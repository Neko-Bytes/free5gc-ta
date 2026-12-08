package taconn

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A "table-driven test": one slice of cases, one loop. Adding a case is one line.
func TestMapErr(t *testing.T) {
	cases := []struct {
		name string
		in   error
		want error
	}{
		{"unavailable", status.Error(codes.Unavailable, "boom"), ErrUnavailable},
		{"deadline", status.Error(codes.DeadlineExceeded, "boom"), ErrUnavailable},
		{"plain context deadline", context.DeadlineExceeded, ErrUnavailable},
		{"permission denied", status.Error(codes.PermissionDenied, "boom"), ErrDenied},
		{"unauthenticated", status.Error(codes.Unauthenticated, "boom"), ErrUnauthenticated},
		{"invalid argument", status.Error(codes.InvalidArgument, "boom"), ErrInvalidArgument},
		{"not found", status.Error(codes.NotFound, "boom"), ErrNotFound},
		{"internal", status.Error(codes.Internal, "boom"), ErrInternal},
		{"non-grpc error", errors.New("boom"), ErrInternal},
		{"cancelled", status.Error(codes.Canceled, "boom"), context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapErr("op", tc.in)
			if !errors.Is(got, tc.want) {
				t.Fatalf("mapErr(%v) = %v, want it to wrap %v", tc.in, got, tc.want)
			}
			if !strings.HasPrefix(got.Error(), "taconn op") {
				t.Errorf("error %q does not name the operation", got)
			}
		})
	}
}

func TestMapErrNil(t *testing.T) {
	if err := mapErr("op", nil); err != nil {
		t.Fatalf("mapErr(nil) = %v, want nil", err)
	}
}

func TestMapErrKeepsOriginalMessage(t *testing.T) {
	err := mapErr("read", status.Error(codes.PermissionDenied, "no link to category 3"))
	if !strings.Contains(err.Error(), "no link to category 3") {
		t.Fatalf("error %q lost the TA's message", err)
	}
}
