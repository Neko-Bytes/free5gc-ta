package provision

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
)

var byPlmn = schema.Params{"servingPlmnId": plmn}

// shallowMerge is a test merge: top-level fields of patch replace those of current.
func shallowMerge(current, patch []byte) ([]byte, error) {
	m := map[string]any{}
	if current != nil {
		if err := json.Unmarshal(current, &m); err != nil {
			return nil, err
		}
	}
	var pm map[string]any
	if err := json.Unmarshal(patch, &pm); err != nil {
		return nil, err
	}
	for k, v := range pm {
		m[k] = v
	}
	return json.Marshal(m)
}

func TestPatchMergesAndKeepsOtherFields(t *testing.T) {
	p, _, _ := newTest(t)
	ctx := context.Background()
	if _, err := p.Create(ctx, "imsi-1", Data{Records: []Record{
		{Coll: amColl, Params: byPlmn, Data: []byte(`{"gpsis":["msisdn-1"],"nssai":{"x":1}}`)},
	}}); err != nil {
		t.Fatal(err)
	}
	err := p.Patch(ctx, "imsi-1", Data{Records: []Record{
		{Coll: amColl, Params: byPlmn, Data: []byte(`{"gpsis":["msisdn-2"]}`)},
	}}, shallowMerge)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := p.Lookup(ctx, "imsi-1")
	b, err := s.Get(ctx, amColl, byPlmn)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	if got["nssai"] == nil || got["gpsis"].([]any)[0] != "msisdn-2" {
		t.Errorf("after Patch: %s, want gpsis replaced and nssai kept", b)
	}
}

func TestPatchRefusals(t *testing.T) {
	p, ta, _ := newTest(t)
	ctx := context.Background()
	if err := p.Patch(ctx, "imsi-9", sample(), shallowMerge); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown subscriber: %v, want ErrNotFound", err)
	}
	if _, err := p.Create(ctx, "imsi-1", sample()); err != nil {
		t.Fatal(err)
	}
	writes := ta.Writes()
	g := "msisdn-1"
	d := sample()
	d.GPSI = &g
	if err := p.Patch(ctx, "imsi-1", d, shallowMerge); !errors.Is(err, ErrBadData) {
		t.Errorf("GPSI in a patch: %v, want ErrBadData", err)
	}
	bad := func([]byte, []byte) ([]byte, error) { return nil, errors.New("not JSON") }
	if err := p.Patch(ctx, "imsi-1", sample(), bad); !errors.Is(err, ErrBadData) {
		t.Errorf("merge error: %v, want ErrBadData", err)
	}
	if ta.Writes() != writes {
		t.Errorf("a refused patch wrote %d values", ta.Writes()-writes)
	}
}
