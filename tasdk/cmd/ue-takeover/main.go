// Command ue-takeover plays the UE in the TA doc's step 3 ("The UE takes over its owner",
// trust-anchor/docs/free5gc-ta-tandem-integration.md) for one subscriber in the lab:
//
//  1. read the subscriber's home DID from the core's phonebook (as an NF of the core),
//  2. create the UE's own Ed25519 key and save it (PKCS#8 PEM, mode 0600),
//  3. add its public key to the home DID at the DID service (it becomes #ue),
//  4. connect to the TA as the home DID with that key and call add_owner, retried once a
//     second for up to T + 10 s, as the TA doc says,
//  5. check that the TA returns the owner the core created for the subscriber.
//
// UERANSIM has no DIDs, so the takeover is done here; the UE then registers as before.
// Example (operator lab on the host, see free5gc/docs/ta-integration/howto.md):
//
//	go run ./cmd/ue-takeover -supi imsi-208930000000001 -ta-did did:key:z6Mk... -key-out /tmp/ue.pem
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/didservice"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

// enrollWait is T + 10 s with the operator lab's did-cache-ttl T = 60 s (TA doc step 3).
const enrollWait = 70 * time.Second

func main() {
	var (
		supi    = flag.String("supi", "", "the subscriber (required); never printed")
		taAddr  = flag.String("ta", "127.0.0.1:9446", "the TA's mTLS listener")
		taDID   = flag.String("ta-did", "", "the TA's did:key (required): docker compose logs trust-anchor | grep 'TA DID'")
		dids    = flag.String("did-service", "http://127.0.0.1:8082", "the DID service's internal API")
		coreKey = flag.String("core-key", "../trust-anchor/deploy/tandem-lab-operator/generated/keys/webconsole.pem",
			"an NF key of the core, to read the phonebook")
		coreDID = flag.String("core-did", "did:web:dids.core.tandem.lab", "the core's DID")
		keyOut  = flag.String("key-out", "", "where to save the UE's new private key (required, must not exist)")
	)
	flag.Parse()
	if *supi == "" || *taDID == "" || *keyOut == "" {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), enrollWait+30*time.Second)
	defer cancel()
	if err := run(ctx, *supi, *taAddr, *taDID, *dids, *coreKey, *coreDID, *keyOut); err != nil {
		fmt.Fprintln(os.Stderr, "ue-takeover:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, supi, taAddr, taDID, dids, coreKey, coreDID, keyOut string) error {
	entry, err := lookup(ctx, supi, taAddr, taDID, coreKey, coreDID)
	if err != nil {
		return err
	}
	if entry.HomeDID == "" {
		return errors.New("the subscriber has no home DID (created before home DIDs)")
	}
	fmt.Printf("subscriber: owner %d, home DID %s\n", entry.OwnerID, entry.HomeDID)

	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate key: %w", err)
	}
	if err := saveKey(keyOut, key); err != nil {
		return err
	}
	client, err := didservice.New(dids, 0)
	if err != nil {
		return err
	}
	if err := client.AddKey(ctx, entry.HomeDID, taconn.PublicKeyMultibase(pub)); err != nil {
		return err
	}
	fmt.Printf("added the UE key %s to the home DID (#ue); key saved to %s\n", taconn.DIDKey(pub), keyOut)

	owner, err := takeOver(ctx, taconn.Config{Addr: taAddr, Auth: taconn.MTLSAuth{Key: key, DID: entry.HomeDID, TADID: taDID}})
	if err != nil {
		return err
	}
	if owner != entry.OwnerID {
		return fmt.Errorf("the TA bound the home DID to owner %d, the phonebook says %d", owner, entry.OwnerID)
	}
	fmt.Printf("takeover done: the UE's own key acts as owner %d, the same owner the core created\n", owner)
	return nil
}

// lookup reads the phonebook entry as the core.
func lookup(ctx context.Context, supi, taAddr, taDID, coreKey, coreDID string) (directory.Entry, error) {
	auth, err := taconn.MTLSConfig{KeyFile: coreKey, DID: coreDID, TADID: taDID}.Auth()
	if err != nil {
		return directory.Entry{}, err
	}
	conn, err := taconn.Dial(ctx, taconn.Config{Addr: taAddr, Auth: auth})
	if err != nil {
		return directory.Entry{}, fmt.Errorf("connect as the core: %w", err)
	}
	defer func() { _ = conn.Close() }()
	dir := directory.New(tastore.New(conn), conn.OwnerID(), directory.Options{CacheTTL: -1})
	e, err := dir.Lookup(ctx, supi)
	if err != nil {
		return directory.Entry{}, fmt.Errorf("phonebook: %w", err)
	}
	return e, nil
}

// takeOver connects as the home DID until the TA knows the new key (it may still hold
// the document without keys for up to T).
func takeOver(ctx context.Context, cfg taconn.Config) (uint64, error) {
	deadline := time.Now().Add(enrollWait)
	for {
		conn, err := taconn.Dial(ctx, cfg)
		if err == nil {
			owner := conn.OwnerID()
			_ = conn.Close()
			return owner, nil
		}
		if errors.Is(err, taconn.ErrInvalidConfig) || time.Now().Add(time.Second).After(deadline) {
			return 0, fmt.Errorf("add_owner as the home DID: %w", err)
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("add_owner as the home DID: %w", errors.Join(ctx.Err(), err))
		case <-time.After(time.Second):
		}
	}
}

func saveKey(path string, key ed25519.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("encode key: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("save key: %w", err)
	}
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		_ = f.Close()
		return fmt.Errorf("save key: %w", err)
	}
	return f.Close()
}
