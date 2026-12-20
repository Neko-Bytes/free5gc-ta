package didservice

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testDID = "did:web:dids.core.tandem.lab:ue:0123456789abcdef0123456789abcdef"

// The answers below are the ones docs/did-service.md documents for the internal API.
func TestCalls(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(body))
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/internal/ue":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"did": "`+testDID+`"}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/keys"):
			_, _ = io.WriteString(w, `{"id": "`+testDID+`"}`)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	did, err := c.Create(ctx)
	if err != nil || did != testDID {
		t.Fatalf("Create = %q, %v", did, err)
	}
	if err := c.RemoveKey(ctx, did, EnrollmentFragment); err != nil {
		t.Fatalf("RemoveKey: %v", err)
	}
	if err := c.AddKey(ctx, did, "z6MkUE"); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	if err := c.AddKey(ctx, did, "did:key:z6MkUE"); !errors.Is(err, ErrRefused) {
		t.Fatalf("AddKey with a did:key = %v, want ErrRefused before any call", err)
	}
	if err := c.Delete(ctx, did); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	want := []string{
		"POST /internal/ue ",
		`POST /internal/ue/0123456789abcdef0123456789abcdef/keys {"remove":"core-enrollment"}`,
		`POST /internal/ue/0123456789abcdef0123456789abcdef/keys {"add":"z6MkUE"}`,
		"DELETE /internal/ue/0123456789abcdef0123456789abcdef ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"unknown id", http.StatusNotFound, `{"error": "unknown id"}`, ErrNotFound},
		{"refused", http.StatusBadRequest, `{"error": "no fragment core-enrollment"}`, ErrRefused},
		{"server error", http.StatusBadGateway, "", ErrUnavailable},
		{"unexpected status", http.StatusOK, "", ErrBadAnswer}, // DELETE answers 204
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			c, _ := New(srv.URL, 0)
			err := c.Delete(context.Background(), testDID)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCreateChecksTheDID(t *testing.T) {
	for _, body := range []string{`{"did": "did:web:x:ue:../../etc"}`, `{"did": ""}`, `not json`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, body)
		}))
		c, _ := New(srv.URL, 0)
		if did, err := c.Create(context.Background()); !errors.Is(err, ErrBadAnswer) {
			t.Errorf("answer %s: Create = %q, %v; want ErrBadAnswer", body, did, err)
		}
		srv.Close()
	}
}

func TestIDOf(t *testing.T) {
	bad := []string{"", "did:web:x", "did:web:x:ue:ABCDEF0123456789abcdef0123456789", "ue:0123456789abcdef0123456789abcdef",
		"did:web:x:ue:0123456789abcdef0123456789abcde/", "did:web:x:ue:0123456789abcdef0123456789abcdef0"}
	for _, did := range bad {
		if id, err := idOf(did); err == nil {
			t.Errorf("idOf(%q) = %q, want an error", did, id)
		}
	}
	if id, err := idOf(testDID); err != nil || id != "0123456789abcdef0123456789abcdef" {
		t.Errorf("idOf(testDID) = %q, %v", id, err)
	}
}

func TestNewChecksTheAddress(t *testing.T) {
	for _, a := range []string{"", "did-service:8080", "ftp://x", "http://"} {
		if _, err := New(a, 0); err == nil {
			t.Errorf("New(%q) accepted", a)
		}
	}
}
