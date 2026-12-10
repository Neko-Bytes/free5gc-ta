// Package policydata reads the policy data that the webconsole keeps per subscriber and
// PLMN in the TA (flow rules, QoS flows, charging data) and returns it as the documents
// that PCF read from MongoDB before (decisions D36).
//
// The document shape is a contract: PCF copies a charging document into MongoDB for
// each PDU session, and CHF reads that copy (quota, unitCost, chargingMethod). The shape
// below is the one the webconsole wrote to MongoDB (webconsole backend/WebUI/api_webui.go,
// dbOperation, before decisions D36).
package policydata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
)

// Kind names one of the lists, by its MongoDB collection.
type Kind string

const (
	FlowRules Kind = "policyData.ues.flowRule"
	QosFlows  Kind = "policyData.ues.qosFlow"
	Charging  Kind = "policyData.ues.chargingData"
)

// Doc is one document, as mongoapi returned it (JSON numbers are float64).
type Doc = map[string]interface{}

// Docs turns one stored list (a JSON array) of subscriber supi in PLMN plmn into documents.
func Docs(kind Kind, supi, plmn string, list []byte) ([]Doc, error) {
	var items []Doc
	if err := json.Unmarshal(list, &items); err != nil {
		return nil, fmt.Errorf("policydata %s (PLMN %s): %w", kind, plmn, err)
	}
	docs := make([]Doc, 0, len(items))
	for _, d := range items {
		if d == nil {
			continue
		}
		if kind == Charging {
			shapeCharging(d)
		}
		d["ueId"] = supi
		d["servingPlmnId"] = plmn
		docs = append(docs, d)
	}
	return docs, nil
}

// shapeCharging applies the webconsole's MongoDB rules for charging data.
func shapeCharging(d Doc) {
	if d["chargingMethod"] == "Offline" {
		d["quota"] = "0" // "Clear quota for offline charging flow"
	}
	dnn, _ := d["dnn"].(string)
	filter, _ := d["filter"].(string)
	if dnn == "" || filter == "" {
		// Slice-level charging: PCF finds it with dnn "" and filter "".
		d["dnn"] = ""
		d["filter"] = ""
	}
}

// Reader reads a subscriber's lists from the TA. It is safe for many goroutines.
type Reader struct {
	store *tastore.Store
	dir   *directory.Directory
}

func NewReader(store *tastore.Store, dir *directory.Directory) *Reader {
	return &Reader{store: store, dir: dir}
}

// Read returns the documents of kind for all PLMNs of the subscriber, PLMNs in sorted
// order. An unknown subscriber has no documents and is not an error (like an empty
// MongoDB result).
func (r *Reader) Read(ctx context.Context, kind Kind, supi string) ([]Doc, error) {
	res, err := schema.Lookup(string(kind))
	if err != nil {
		return nil, fmt.Errorf("policydata: %w", err)
	}
	prefix, ok := res.ParamPrefix()
	if !ok {
		return nil, fmt.Errorf("policydata: %s has no PLMN key", kind)
	}
	e, err := r.dir.Lookup(ctx, supi)
	if errors.Is(err, directory.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("policydata %s: %w", kind, err)
	}
	lists, err := r.store.List(ctx, e.OwnerID, res.Category, prefix)
	if err != nil {
		return nil, fmt.Errorf("policydata %s (owner %d): %w", kind, e.OwnerID, err)
	}
	byPlmn := make(map[string][]byte, len(lists))
	for name, list := range lists {
		if plmn, ok := res.ParamOf(name); ok {
			byPlmn[plmn] = list
		}
	}
	plmns := make([]string, 0, len(byPlmn))
	for p := range byPlmn {
		plmns = append(plmns, p)
	}
	sort.Strings(plmns)
	var out []Doc
	for _, plmn := range plmns {
		docs, err := Docs(kind, supi, plmn, byPlmn[plmn])
		if err != nil {
			return nil, fmt.Errorf("owner %d: %w", e.OwnerID, err)
		}
		out = append(out, docs...)
	}
	return out, nil
}

// Match keeps the documents whose string fields equal want, ignoring case: PCF asked
// MongoDB with collation strength 2. A missing field does not match, as in MongoDB.
func Match(docs []Doc, want map[string]string) []Doc {
	var out []Doc
	for _, d := range docs {
		if matches(d, want) {
			out = append(out, d)
		}
	}
	return out
}

func matches(d Doc, want map[string]string) bool {
	for k, v := range want {
		s, ok := d[k].(string)
		if !ok || !strings.EqualFold(s, v) {
			return false
		}
	}
	return true
}
