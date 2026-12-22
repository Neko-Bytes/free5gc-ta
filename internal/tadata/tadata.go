// Package tadata gives PCF the subscriber's flow rules, QoS flows and charging data from
// the trust anchor (decisions D36). They replace PCF's reads of three MongoDB
// collections; the documents keep the MongoDB shape (tasdk/policydata), so the code
// that uses them is unchanged.
//
// PCF's per-session copies of charging data (with a ratingGroup, read and updated by
// CHF) stay in MongoDB: they change with every credit request, and every TA write is
// kept for ever.
package tadata

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/policydata"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

// ErrNotConnected: PCF has no TA connection (yet, or any more).
var ErrNotConnected = errors.New("tadata: trust anchor not connected")

// Config is the TA connection (factory.TrustAnchorConfig).
type Config struct {
	Addr              string
	Auth              taconn.Auth // the core's identity at the TA (taconn.MTLSAuth)
	CallTimeout       time.Duration
	PhonebookCacheTTL time.Duration
	// WatchLog, if not nil, gets the errors of the phonebook watch (directory.StartWatch).
	WatchLog func(err error)
}

type state struct {
	conn      *taconn.Conn // nil in tests
	reader    *policydata.Reader
	stopWatch func() // nil in tests
}

var current atomic.Pointer[state]

// Connect connects to the TA and keeps retrying until it works, ctx ends, or the TA
// refuses PCF's identity (taconn.DialWithRetry).
func Connect(ctx context.Context, cfg Config, onRetry func(attempt int, err error)) error {
	conn, err := taconn.DialWithRetry(ctx, taconn.Config{
		Addr:        cfg.Addr,
		Auth:        cfg.Auth,
		CallTimeout: cfg.CallTimeout,
	}, 2*time.Second, onRetry)
	if err != nil {
		return fmt.Errorf("tadata connect: %w", err)
	}
	store := tastore.New(conn)
	dir := directory.New(store, conn.OwnerID(), directory.Options{CacheTTL: cfg.PhonebookCacheTTL})
	// The webconsole changes the phonebook in another process: follow its writes (D24).
	stop := dir.StartWatch(conn, 2*time.Second, cfg.WatchLog)
	current.Store(&state{conn: conn, reader: policydata.NewReader(store, dir), stopWatch: stop})
	return nil
}

// SetReader sets the reader without a connection (tests of other packages). nil disconnects.
func SetReader(r *policydata.Reader) {
	if r == nil {
		current.Store(nil)
		return
	}
	current.Store(&state{reader: r})
}

// Close releases the TA connection. Later reads fail with ErrNotConnected.
func Close() error {
	s := current.Swap(nil)
	if s == nil || s.conn == nil {
		return nil
	}
	s.stopWatch()
	return s.conn.Close()
}

// TaID returns the connected TA's ID, or "" (for logs).
func TaID() string {
	if s := current.Load(); s != nil && s.conn != nil {
		return s.conn.TaID()
	}
	return ""
}

func reader() (*policydata.Reader, error) {
	s := current.Load()
	if s == nil {
		return nil, ErrNotConnected
	}
	return s.reader, nil
}

// QosFlows returns the subscriber's QoS flows of one slice (hex S-NSSAI) and DNN, as
// RestfulAPIGetMany(qosFlowDataColl, {ueId, snssai, dnn}, strength 2) did.
func QosFlows(ctx context.Context, supi, snssai, dnn string) ([]map[string]interface{}, error) {
	return find(ctx, policydata.QosFlows, supi, map[string]string{"snssai": snssai, "dnn": dnn})
}

// FlowRules returns the subscriber's flow rules of one slice and DNN.
func FlowRules(ctx context.Context, supi, snssai, dnn string) ([]map[string]interface{}, error) {
	return find(ctx, policydata.FlowRules, supi, map[string]string{"snssai": snssai, "dnn": dnn})
}

// ChargingData returns the first provisioned charging data of the slice with this dnn
// and filter ("" and "" = slice level), or nil, as RestfulAPIGetOne did. Unlike the
// MongoDB query, it never returns a per-session copy of an earlier session.
func ChargingData(ctx context.Context, supi, snssai, dnn, filter string) (map[string]interface{}, error) {
	docs, err := find(ctx, policydata.Charging, supi,
		map[string]string{"snssai": snssai, "dnn": dnn, "filter": filter})
	if err != nil || len(docs) == 0 {
		return nil, err
	}
	return docs[0], nil
}

func find(ctx context.Context, kind policydata.Kind, supi string, want map[string]string,
) ([]map[string]interface{}, error) {
	r, err := reader()
	if err != nil {
		return nil, err
	}
	docs, err := r.Read(ctx, kind, supi)
	if err != nil {
		return nil, err
	}
	return policydata.Match(docs, want), nil
}
