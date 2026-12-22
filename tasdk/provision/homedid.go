package provision

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/didservice"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/internal/redact"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

// Owners creates and retires the TA owners of subscribers. HomeDIDs is the real one.
type Owners interface {
	// NewOwner creates the owner of a new subscriber and returns it with its home DID.
	NewOwner(ctx context.Context) (owner uint64, homeDID string, err error)
	// Retire deletes the home DID, so that nobody can act as the owner any more. The TA
	// keeps the owner itself (it cannot delete owners). A home DID that is gone already
	// is not an error, so a delete can be retried.
	Retire(ctx context.Context, homeDID string) error
}

// DefaultEnrollWait is how long NewOwner retries add_owner as a new home DID. The TA
// fetches the new DID document over did:web on the first connection, and caches a
// failure for up to 10 s (TA doc, "Timing"); the TA team's own lab check retries 15 s
// (trust-anchor deploy/tandem-lab-operator/e2e.sh).
const DefaultEnrollWait = 15 * time.Second

// HomeDIDsConfig is what HomeDIDs needs.
type HomeDIDsConfig struct {
	// DIDService is the DID service's internal API.
	DIDService *didservice.Client
	// TA is the connection to the TA's mTLS listener (Addr, CallTimeout). Auth is ignored:
	// every enrollment connects as the new home DID.
	TA taconn.Config
	// EnrollmentKey is the core enrollment key; the DID service puts it into every new
	// home DID document as #core-enrollment.
	EnrollmentKey ed25519.PrivateKey
	// TADID is the TA's did:key, as for the NFs' own connections.
	TADID string
	// EnrollWait: see DefaultEnrollWait. 0 means DefaultEnrollWait.
	EnrollWait time.Duration
}

// HomeDIDs creates subscriber owners with home DIDs, in the order of the TA doc
// (trust-anchor docs/free5gc-ta-tandem-integration.md, step 2):
//
//  1. REST call POST /internal/ue to the DID service: a new home DID, holding only the
//     core enrollment key. Only then connect as it, or the TA caches the failure.
//  2. Connect to the TA as the home DID with the enrollment key, call add_owner, close
//     the connection right away. Retried for EnrollWait.
//  3. Only after add_owner worked: remove the enrollment key from the document. From
//     then on nobody acts as the owner; the core works through its admin links.
type HomeDIDs struct {
	dids  *didservice.Client
	wait  time.Duration
	every time.Duration
	// enroll is step 2 for one attempt; tests replace it.
	enroll func(ctx context.Context, homeDID string) (uint64, error)
}

var _ Owners = (*HomeDIDs)(nil)

// NewHomeDIDs checks cfg and returns a HomeDIDs.
func NewHomeDIDs(cfg HomeDIDsConfig) (*HomeDIDs, error) {
	if cfg.DIDService == nil {
		return nil, fmt.Errorf("provision: %w: no DID service", taconn.ErrInvalidConfig)
	}
	// The DID here is a placeholder: the real one is known only after step 1.
	if err := (taconn.MTLSAuth{Key: cfg.EnrollmentKey, DID: "did:web:check", TADID: cfg.TADID}).Validate(); err != nil {
		return nil, fmt.Errorf("provision: core enrollment: %w", err)
	}
	h := &HomeDIDs{dids: cfg.DIDService, wait: cfg.EnrollWait, every: time.Second}
	if h.wait <= 0 {
		h.wait = DefaultEnrollWait
	}
	h.enroll = func(ctx context.Context, homeDID string) (uint64, error) {
		ta := cfg.TA
		ta.Auth = taconn.MTLSAuth{Key: cfg.EnrollmentKey, DID: homeDID, TADID: cfg.TADID}
		conn, err := taconn.Dial(ctx, ta)
		if err != nil {
			return 0, err
		}
		owner := conn.OwnerID()
		if err := conn.Close(); err != nil {
			return 0, fmt.Errorf("close the enrollment connection: %w", err)
		}
		return owner, nil
	}
	return h, nil
}

// NewOwner runs steps 1-3. If step 2 or 3 fails, it deletes the new home DID again, so
// that no document with the enrollment key is left behind; an owner created in step 2
// then stays in the TA unused (like any owner without a phonebook entry).
func (h *HomeDIDs) NewOwner(ctx context.Context) (uint64, string, error) {
	homeDID, err := h.dids.Create(ctx)
	if err != nil {
		return 0, "", fmt.Errorf("new home DID: %w", err)
	}
	owner, err := h.enrollWithRetry(ctx, homeDID)
	if err == nil {
		err = h.dids.RemoveKey(ctx, homeDID, didservice.EnrollmentFragment)
	}
	if err != nil {
		return 0, "", hideHomeDID(errors.Join(fmt.Errorf("enroll %s: %w", homeDID, err), h.forget(ctx, homeDID)), homeDID)
	}
	return owner, homeDID, nil
}

// hideHomeDID replaces the home DID's <id> in an error text. It names one subscriber, and
// it comes back in DIDs (taconn, the TA) and in the DID service URLs (/internal/ue/<id>).
func hideHomeDID(err error, homeDID string) error {
	return redact.As(err, homeDID[strings.LastIndex(homeDID, ":")+1:], "<id>")
}

func (h *HomeDIDs) enrollWithRetry(ctx context.Context, homeDID string) (uint64, error) {
	deadline := time.Now().Add(h.wait)
	for {
		owner, err := h.enroll(ctx, homeDID)
		if err == nil {
			return owner, nil
		}
		if errors.Is(err, taconn.ErrInvalidConfig) || time.Now().Add(h.every).After(deadline) {
			return 0, fmt.Errorf("add_owner: %w", err)
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("add_owner: %w", errors.Join(ctx.Err(), err))
		case <-time.After(h.every):
		}
	}
}

// forget deletes a half-created home DID. It runs also when ctx is cancelled (that may
// be why NewOwner failed), with its own short deadline.
func (h *HomeDIDs) forget(ctx context.Context, homeDID string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), didservice.DefaultTimeout)
	defer cancel()
	if err := h.dids.Delete(ctx, homeDID); err != nil && !errors.Is(err, didservice.ErrNotFound) {
		return fmt.Errorf("delete the unused home DID: %w", err)
	}
	return nil
}

// Retire deletes the home DID at the DID service (REST call DELETE /internal/ue/{id}).
func (h *HomeDIDs) Retire(ctx context.Context, homeDID string) error {
	if err := h.dids.Delete(ctx, homeDID); err != nil && !errors.Is(err, didservice.ErrNotFound) {
		return hideHomeDID(err, homeDID)
	}
	return nil
}
