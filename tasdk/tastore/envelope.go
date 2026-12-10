package tastore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// formatVersion is the envelope version this code writes and reads.
// Raise it only together with a migration plan.
const formatVersion = 1

var (
	// ErrNotFound: the key does not exist or holds a tombstone.
	ErrNotFound = errors.New("tastore: not found")
	// ErrBadValue: the stored bytes or the data to store are not usable.
	ErrBadValue = errors.New("tastore: bad value")
)

// envelope is the stored form of every value.
//
// The marker field is called "tasdk" and not "v": a record from the old code could
// itself have a top-level "v" field and would then be mistaken for an envelope.
type envelope struct {
	Marker  *int            `json:"tasdk"`         // pointer: nil means "field absent"
	Type    string          `json:"t,omitempty"`   // e.g. "authSubs"; for humans and checks
	Deleted bool            `json:"del,omitempty"` // tombstone
	Data    json.RawMessage `json:"d,omitempty"`   // the record, JSON
}

// encodeRecord wraps JSON data. data must be valid JSON (json.Marshal checks a RawMessage).
func encodeRecord(typ string, data []byte) ([]byte, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%w: empty data for type %q (use Delete to remove a record)", ErrBadValue, typ)
	}
	v := formatVersion
	out, err := json.Marshal(envelope{Marker: &v, Type: typ, Data: data})
	if err != nil {
		return nil, fmt.Errorf("%w: data for type %q is not valid JSON: %w", ErrBadValue, typ, err)
	}
	return out, nil
}

// encodeTombstone returns the stored form of a deleted record.
func encodeTombstone() []byte {
	v := formatVersion
	out, _ := json.Marshal(envelope{Marker: &v, Deleted: true}) // cannot fail: no RawMessage
	return out
}

// decode turns stored bytes back into the record's JSON data.
//
// It returns ErrNotFound for: no bytes, the legacy tombstone "" and null, and an
// envelope tombstone. Anything that is not an envelope is legacy data and is returned
// unchanged.
func decode(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	switch string(trimmed) {
	case "", `""`, "null":
		return nil, ErrNotFound
	}

	var env envelope
	if err := json.Unmarshal(trimmed, &env); err != nil || env.Marker == nil {
		// Not a JSON object, or an object without our marker: legacy data.
		return raw, nil
	}
	if *env.Marker != formatVersion {
		return nil, fmt.Errorf("%w: envelope version %d, this code reads %d", ErrBadValue, *env.Marker, formatVersion)
	}
	if env.Deleted || len(env.Data) == 0 {
		return nil, ErrNotFound
	}
	return env.Data, nil
}

// sameRecord reports whether raw already stores data as a live record of type typ, so
// writing it again would change nothing. Legacy values, tombstones and other types are
// not the same: writing them changes the stored form.
func sameRecord(raw []byte, typ string, data []byte) bool {
	var env envelope
	if err := json.Unmarshal(bytes.TrimSpace(raw), &env); err != nil || env.Marker == nil ||
		*env.Marker != formatVersion || env.Deleted || env.Type != typ {
		return false
	}
	return jsonEqual(env.Data, data)
}

// jsonEqual compares two JSON documents by value: key order and spacing do not count.
// Numbers are compared by their text, so 1 and 1.0 count as different (then the
// caller writes, which is safe).
func jsonEqual(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	va, okA := decodeJSON(a)
	vb, okB := decodeJSON(b)
	return okA && okB && reflect.DeepEqual(va, vb)
}

func decodeJSON(b []byte) (interface{}, bool) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v interface{}
	if err := d.Decode(&v); err != nil || d.More() {
		return nil, false
	}
	return v, true
}
