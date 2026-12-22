package taconn

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/pb"
)

// fakeTA is a tiny in-memory trust anchor. It implements only the RPCs taconn uses.
// Embedding pb.UnimplementedTrustAnchorServer answers all other RPCs with UNIMPLEMENTED.
type fakeTA struct {
	pb.UnimplementedTrustAnchorServer

	mu         sync.Mutex
	taID       string
	owners     map[uint64]bool   // owners that exist
	data       map[string][]byte // "owner/cat/key" -> value
	lastCaller []uint64          // owner IDs seen in id-bin, in call order
	readErr    error             // if set, Read returns it
	blockReads bool              // if set, Read waits until the client gives up
	getMapErr  error             // if set, GetMap returns it
	watchKeys  []string          // keys SubscribeValueUpdates reports
}

func newFakeTA() *fakeTA {
	return &fakeTA{
		taID:   "ta-test",
		owners: map[uint64]bool{1: true},
		data:   map[string][]byte{},
	}
}

func dataKey(owner uint64, cat []byte, key []byte) string {
	return fmt.Sprintf("%d/%x/%s", owner, cat, key)
}

// caller reads the id-bin metadata like the real legacy listener does. An unknown
// owner gets unknownOwner: the real TA's get_map answers INTERNAL
// (trust-anchor src/api/rpc.rs, get_map); the other RPCs here use UNAUTHENTICATED
// (not checked against the real TA).
func (f *fakeTA) caller(ctx context.Context, unknownOwner ...codes.Code) (uint64, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	vals := md.Get("id-bin")
	if len(vals) != 1 || len(vals[0]) != 8 {
		return 0, status.Error(codes.Unauthenticated, "missing or malformed id-bin")
	}
	id := binary.BigEndian.Uint64([]byte(vals[0]))
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastCaller = append(f.lastCaller, id)
	if !f.owners[id] {
		code := codes.Unauthenticated
		if len(unknownOwner) > 0 {
			code = unknownOwner[0]
		}
		return 0, status.Errorf(code, "unknown owner %d", id)
	}
	return id, nil
}

func (f *fakeTA) checkLocation(l *pb.Location) error {
	if l == nil || l.GetTaId() != f.taID || len(l.GetCategory()) != 1 {
		return status.Error(codes.InvalidArgument, "bad location")
	}
	return nil
}

func (f *fakeTA) GetTaId(context.Context, *pb.Empty) (*pb.TaId, error) {
	return &pb.TaId{TaId: f.taID}, nil
}

func (f *fakeTA) GetMap(ctx context.Context, _ *pb.GetMap) (*pb.GetMapResponse, error) {
	f.mu.Lock()
	mapErr := f.getMapErr
	f.mu.Unlock()
	if mapErr != nil {
		return nil, mapErr
	}
	if _, err := f.caller(ctx, codes.Internal); err != nil {
		return nil, err
	}
	return &pb.GetMapResponse{}, nil
}

func (f *fakeTA) Read(ctx context.Context, req *pb.Read) (*pb.ReadResponse, error) {
	if _, err := f.caller(ctx); err != nil {
		return nil, err
	}
	if err := f.checkLocation(req.GetLocation()); err != nil {
		return nil, err
	}
	f.mu.Lock()
	readErr, block := f.readErr, f.blockReads
	f.mu.Unlock()
	if block {
		<-ctx.Done() // wait until the client's deadline ends the call
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	if readErr != nil {
		return nil, readErr
	}
	l := req.GetLocation()
	f.mu.Lock()
	defer f.mu.Unlock()
	return &pb.ReadResponse{Value: f.data[dataKey(l.GetOwnerId(), l.GetCategory(), l.GetKey())]}, nil
}

// SubscribeValueUpdates sends one notification per key in f.watchKeys, then ends the
// stream (as the TA does when the subscriber falls behind).
func (f *fakeTA) SubscribeValueUpdates(req *pb.SubscribeValues, stream pb.TrustAnchor_SubscribeValueUpdatesServer) error {
	if _, err := f.caller(stream.Context()); err != nil {
		return err
	}
	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}
	f.mu.Lock()
	keys := f.watchKeys
	f.mu.Unlock()
	for _, k := range keys {
		l := &pb.Location{OwnerId: req.GetLocation().GetOwnerId(), Category: req.GetLocation().GetCategory(), Key: []byte(k)}
		if err := stream.Send(&pb.ValueUpdateNotification{Location: l}); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeTA) Write(ctx context.Context, req *pb.Write) (*pb.Empty, error) {
	if _, err := f.caller(ctx); err != nil {
		return nil, err
	}
	if err := f.checkLocation(req.GetLocation()); err != nil {
		return nil, err
	}
	l := req.GetLocation()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[dataKey(l.GetOwnerId(), l.GetCategory(), l.GetKey())] = req.GetValue()
	return &pb.Empty{}, nil
}

func (f *fakeTA) GetCategory(ctx context.Context, req *pb.GetCategory) (*pb.GetCategoryResponse, error) {
	if _, err := f.caller(ctx); err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf("%d/%x/", req.GetOwnerId(), req.GetCategory())
	f.mu.Lock()
	defer f.mu.Unlock()
	res := &pb.GetCategoryResponse{}
	for k, v := range f.data {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			res.Entries = append(res.Entries, &pb.GetCategoryResponse_KvPair{Key: []byte(k[len(prefix):]), Value: v})
		}
	}
	return res, nil
}

// startFakeTA runs f on an in-memory listener ("bufconn") and returns a Config that
// connects to it. No network port is opened.
func startFakeTA(t *testing.T, f *fakeTA) Config {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pb.RegisterTrustAnchorServer(srv, f)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	return Config{
		Addr:        "passthrough:///bufnet",
		Auth:        idBinAuth{OwnerID: 1},
		CallTimeout: 300 * time.Millisecond,
		extraDialOptions: []grpc.DialOption{
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				return lis.DialContext(ctx)
			}),
		},
	}
}

func dialFake(t *testing.T, f *fakeTA) *Conn {
	t.Helper()
	c, err := Dial(context.Background(), startFakeTA(t, f))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestDialSendsIDBinAndLearnsTaID(t *testing.T) {
	f := newFakeTA()
	c := dialFake(t, f)

	if c.TaID() != "ta-test" {
		t.Errorf("TaID() = %q, want %q", c.TaID(), "ta-test")
	}
	if c.OwnerID() != 1 {
		t.Errorf("OwnerID() = %d, want 1", c.OwnerID())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.lastCaller) == 0 || f.lastCaller[0] != 1 {
		t.Errorf("TA saw callers %v, want owner 1 from id-bin", f.lastCaller)
	}
}

func TestWriteThenRead(t *testing.T) {
	c := dialFake(t, newFakeTA())
	ctx := context.Background()
	loc := Location{Owner: 7, Category: 0x03, Key: "auth"}

	if err := c.Write(ctx, loc, []byte(`{"k":"v"}`)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := c.Read(ctx, loc)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if string(got) != `{"k":"v"}` {
		t.Errorf("Read = %q, want %q", got, `{"k":"v"}`)
	}
}

func TestReadMissingKeyIsEmptyNotError(t *testing.T) {
	c := dialFake(t, newFakeTA())
	got, err := c.Read(context.Background(), Location{Owner: 7, Category: 0x03, Key: "nope"})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Read = %q, want empty", got)
	}
}

func TestListCategory(t *testing.T) {
	c := dialFake(t, newFakeTA())
	ctx := context.Background()
	for _, k := range []string{"amData_20893", "smData_20893"} {
		if err := c.Write(ctx, Location{Owner: 7, Category: 0x03, Key: k}, []byte("x")); err != nil {
			t.Fatalf("Write %s: %v", k, err)
		}
	}
	// Different category: must not show up.
	if err := c.Write(ctx, Location{Owner: 7, Category: 0x04, Key: "amPolicy"}, []byte("x")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := c.ListCategory(ctx, 7, 0x03)
	if err != nil {
		t.Fatalf("ListCategory: %v", err)
	}
	if len(got) != 2 || got["amData_20893"] == nil || got["smData_20893"] == nil {
		t.Errorf("ListCategory = %v, want the two category-3 keys", got)
	}
}

func TestReadPermissionDeniedMapsToErrDenied(t *testing.T) {
	f := newFakeTA()
	c := dialFake(t, f)
	f.mu.Lock()
	f.readErr = status.Error(codes.PermissionDenied, "no link")
	f.mu.Unlock()

	_, err := c.Read(context.Background(), Location{Owner: 7, Category: 0x00, Key: "webAuth"})
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("Read error = %v, want ErrDenied", err)
	}
}

func TestCallTimeoutEndsSlowCall(t *testing.T) {
	f := newFakeTA()
	c := dialFake(t, f)
	f.mu.Lock()
	f.blockReads = true
	f.mu.Unlock()

	start := time.Now()
	_, err := c.Read(context.Background(), Location{Owner: 7, Category: 0x03, Key: "auth"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Read error = %v, want ErrUnavailable", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Read took %v, the 300ms CallTimeout did not apply", d)
	}
}

func TestDialUnknownOwnerFails(t *testing.T) {
	cfg := startFakeTA(t, newFakeTA())
	cfg.Auth = idBinAuth{OwnerID: 42} // does not exist in the fake
	_, err := Dial(context.Background(), cfg)
	if !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("Dial error = %v, want ErrUnauthenticated", err)
	}
}

func TestDialEmptyTaIDFails(t *testing.T) {
	f := newFakeTA()
	f.taID = ""
	_, err := Dial(context.Background(), startFakeTA(t, f))
	if !errors.Is(err, ErrInternal) {
		t.Fatalf("Dial error = %v, want ErrInternal", err)
	}
}

func TestDialInvalidConfig(t *testing.T) {
	cases := map[string]Config{
		"no addr":   {Auth: idBinAuth{OwnerID: 1}},
		"no auth":   {Addr: "127.0.0.1:9000"},
		"owner 0":   {Addr: "127.0.0.1:9000", Auth: idBinAuth{}},
		"neg. time": {Addr: "127.0.0.1:9000", Auth: idBinAuth{OwnerID: 1}, CallTimeout: -1},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Dial(context.Background(), cfg); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Dial error = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestDialWithRetryGivesUpWhenContextEnds(t *testing.T) {
	cfg := Config{
		Addr:        "passthrough:///unreachable",
		Auth:        idBinAuth{OwnerID: 1},
		CallTimeout: 100 * time.Millisecond,
		extraDialOptions: []grpc.DialOption{
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
				return nil, errors.New("connection refused (test)")
			}),
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()

	attempts := 0
	_, err := DialWithRetry(ctx, cfg, 50*time.Millisecond, func(int, error) { attempts++ })
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DialWithRetry error = %v, want ErrUnavailable and DeadlineExceeded", err)
	}
	if attempts < 2 {
		t.Errorf("attempts = %d, want at least 2 retries", attempts)
	}
}

func TestDialWithRetryStopsOnUnauthenticated(t *testing.T) {
	cfg := startFakeTA(t, newFakeTA())
	cfg.Auth = idBinAuth{OwnerID: 42}
	attempts := 0
	_, err := DialWithRetry(context.Background(), cfg, 10*time.Millisecond, func(int, error) { attempts++ })
	if !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("error = %v, want ErrUnauthenticated", err)
	}
	if attempts != 0 {
		t.Errorf("retried %d times, want no retry for a rejected identity", attempts)
	}
}

// The owner check at startup: an unreachable TA is retried; a TA that answers and
// refuses the owner stops the retry (waiting does not fix a wrong admin-owner-id).
func TestDialWithRetryOwnerCheck(t *testing.T) {
	tests := map[string]struct {
		getMapErr error
		wantKind  error
		wantRetry bool
	}{
		"unknown owner (real TA: INTERNAL)": {status.Error(codes.Internal, "Error getting map: unknown owner"), ErrUnauthenticated, false},
		"permission denied":                 {status.Error(codes.PermissionDenied, "no"), ErrUnauthenticated, false},
		"TA not ready":                      {status.Error(codes.Unavailable, "starting"), ErrUnavailable, true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFakeTA()
			f.getMapErr = tc.getMapErr
			cfg := startFakeTA(t, f)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			attempts := 0
			_, err := DialWithRetry(ctx, cfg, 20*time.Millisecond, func(int, error) { attempts++ })
			if !errors.Is(err, tc.wantKind) {
				t.Fatalf("error = %v, want %v", err, tc.wantKind)
			}
			if retried := attempts > 0; retried != tc.wantRetry {
				t.Errorf("retried %d times, want retry = %v", attempts, tc.wantRetry)
			}
		})
	}
}

func TestWatchCategoryReportsWritesThenEnds(t *testing.T) {
	f := newFakeTA()
	f.watchKeys = []string{"ue-map/a", "ue-map/b"}
	c := dialFake(t, f)
	subscribed := false
	var got []string
	err := c.WatchCategory(context.Background(), 1, 0x10, func() { subscribed = true },
		func(key string) { got = append(got, key) })
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable (stream closed by the TA)", err)
	}
	if !subscribed || len(got) != 2 || got[0] != "ue-map/a" || got[1] != "ue-map/b" {
		t.Fatalf("subscribed = %v, keys = %v", subscribed, got)
	}
}

// After UNAUTHENTICATED (a revoked key) the Conn makes no more calls with that key.
func TestUnauthenticatedLatchesTheConn(t *testing.T) {
	f := newFakeTA()
	c := dialFake(t, f)
	f.mu.Lock()
	f.readErr = status.Error(codes.Unauthenticated, "no longer an authentication key")
	f.mu.Unlock()
	loc := Location{Owner: 1, Category: 3, Key: "k"}
	if _, err := c.Read(context.Background(), loc); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("first read: %v, want ErrUnauthenticated", err)
	}
	f.mu.Lock()
	f.readErr = nil
	calls := len(f.lastCaller)
	f.mu.Unlock()
	if err := c.Write(context.Background(), loc, []byte("v")); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("write after revoke: %v, want ErrUnauthenticated", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.lastCaller) != calls {
		t.Fatalf("the TA got %d more calls after the revoke, want 0", len(f.lastCaller)-calls)
	}
}

// get_category returns a whole category in one message: more than grpc-go's default 4 MiB
// must get through.
func TestListCategoryLargerThanGRPCDefault(t *testing.T) {
	f := newFakeTA()
	c := dialFake(t, f)
	ctx := context.Background()
	for i := range 5 {
		l := Location{Owner: c.OwnerID(), Category: 1, Key: fmt.Sprint(i)}
		if err := c.Write(ctx, l, make([]byte, 1<<20)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := c.ListCategory(ctx, c.OwnerID(), 1)
	if err != nil || len(got) != 5 {
		t.Fatalf("ListCategory = (%d entries, %v), want 5", len(got), err)
	}
}
