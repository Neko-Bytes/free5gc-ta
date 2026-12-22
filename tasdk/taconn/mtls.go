package taconn

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/pb"
)

// MTLSAuth talks to the TA's mTLS listener (TA config `listen-address`), as described in
// trust-anchor/docs/mtls-clients.md.
//
// The client proves its identity with an Ed25519 key in a self-signed certificate. The
// TA binds the certificate's DID to one owner on add_owner; every later call acts as that
// owner. Nothing per call is sent (no `id-bin`).
type MTLSAuth struct {
	// Key is the client's Ed25519 private key (see LoadKeyFile). It is the owner's
	// credential: keep it out of logs and version control.
	Key ed25519.PrivateKey
	// DID is the DID to present. Empty means the did:key of Key. Set it to an
	// organisation's DID (e.g. the core's) when Key is one of the keys listed in that
	// DID's document ("Acting for a DID with several keys" in mtls-clients.md).
	DID string
	// TADID is the did:key the TA must prove to hold. Take it from configuration (the
	// TA logs it at start-up), never from get_ta_id: that answer comes over the
	// connection it would have to vouch for.
	TADID string
}

func (a MTLSAuth) validate() error {
	if len(a.Key) != ed25519.PrivateKeySize {
		return fmt.Errorf("%w: MTLSAuth.Key must be an Ed25519 private key", ErrInvalidConfig)
	}
	if a.DID != "" && !strings.HasPrefix(a.DID, "did:") {
		return fmt.Errorf("%w: MTLSAuth.DID %q is not a DID", ErrInvalidConfig, a.DID)
	}
	if _, err := ed25519FromDIDKey(a.TADID); err != nil {
		return fmt.Errorf("%w: MTLSAuth.TADID: %w", ErrInvalidConfig, err)
	}
	return nil
}

// Validate checks the settings without dialling (Dial checks them too).
func (a MTLSAuth) Validate() error { return a.validate() }

// did returns the DID this client presents.
func (a MTLSAuth) did() string {
	if a.DID != "" {
		return a.DID
	}
	return DIDKey(a.Key.Public().(ed25519.PublicKey))
}

func (a MTLSAuth) dialOptions() ([]grpc.DialOption, error) {
	cert, err := selfSignedCert(a.Key, a.did())
	if err != nil {
		return nil, fmt.Errorf("%w: client certificate: %w", ErrInvalidConfig, err)
	}
	taKey, err := ed25519FromDIDKey(a.TADID)
	if err != nil {
		return nil, fmt.Errorf("%w: MTLSAuth.TADID: %w", ErrInvalidConfig, err)
	}
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		// The TA's certificate is self-signed for its did:key: there is no CA and no
		// host name to check. VerifyConnection does the check the contract asks for
		// instead, and Go runs it also when this is true and also on resumption.
		InsecureSkipVerify: true, //nolint:gosec // replaced by VerifyConnection below
		VerifyConnection: func(cs tls.ConnectionState) error {
			return verifyTACert(cs.PeerCertificates, a.TADID, taKey)
		},
	}
	// credentials.NewTLS adds ALPN "h2", which the TA requires.
	return []grpc.DialOption{grpc.WithTransportCredentials(credentials.NewTLS(cfg))}, nil
}

// outgoing adds nothing: the TLS session is the identity. The TA strips `id-bin` on
// this listener anyway.
func (a MTLSAuth) outgoing(ctx context.Context) context.Context { return ctx }

// establish calls add_owner, which binds our DID to an owner (or returns the one already
// bound: the same key always gets the same owner). Before it, only get_ta_id works.
// The TA checks the identity in the handshake, so add_owner itself fails only with a
// server fault (INTERNAL, trust-anchor src/api/rpc.rs add_owner) or with UNAUTHENTICATED
// for a key revoked on this connection. mapErr keeps that kind: DialWithRetry retries
// the first and stops on the second.
func (a MTLSAuth) establish(ctx context.Context, c *Conn) (uint64, error) {
	cctx, cancel := c.callCtx(ctx)
	defer cancel()
	res, err := c.rpc.AddOwner(cctx, &pb.AddOwner{})
	if err != nil {
		return 0, mapErr("add_owner as "+a.did(), err)
	}
	if res.GetOwnerId() == 0 {
		return 0, fmt.Errorf("taconn add_owner: %w: TA returned owner 0", ErrInternal)
	}
	if res.GetTaId() != c.taID {
		return 0, fmt.Errorf("taconn add_owner: %w: TA ID %q differs from get_ta_id %q",
			ErrInternal, res.GetTaId(), c.taID)
	}
	return res.GetOwnerId(), nil
}

// MTLSConfig is the identity part of an NF's `trustAnchor` config section. UDR, PCF and
// the webconsole embed it with `yaml:",inline"`, so all of them read the same keys.
//
// Every NF of the core has its own key and presents the core's DID (TA doc
// free5gc-ta-tandem-integration.md, "The core's DID"): the TA then lets all of them act as
// the core's owner, the admin of the subscriber owners, and its audit log shows which key
// wrote.
type MTLSConfig struct {
	// KeyFile is the NF's Ed25519 key, PKCS#8 PEM, e.g. generated/keys/udr.pem of the TA's
	// deploy/tandem-lab-operator.
	KeyFile string `yaml:"keyFile"`
	// DID is the core's DID, e.g. did:web:dids.core.tandem.lab (the TA's admin-did).
	DID string `yaml:"did"`
	// TADID is the TA's did:key (TA log line "TA DID ...").
	TADID string `yaml:"taDid"`
}

// Auth loads the key file and returns the checked MTLSAuth. Call it when the config is
// read, so a missing key or a typo stops the start with a clear message.
func (m MTLSConfig) Auth() (MTLSAuth, error) {
	if m.KeyFile == "" || m.DID == "" || m.TADID == "" {
		return MTLSAuth{}, fmt.Errorf("%w: trustAnchor needs keyFile, did and taDid", ErrInvalidConfig)
	}
	key, err := LoadKeyFile(m.KeyFile)
	if err != nil {
		return MTLSAuth{}, err
	}
	a := MTLSAuth{Key: key, DID: m.DID, TADID: m.TADID}
	if err := a.validate(); err != nil {
		return MTLSAuth{}, err
	}
	return a, nil
}

// LoadKeyFile reads an Ed25519 private key from a PKCS#8 PEM file, as written by
// `openssl genpkey -algorithm ed25519` (the format the TA uses for its own key).
func LoadKeyFile(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: key file: %w", ErrInvalidConfig, err)
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("%w: key file %s: no PKCS#8 \"PRIVATE KEY\" PEM block", ErrInvalidConfig, path)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: key file %s: %w", ErrInvalidConfig, path, err)
	}
	ed, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%w: key file %s: key is %T, want Ed25519", ErrInvalidConfig, path, key)
	}
	return ed, nil
}

// selfSignedCert makes the certificate the TA expects: self-signed for key, with did as
// the only `did:` URI in the subject alternative name. The TA checks nothing else
// (subject, validity and extensions are ignored, mtls-clients.md "Certificate").
func selfSignedCert(key ed25519.PrivateKey, did string) (tls.Certificate, error) {
	uri, err := url.Parse(did)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("DID %q: %w", did, err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "tasdk"},
		NotBefore:    now.Add(-time.Hour),
		// One certificate serves the whole life of the process (gRPC reuses it on every
		// reconnect); the TA does not check validity, so a long one costs nothing.
		NotAfter: now.AddDate(10, 0, 0),
		URIs:     []*url.URL{uri},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// verifyTACert checks the TA's certificate the way mtls-clients.md ("Connection") asks:
// its only did: SAN URI is the expected TA DID, and its key is the key in that DID. The
// TLS handshake has already proven that the TA holds the certificate's private key.
func verifyTACert(certs []*x509.Certificate, wantDID string, wantKey ed25519.PublicKey) error {
	if len(certs) == 0 {
		return errors.New("taconn: TA sent no certificate")
	}
	did, err := certDID(certs[0])
	if err != nil {
		return fmt.Errorf("taconn: TA certificate: %w", err)
	}
	if did != wantDID {
		return fmt.Errorf("taconn: TA certificate is for %s, expected %s (trustAnchor TA DID in the config)", did, wantDID)
	}
	pub, ok := certs[0].PublicKey.(ed25519.PublicKey)
	if !ok || !pub.Equal(wantKey) {
		return fmt.Errorf("taconn: TA certificate key does not match %s", wantDID)
	}
	return nil
}

// certDID returns the certificate's only did: SAN URI, like the TA's own parser
// (trust-anchor-client identity.rs parse_peer_certificate).
func certDID(cert *x509.Certificate) (string, error) {
	var dids []string
	for _, u := range cert.URIs {
		if u.Scheme == "did" {
			dids = append(dids, u.String())
		}
	}
	if len(dids) != 1 {
		return "", fmt.Errorf("want exactly one did: SAN URI, found %d", len(dids))
	}
	return dids[0], nil
}
