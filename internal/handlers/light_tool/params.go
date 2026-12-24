package light_tool

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// The kinds of argument a light tool takes; "" is a string.
const (
	kindString  = "string"
	kindInteger = "integer"
	kindBoolean = "boolean"
)

// defaultMaxArg bounds a string argument that declares no bound of its own.
const defaultMaxArg = 500

// param is one argument. The schema a model is offered and the check its
// arguments get are both read from it, so they cannot disagree.
type param struct {
	name     string
	kind     string
	desc     string
	required bool
	enum     []string
	max      int // characters
}

func (p param) typ() string {
	if p.kind == "" {
		return kindString
	}
	return p.kind
}

func (p param) limit() int {
	if p.max > 0 {
		return p.max
	}
	return defaultMaxArg
}

// schemaJSON is params as the JSON Schema of the tool's arguments.
func schemaJSON(params []param) string {
	props := make(map[string]any, len(params))
	required := []string{}
	for _, p := range params {
		prop := map[string]any{"type": p.typ(), "description": p.desc}
		if len(p.enum) > 0 {
			prop["enum"] = p.enum
		}
		props[p.name] = prop
		if p.required {
			required = append(required, p.name)
		}
	}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	out, err := json.Marshal(schema)
	if err != nil {
		// Strings and booleans only: it cannot fail.
		return `{"type":"object"}`
	}
	return string(out)
}

// arguments are a call's checked arguments.
type arguments map[string]any

func (a arguments) str(name string) string {
	s, _ := a[name].(string)
	return s
}

func (a arguments) integer(name string) int {
	f, _ := a[name].(float64)
	return int(f)
}

func (a arguments) boolean(name string) bool {
	b, _ := a[name].(bool)
	return b
}

// parseArguments reads what a model wrote against params. The error is for
// the model: it names what to fix. A null or blank optional argument is one
// left out, and a number written as a string is read as the number, which
// small models do often.
func parseArguments(raw string, params []param) (arguments, error) {
	in := map[string]any{}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &in); err != nil {
			return nil, fmt.Errorf("the arguments must be one JSON object")
		}
	}
	out := arguments{}
	for name, value := range in {
		i := slices.IndexFunc(params, func(p param) bool { return p.name == name })
		if i < 0 {
			return nil, fmt.Errorf("there is no argument %q; the arguments are: %s", clip(name, 40), paramNames(params))
		}
		checked, err := params[i].check(value)
		if err != nil {
			return nil, err
		}
		if checked != nil {
			out[name] = checked
		}
	}
	for _, p := range params {
		if _, set := out[p.name]; p.required && !set {
			return nil, fmt.Errorf("%s is required: %s", p.name, p.desc)
		}
	}
	return out, nil
}

// check is value as p takes it, or nil for one left out.
func (p param) check(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch p.typ() {
	case kindInteger:
		if s, ok := value.(string); ok {
			var n json.Number
			if json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(s), "#")), &n) == nil {
				if f, err := n.Float64(); err == nil {
					value = f
				}
			}
		}
		f, ok := value.(float64)
		if !ok || f != math.Trunc(f) || f < 1 || f > math.MaxInt32 {
			return nil, fmt.Errorf("%s must be a whole number", p.name)
		}
		return f, nil
	case kindBoolean:
		b, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("%s must be true or false", p.name)
		}
		return b, nil
	default:
		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be text", p.name)
		}
		s = strings.TrimSpace(s)
		switch {
		case s == "":
			return nil, nil
		case utf8.RuneCountInString(s) > p.limit():
			return nil, fmt.Errorf("%s is too long: at most %d characters", p.name, p.limit())
		case len(p.enum) > 0 && !slices.Contains(p.enum, s):
			return nil, fmt.Errorf("%s must be one of: %s", p.name, strings.Join(p.enum, ", "))
		}
		return s, nil
	}
}

func paramNames(params []param) string {
	if len(params) == 0 {
		return "none"
	}
	names := make([]string, len(params))
	for i, p := range params {
		names[i] = p.name
	}
	return strings.Join(names, ", ")
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
