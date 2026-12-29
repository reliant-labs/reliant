package conventions

import (
	"fmt"
	"strings"
)

// OTTL compiles Rules into OpenTelemetry Transformation Language statements
// for a transform processor's span context, one per rule, in order:
//
//	set(attributes["gen_ai.request.model"], attributes["llm.model_name"]) where attributes["gen_ai.request.model"] == nil and attributes["llm.model_name"] != nil and attributes["forge.ai.convention"] == "openinference"
//
// Attribute-to-attribute set preserves OTLP types, including int64 token
// counts and double costs; do not wrap copies in String or parse integers
// through floating point. A JSONNumber source compiles to ParseJSON and Int
// or Double, guarded by IsDouble:
//
//	set(attributes["gen_ai.usage.input_tokens"], Int(ParseJSON(attributes["langfuse.observation.usage_details"])["input"])) where attributes["gen_ai.usage.input_tokens"] == nil and attributes["langfuse.observation.usage_details"] != nil and attributes["forge.ai.convention"] == "langfuse" and IsDouble(ParseJSON(attributes["langfuse.observation.usage_details"])["input"])
//
// Its statement fails on a span whose attribute is not a JSON object
// (ParseJSON errors), which error_mode ignore skips; that is the rule not
// applying. TypedVectors supplies typed collector test inputs.
// Run them with error_mode ignore: a statement that cannot apply to one span
// must never drop the span. The result has no single quote or backslash, so
// it embeds in KCL or YAML single-quoted strings as is.
func OTTL() []string {
	rules := Rules()
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		if r.JSON == nil || len(r.JSON.Add) == 0 {
			out = append(out, statement(r))
			continue
		}
		// ParseJSON indexing errors on a missing key, so emit each optional
		// detail combination rather than evaluating absent members.
		for mask := 0; mask < 1<<len(r.JSON.Add); mask++ {
			j := *r.JSON
			j.Add = nil
			var selects []string
			for i, key := range r.JSON.Add {
				present := "ContainsValue(Keys(ParseJSON(" + attr(j.Attr) + ")), " + lit(key) + ")"
				if mask&(1<<i) != 0 {
					j.Add = append(j.Add, key)
					selects = append(selects, present)
				} else {
					selects = append(selects, "not "+present)
				}
			}
			rr := r
			rr.JSON = &j
			out = append(out, statement(rr, selects...))
		}
	}
	return out
}

// statement compiles one rule. selects are the conditions that pick one
// combination of a JSON rule's optional details; they parse the source, so
// they go with the other parsing conditions, after the cheap ones.
func statement(r Rule, selects ...string) string {
	var value, member string
	conds := []string{attr(r.Set) + " == nil"}
	switch {
	case r.Value != "":
		value = lit(r.Value)
	case r.JSON != nil:
		member = "ParseJSON(" + attr(r.JSON.Attr) + ")[" + lit(r.JSON.Key) + "]"
		sum := member
		for _, key := range r.JSON.Add {
			detail := "ParseJSON(" + attr(r.JSON.Attr) + ")[" + lit(key) + "]"
			sum += " + " + detail
		}
		value = "Int(" + sum + ")"
		if r.JSON.As == NumberDouble {
			value = "Double(" + sum + ")"
		}
		conds = append(conds, attr(r.JSON.Attr)+" != nil")
	case r.Copy == TraceID:
		value = "trace_id.string"
	default:
		value = attr(r.Copy)
		conds = append(conds, attr(r.Copy)+" != nil")
	}
	for _, c := range r.When {
		if c.Equals == "" {
			conds = append(conds, attr(c.Key)+" != nil")
		} else {
			conds = append(conds, attr(c.Key)+" == "+lit(c.Equals))
		}
	}
	if member != "" {
		// Last, so the cheap conditions short-circuit before the parse:
		// OTTL evaluates "and" left to right, and ParseJSON errors on a
		// span without the source, which error_mode ignore logs. A JSON
		// number is a double after ParseJSON, so IsDouble is false for a
		// missing member (set would add an empty value), a string, a null
		// or anything else that is not a number.
		conds = append(conds, selects...)
		conds = append(conds, "IsDouble("+member+")")
		for _, key := range r.JSON.Add {
			object := "ParseJSON(" + attr(r.JSON.Attr) + ")"
			detail := object + "[" + lit(key) + "]"
			// ContainsValue distinguishes a missing key from an explicit null.
			conds = append(conds, "(not ContainsValue(Keys("+object+"), "+lit(key)+") or IsDouble("+detail+"))")
		}
		if len(r.JSON.OnlyKeys) != 0 {
			keys := "Keys(ParseJSON(" + attr(r.JSON.Attr) + "))"
			joined := "Concat(" + keys + ", \",\")"
			choices := strings.Join(r.JSON.OnlyKeys, "|")
			conds = append(conds, "IsMatch("+joined+", "+lit("^("+choices+")(,("+choices+"))*$")+")")
			// A key containing a comma must not masquerade as two known keys.
			conds = append(conds, "Len("+keys+") == Len(Split("+joined+", \",\"))")
		}
	}
	return fmt.Sprintf("set(%s, %s) where %s", attr(r.Set), value, strings.Join(conds, " and "))
}

func attr(key string) string { return "attributes[" + lit(key) + "]" }

// lit is an OTTL string literal. The table holds attribute names and enum
// values only; validate (conventions_test.go) refuses anything that would
// need escaping.
func lit(s string) string { return `"` + s + `"` }
