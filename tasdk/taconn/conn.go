package taconn

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/pb"
)

// DefaultCallTimeout is used when Config.CallTimeout is 0.
const DefaultCallTimeout = 2 * time.Second

// Config holds everything Dial needs.
type Config struct {
	// Addr is the TA's gRPC address, e.g. "127.0.0.1:9000".
	Addr string
	// Auth selects how the client identifies itself, e.g. LegacyAuth{OwnerID: 1}.
	Auth Auth
	// CallTimeout limits every single RPC. 0 means DefaultCallTimeout.
	CallTimeout time.Duration

	// extraDialOptions lets the tests in this package connect to an in-memory server.
	extraDialOptions []grpc.DialOption
}

func (cfg Config) validate() error {
	if cfg.Addr == "" {
		return fmt.Errorf("%w: Addr is empty", ErrInvalidConfig)
	}
	if cfg.Auth == nil {
		return fmt.Errorf("%w: Auth is nil", ErrInvalidConfig)
	}
	if cfg.CallTimeout < 0 {
		return fmt.Errorf("%w: CallTimeout is negative", ErrInvalidConfig)
	}
	return cfg.Auth.validate()
}

// Location addresses one value in the TA: owner, category, key.
// The TA ID is filled in by Conn, so callers never deal with it.
type Location struct {
	Owner    uint64
	Category byte
	Key      string
}

func (l Location) String() string {
	return fmt.Sprintf("owner=%d cat=%#02x key=%q", l.Owner, l.Category, l.Key)
}

// Conn is a connection to one TA, acting as one owner.
//
// All fields are set once in Dial and never change afterwards. That is why a Conn is
// safe for use by many goroutines at the same time without any mutex. The underlying
// grpc.ClientConn reconnects by itself if the TCP connection drops.
type Conn struct {
	cc      *grpc.ClientConn
	rpc     pb.TrustAnchorClient
	auth    Auth
	timeout time.Duration
	taID    string
	ownerID uint64
}

// Dial makes ONE attempt to connect: it asks the TA for its ID and lets the Auth
// establish the owner identity. Use DialWithRetry to keep trying at startup.
func Dial(ctx context.Context, cfg Config) (*Conn, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	timeout := cfg.CallTimeout
	if timeout == 0 {
		timeout = DefaultCallTimeout
	}

	opts, err := cfg.Auth.dialOptions()
	if err != nil {
		return nil, fmt.Errorf("taconn dial %s: %w", cfg.Addr, err)
	}
	opts = append(opts, cfg.extraDialOptions...)

	// NewClient does not connect yet. The first RPC below opens the connection.
	cc, err := grpc.NewClient(cfg.Addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("%w: grpc client for %s: %w", ErrInvalidConfig, cfg.Addr, err)
	}

	c := &Conn{cc: cc, rpc: pb.NewTrustAnchorClient(cc), auth: cfg.Auth, timeout: timeout}

	if err := c.fetchTaID(ctx); err != nil {
		_ = cc.Close() // the dial error matters more than a close error
		return nil, err
	}
	owner, err := cfg.Auth.establish(ctx, c)
	if err != nil {
		_ = cc.Close()
		return nil, err
	}
	c.ownerID = owner
	return c, nil
}

// DialWithRetry calls Dial until it works, until ctx ends, or until the error cannot be
// fixed by waiting (invalid config, rejected identity). onRetry, if not nil, is called
// after each failed attempt, e.g. to log it.
func DialWithRetry(ctx context.Context, cfg Config, interval time.Duration,
	onRetry func(attempt int, err error),
) (*Conn, error) {
	if interval <= 0 {
		return nil, fmt.Errorf("%w: retry interval must be > 0", ErrInvalidConfig)
	}
	for attempt := 1; ; attempt++ {
		c, err := Dial(ctx, cfg)
		if err == nil {
			return c, nil
		}
		if errors.Is(err, ErrInvalidConfig) || errors.Is(err, ErrUnauthenticated) {
			return nil, err
		}
		if onRetry != nil {
			onRetry(attempt, err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("taconn dial: gave up after %d attempts: %w", attempt, errors.Join(ctx.Err(), err))
		case <-time.After(interval):
		}
	}
}

func (c *Conn) fetchTaID(ctx context.Context) error {
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	res, err := c.rpc.GetTaId(cctx, &pb.Empty{})
	if err != nil {
		return mapErr("get_ta_id", err)
	}
	if res.GetTaId() == "" {
		return fmt.Errorf("taconn get_ta_id: %w: TA returned an empty TA ID", ErrInternal)
	}
	c.taID = res.GetTaId()
	return nil
}

// callCtx gives one RPC its own deadline and the caller's identity.
// If ctx already has an earlier deadline, that earlier deadline wins.
// Always call the returned cancel function (use defer).
func (c *Conn) callCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	return c.auth.outgoing(ctx), cancel
}

func (c *Conn) location(l Location) *pb.Location {
	return &pb.Location{
		OwnerId:  l.Owner,
		Category: []byte{l.Category},
		Key:      []byte(l.Key),
		TaId:     c.taID,
	}
}

// TaID returns the ID of the connected TA.
func (c *Conn) TaID() string { return c.taID }

// OwnerID returns the owner this connection acts as.
func (c *Conn) OwnerID() uint64 { return c.ownerID }

// Read returns the stored bytes. A key that does not exist gives an empty value and no
// error: deciding what "empty" means is the job of the layer above (tastore).
func (c *Conn) Read(ctx context.Context, l Location) ([]byte, error) {
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	res, err := c.rpc.Read(cctx, &pb.Read{Location: c.location(l)})
	if err != nil {
		return nil, mapErr("read "+l.String(), err)
	}
	return res.GetValue(), nil
}

// Write stores value under l. The TA keeps every earlier version in its audit log.
func (c *Conn) Write(ctx context.Context, l Location, value []byte) error {
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	if _, err := c.rpc.Write(cctx, &pb.Write{Location: c.location(l), Value: value}); err != nil {
		return mapErr("write "+l.String(), err)
	}
	return nil
}

// ListCategory returns all key/value pairs of one category of one owner.
func (c *Conn) ListCategory(ctx context.Context, owner uint64, category byte) (map[string][]byte, error) {
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	res, err := c.rpc.GetCategory(cctx, &pb.GetCategory{
		OwnerId:  owner,
		Category: []byte{category},
		TaId:     c.taID,
	})
	if err != nil {
		return nil, mapErr(fmt.Sprintf("get_category owner=%d cat=%#02x", owner, category), err)
	}
	out := make(map[string][]byte, len(res.GetEntries()))
	for _, e := range res.GetEntries() {
		out[string(e.GetKey())] = e.GetValue()
	}
	return out, nil
}

// AddOwner registers a new owner and returns its ID. On the legacy listener every call
// creates a new owner. Only provisioning code should call it (plan phase 6).
func (c *Conn) AddOwner(ctx context.Context) (uint64, error) {
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	res, err := c.rpc.AddOwner(cctx, &pb.AddOwner{})
	if err != nil {
		return 0, mapErr("add_owner", err)
	}
	if res.GetOwnerId() == 0 {
		return 0, fmt.Errorf("taconn add_owner: %w: TA returned owner 0", ErrInternal)
	}
	return res.GetOwnerId(), nil
}

// Close releases the connection. Calls after Close fail.
func (c *Conn) Close() error {
	if err := c.cc.Close(); err != nil {
		return fmt.Errorf("taconn close: %w", err)
	}
	return nil
}
