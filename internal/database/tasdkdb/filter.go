package tasdkdb

import (
	"fmt"
	"reflect"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
)

// matches reports whether a record satisfies a MongoDB-style filter.
//
// UDR's handlers were written for MongoDB and pass Mongo filters. The TA has no
// queries, so "get many" lists a category and then keeps the records that match.
// Supported, because UDR uses exactly these (see processor/*.go and
// sbi/api_datarepository.go:1165-1202):
//
//	{"field": value}                 equality ("a.b" = nested field)
//	{"field": {"$exists": bool}}
//	{"field": {"$in": [v1, v2]}}
//	{"$and": [filter, ...]}, {"$or": [filter, ...]}
//
// Like MongoDB, if the record's field is an array, it matches when any element matches.
// Any other operator is an error, never silently ignored.
//
// skip lists top-level fields that are already handled by owner and key selection
// (e.g. "ueId"); records written by the webconsole do not contain them.
//
// foldCase compares strings without case, like MongoDB's collation strength 2
// (mongoapi.COLLATION_STRENGTH_IGNORE_CASE). Example: a slice SD is hex, and
// "fedcba" must match a stored "FEDCBA".
func matches(record map[string]interface{}, filter bson.M, skip map[string]bool, foldCase bool) (bool, error) {
	for field, cond := range filter {
		if skip[field] {
			continue
		}
		var ok bool
		var err error
		switch field {
		case "$and":
			ok, err = matchAll(record, cond, true, foldCase)
		case "$or":
			ok, err = matchAll(record, cond, false, foldCase)
		default:
			if strings.HasPrefix(field, "$") {
				return false, fmt.Errorf("unsupported filter operator %q", field)
			}
			ok, err = matchField(record, field, cond, foldCase)
		}
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// matchAll handles $and (all=true) and $or (all=false).
func matchAll(record map[string]interface{}, cond interface{}, all, foldCase bool) (bool, error) {
	subs, err := toFilters(cond)
	if err != nil {
		return false, err
	}
	for _, sub := range subs {
		ok, err := matches(record, sub, nil, foldCase)
		if err != nil {
			return false, err
		}
		if ok && !all {
			return true, nil
		}
		if !ok && all {
			return false, nil
		}
	}
	return all, nil
}

func toFilters(cond interface{}) ([]bson.M, error) {
	switch c := cond.(type) {
	case []bson.M:
		return c, nil
	case []interface{}:
		out := make([]bson.M, 0, len(c))
		for _, e := range c {
			m, ok := e.(bson.M)
			if !ok {
				return nil, fmt.Errorf("$and/$or element is %T, want bson.M", e)
			}
			out = append(out, m)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("$and/$or value is %T, want a list of filters", cond)
	}
}

func matchField(record map[string]interface{}, path string, cond interface{}, foldCase bool) (bool, error) {
	value, present := lookupPath(record, path)

	if ops, isOps := cond.(bson.M); isOps {
		for op, arg := range ops {
			switch op {
			case "$exists":
				want, ok := arg.(bool)
				if !ok {
					return false, fmt.Errorf("$exists needs a bool, got %T", arg)
				}
				if present != want {
					return false, nil
				}
			case "$in":
				if !present {
					return false, nil
				}
				list := reflect.ValueOf(arg)
				if list.Kind() != reflect.Slice {
					return false, fmt.Errorf("$in needs a list, got %T", arg)
				}
				found := false
				for i := 0; i < list.Len() && !found; i++ {
					found = equalOrContains(value, list.Index(i).Interface(), foldCase)
				}
				if !found {
					return false, nil
				}
			default:
				return false, fmt.Errorf("unsupported filter operator %q on %q", op, path)
			}
		}
		return true, nil
	}

	return present && equalOrContains(value, cond, foldCase), nil
}

// lookupPath follows "a.b.c" into nested maps.
func lookupPath(record map[string]interface{}, path string) (interface{}, bool) {
	var cur interface{} = record
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]interface{})
		if !ok {
			return nil, false
		}
		cur, ok = m[part]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// equalOrContains compares a record value (decoded from JSON: string, float64, bool,
// []interface{}, map) with a filter value (Go types: string, int32, ...). Numbers and
// strings are compared by their printed form, so float64(1) equals int32(1).
func equalOrContains(value, want interface{}, foldCase bool) bool {
	if arr, ok := value.([]interface{}); ok {
		for _, e := range arr {
			if equalOrContains(e, want, foldCase) {
				return true
			}
		}
		return false
	}
	switch value.(type) {
	case map[string]interface{}:
		return false
	}
	if foldCase {
		return strings.EqualFold(fmt.Sprint(value), fmt.Sprint(want))
	}
	return fmt.Sprint(value) == fmt.Sprint(want)
}
