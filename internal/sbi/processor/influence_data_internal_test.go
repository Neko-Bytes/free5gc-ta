package processor

import (
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/bson"

	"github.com/free5gc/openapi/models"
)

// A slice without SD is stored without the field, so an empty string never matched it.
func TestBuildSnssaiMatchList(t *testing.T) {
	got := (&Processor{}).BuildSnssaiMatchList([]models.Snssai{{Sst: 1, Sd: "010203"}, {Sst: 1}})
	want := []bson.M{
		{"snssai.sst": int32(1), "snssai.sd": "010203"},
		{"snssai.sst": int32(1), "snssai.sd": bson.M{"$exists": false}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("match list = %v, want %v", got, want)
	}
}
