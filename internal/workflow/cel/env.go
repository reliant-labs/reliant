// Temporal workflow/activity code. The exported functions are registered with
// the Temporal SDK by name and invoked by the runtime, not through a Go
// interface a caller could substitute. Determinism constraints, not an
// interface, define this boundary.
//
//forge:lint-disable-next-line forge-exclude-contract-multi-impl: CELEvalContext is a family of evaluation scopes (edge, loop, node, template) consumed by one evaluator, not interchangeable services; tracked in H-RELIANT-CI-lint follow-ups
//forge:exclude-contract: CEL environment and evaluation-context types for workflows; pure compile/evaluate
package wfcel

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/env"
	"cel.dev/cel-go/common/functions"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/ext"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// =============================================================================
// CEL ENVIRONMENT CONFIGURATION
// =============================================================================

// CELEnvConfig specifies which namespaces and features to include in the CEL environment.
type CELEnvConfig struct {
	// Namespaces to include in the environment
	Namespaces []CELNamespace

	// IncludeStdLib includes the CEL standard library (true by default)
	IncludeStdLib bool

	// IncludeCustomFunctions includes parseJson(), toJson(), coalesce(), etc.
	IncludeCustomFunctions bool
}

// =============================================================================
// PRESET CONFIGURATIONS
// =============================================================================

// DefaultCELEnvConfig returns the standard config for workflow template evaluation.
// Includes: inputs, workflow, nodes, iter
func DefaultCELEnvConfig() CELEnvConfig {
	return CELEnvConfig{
		Namespaces: []CELNamespace{
			CELInputs,
			CELTrigger,
			CELWorkflow,
			CELNodes,
			CELIter,
		},
		IncludeStdLib:          true,
		IncludeCustomFunctions: true,
	}
}

// SaveMessageCELEnvConfig returns config for save_message expression evaluation.
// Includes: output, inputs, workflow, iter. `nodes` is excluded on purpose — see
// PostActivityContext.
func SaveMessageCELEnvConfig() CELEnvConfig {
	return CELEnvConfig{
		Namespaces: []CELNamespace{
			CELOutput,
			CELInputs,
			CELTrigger,
			CELWorkflow,
			CELIter,
		},
		IncludeStdLib:          true,
		IncludeCustomFunctions: true,
	}
}

// LoopWhileCELEnvConfig returns config for loop while expression evaluation.
// Includes: outputs, iter, inputs (for iteration limits via inputs.max_turns etc.),
// and nodes (for while conditions that reference parent node outputs).
//
// Custom functions are included: the runtime evaluates `while` through
// evaluateRaw, which always has them, so the preset must describe the same
// function set or it would type-check a different language than runs.
func LoopWhileCELEnvConfig() CELEnvConfig {
	return CELEnvConfig{
		Namespaces: []CELNamespace{
			CELOutputs,
			CELIter,
			CELInputs,
			CELTrigger,
			CELNodes,
		},
		IncludeStdLib:          true,
		IncludeCustomFunctions: true,
	}
}

// TemplateResolutionCELEnvConfig returns config for initial template resolution.
// Includes inputs and workflow namespaces.
func TemplateResolutionCELEnvConfig() CELEnvConfig {
	return CELEnvConfig{
		Namespaces: []CELNamespace{
			CELInputs,
			CELTrigger,
			CELWorkflow,
		},
		IncludeStdLib:          true,
		IncludeCustomFunctions: true,
	}
}

// EdgeConditionCELEnvConfig returns config for edge condition evaluation.
// Includes all namespaces that might be referenced in conditions.
func EdgeConditionCELEnvConfig() CELEnvConfig {
	return CELEnvConfig{
		Namespaces: []CELNamespace{
			CELInputs,
			CELTrigger,
			CELWorkflow,
			CELNodes,
			CELIter,
			CELOutputs,
		},
		IncludeStdLib:          true,
		IncludeCustomFunctions: true,
	}
}

// =============================================================================
// CEL ENVIRONMENT FACTORY
// =============================================================================

// NewEnv returns the CEL environment for the specified configuration, built
// once per distinct configuration and shared (see cache.go): an environment is
// immutable, so callers may compile against it concurrently and Extend it.
// Uses native Go types for compile-time field validation.
func NewEnv(config CELEnvConfig) (*cel.Env, error) {
	key := config.cacheKey()
	if env, ok := envCache.get(key); ok {
		return env, nil
	}
	env, err := buildEnv(config)
	if err != nil {
		return nil, err
	}
	envCache.add(key, env)
	return env, nil
}

// buildEnv constructs the environment NewEnv caches.
func buildEnv(config CELEnvConfig) (*cel.Env, error) {
	var opts []cel.EnvOption

	if config.IncludeStdLib {
		opts = append(opts, StdLib())
	}

	// Enable OptionalTypes for ?. syntax (optional field access on potentially-skipped nodes)
	opts = append(opts, cel.OptionalTypes())

	// Enable cross-type numeric comparisons (e.g., int > double)
	opts = append(opts, cel.CrossTypeNumericComparisons(true))

	// Register context types with CEL for native field validation.
	// Uses json tags for field names via ext.ParseStructTag("json").
	opts = append(opts, ext.NativeTypes(
		ext.ParseStructTag("json"),
		reflect.TypeOf(&model.WorkflowContext{}),
		reflect.TypeOf(&model.IterContext{}),
	))

	// Add namespace variable declarations
	for _, ns := range config.Namespaces {
		opts = append(opts, getNamespaceDecl(ns))
	}

	// Extended libraries: strings, lists, sets, math, encoders, bindings,
	// regex, two-variable comprehensions, json.decode.
	opts = append(opts, Extensions()...)

	// Add custom functions
	if config.IncludeCustomFunctions {
		opts = append(opts, CustomFunctions()...)
	}

	// NewCustomEnv, not NewEnv: cel.NewEnv always starts from cel-go's full
	// stdlib, which would reintroduce the singleton size() that StdLib replaces.
	return cel.NewCustomEnv(opts...)
}

// MaxEvalCost bounds one workflow expression's work, in CEL cost units (about
// one per operation or comprehension step; mapping a 20,000-element list costs
// ~260,000). It stops a runaway expression, not a large one. It is also the
// wall-clock bound: cel-go's cost tracking makes one long comprehension
// superlinear, so a limit this size keeps the worst case to a few seconds.
const MaxEvalCost = 1_000_000

// MaxRangeSize bounds lists.range(n).
const MaxRangeSize = 100_000

// Extensions returns the standard CEL libraries and workflow functions every
// workflow expression environment includes. The runtime, validation and the
// trigger filter all take them from here, so what validates is what runs.
//
//   - ext.Strings: split, join, format, lowerAscii, padLeft, ...
//   - trimPrefix, trimSuffix: member functions ext.Strings lacks (see celTrimFunctions)
//   - ext.Lists: sort, sortBy, distinct, flatten, slice, first, last, lists.range
//   - ext.Sets: sets.contains, sets.intersects, sets.equivalent
//   - ext.Math: math.greatest, math.least, math.abs, math.ceil, ...
//   - ext.Encoders: base64.encode, base64.decode
//   - ext.Bindings: cel.bind(name, value, body)
//   - ext.Regex: regex.extract, regex.extractAll, regex.replace
//   - ext.TwoVarComprehensions: m.all(k, v, ...), m.transformMap(k, v, ...)
//   - json.decode(string) -> optional
//
// Requires cel.OptionalTypes() earlier in the environment.
func Extensions() []cel.EnvOption {
	opts := []cel.EnvOption{
		ext.Strings(),
		ext.Lists(ext.ListsMaxRangeSize(MaxRangeSize)),
		ext.Sets(),
		ext.Math(),
		ext.Encoders(),
		ext.Bindings(),
		ext.Regex(),
		ext.TwoVarComprehensions(),
		celJSONDecodeFunction(),
	}
	opts = append(opts, celMathIntOverloads()...)
	return append(opts, celTrimFunctions()...)
}

// maxExactDoubleInt is 2^53, the largest magnitude below which every integer
// has an exact float64.
const maxExactDoubleInt = types.Int(1 << 53)

// celMathIntOverloads gives math.ceil, math.floor, math.round and math.trunc
// an int overload beside ext.Math's double one. A whole number crossing a node
// boundary arrives as an int (node outputs are normalized so `n + 1` stays
// integer arithmetic), so a compute output of 1500.0 reaches the next node as
// 1500 and `math.round(nodes.x.total)` failed with "no such overload:
// math.round(int)". Rounding a whole number changes nothing; the result is
// the double the double overload would return, so both forms read the same.
// A double holds every integer only up to 2^53, so an int beyond that is an
// error rather than a silently different number.
func celMathIntOverloads() []cel.EnvOption {
	asDouble := cel.UnaryBinding(func(v ref.Val) ref.Val {
		i, ok := v.(types.Int)
		if !ok {
			return types.NoSuchOverloadErr()
		}
		if i > maxExactDoubleInt || i < -maxExactDoubleInt {
			return types.NewErr("math: %d is beyond ±2^53 and has no exact double; use the int itself", int64(i))
		}
		return types.Double(float64(i))
	})
	var opts []cel.EnvOption
	for _, name := range []string{"ceil", "floor", "round", "trunc"} {
		opts = append(opts, cel.Function("math."+name,
			cel.Overload("math_"+name+"_int", []*cel.Type{cel.IntType}, cel.DoubleType, asDouble)))
	}
	return opts
}

// ProgramOptions are applied to every program built from a workflow
// expression: the cost limit (MaxEvalCost) and a per-call charge for the
// functions whose work scales with their input, including ext.Encoders' JSON
// and YAML overloads (encoderCostTrackers).
func ProgramOptions() []cel.ProgramOption {
	return []cel.ProgramOption{
		cel.CostLimit(MaxEvalCost),
		cel.CostTracking(costEstimator{}),
		cel.CostTrackerOptions(encoderCostTrackers()...),
	}
}

// EnsureNamespaceDefaults ensures all required namespaces have at least defaults.
// Typed namespaces (workflow, iter) get empty struct instances; dynamic namespaces get empty maps.
// This prevents "no such key" errors when evaluating CEL expressions.
func EnsureNamespaceDefaults(ctx map[string]interface{}, namespaces []CELNamespace) map[string]interface{} {
	result := make(map[string]interface{})
	for k, v := range ctx {
		result[k] = v
	}
	for _, ns := range namespaces {
		if _, ok := result[string(ns)]; !ok {
			result[string(ns)] = namespaceDefault(ns)
		}
	}
	return result
}

// namespaceDefault returns the appropriate default value for a namespace.
// Typed namespaces get empty struct pointers; dynamic namespaces get empty maps.
func namespaceDefault(ns CELNamespace) interface{} {
	switch ns {
	case CELWorkflow:
		return &model.WorkflowContext{}
	case CELIter:
		return map[string]interface{}{"iteration": 0, "index": 0}
	default:
		return make(map[string]interface{})
	}
}

// getNamespaceDecl returns the appropriate CEL declaration for a namespace.
// Typed namespaces (workflow, iter) use ObjectType for compile-time field validation.
// Dynamic namespaces (inputs, nodes, output, outputs) use DynType.
func getNamespaceDecl(ns CELNamespace) cel.EnvOption {
	switch ns {
	case CELWorkflow:
		return cel.Variable(string(ns), cel.ObjectType("model.WorkflowContext"))
	case CELIter:
		return cel.Variable(string(ns), cel.DynType)
	default:
		// Dynamic namespaces (inputs, nodes, output, outputs)
		return cel.Variable(string(ns), cel.DynType)
	}
}

// =============================================================================
// STANDARD LIBRARY
// =============================================================================

// StdLib is the CEL standard library as every workflow evaluation site sees it:
// cel-go's stdlib with ONE deliberate change — size() of null is 0.
//
// A workflow reads a lot of values that are legitimately null: an unset
// response_data, an optional response-tool field the model left out, a
// coalesce() that fell through. `size(x) > 0` over those failed the step with
// "no such overload: size", so every author had to write
// `x != null && size(x) > 0`. Treating null as empty removes that class of
// failure without making anything else lenient: `null + 'x'`, `null > 1` and
// friends still fail, and size() of an int is still a type error.
//
// Only null is forgiven. An ABSENT key (`size(inputs.nope)`, `size(m.missing)`)
// still fails with "no such key" — the error is raised by the field access,
// before size() is ever called. Guard those with has() or `?.`.
//
// It is tied to the stdlib rather than to CustomFunctions so that every
// environment that has size() at all gets the same semantics, including the
// loop-while environment, which carries no custom functions.
//
// cel-go binds size() as a single "singleton" implementation, and a singleton
// cannot be combined with added overloads, so the function is excluded from the
// stdlib and redeclared whole with per-overload bindings. Because cel.NewEnv
// always pre-loads the full stdlib, an environment using this must be built
// with cel.NewCustomEnv.
func StdLib() cel.EnvOption {
	return cel.Lib(stdLibrary{})
}

type stdLibrary struct{}

func (stdLibrary) CompileOptions() []cel.EnvOption {
	return []cel.EnvOption{
		cel.StdLib(cel.StdLibSubset(&env.LibrarySubset{
			ExcludeFunctions: []*env.Function{env.NewFunction(overloads.Size)},
		})),
		nullSafeSizeFunction(),
	}
}

func (stdLibrary) ProgramOptions() []cel.ProgramOption { return nil }

// nullSafeSizeFunction declares size() with the stdlib's overloads plus a null
// overload (global and receiver form) that returns 0.
func nullSafeSizeFunction() cel.EnvOption {
	sizeOf := cel.UnaryBinding(func(val ref.Val) ref.Val {
		sizer, ok := val.(traits.Sizer)
		if !ok {
			return types.NoSuchOverloadErr()
		}
		return sizer.Size()
	})
	sizeOfNull := cel.UnaryBinding(func(ref.Val) ref.Val { return types.IntZero })
	listOfA := cel.ListType(cel.TypeParamType("A"))
	mapOfAB := cel.MapType(cel.TypeParamType("A"), cel.TypeParamType("B"))

	return cel.Function(overloads.Size,
		cel.Overload(overloads.SizeString, []*cel.Type{cel.StringType}, cel.IntType, sizeOf),
		cel.MemberOverload(overloads.SizeStringInst, []*cel.Type{cel.StringType}, cel.IntType, sizeOf),
		cel.Overload(overloads.SizeBytes, []*cel.Type{cel.BytesType}, cel.IntType, sizeOf),
		cel.MemberOverload(overloads.SizeBytesInst, []*cel.Type{cel.BytesType}, cel.IntType, sizeOf),
		cel.Overload(overloads.SizeList, []*cel.Type{listOfA}, cel.IntType, sizeOf),
		cel.MemberOverload(overloads.SizeListInst, []*cel.Type{listOfA}, cel.IntType, sizeOf),
		cel.Overload(overloads.SizeMap, []*cel.Type{mapOfAB}, cel.IntType, sizeOf),
		cel.MemberOverload(overloads.SizeMapInst, []*cel.Type{mapOfAB}, cel.IntType, sizeOf),
		cel.Overload("size_null", []*cel.Type{cel.NullType}, cel.IntType, sizeOfNull),
		cel.MemberOverload("null_size", []*cel.Type{cel.NullType}, cel.IntType, sizeOfNull),
	)
}

// =============================================================================
// CUSTOM CEL FUNCTIONS
// =============================================================================

// CustomFunctions returns all custom CEL functions we provide.
func CustomFunctions() []cel.EnvOption {
	return append([]cel.EnvOption{
		cel.Function("sha256", cel.Overload("sha256_string", []*cel.Type{cel.StringType}, cel.StringType,
			cel.UnaryBinding(func(v ref.Val) ref.Val {
				return types.String(fmt.Sprintf("%x", sha256.Sum256([]byte(v.(types.String)))))
			}))),
		celParseJsonFunction(),
		celToJsonFunction(),
		celCoalesceFunction(),
		celGetOrDefaultFunction(),
		celMergeFunction(),
		celParseDurationFunction(),
		celNowFunction(),
		celDateInTimezoneFunction(),
		celSpawnFunction(),
		celUntrustedFunctions(),
	}, celRedactPersonalFunctions()...)
}

// CelParseJsonFunction returns the parseJson CEL function.
func CelParseJsonFunction() cel.EnvOption { return celParseJsonFunction() }

// CelToJsonFunction returns the toJson CEL function.
func CelToJsonFunction() cel.EnvOption { return celToJsonFunction() }

// CelCoalesceFunction returns the coalesce CEL function.
func CelCoalesceFunction() cel.EnvOption { return celCoalesceFunction() }

// CelNowFunction returns the now CEL function.
func CelNowFunction() cel.EnvOption { return celNowFunction() }

// CelSpawnFunction returns the spawn CEL function.
func CelSpawnFunction() cel.EnvOption { return celSpawnFunction() }

// celParseJsonFunction parses a JSON string into a CEL value.
// Usage in CEL: parseJson(jsonString)
func celParseJsonFunction() cel.EnvOption {
	return cel.Function("parseJson",
		cel.Overload("parse_json_string",
			[]*cel.Type{cel.StringType},
			cel.DynType,
			cel.UnaryBinding(func(val ref.Val) ref.Val {
				jsonStr, ok := val.Value().(string)
				if !ok {
					return types.NewErr("parseJson() requires a string, got %T", val)
				}

				result, err := decodeJSON(jsonStr)
				if err != nil {
					return types.NewErr("parseJson() failed to parse JSON: %v", err)
				}

				return types.DefaultTypeAdapter.NativeToValue(result)
			}),
		),
	)
}

// celToJsonFunction converts a CEL value to a JSON string.
// Usage in CEL: toJson(value) or value.toJson()
func celToJsonFunction() cel.EnvOption {
	toJsonImpl := func(val ref.Val) ref.Val {
		native, err := celValueToJSON(val)
		if err != nil {
			return types.NewErr("toJson() failed to convert value: %v", err)
		}
		jsonBytes, err := json.Marshal(native)
		if err != nil {
			return types.NewErr("toJson() failed to marshal: %v", err)
		}
		return types.String(string(jsonBytes))
	}

	return cel.Function("toJson",
		// Global function: toJson(value)
		cel.Overload("to_json_dyn",
			[]*cel.Type{cel.DynType},
			cel.StringType,
			cel.UnaryBinding(toJsonImpl),
		),
		// Member function: value.toJson()
		cel.MemberOverload("dyn_to_json",
			[]*cel.Type{cel.DynType},
			cel.StringType,
			cel.UnaryBinding(toJsonImpl),
		),
	)
}

// celValueToJSON converts a CEL value into plain Go values that json.Marshal
// renders as JSON. Lists and maps built inside CEL (literals, map(), filter(),
// merge()) are cel-go adapter types whose Value() marshals as {"Adapter":{}},
// and null's Value() is a structpb enum that marshals as 0, so containers are
// walked element by element rather than trusting Value(). Integers stay
// integers; a map key must be a string.
func celValueToJSON(val ref.Val) (any, error) {
	switch v := val.(type) {
	case types.Null:
		return nil, nil
	case types.Bool, types.Int, types.Uint, types.Double, types.String, types.Bytes:
		return v.Value(), nil
	case types.Duration:
		return v.ConvertToType(types.StringType).Value(), nil
	case *types.Optional:
		if !v.HasValue() {
			return nil, nil
		}
		return celValueToJSON(v.GetValue())
	}
	if lister, ok := val.(traits.Lister); ok {
		out := []any{}
		for it := lister.Iterator(); it.HasNext() == types.True; {
			item, err := celValueToJSON(it.Next())
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		return out, nil
	}
	if mapper, ok := val.(traits.Mapper); ok {
		out := map[string]any{}
		for it := mapper.Iterator(); it.HasNext() == types.True; {
			key := it.Next()
			name, ok := key.Value().(string)
			if !ok {
				return nil, fmt.Errorf("map key %v is %s; JSON object keys must be strings", key, key.Type().TypeName())
			}
			item, err := celValueToJSON(mapper.Get(key))
			if err != nil {
				return nil, err
			}
			out[name] = item
		}
		return out, nil
	}
	if types.IsError(val) {
		return nil, fmt.Errorf("%v", val)
	}
	return ConvertToNative(val.Value()), nil
}

// celTrimFunctions is string.trimPrefix(prefix) and string.trimSuffix(suffix):
// the string without the leading/trailing text when present, otherwise
// unchanged. ext.Strings has trim() for whitespace but nothing for a literal.
func celTrimFunctions() []cel.EnvOption {
	strBinding := func(trim func(s, affix string) string) functions.BinaryOp {
		return func(lhs, rhs ref.Val) ref.Val {
			s, ok := lhs.(types.String)
			if !ok {
				return types.MaybeNoSuchOverloadErr(lhs)
			}
			affix, ok := rhs.(types.String)
			if !ok {
				return types.MaybeNoSuchOverloadErr(rhs)
			}
			return types.String(trim(string(s), string(affix)))
		}
	}
	return []cel.EnvOption{
		cel.Function("trimPrefix",
			cel.MemberOverload("string_trim_prefix_string", []*cel.Type{cel.StringType, cel.StringType}, cel.StringType,
				cel.BinaryBinding(strBinding(strings.TrimPrefix)))),
		cel.Function("trimSuffix",
			cel.MemberOverload("string_trim_suffix_string", []*cel.Type{cel.StringType, cel.StringType}, cel.StringType,
				cel.BinaryBinding(strBinding(strings.TrimSuffix)))),
	}
}

// celCoalesceFunction returns the first non-null value.
// Usage in CEL: coalesce(a, b) or coalesce(a, b, c) or coalesce(a, b, c, d)
func celCoalesceFunction() cel.EnvOption {
	return cel.Function("coalesce",
		// Two-argument version: coalesce(a, b)
		cel.Overload("coalesce_two",
			[]*cel.Type{cel.DynType, cel.DynType},
			cel.DynType,
			cel.BinaryBinding(func(a, b ref.Val) ref.Val {
				if a.Type() != types.NullType {
					return a
				}
				return b
			}),
		),
		// Three-argument version: coalesce(a, b, c)
		cel.Overload("coalesce_three",
			[]*cel.Type{cel.DynType, cel.DynType, cel.DynType},
			cel.DynType,
			cel.FunctionBinding(func(args ...ref.Val) ref.Val {
				for _, arg := range args {
					if arg.Type() != types.NullType {
						return arg
					}
				}
				return types.NullValue
			}),
		),
		// Four-argument version: coalesce(a, b, c, d)
		cel.Overload("coalesce_four",
			[]*cel.Type{cel.DynType, cel.DynType, cel.DynType, cel.DynType},
			cel.DynType,
			cel.FunctionBinding(func(args ...ref.Val) ref.Val {
				for _, arg := range args {
					if arg.Type() != types.NullType {
						return arg
					}
				}
				return types.NullValue
			}),
		),
	)
}

// celGetOrDefaultFunction safely accesses a map key with a default value.
// Usage in CEL: getOrDefault(map, key, default)
func celGetOrDefaultFunction() cel.EnvOption {
	return cel.Function("getOrDefault",
		cel.Overload("get_or_default_dyn_string_dyn",
			[]*cel.Type{cel.DynType, cel.StringType, cel.DynType},
			cel.DynType,
			cel.FunctionBinding(func(args ...ref.Val) ref.Val {
				if len(args) != 3 {
					return types.NewErr("getOrDefault() requires exactly 3 arguments")
				}

				mapVal := args[0]
				keyVal := args[1]
				defaultVal := args[2]

				// Handle null map
				if mapVal.Type() == types.NullType {
					return defaultVal
				}

				// Try to access the map
				mapper, ok := mapVal.(traits.Mapper)
				if !ok {
					return types.NewErr("getOrDefault() first argument must be a map, got %T", mapVal)
				}

				// Check if key exists
				result := mapper.Get(keyVal)
				if result.Type() == types.ErrType {
					return defaultVal
				}
				if result.Type() == types.NullType {
					return defaultVal
				}

				return result
			}),
		),
	)
}

// celMergeFunction shallow-merges two maps; keys in the right map win. A null
// side is treated as an empty map.
// Usage in CEL: merge(inputs.model, {'thinking_level': 'high'})
func celMergeFunction() cel.EnvOption {
	return cel.Function("merge",
		cel.Overload("merge_dyn_dyn",
			[]*cel.Type{cel.DynType, cel.DynType},
			cel.DynType,
			cel.BinaryBinding(func(base, overrides ref.Val) ref.Val {
				merged := map[string]interface{}{}
				for i, side := range []ref.Val{base, overrides} {
					if side.Type() == types.NullType {
						continue
					}
					if _, ok := side.(traits.Mapper); !ok {
						return types.NewErr("merge() argument %d must be a map, got %s", i+1, side.Type().TypeName())
					}
					native, err := side.ConvertToNative(reflect.TypeOf(map[string]interface{}{}))
					if err != nil {
						return types.NewErr("merge() argument %d: %v", i+1, err)
					}
					for k, v := range native.(map[string]interface{}) {
						merged[k] = v
					}
				}
				return types.DefaultTypeAdapter.NativeToValue(merged)
			}),
		),
	)
}

// celParseDurationFunction parses a Go duration string and returns seconds as a number.
// Usage in CEL: parseDuration("5m") returns 300
func celParseDurationFunction() cel.EnvOption {
	return cel.Function("parseDuration",
		cel.Overload("parse_duration_string",
			[]*cel.Type{cel.StringType},
			cel.DoubleType,
			cel.UnaryBinding(func(val ref.Val) ref.Val {
				durStr, ok := val.Value().(string)
				if !ok {
					return types.NewErr("parseDuration() requires a string, got %T", val)
				}

				d, err := time.ParseDuration(durStr)
				if err != nil {
					return types.NewErr("parseDuration() failed to parse %q: %v", durStr, err)
				}

				return types.Double(d.Seconds())
			}),
		),
	)
}

// celDateInTimezoneFunction resolves a calendar date at local midnight, using
// the offset at that boundary (not the offset at the time the workflow runs).
func celDateInTimezoneFunction() cel.EnvOption {
	return cel.Function("dateInTimezone",
		cel.Overload("dateInTimezone_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.StringType,
			cel.BinaryBinding(func(date, zone ref.Val) ref.Val {
				loc, err := time.LoadLocation(string(zone.(types.String)))
				if err != nil {
					return types.NewErr("dateInTimezone: %v", err)
				}
				t, err := time.ParseInLocation("2006-01-02", string(date.(types.String)), loc)
				if err != nil {
					return types.NewErr("dateInTimezone: %v", err)
				}
				return types.String(t.Format(time.RFC3339))
			})))
}

// celNowFunction returns the current time as an RFC3339 string.
// Usage in CEL: now() returns "2024-01-15T10:30:00Z"
func celNowFunction() cel.EnvOption {
	return cel.Function("now",
		cel.Overload("now_void",
			[]*cel.Type{},
			cel.StringType,
			cel.FunctionBinding(func(args ...ref.Val) ref.Val {
				return types.String(time.Now().UTC().Format(time.RFC3339))
			}),
		),
	)
}

// celSpawnFunction implements spawn(workflowRef, presets) → "spawn:WORKFLOW(preset1,preset2)" or "".
// Used in tool_filter to spawn a child workflow as a tool.
// spawn("builtin://agent", ["general", "researcher"]) → "spawn:builtin://agent(general,researcher)"
// spawn("builtin://agent", []) → "" (disabled when no presets)
func celSpawnFunction() cel.EnvOption {
	return cel.Function("spawn",
		cel.Overload("spawn_string_list",
			[]*cel.Type{cel.StringType, cel.ListType(cel.StringType)},
			cel.StringType,
			cel.BinaryBinding(func(workflowRefVal, presetsVal ref.Val) ref.Val {
				workflowRef, ok := workflowRefVal.Value().(string)
				if !ok {
					return types.NewErr("spawn() first argument must be a string, got %T", workflowRefVal.Value())
				}

				list, ok := presetsVal.(traits.Lister)
				if !ok {
					return types.NewErr("spawn() second argument must be a list, got %T", presetsVal)
				}

				size := list.Size().(types.Int)
				if size == 0 {
					// Empty presets = disabled spawn (empty string filtered out of tool_filter)
					return types.String("")
				}

				presets := make([]string, int(size))
				for i := 0; i < int(size); i++ {
					elem := list.Get(types.Int(i))
					if s, ok := elem.Value().(string); ok {
						presets[i] = s
					} else {
						presets[i] = fmt.Sprintf("%v", elem.Value())
					}
				}

				return types.String(fmt.Sprintf("spawn:%s(%s)", workflowRef, strings.Join(presets, ",")))
			}),
		),
	)
}

// ExplainEvalError adds what to do about the one evaluation error whose cause
// is not in the expression's text: the cost limit.
func ExplainEvalError(err error) error {
	if err != nil && strings.Contains(err.Error(), "cost limit exceeded") {
		return fmt.Errorf("%w (an expression may do at most %d units of work; narrow the data it loops over)", err, MaxEvalCost)
	}
	return err
}
