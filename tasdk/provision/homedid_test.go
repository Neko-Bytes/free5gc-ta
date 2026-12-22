package provision

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/didservice"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
)

const fakeHomeDID = "did:web:dids.core.tandem.lab:ue:0123456789abcdef0123456789abcdef"

// fakeDIDService answers the internal API like docs/did-service.md and logs each call
// into log, shared with the fake enrollment.
func fakeDIDService(t *testing.T, log *callLog) *didservice.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/internal/ue":
			log.add("create")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"did": "`+fakeHomeDID+`"}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/keys"):
			log.add("remove " + string(body))
			_, _ = io.WriteString(w, `{}`)
		case r.Method == http.MethodDelete:
			log.add("delete")
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := didservice.New(srv.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, s)
}

func (l *callLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.calls, ", ")
}

// newTestHomeDIDs: enrollment fails failFirst times with err, then returns owner 42.
func newTestHomeDIDs(t *testing.T, log *callLog, failFirst int, err error) *HomeDIDs {
	t.Helper()
	h := &HomeDIDs{dids: fakeDIDService(t, log), wait: time.Second, every: time.Millisecond}
	attempts := 0
	h.enroll = func(_ context.Context, homeDID string) (uint64, error) {
		attempts++
		log.add(fmt.Sprintf("add_owner as %s", homeDID[strings.LastIndex(homeDID, ":")+1:][:4]))
		if attempts <= failFirst {
			return 0, err
		}
		return 42, nil
	}
	return h
}

func TestHomeDIDsOrder(t *testing.T) {
	tests := []struct {
		name      string
		failFirst int
		err       error
		wantCalls string
		wantErr   bool
	}{
		{"first try", 0, nil,
			`create, add_owner as 0123, remove {"remove":"core-enrollment"}`, false},
		// The TA closes a connection whose DID document it cannot fetch yet: Unavailable.
		{"TA not ready yet", 2, taconn.ErrUnavailable,
			`create, add_owner as 0123, add_owner as 0123, add_owner as 0123, remove {"remove":"core-enrollment"}`, false},
		// Never enrolled: the document with the enrollment key is deleted again.
		{"bad config", 5, taconn.ErrInvalidConfig, `create, add_owner as 0123, delete`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			log := &callLog{}
			h := newTestHomeDIDs(t, log, tc.failFirst, tc.err)
			owner, did, err := h.NewOwner(context.Background())
			if tc.wantErr != (err != nil) {
				t.Fatalf("NewOwner = %d, %q, %v", owner, did, err)
			}
			if !tc.wantErr && (owner != 42 || did != fakeHomeDID) {
				t.Errorf("NewOwner = %d, %q; want 42, %q", owner, did, fakeHomeDID)
			}
			if log.String() != tc.wantCalls {
				t.Errorf("calls: %s\nwant:  %s", log, tc.wantCalls)
			}
		})
	}
}

func TestHomeDIDsGivesUpAfterWait(t *testing.T) {
	log := &callLog{}
	h := newTestHomeDIDs(t, log, 1<<30, taconn.ErrUnavailable)
	h.wait = 20 * time.Millisecond
	_, _, err := h.NewOwner(context.Background())
	if !errors.Is(err, taconn.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if !strings.HasSuffix(log.String(), "delete") {
		t.Errorf("the unused home DID was not deleted: %s", log)
	}
	// The home DID names one subscriber: it must not reach the webconsole log.
	if id := fakeHomeDID[strings.LastIndex(fakeHomeDID, ":")+1:]; strings.Contains(err.Error(), id) {
		t.Errorf("error text contains the home DID: %v", err)
	}
}

func TestRetireIgnoresUnknownDID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	c, _ := didservice.New(srv.URL, time.Second)
	h := &HomeDIDs{dids: c}
	if err := h.Retire(context.Background(), fakeHomeDID); err != nil {
		t.Errorf("Retire of a DID that is gone: %v (a retried delete must finish)", err)
	}
}
