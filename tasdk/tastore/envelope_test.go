package tastore

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestDecode(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string // expected data, if wantErr is nil
		wantErr error
	}{
		{"no bytes (missing key / webconsole tombstone)", "", "", ErrNotFound},
		{"legacy UDR tombstone", `""`, "", ErrNotFound},
		{"legacy null", "null", "", ErrNotFound},
		{"legacy object", `{"sequenceNumber":"000000000001"}`, `{"sequenceNumber":"000000000001"}`, nil},
		{"legacy object with its own v field", `{"v":1,"x":2}`, `{"v":1,"x":2}`, nil},
		{"legacy JSON string (webconsole plmnId)", `"20893"`, `"20893"`, nil},
		{"legacy JSON number (old phonebook)", `42`, `42`, nil},
		{"envelope", `{"tasdk":1,"t":"authSubs","d":{"a":1}}`, `{"a":1}`, nil},
		{"envelope tombstone", `{"tasdk":1,"del":true}`, "", ErrNotFound},
		{"envelope without data", `{"tasdk":1,"t":"x"}`, "", ErrNotFound},
		{"future envelope version", `{"tasdk":2,"d":{}}`, "", ErrBadValue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decode([]byte(tc.raw))
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("decode(%q) error = %v, want %v", tc.raw, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("decode(%q) error = %v", tc.raw, err)
			}
			if string(got) != tc.want {
				t.Errorf("decode(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	stored, err := encodeRecord("amData", []byte(`{"gpsis":["msisdn-0900000000"]}`))
	if err != nil {
		t.Fatalf("encodeRecord: %v", err)
	}
	got, err := decode(stored)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(got) != `{"gpsis":["msisdn-0900000000"]}` {
		t.Errorf("round trip = %q", got)
	}

	// The stored form must name its type, for humans reading the TA web UI.
	var env map[string]any
	if err := json.Unmarshal(stored, &env); err != nil {
		t.Fatalf("stored form is not JSON: %v", err)
	}
	if env["t"] != "amData" {
		t.Errorf("stored type = %v, want amData", env["t"])
	}
}

func TestEncodeRejectsBadData(t *testing.T) {
	for _, data := range []string{"", "   ", "{not json"} {
		if _, err := encodeRecord("x", []byte(data)); !errors.Is(err, ErrBadValue) {
			t.Errorf("encodeRecord(%q) error = %v, want ErrBadValue", data, err)
		}
	}
}

func TestTombstoneDecodesAsNotFound(t *testing.T) {
	if _, err := decode(encodeTombstone()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("decode(tombstone) error = %v, want ErrNotFound", err)
	}
}
