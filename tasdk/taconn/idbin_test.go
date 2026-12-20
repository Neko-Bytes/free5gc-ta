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

// idBinAuth is the identity of the plaintext fake TA in conn_test.go: the owner ID in
// `id-bin` metadata, as the TA's legacy listener reads it. Tests only: the core uses
// MTLSAuth (the production LegacyAuth was removed in PLAN.md 9.8).
type idBinAuth struct {
	// OwnerID is the owner to act as.
	OwnerID uint64
}

func (a idBinAuth) validate() error {
	if a.OwnerID == 0 {
		return fmt.Errorf("%w: idBinAuth.OwnerID must not be 0", ErrInvalidConfig)
	}
	return nil
}

func (a idBinAuth) dialOptions() ([]grpc.DialOption, error) {
	return []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, nil
}

func (a idBinAuth) outgoing(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "id-bin", encodeOwnerID(a.OwnerID))
}

// establish checks that the configured owner exists, by reading its own category map.
// A wrong admin-owner-id in the TA config shows up here, at startup, and not at the
// first subscriber request.
func (a idBinAuth) establish(ctx context.Context, c *Conn) (uint64, error) {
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
