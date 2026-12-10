package taconn

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/pb"
)

// Auth decides how the client proves to the TA who it is.
//
// The methods are unexported (lower-case), so only this package can implement Auth.
// That keeps every way of authenticating in one place: today LegacyAuth, later an
// mTLS variant (plan phase 8). Code outside the package only picks one, for example
// taconn.LegacyAuth{OwnerID: 1}.
type Auth interface {
	// validate checks the settings before anything is dialled.
	validate() error
	// dialOptions returns the transport settings (plaintext or TLS).
	dialOptions() ([]grpc.DialOption, error)
	// outgoing adds per-call identity data (e.g. metadata) to a call's context.
	outgoing(ctx context.Context) context.Context
	// establish runs once after the TA answered get_ta_id. It returns the owner ID the
	// client acts as from now on.
	establish(ctx context.Context, c *Conn) (uint64, error)
}

// LegacyAuth talks to the TA's plaintext legacy listener (TA config `legacy-listen-address`).
//
// The caller is whatever owner ID is sent in the `id-bin` metadata: 8 bytes, big-endian.
// The TA does not check it (trust-anchor/src/api/auth.rs header). Use it only for
// development and for the transition to mTLS.
type LegacyAuth struct {
	// OwnerID is the owner to act as. free5gc uses 1, the TA's admin-owner-id.
	OwnerID uint64
}

func (a LegacyAuth) validate() error {
	if a.OwnerID == 0 {
		return fmt.Errorf("%w: LegacyAuth.OwnerID must not be 0", ErrInvalidConfig)
	}
	return nil
}

func (a LegacyAuth) dialOptions() ([]grpc.DialOption, error) {
	return []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, nil
}

func (a LegacyAuth) outgoing(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "id-bin", encodeOwnerID(a.OwnerID))
}

// establish checks that the configured owner exists, by reading its own category map.
// A wrong admin-owner-id in the TA config shows up here, at startup, and not at the
// first subscriber request.
func (a LegacyAuth) establish(ctx context.Context, c *Conn) (uint64, error) {
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	if _, err := c.rpc.GetMap(cctx, &pb.GetMap{}); err != nil {
		err = mapErr(fmt.Sprintf("get_map as owner %d", a.OwnerID), err)
		if errors.Is(err, ErrUnavailable) || errors.Is(err, context.Canceled) {
			return 0, err // the TA is not reachable (yet): DialWithRetry tries again
		}
		// The TA answered and refused the owner. The real TA reports an unknown caller
		// as INTERNAL (trust-anchor src/api/rpc.rs get_map → state get_owner_space), so
		// the code alone does not tell; waiting does not fix it in any case.
		return 0, fmt.Errorf("%w: owner %d rejected (check admin-owner-id in the TA config): %w",
			ErrUnauthenticated, a.OwnerID, err)
	}
	return a.OwnerID, nil
}

// encodeOwnerID returns the 8-byte big-endian form that `id-bin` expects.
// gRPC base64-encodes values of keys that end in "-bin" on the wire by itself.
func encodeOwnerID(id uint64) string {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, id)
	return string(b)
}
