// Package didservice is a client of the internal API of the TA's DID service, the
// component that keeps the subscribers' home DIDs (trust-anchor docs/did-service.md,
// "What it does", and docs/free5gc-ta-tandem-integration.md, "The DID service").
//
// The internal API is plain HTTP without authentication; the core's internal network is
// its protection. Only the calls the core needs are here: create a home DID, remove a key
// from it, delete it.
package didservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrNotFound: the DID service does not know the home DID (HTTP 404).
	ErrNotFound = errors.New("didservice: not found")
	// ErrRefused: the DID service refused the call (HTTP 400), e.g. a key fragment that
	// is not in the document. Retrying does not help.
	ErrRefused = errors.New("didservice: refused")
	// ErrUnavailable: no answer, or HTTP 5xx. Retrying later may help.
	ErrUnavailable = errors.New("didservice: unavailable")
	// ErrBadAnswer: an answer that does not fit the documented API.
	ErrBadAnswer = errors.New("didservice: bad answer")
)

// EnrollmentFragment is the key of the core enrollment key in a new home DID document.
const EnrollmentFragment = "core-enrollment"

// segment is the path segment of the subscribers' home DIDs:
// did:web:dids.core.tandem.lab:ue:<id> (TA doc "The DID service").
const segment = "ue"

// DefaultTimeout limits one call when New gets 0.
const DefaultTimeout = 5 * time.Second

// maxAnswer bounds what is read from an answer. A home DID document is far smaller.
const maxAnswer = 64 << 10

// Client is safe for use by many goroutines.
type Client struct {
	base string // e.g. "http://did-service:8080/internal/ue"
	http *http.Client
}

// New returns a client for the DID service at baseURL, e.g. "http://did-service:8080".
func New(baseURL string, timeout time.Duration) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("didservice: address %q is not an http(s) URL", baseURL)
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{
		base: strings.TrimRight(baseURL, "/") + "/internal/" + segment,
		http: &http.Client{Timeout: timeout},
	}, nil
}

// Create makes a new home DID (REST call POST /internal/ue). Its document holds only the
// core enrollment key.
func (c *Client) Create(ctx context.Context) (string, error) {
	body, err := c.call(ctx, http.MethodPost, c.base, nil, http.StatusCreated)
	if err != nil {
		return "", fmt.Errorf("didservice create: %w", err)
	}
	var ans struct {
		DID string `json:"did"`
	}
	if err := json.Unmarshal(body, &ans); err != nil {
		return "", fmt.Errorf("didservice create: %w: %w", ErrBadAnswer, err)
	}
	if _, err := idOf(ans.DID); err != nil {
		return "", fmt.Errorf("didservice create: %w: %w", ErrBadAnswer, err)
	}
	return ans.DID, nil
}

// RemoveKey removes the key with fragment (e.g. EnrollmentFragment) from the home DID's
// document (REST call POST /internal/ue/{id}/keys with {"remove": fragment}).
func (c *Client) RemoveKey(ctx context.Context, homeDID, fragment string) error {
	id, err := idOf(homeDID)
	if err != nil {
		return fmt.Errorf("didservice remove key: %w", err)
	}
	req, _ := json.Marshal(map[string]string{"remove": fragment}) // cannot fail: plain strings
	if _, err := c.call(ctx, http.MethodPost, c.base+"/"+id+"/keys", req, http.StatusOK); err != nil {
		return fmt.Errorf("didservice remove key %q of %s: %w", fragment, homeDID, err)
	}
	return nil
}

// AddKey adds an Ed25519 public key (publicKeyMultibase, "z6Mk...") to the home DID
// (REST call POST /internal/ue/{id}/keys with {"add": ...}). The key becomes "#ue":
// the UE's own key, with which it takes over its owner (TA doc step 3).
func (c *Client) AddKey(ctx context.Context, homeDID, multibase string) error {
	id, err := idOf(homeDID)
	if err != nil {
		return fmt.Errorf("didservice add key: %w", err)
	}
	if !strings.HasPrefix(multibase, "z") {
		return fmt.Errorf("didservice add key: %w: %q is not a base58btc multibase key", ErrRefused, multibase)
	}
	req, _ := json.Marshal(map[string]string{"add": multibase}) // cannot fail: plain strings
	if _, err := c.call(ctx, http.MethodPost, c.base+"/"+id+"/keys", req, http.StatusOK); err != nil {
		return fmt.Errorf("didservice add key to %s: %w", homeDID, err)
	}
	return nil
}

// Delete deletes the home DID (REST call DELETE /internal/ue/{id}). From then on the TA
// accepts nobody as that DID. A DID the service does not know gives ErrNotFound.
func (c *Client) Delete(ctx context.Context, homeDID string) error {
	id, err := idOf(homeDID)
	if err != nil {
		return fmt.Errorf("didservice delete: %w", err)
	}
	if _, err := c.call(ctx, http.MethodDelete, c.base+"/"+id, nil, http.StatusNoContent); err != nil {
		return fmt.Errorf("didservice delete %s: %w", homeDID, err)
	}
	return nil
}

func (c *Client) call(ctx context.Context, method, target string, body []byte, want int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadAnswer, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }() // the answer is read in full below
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return nil, fmt.Errorf("%w: reading the answer: %w", ErrUnavailable, err)
	}
	switch {
	case resp.StatusCode == want:
		return data, nil
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w: %s", ErrNotFound, errorText(data))
	case resp.StatusCode == http.StatusBadRequest:
		return nil, fmt.Errorf("%w: %s", ErrRefused, errorText(data))
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: HTTP %d: %s", ErrUnavailable, resp.StatusCode, errorText(data))
	default:
		return nil, fmt.Errorf("%w: HTTP %d, want %d: %s", ErrBadAnswer, resp.StatusCode, want, errorText(data))
	}
}

// errorText returns the "error" field of an error answer ({"error": "..."}), or a short
// excerpt of the raw answer.
func errorText(data []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &e) == nil && e.Error != "" {
		return e.Error
	}
	if len(data) > 200 {
		data = data[:200]
	}
	return strings.TrimSpace(string(data))
}

// idOf returns the <id> of a home DID "did:...:ue:<id>": 32 lowercase hex characters
// (docs/did-service.md: 16 random bytes in lowercase hex). It also keeps any other
// string out of the request paths.
func idOf(homeDID string) (string, error) {
	i := strings.LastIndex(homeDID, ":"+segment+":")
	if !strings.HasPrefix(homeDID, "did:") || i < 0 {
		return "", fmt.Errorf("%w: %q is not a home DID (did:...:%s:<id>)", ErrBadAnswer, homeDID, segment)
	}
	id := homeDID[i+len(segment)+2:]
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return "", fmt.Errorf("%w: %q: the ID is not 32 lowercase hex characters", ErrBadAnswer, homeDID)
	}
	return id, nil
}
