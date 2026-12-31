package wfcel

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

// MaxJSONDecodeBytes bounds the text parseJson and json.decode will read.
// Decoding is one function call to CEL's cost model, so the bound has to be
// enforced here; a run node's whole stdout is the realistic input.
const MaxJSONDecodeBytes = 8 << 20

// decodeJSON parses exactly one JSON value. Numbers written as integers become
// int64 and everything else float64: a GitHub id such as 225976313 must stay
// 225976313 under string(), where a float64 renders as 2.25976313e+08.
func decodeJSON(text string) (any, error) {
	if len(text) > MaxJSONDecodeBytes {
		return nil, fmt.Errorf("JSON text is %d bytes; the limit is %d", len(text), MaxJSONDecodeBytes)
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after the JSON value")
	}
	return normalizeJSONNumbers(out), nil
}

func normalizeJSONNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		s := t.String()
		if !strings.ContainsAny(s, ".eE") {
			if i, err := t.Int64(); err == nil {
				return i
			}
		}
		f, _ := t.Float64()
		return f
	case []any:
		for i := range t {
			t[i] = normalizeJSONNumbers(t[i])
		}
		return t
	case map[string]any:
		for k := range t {
			t[k] = normalizeJSONNumbers(t[k])
		}
		return t
	default:
		return v
	}
}

// celJSONDecodeFunction is json.decode(string) -> optional<dyn>: the parsed
// value, or optional.none() when the text is empty or is not JSON. A node's
// stdout is often "not JSON yet" (a tool printed an error instead); this reads
// it without failing the step:
//
//	json.decode(nodes.start.stdout).?status.orValue('error')
//	json.decode(nodes.start.stdout).hasValue()
func celJSONDecodeFunction() cel.EnvOption {
	return cel.Function("json.decode",
		cel.Overload("json_decode_string", []*cel.Type{cel.StringType}, cel.OptionalType(cel.DynType),
			cel.UnaryBinding(func(val ref.Val) ref.Val {
				text, ok := val.Value().(string)
				if !ok {
					return types.MaybeNoSuchOverloadErr(val)
				}
				if strings.TrimSpace(text) == "" {
					return types.OptionalNone
				}
				if len(text) > MaxJSONDecodeBytes {
					return types.NewErr("json.decode(): JSON text is %d bytes; the limit is %d", len(text), MaxJSONDecodeBytes)
				}
				decoded, err := decodeJSON(text)
				if err != nil {
					return types.OptionalNone
				}
				return types.OptionalOf(types.DefaultTypeAdapter.NativeToValue(decoded))
			}),
		),
	)
}

// costEstimator charges the functions whose work scales with their argument
// by that size; CEL's default is a flat 1 per call, which would let one call
// parse megabytes for free.
type costEstimator struct{}

func (costEstimator) CallCost(function, _ string, args []ref.Val, result ref.Val) *uint64 {
	switch function {
	case "parseJson", "json.decode":
		return inputSizeCost(args, result)
	case "toJson":
		return resultSizeCost(args, result)
	case "redactPersonal", "redactCredentials":
		return redactCost(args)
	default:
		return nil
	}
}

// textSizeCost is the charge for reading or writing n bytes of text: one unit
// per 16 bytes, plus the call.
func textSizeCost(n int) *uint64 {
	c := uint64(n/16) + 1
	return &c
}

// inputSizeCost charges a call by the length of its first (string) argument.
func inputSizeCost(args []ref.Val, _ ref.Val) *uint64 {
	if len(args) > 0 {
		if s, ok := args[0].Value().(string); ok {
			return textSizeCost(len(s))
		}
	}
	return textSizeCost(0)
}

// resultSizeCost charges a call by the length of the string it returned.
func resultSizeCost(_ []ref.Val, result ref.Val) *uint64 {
	if result != nil {
		if s, ok := result.Value().(string); ok {
			return textSizeCost(len(s))
		}
	}
	return textSizeCost(0)
}

// encoderCostTrackers replace the runtime cost ext.Encoders gives its JSON and
// YAML overloads. Since cel.dev/cel-go v0.33 (google/cel-go#1430) the library
// charges each of them math.MaxUint64 per call, because its encoder traverses
// the argument where the tracker cannot see it; under any CostLimit that makes
// every call fail ("actual cost limit exceeded"), whatever the value's size.
// A library overload tracker is consulted before the program's
// ActualCostEstimator, so costEstimator cannot override it: these trackers
// must be registered as overload trackers themselves, after the library's.
//
// Each is charged like toJson and parseJson: by the text it writes (encode) or
// reads (parse), which is proportional to the value traversed. The parse
// overloads also stop at ext's own 10 MiB input bound, so MaxEvalCost still
// stops a runaway (an encode inside a 20,000-step loop) without failing the
// ordinary json.encode(nodes.x.?y.orValue([])).
func encoderCostTrackers() []cost.TrackerOption {
	return []cost.TrackerOption{
		cost.OverloadTracker("json_encode_dyn", resultSizeCost),
		cost.OverloadTracker("yaml_encode_dyn", resultSizeCost),
		cost.OverloadTracker("json_parse_string", inputSizeCost),
		cost.OverloadTracker("json_parse_string_type", inputSizeCost),
		cost.OverloadTracker("yaml_parse_string", inputSizeCost),
		cost.OverloadTracker("yaml_parse_string_type", inputSizeCost),
	}
}
