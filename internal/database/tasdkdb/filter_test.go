package tasdkdb

import (
	"testing"

	"go.mongodb.org/mongo-driver/bson"
)

func TestMatches(t *testing.T) {
	// A record as json.Unmarshal produces it: numbers are float64.
	rec := map[string]interface{}{
		"influenceId": "inf-1",
		"dnn":         "internet",
		"supis":       []interface{}{"imsi-1", "imsi-2"},
		"singleNssai": map[string]interface{}{"sst": float64(1), "sd": "010203"},
		"dnnConfigurations": map[string]interface{}{
			"internet": map[string]interface{}{},
		},
	}

	cases := []struct {
		name   string
		filter bson.M
		want   bool
	}{
		{"empty filter", bson.M{}, true},
		{"equal string", bson.M{"dnn": "internet"}, true},
		{"unequal string", bson.M{"dnn": "ims"}, false},
		{"missing field", bson.M{"gpsi": "x"}, false},
		{"nested number vs int32", bson.M{"singleNssai.sst": int32(1)}, true},
		{"nested number mismatch", bson.M{"singleNssai.sst": int32(2)}, false},
		{"exists true", bson.M{"dnnConfigurations.internet": bson.M{"$exists": true}}, true},
		{"exists true, absent", bson.M{"dnnConfigurations.ims": bson.M{"$exists": true}}, false},
		{"exists false, absent", bson.M{"dnnConfigurations.ims": bson.M{"$exists": false}}, true},
		{"in", bson.M{"influenceId": bson.M{"$in": []string{"inf-0", "inf-1"}}}, true},
		{"not in", bson.M{"influenceId": bson.M{"$in": []string{"inf-0"}}}, false},
		{"array field equality", bson.M{"supis": "imsi-2"}, true},
		{"array field in", bson.M{"supis": bson.M{"$in": []string{"imsi-9", "imsi-1"}}}, true},
		{"and: all true", bson.M{"$and": []bson.M{{"dnn": "internet"}, {"singleNssai.sd": "010203"}}}, true},
		{"and: one false", bson.M{"$and": []bson.M{{"dnn": "internet"}, {"singleNssai.sd": "ffffff"}}}, false},
		{"or: one true", bson.M{"$or": []bson.M{{"dnn": "ims"}, {"singleNssai.sst": 1}}}, true},
		{"or: none true", bson.M{"$or": []bson.M{{"dnn": "ims"}, {"singleNssai.sst": 2}}}, false},
		{"skipped field ignored", bson.M{"ueId": "imsi-1"}, true}, // ueId is in skip below
	}
	skip := map[string]bool{"ueId": true}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := matches(rec, tc.filter, skip)
			if err != nil {
				t.Fatalf("matches: %v", err)
			}
			if got != tc.want {
				t.Errorf("matches(%v) = %v, want %v", tc.filter, got, tc.want)
			}
		})
	}
}

func TestMatchesRejectsUnknownOperators(t *testing.T) {
	rec := map[string]interface{}{"n": float64(5)}
	for _, f := range []bson.M{
		{"n": bson.M{"$gt": 3}},
		{"$nor": []bson.M{{"n": 1}}},
		{"$and": "not a list"},
		{"n": bson.M{"$exists": "yes"}},
		{"n": bson.M{"$in": "not a list"}},
	} {
		if _, err := matches(rec, f, nil); err == nil {
			t.Errorf("matches(%v): no error, want one (never ignore a filter silently)", f)
		}
	}
}
