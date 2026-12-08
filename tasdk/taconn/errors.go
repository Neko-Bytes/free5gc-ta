package taconn

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Error kinds. Callers test for them with errors.Is, for example:
//
//	if errors.Is(err, taconn.ErrUnavailable) { ... answer 503/500, never 404 ... }
//
// A missing key is NOT an error: the TA returns an empty value for it.
var (
	// ErrInvalidConfig: the Config passed to Dial is incomplete or wrong.
	ErrInvalidConfig = errors.New("taconn: invalid config")
	// ErrUnavailable: the TA did not answer in time or cannot be reached. Retrying later can help.
	ErrUnavailable = errors.New("taconn: trust anchor unavailable")
	// ErrDenied: the caller has no right (no link) to the owner's category.
	ErrDenied = errors.New("taconn: permission denied")
	// ErrUnauthenticated: the TA does not accept the caller's identity. Do not retry
	// with the same identity (TA guide: a revoked key stays revoked).
	ErrUnauthenticated = errors.New("taconn: unauthenticated")
	// ErrInvalidArgument: the TA rejected the request itself (bad location, reserved key, ...).
	ErrInvalidArgument = errors.New("taconn: invalid argument")
	// ErrNotFound: the TA reports NOT_FOUND, e.g. an unknown remote TA.
	// It does not mean "missing key" (see above).
	ErrNotFound = errors.New("taconn: not found")
	// ErrInternal: any other failure inside the TA.
	ErrInternal = errors.New("taconn: internal trust anchor error")
)

// mapErr converts an error from a gRPC call into one of the kinds above.
//
// The result wraps BOTH the kind and the original error ("%w" twice, Go >= 1.20),
// so errors.Is(err, ErrDenied) works and the gRPC status message is kept for logs.
// op names the operation, e.g. "read owner 5 cat 3 key auth".
func mapErr(op string, err error) error {
	if err == nil {
		return nil
	}

	// The caller cancelled its own context: report that unchanged.
	if errors.Is(err, context.Canceled) || status.Code(err) == codes.Canceled {
		return fmt.Errorf("taconn %s: %w", op, context.Canceled)
	}

	var kind error
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Aborted:
		kind = ErrUnavailable
	case codes.PermissionDenied:
		kind = ErrDenied
	case codes.Unauthenticated:
		kind = ErrUnauthenticated
	case codes.InvalidArgument, codes.OutOfRange, codes.FailedPrecondition:
		kind = ErrInvalidArgument
	case codes.NotFound:
		kind = ErrNotFound
	default:
		// codes.Unknown also lands here. A plain context.DeadlineExceeded that is not a
		// gRPC status (rare) is still a timeout.
		if errors.Is(err, context.DeadlineExceeded) {
			kind = ErrUnavailable
		} else {
			kind = ErrInternal
		}
	}
	return fmt.Errorf("taconn %s: %w: %w", op, kind, err)
}
