// Copyright (c) 2025 Reliant Labs

package wfcel

import (
	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"

	"github.com/reliant-labs/reliant/internal/untrusted"
)

// celUntrustedFunctions are untrustedText, untrustedJson, untrustedMarkdown,
// untrustedPage and untrustedLeaks: how a workflow puts text an outside party
// can write (an error message, an alert label, a webhook body) in front of a
// model, and checks that a page a model wrote keeps such text quoted.
//
//	untrustedText(s)        one plain line, control and invisible characters
//	                        dropped, backticks and angle brackets neutralized, at
//	                        most 400 runes (for a title or a chat line)
//	untrustedText(s, n)     the same, at most n runes
//	untrustedJson(v)        v as compact JSON: every string treated as above,
//	                        keys sorted, lists and nesting bounded, <, > and &
//	                        escaped so a value cannot close the tag it sits in
//	untrustedJson(v, n)     the same, strings of at most n runes
//	untrustedMarkdown(s)    a multi-line document (a runbook page) kept as
//	                        markdown: lines and code fences kept, control and
//	                        invisible characters dropped, angle brackets
//	                        neutralized so it cannot close the tag it sits in,
//	                        at most 8000 runes
//	untrustedMarkdown(s, n) the same, at most n runes
//	untrustedPage(doc[, n]) a page an agent wrote, with the body of each
//	                        ```telemetry block cleaned like untrustedMarkdown
//	                        and cut at n runes (default 2000), and control and
//	                        invisible characters dropped everywhere else
//	untrustedLeaks(doc, quotes[, base])
//	                        the runs of five words (or whole short quotes) of
//	                        quotes that doc repeats outside its ```telemetry
//	                        fences and base (the revised document) did not:
//	                        an empty list when telemetry stayed quoted
//
// A template that interpolates such text without them has handed the author of
// the text the prompt. See internal/untrusted.
func celUntrustedFunctions() cel.EnvOption {
	text := func(val ref.Val, max int) ref.Val {
		s, ok := val.Value().(string)
		if !ok {
			return types.NewErr("untrustedText() requires a string, got %s", val.Type().TypeName())
		}
		return types.String(untrusted.Line(s, max))
	}
	markdown := func(val ref.Val, max int) ref.Val {
		s, ok := val.Value().(string)
		if !ok {
			return types.NewErr("untrustedMarkdown() requires a string, got %s", val.Type().TypeName())
		}
		return types.String(untrusted.Markdown(s, max))
	}
	jsonOf := func(val ref.Val, max int) ref.Val {
		native, err := celValueToJSON(val)
		if err != nil {
			return types.NewErr("untrustedJson() failed to convert value: %v", err)
		}
		out, err := untrusted.JSON(native, max)
		if err != nil {
			return types.NewErr("untrustedJson() failed to render value: %v", err)
		}
		return types.String(out)
	}
	page := func(val ref.Val, max int) ref.Val {
		s, ok := val.Value().(string)
		if !ok {
			return types.NewErr("untrustedPage() requires a string, got %s", val.Type().TypeName())
		}
		return types.String(untrusted.Page(s, max))
	}
	leaks := func(doc, quotes, base ref.Val) ref.Val {
		d, ok := doc.Value().(string)
		if !ok {
			return types.NewErr("untrustedLeaks() requires a string document, got %s", doc.Type().TypeName())
		}
		b, ok := base.Value().(string)
		if !ok {
			return types.NewErr("untrustedLeaks() requires a string base, got %s", base.Type().TypeName())
		}
		native, err := celValueToJSON(quotes)
		if err != nil {
			return types.NewErr("untrustedLeaks() failed to convert the quotes: %v", err)
		}
		list, ok := native.([]any)
		if !ok {
			return types.NewErr("untrustedLeaks() requires a list of quotes, got %s", quotes.Type().TypeName())
		}
		// Walk structured telemetry too: a new field must not silently bypass
		// the guard just because the workflow did not enumerate its name.
		var qs []string
		var collect func(any)
		collect = func(v any) {
			switch v := v.(type) {
			case string:
				qs = append(qs, v)
			case []any:
				for _, item := range v {
					collect(item)
				}
			case map[string]any:
				for key, value := range v {
					qs = append(qs, key)
					collect(value)
				}
			}
		}
		collect(list)
		found := untrusted.Leaks(d, b, qs)
		if found == nil {
			found = []string{}
		}
		return types.DefaultTypeAdapter.NativeToValue(found)
	}
	limit := func(val ref.Val) (int, ref.Val) {
		n, ok := val.Value().(int64)
		if !ok || n < 1 || n > 100_000 {
			return 0, types.NewErr("the length limit must be an int between 1 and 100000")
		}
		return int(n), nil
	}

	return cel.Lib(untrustedLib{funcs: []cel.EnvOption{
		cel.Function("untrustedText",
			cel.Overload("untrusted_text_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val { return text(v, 0) })),
			cel.Overload("untrusted_text_string_int", []*cel.Type{cel.StringType, cel.IntType}, cel.StringType,
				cel.BinaryBinding(func(v, n ref.Val) ref.Val {
					max, bad := limit(n)
					if bad != nil {
						return bad
					}
					return text(v, max)
				})),
		),
		cel.Function("untrustedJson",
			cel.Overload("untrusted_json_dyn", []*cel.Type{cel.DynType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val { return jsonOf(v, 0) })),
			cel.Overload("untrusted_json_dyn_int", []*cel.Type{cel.DynType, cel.IntType}, cel.StringType,
				cel.BinaryBinding(func(v, n ref.Val) ref.Val {
					max, bad := limit(n)
					if bad != nil {
						return bad
					}
					return jsonOf(v, max)
				})),
		),
		cel.Function("untrustedMarkdown",
			cel.Overload("untrusted_markdown_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val { return markdown(v, 0) })),
			cel.Overload("untrusted_markdown_string_int", []*cel.Type{cel.StringType, cel.IntType}, cel.StringType,
				cel.BinaryBinding(func(v, n ref.Val) ref.Val {
					max, bad := limit(n)
					if bad != nil {
						return bad
					}
					return markdown(v, max)
				})),
		),
		cel.Function("untrustedPage",
			cel.Overload("untrusted_page_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val { return page(v, 0) })),
			cel.Overload("untrusted_page_string_int", []*cel.Type{cel.StringType, cel.IntType}, cel.StringType,
				cel.BinaryBinding(func(v, n ref.Val) ref.Val {
					max, bad := limit(n)
					if bad != nil {
						return bad
					}
					return page(v, max)
				})),
		),
		cel.Function("untrustedLeaks",
			cel.Overload("untrusted_leaks_string_list", []*cel.Type{cel.StringType, cel.ListType(cel.DynType)}, cel.ListType(cel.StringType),
				cel.BinaryBinding(func(doc, quotes ref.Val) ref.Val { return leaks(doc, quotes, types.String("")) })),
			cel.Overload("untrusted_leaks_string_list_string", []*cel.Type{cel.StringType, cel.ListType(cel.DynType), cel.StringType}, cel.ListType(cel.StringType),
				cel.FunctionBinding(func(args ...ref.Val) ref.Val { return leaks(args[0], args[1], args[2]) })),
		),
	}})
}

// untrustedLib bundles the functions as one cel.EnvOption.
type untrustedLib struct{ funcs []cel.EnvOption }

func (l untrustedLib) LibraryName() string { return "reliant.untrusted" }

func (l untrustedLib) CompileOptions() []cel.EnvOption { return l.funcs }

func (untrustedLib) ProgramOptions() []cel.ProgramOption { return nil }
