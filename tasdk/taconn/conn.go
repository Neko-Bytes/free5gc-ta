package taconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/pb"
)

// DefaultCallTimeout is used when Config.CallTimeout is 0.
const DefaultCallTimeout = 2 * time.Second

// Config holds everything Dial needs.
type Config struct {
	// Addr is the TA's gRPC address, e.g. "127.0.0.1:9000".
	Addr string
	// Auth selects how the client identifies itself: MTLSAuth (MTLSConfig.Auth).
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
// All fields except revoked are set once in Dial and never change afterwards; revoked is
// atomic. That is why a Conn is safe for use by many goroutines at the same time without
// any mutex. The underlying grpc.ClientConn reconnects by itself if the TCP connection drops.
type Conn struct {
	cc      *grpc.ClientConn
	rpc     pb.TrustAnchorClient
	auth    Auth
	timeout time.Duration
	taID    string
	ownerID uint64
	// revoked is set by the first UNAUTHENTICATED answer. The TA then no longer accepts
	// this key (it was revoked), and a client must not retry with it
	// (trust-anchor docs/free5gc-ta-tandem-integration.md, "Timing"): later calls fail here.
	revoked atomic.Bool
}

const (
	// maxRecvMsgSize bounds one answer. get_category returns a whole category in one message,
	// and the phonebook category grows with every subscriber: grpc-go's default of 4 MiB is
	// too small for it. (The TA's own clients set no limit at all.)
	maxRecvMsgSize = 64 << 20
	// A TA host that disappears without closing the connection is noticed after about
	// keepaliveTime + keepaliveTimeout, not after the kernel's retransmission limit (many
	// minutes). grpc-go also sets TCP_USER_TIMEOUT to keepaliveTimeout. Pings go out only
	// while a call is open (UDR and PCF: always, the phonebook watch).
	keepaliveTime    = 30 * time.Second
	keepaliveTimeout = 10 * time.Second
)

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
	opts = append(opts,
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxRecvMsgSize)),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: keepaliveTime, Timeout: keepaliveTimeout}))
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
// fixed by waiting (invalid config, UNAUTHENTICATED). onRetry, if not nil, is called
// after each failed attempt, e.g. to log it. A key the TA does not accept is retried:
// the TA drops such a handshake without a TLS alert, so it looks like a TA that is down
// (decisions D44; the TA log names the reason).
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

// fail maps a call error and latches the Conn on UNAUTHENTICATED.
func (c *Conn) fail(op string, err error) error {
	err = mapErr(op, err)
	if errors.Is(err, ErrUnauthenticated) {
		c.revoked.Store(true)
	}
	return err
}

// refused returns an ErrUnauthenticated error, without a call, once the TA refused this key.
func (c *Conn) refused(op string) error {
	if c.revoked.Load() {
		return fmt.Errorf("taconn %s: %w: the TA refused this key earlier (revoked?); "+
			"restart with a key from the core's DID document", op, ErrUnauthenticated)
	}
	return nil
}

// TaID returns the ID of the connected TA.
func (c *Conn) TaID() string { return c.taID }

// OwnerID returns the owner this connection acts as.
func (c *Conn) OwnerID() uint64 { return c.ownerID }

// Read returns the stored bytes. A key that does not exist gives an empty value and no
// error: deciding what "empty" means is the job of the layer above (tastore).
func (c *Conn) Read(ctx context.Context, l Location) ([]byte, error) {
	if err := c.refused("read " + l.String()); err != nil {
		return nil, err
	}
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	res, err := c.rpc.Read(cctx, &pb.Read{Location: c.location(l)})
	if err != nil {
		return nil, c.fail("read "+l.String(), err)
	}
	return res.GetValue(), nil
}

// Write stores value under l. The TA keeps every earlier version in its audit log.
func (c *Conn) Write(ctx context.Context, l Location, value []byte) error {
	if err := c.refused("write " + l.String()); err != nil {
		return err
	}
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	if _, err := c.rpc.Write(cctx, &pb.Write{Location: c.location(l), Value: value}); err != nil {
		return c.fail("write "+l.String(), err)
	}
	return nil
}

// ListCategory returns all key/value pairs of one category of one owner.
func (c *Conn) ListCategory(ctx context.Context, owner uint64, category byte) (map[string][]byte, error) {
	op := fmt.Sprintf("get_category owner=%d cat=%#02x", owner, category)
	if err := c.refused(op); err != nil {
		return nil, err
	}
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	res, err := c.rpc.GetCategory(cctx, &pb.GetCategory{
		OwnerId:  owner,
		Category: []byte{category},
		TaId:     c.taID,
	})
	if err != nil {
		return nil, c.fail(op, err)
	}
	out := make(map[string][]byte, len(res.GetEntries()))
	for _, e := range res.GetEntries() {
		out[string(e.GetKey())] = e.GetValue()
	}
	return out, nil
}

// WatchCategory follows the writes to one category (TA subscribe_value_updates) and
// blocks until the stream ends. onSubscribed runs once the TA accepted the subscription:
// writes before that moment are not reported. onWrite gets the key of each later write,
// in the order of the writes per writer. Delivery is best effort.
//
// It returns ctx's error when ctx ends; ErrDenied when the read right is gone (the TA's
// access_lost); an ErrUnavailable error when the TA closed the stream for another reason
// (it fell behind, TA shutdown): read again and watch anew. The stream has no deadline.
func (c *Conn) WatchCategory(ctx context.Context, owner uint64, category byte,
	onSubscribed func(), onWrite func(key string),
) error {
	op := fmt.Sprintf("subscribe_value_updates owner=%d cat=%#02x", owner, category)
	if err := c.refused(op); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(c.auth.outgoing(ctx))
	defer cancel()
	stream, err := c.rpc.SubscribeValueUpdates(ctx, &pb.SubscribeValues{Location: &pb.Location{
		OwnerId: owner, Category: []byte{category}, TaId: c.taID,
	}})
	if err != nil {
		return c.fail(op, err)
	}
	// The TA answers with headers once it has checked the read right.
	if _, err := stream.Header(); err != nil {
		return c.fail(op, err)
	}
	onSubscribed()
	for {
		n, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("taconn %s: %w: stream closed by the TA", op, ErrUnavailable)
		}
		if err != nil {
			return c.fail(op, err)
		}
		if n.GetAccessLost() {
			return fmt.Errorf("taconn %s: %w: read right gone", op, ErrDenied)
		}
		onWrite(string(n.GetLocation().GetKey()))
	}
}

// Close releases the connection. Calls after Close fail.
func (c *Conn) Close() error {
	if err := c.cc.Close(); err != nil {
		return fmt.Errorf("taconn close: %w", err)
	}
	return nil
}
