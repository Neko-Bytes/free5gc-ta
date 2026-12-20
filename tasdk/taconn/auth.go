package taconn

import (
	"context"

	"google.golang.org/grpc"
)

// Auth decides how the client proves to the TA who it is.
//
// The methods are unexported (lower-case), so only this package can implement Auth.
// That keeps every way of authenticating in one place: MTLSAuth (mtls.go), the TA's
// mTLS listener. Code outside the package builds one with MTLSConfig.Auth.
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
