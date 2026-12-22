package taconn

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/pb"
)

// mtlsFakeTA behaves like the TA's mTLS listener for the calls MTLSAuth makes: the
// caller is the owner bound to the DID of its client certificate (trust-anchor
// src/api/rpc.rs add_owner), and calls other than get_ta_id need add_owner first.
type mtlsFakeTA struct {
	pb.UnimplementedTrustAnchorServer

	taID string
	did  string

	mu          sync.Mutex
	owners      map[string]uint64 // DID -> owner
	nextOwner   uint64
	sawIDBin    bool
	addOwnerErr error
	addOwnerTA  string // if set, add_owner answers this TA ID
}

func newMTLSFakeTA(taDID string) *mtlsFakeTA {
	return &mtlsFakeTA{taID: "ta-mtls", did: taDID, owners: map[string]uint64{}, nextOwner: 100}
}

// clientDID authenticates the caller like the TA does for a did:key: the certificate's
// key must be the key in its DID. Other DIDs are accepted as is (no resolver here).
func (f *mtlsFakeTA) clientDID(ctx context.Context) (string, error) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return "", status.Error(codes.Unauthenticated, "no peer")
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.PeerCertificates) == 0 {
		return "", status.Error(codes.Unauthenticated, "no client certificate")
	}
	cert := info.State.PeerCertificates[0]
	did, err := certDID(cert)
	if err != nil {
		return "", status.Error(codes.Unauthenticated, err.Error())
	}
	if strings.HasPrefix(did, "did:key:") {
		want, err := ed25519FromDIDKey(did)
		pub, ok := cert.PublicKey.(ed25519.PublicKey)
		if err != nil || !ok || !pub.Equal(want) {
			return "", status.Error(codes.Unauthenticated, "KeyNotAuthorized")
		}
	}
	md, _ := metadata.FromIncomingContext(ctx)
	f.mu.Lock()
	f.sawIDBin = f.sawIDBin || len(md.Get("id-bin")) > 0
	f.mu.Unlock()
	return did, nil
}

// ownersCopy returns the DID -> owner bindings, read under the lock.
func (f *mtlsFakeTA) ownersCopy() map[string]uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.owners)
}

func (f *mtlsFakeTA) GetTaId(context.Context, *pb.Empty) (*pb.TaId, error) {
	return &pb.TaId{TaId: f.taID, Did: f.did}, nil
}

func (f *mtlsFakeTA) AddOwner(ctx context.Context, _ *pb.AddOwner) (*pb.AddOwnerResponse, error) {
	did, err := f.clientDID(ctx)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addOwnerErr != nil {
		return nil, f.addOwnerErr
	}
	owner, ok := f.owners[did]
	if !ok {
		owner = f.nextOwner
		f.nextOwner++
		f.owners[did] = owner
	}
	taID := f.taID
	if f.addOwnerTA != "" {
		taID = f.addOwnerTA
	}
	return &pb.AddOwnerResponse{OwnerId: owner, TaId: taID}, nil
}

// Read answers the caller's owner ID as the value, so a test can see who the TA thinks
// is calling.
func (f *mtlsFakeTA) Read(ctx context.Context, _ *pb.Read) (*pb.ReadResponse, error) {
	did, err := f.clientDID(ctx)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	owner, ok := f.owners[did]
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "add_owner first")
	}
	return &pb.ReadResponse{Value: []byte(strconv.FormatUint(owner, 10))}, nil
}

func genKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// startMTLSFake serves f over real TLS 1.3 on an in-memory listener, with a certificate
// for taKey's did:key, and returns a Config without Auth.
func startMTLSFake(t *testing.T, f *mtlsFakeTA, taKey ed25519.PrivateKey) Config {
	t.Helper()
	cert, err := selfSignedCert(taKey, DIDKey(taKey.Public().(ed25519.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	creds := credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAnyClientCert, // self-signed: the DID check is in clientDID
	})
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer(grpc.Creds(creds))
	pb.RegisterTrustAnchorServer(srv, f)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return Config{
		Addr:        "passthrough:///bufnet",
		CallTimeout: 2 * time.Second, // a TLS handshake under -race needs more than 300 ms
		extraDialOptions: []grpc.DialOption{
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				return lis.DialContext(ctx)
			}),
		},
	}
}

func TestMTLSDialBindsDIDToOwner(t *testing.T) {
	taKey, clientKey := genKey(t), genKey(t)
	taDID := DIDKey(taKey.Public().(ed25519.PublicKey))
	f := newMTLSFakeTA(taDID)
	cfg := startMTLSFake(t, f, taKey)
	cfg.Auth = MTLSAuth{Key: clientKey, TADID: taDID}

	c1, err := Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c1.Close() })
	if c1.TaID() != "ta-mtls" || c1.OwnerID() != 100 {
		t.Errorf("TaID, OwnerID = %q, %d; want ta-mtls, 100", c1.TaID(), c1.OwnerID())
	}
	clientDID := DIDKey(clientKey.Public().(ed25519.PublicKey))
	if got := f.ownersCopy()[clientDID]; got != 100 {
		t.Errorf("fake TA bound %s to owner %d, want 100", clientDID, got)
	}

	// The TLS session is the identity: a call reaches the TA as the bound owner.
	val, err := c1.Read(context.Background(), Location{Owner: 100, Category: 1, Key: "k"})
	if err != nil || string(val) != "100" {
		t.Errorf("Read = %q, %v; want caller 100", val, err)
	}

	// The same key always gets the same owner (contract checklist).
	c2, err := Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("second Dial: %v", err)
	}
	t.Cleanup(func() { _ = c2.Close() })
	if c2.OwnerID() != 100 {
		t.Errorf("second OwnerID = %d, want 100", c2.OwnerID())
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sawIDBin {
		t.Error("client sent id-bin on the mTLS listener")
	}
}

func TestMTLSPresentsConfiguredDID(t *testing.T) {
	taKey := genKey(t)
	taDID := DIDKey(taKey.Public().(ed25519.PublicKey))
	f := newMTLSFakeTA(taDID)
	cfg := startMTLSFake(t, f, taKey)
	cfg.Auth = MTLSAuth{Key: genKey(t), DID: "did:web:core.example", TADID: taDID}

	c, err := Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if owners := f.ownersCopy(); owners["did:web:core.example"] == 0 {
		t.Errorf("fake TA owners = %v, want did:web:core.example", owners)
	}
}

func TestMTLSRejectsWrongTA(t *testing.T) {
	taKey, otherKey := genKey(t), genKey(t)
	taDID := DIDKey(taKey.Public().(ed25519.PublicKey))

	tests := []struct {
		name    string
		certKey ed25519.PrivateKey // key the TA's certificate is made for
		certDID string             // DID in that certificate
		wantDID string             // TA DID the client expects
	}{
		// A different TA (or an attacker) with its own valid did:key certificate.
		{"other TA", otherKey, DIDKey(otherKey.Public().(ed25519.PublicKey)), taDID},
		// Claims our TA's DID but holds another key.
		{"key not in DID", otherKey, taDID, taDID},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cert, err := selfSignedCert(tc.certKey, tc.certDID)
			if err != nil {
				t.Fatal(err)
			}
			err = verifyTACert(mustParse(t, cert), tc.wantDID, taKey.Public().(ed25519.PublicKey))
			if err == nil {
				t.Fatal("verifyTACert accepted the certificate")
			}
		})
	}

	// End to end: the handshake fails, so the client never talks to the wrong TA.
	f := newMTLSFakeTA(taDID)
	cfg := startMTLSFake(t, f, otherKey)
	cfg.Auth = MTLSAuth{Key: genKey(t), TADID: taDID}
	_, err := Dial(context.Background(), cfg)
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "expected "+taDID) {
		t.Fatalf("Dial to the wrong TA: err = %v, want ErrUnavailable naming the expected DID", err)
	}
	if owners := f.ownersCopy(); len(owners) != 0 {
		t.Errorf("wrong TA saw add_owner: %v", owners)
	}
}

func TestVerifyTACertNeedsOneDID(t *testing.T) {
	taKey := genKey(t)
	pub := taKey.Public().(ed25519.PublicKey)
	cert, err := selfSignedCert(taKey, "https://ta.example")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyTACert(mustParse(t, cert), DIDKey(pub), pub); err == nil {
		t.Error("accepted a certificate without a did: SAN URI")
	}
	if err := verifyTACert(nil, DIDKey(pub), pub); err == nil {
		t.Error("accepted no certificate")
	}
}

func TestMTLSAddOwnerErrors(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		taID  string
		want  error
		retry bool
	}{
		{"TA fault (INTERNAL)", status.Error(codes.Internal, "boom"), "", ErrInternal, true},
		{"key revoked", status.Error(codes.Unauthenticated, "no longer an authentication key"), "", ErrUnauthenticated, false},
		{"TA busy", status.Error(codes.Unavailable, "later"), "", ErrUnavailable, true},
		{"other TA ID", nil, "ta-other", ErrInternal, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			taKey := genKey(t)
			taDID := DIDKey(taKey.Public().(ed25519.PublicKey))
			f := newMTLSFakeTA(taDID)
			f.addOwnerErr, f.addOwnerTA = tc.err, tc.taID
			cfg := startMTLSFake(t, f, taKey)
			cfg.Auth = MTLSAuth{Key: genKey(t), TADID: taDID}
			_, err := Dial(context.Background(), cfg)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			// DialWithRetry stops only on ErrUnauthenticated and ErrInvalidConfig.
			if retry := !errors.Is(err, ErrUnauthenticated); retry != tc.retry {
				t.Errorf("retryable = %v, want %v", retry, tc.retry)
			}
		})
	}
}

func TestMTLSAuthValidate(t *testing.T) {
	key := genKey(t)
	taDID := DIDKey(genKey(t).Public().(ed25519.PublicKey))
	tests := []struct {
		name string
		auth MTLSAuth
		ok   bool
	}{
		{"valid", MTLSAuth{Key: key, TADID: taDID}, true},
		{"valid with DID", MTLSAuth{Key: key, DID: "did:web:core.example", TADID: taDID}, true},
		{"no key", MTLSAuth{TADID: taDID}, false},
		{"short key", MTLSAuth{Key: key[:10], TADID: taDID}, false},
		{"no TA DID", MTLSAuth{Key: key}, false},
		{"TA DID not did:key", MTLSAuth{Key: key, TADID: "did:web:ta.example"}, false},
		{"DID not a DID", MTLSAuth{Key: key, DID: "core", TADID: taDID}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.auth.validate()
			if tc.ok && err != nil {
				t.Fatalf("validate: %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("validate = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestLoadKeyFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pemOf := func(k any) []byte {
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	}

	edKey := genKey(t)
	got, err := LoadKeyFile(write("ed.pem", pemOf(edKey)))
	if err != nil || !got.Equal(edKey) {
		t.Fatalf("LoadKeyFile(ed25519) = %v; want the written key", err)
	}

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	bad := map[string]string{
		"missing":  filepath.Join(dir, "nope.pem"),
		"not PEM":  write("text.pem", []byte("hello")),
		"ECDSA":    write("ec.pem", pemOf(ecKey)),
		"PEM junk": write("junk.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte{1, 2}})),
	}
	for name, path := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadKeyFile(path); !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("err = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func mustParse(t *testing.T, c tls.Certificate) []*x509.Certificate {
	t.Helper()
	x, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return []*x509.Certificate{x}
}
