// Package schema is the single place that says WHERE each kind of data lives in the TA:
// which owner, which category, which key.
//
// UDR (and later the webconsole and tests) ask this package instead of inventing key
// names themselves. A collection that is not in the table is an error, never a guess.
//
// The package has no dependencies, so every other layer may use it.
package schema

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Categories in an owner space (one byte in the TA).
const (
	CatDefault          byte = 0x00 // reserved by the TA for metadata; do not store records here
	CatInfluenceData    byte = 0x01
	CatPfd              byte = 0x02
	CatSubscriptionData byte = 0x03
	CatPolicyData       byte = 0x04
	CatPhonebook        byte = 0x10
)

// OwnerKind says whose owner space holds a record.
type OwnerKind int

const (
	// OwnerSubscriber: the subscriber's own owner, found via the phonebook (param "ueId").
	OwnerSubscriber OwnerKind = iota + 1
	// OwnerCore: the core's own owner (the one the connection acts as; today owner 1).
	OwnerCore
)

func (o OwnerKind) String() string {
	switch o {
	case OwnerSubscriber:
		return "subscriber"
	case OwnerCore:
		return "core"
	default:
		return fmt.Sprintf("OwnerKind(%d)", int(o))
	}
}

var (
	// ErrUnknownCollection: the collection name is not in the table.
	ErrUnknownCollection = errors.New("schema: unknown collection")
	// ErrMissingParam: a filter value that the key needs is missing or empty.
	ErrMissingParam = errors.New("schema: missing parameter")
	// ErrNotListable: the collection has no list (GetMany) form.
	ErrNotListable = errors.New("schema: collection cannot be listed")
)

// Params are the filter values from a request, e.g. {"ueId": "imsi-208930000000001",
// "servingPlmnId": "20893"}. The UDR adapter builds them from its bson filter.
type Params map[string]string

// KeyRule builds a key: Prefix + Params[Param]. If Param is "", the key is just Prefix.
type KeyRule struct {
	Param  string
	Prefix string
}

// Resource describes one collection.
type Resource struct {
	Coll     string    // free5gc/MongoDB collection name, e.g. "subscriptionData.provisionedData.amData"
	Type     string    // record type written into the envelope, e.g. "amData"
	Owner    OwnerKind // whose owner space
	Category byte      // which category in that owner space
	// Keys are tried in order; the first rule whose Param is present wins.
	// A rule with Param "" always matches, so put it last.
	Keys []KeyRule
	// List gives the key prefix for "get many". nil: the collection cannot be listed.
	List *KeyRule
}

// Lookup returns the resource of a collection.
func Lookup(coll string) (Resource, error) {
	r, ok := byColl[coll]
	if !ok {
		return Resource{}, fmt.Errorf("%w: %q", ErrUnknownCollection, coll)
	}
	return r, nil
}

// All returns every resource (a copy, in table order), e.g. for tests and docs.
func All() []Resource {
	out := make([]Resource, len(table))
	copy(out, table)
	return out
}

// Key returns the key of a single record.
func (r Resource) Key(p Params) (string, error) {
	for _, rule := range r.Keys {
		if rule.Param == "" {
			return rule.Prefix, nil
		}
		if v := p[rule.Param]; v != "" {
			return rule.Prefix + v, nil
		}
	}
	return "", fmt.Errorf("%w: %s needs one of %v", ErrMissingParam, r.Coll, r.keyParams())
}

// ListPrefix returns the key prefix that all records of a "get many" share.
func (r Resource) ListPrefix(p Params) (string, error) {
	if r.List == nil {
		return "", fmt.Errorf("%w: %s", ErrNotListable, r.Coll)
	}
	if r.List.Param == "" {
		return r.List.Prefix, nil
	}
	v := p[r.List.Param]
	if v == "" {
		return "", fmt.Errorf("%w: listing %s needs %q", ErrMissingParam, r.Coll, r.List.Param)
	}
	return r.List.Prefix + v, nil
}

// ParamOf is the reverse of Key for the first parameter rule: "amData_20893" -> "20893".
// ok is false if key was not built by that rule (other prefix, empty value, or an item key).
func (r Resource) ParamOf(key string) (value string, ok bool) {
	for _, rule := range r.Keys {
		if rule.Param == "" {
			continue
		}
		value, found := strings.CutPrefix(key, rule.Prefix)
		if !found || value == "" || strings.Contains(value, ItemSep) {
			return "", false
		}
		return value, true
	}
	return "", false
}

// ParamPrefix is the key prefix of the first parameter rule ("amData_"), and ok is
// false if the resource has no parameter rule.
func (r Resource) ParamPrefix() (prefix string, ok bool) {
	for _, rule := range r.Keys {
		if rule.Param != "" {
			return rule.Prefix, true
		}
	}
	return "", false
}

// ItemSep separates the list prefix from the item ID in an item key.
const ItemSep = "/"

// ItemKey returns the key of one item of a listable collection: ListPrefix + "/" + id.
// Items let one subscriber hold several records of one collection, e.g. one smData
// record per network slice. A "get many" on the collection finds all of them.
func (r Resource) ItemKey(p Params, id string) (string, error) {
	if id == "" {
		return "", fmt.Errorf("%w: %s needs an item ID", ErrMissingParam, r.Coll)
	}
	prefix, err := r.ListPrefix(p)
	if err != nil {
		return "", err
	}
	return prefix + ItemSep + id, nil
}

// InList reports whether key belongs to the list with this prefix: the single record
// (key == prefix) or one of its items (prefix + "/" + id). Use it instead of a plain
// prefix test, because "smData_20893" is also a prefix of "smData_208930/...".
func InList(key, prefix string) bool {
	return key == prefix || strings.HasPrefix(key, prefix+ItemSep)
}

// SubscriberCategories returns the categories that hold subscriber data, in ascending
// order. Deleting a subscriber clears these categories of its owner.
func SubscriberCategories() []byte {
	seen := map[byte]bool{}
	var out []byte
	for _, r := range table {
		if r.Owner == OwnerSubscriber && !seen[r.Category] {
			seen[r.Category] = true
			out = append(out, r.Category)
		}
	}
	slices.Sort(out)
	return out
}

func (r Resource) keyParams() []string {
	var out []string
	for _, rule := range r.Keys {
		if rule.Param != "" {
			out = append(out, rule.Param)
		}
	}
	return out
}

// PhonebookKey is the phonebook key of a subscriber (owner: core, category CatPhonebook).
func PhonebookKey(supi string) string { return "ue-map/" + supi }

// PhonebookPrefix is the common prefix of all phonebook keys.
const PhonebookPrefix = "ue-map/"

// GPSIKey is the key of a GPSI index entry (GPSI -> SUPI; owner: core, category
// CatPhonebook). It sits next to the phonebook: both turn an identity into a subscriber.
func GPSIKey(gpsi string) string { return GPSIPrefix + gpsi }

// GPSIPrefix is the common prefix of all GPSI index keys.
const GPSIPrefix = "gpsi-map/"

// byColl indexes table by collection name. Built once at program start.
var byColl = func() map[string]Resource {
	m := make(map[string]Resource, len(table))
	for _, r := range table {
		m[r.Coll] = r
	}
	return m
}()
