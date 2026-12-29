package conventions

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
)

// Normalize applies Rules to one span's attributes and returns the result,
// leaving attrs untouched. traceID is the span's trace id in lowercase hex
// (the TraceID source). It is the reference semantics of the OTTL
// statements: rules apply in order, each adds its key only when absent, and
// nothing present is changed. This legacy entry point handles string-only
// attributes; real OTLP spans should use NormalizeAttributes.
//
// Deprecated: use NormalizeAttributes for typed OTLP attributes.
func Normalize(traceID string, attrs map[string]string) map[string]string {
	return normalize(traceID, attrs)
}

// NormalizeAttributes applies Rules while preserving OTLP value types. Integer
// usage counts are int64 and costs are float64; string conditions match only
// string values. The input map is not modified.
func NormalizeAttributes(traceID string, attrs map[string]any) map[string]any {
	return normalize(traceID, attrs)
}

func normalize[V any](traceID string, attrs map[string]V) map[string]V {
	out := maps.Clone(attrs)
	if out == nil {
		out = map[string]V{}
	}
	for _, r := range Rules() {
		if _, ok := out[r.Set]; ok || !holds(out, r.When) {
			continue
		}
		switch {
		case r.Value != "":
			if v, ok := any(r.Value).(V); ok {
				out[r.Set] = v
			}
		case r.JSON != nil:
			if v, ok := jsonNumber[V](out[r.JSON.Attr], *r.JSON); ok {
				out[r.Set] = v
			}
		case r.Copy == TraceID:
			if v, ok := any(traceID).(V); ok && traceID != "" {
				out[r.Set] = v
			}
		default:
			if v, ok := out[r.Copy]; ok {
				out[r.Set] = v
			}
		}
	}
	return out
}

// jsonNumber is what the OTTL Int or Double of ParseJSON(src)[j.Key] makes
// of src: false unless src is a string holding a JSON object whose member
// j.Key is a number. Typed callers get an int64 or a float64; the legacy
// string-only Normalize gets its decimal text.
func jsonNumber[V any](src V, j JSONNumber) (V, bool) {
	var zero V
	text, ok := any(src).(string)
	if !ok {
		return zero, false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(text), &obj); err != nil {
		return zero, false
	}
	f, ok := obj[j.Key].(float64)
	if !ok {
		return zero, false
	}
	if len(j.OnlyKeys) != 0 {
		for key := range obj {
			if !slices.Contains(j.OnlyKeys, key) {
				return zero, false
			}
		}
	}
	for _, key := range j.Add {
		if v, present := obj[key]; present {
			n, ok := v.(float64)
			if !ok {
				return zero, false
			}
			f += n
		}
	}
	var typed any = f
	str := strconv.FormatFloat(f, 'g', -1, 64)
	if j.As == NumberInt {
		typed = int64(f)
		str = strconv.FormatInt(int64(f), 10)
	}
	if v, ok := typed.(V); ok {
		return v, true
	}
	v, ok := any(str).(V)
	return v, ok
}

// holds reports whether every condition holds on attrs.
func holds[V any](attrs map[string]V, when []Cond) bool {
	for _, c := range when {
		v, ok := attrs[c.Key]
		text, isString := any(v).(string)
		if !ok || any(v) == nil || (c.Equals != "" && (!isString || text != c.Equals)) {
			return false
		}
	}
	return true
}

func sortedKeys(m map[string]string) []string {
	return slices.Sorted(maps.Keys(m))
}
