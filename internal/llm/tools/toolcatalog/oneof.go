// Copyright (c) 2025 Reliant Labs
package toolcatalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// OneOfKey is the one key of a tools_config.tools value that constrains a
// parameter instead of fixing it:
//
//	tools_config:
//	  tools:
//	    github__repo_get_content:
//	      owner: reliant-labs
//	      repo: {one_of: [forge, reliant]}
//
// The model sets a constrained parameter, to one of the listed values; any
// other value, or none, is refused before the call runs (tools.ApplyBindings).
// Here, in the dependency-free catalog package, so the workflow validator and
// the tool layer read the one shape alike.
const OneOfKey = "one_of"

// MaxOneOfValues bounds a one_of list: the model is shown it as an enum.
const MaxOneOfValues = 100

// OneOfFromValue reads a tools_config.tools value as a constraint: an object
// whose ONLY key is `one_of`, holding a list. ok is false for any other value,
// which is a literal binding as before (an object with another key beside
// one_of is a literal too). The list is returned as written: ValidateOneOf
// judges it, and an empty one admits nothing.
func OneOfFromValue(v any) (values []any, ok bool) {
	m, isMap := v.(map[string]any)
	if !isMap || len(m) != 1 {
		return nil, false
	}
	list, isList := m[OneOfKey].([]any)
	if !isList {
		return nil, false
	}
	if list == nil {
		list = []any{}
	}
	return list, true
}

// ValidateOneOf reports what is wrong with a one_of list: it must hold 1 to
// MaxOneOfValues distinct scalars (strings, numbers or booleans).
func ValidateOneOf(values []any) error {
	if len(values) == 0 {
		return errors.New("one_of lists no value, so every call would be refused: list at least one")
	}
	if len(values) > MaxOneOfValues {
		return fmt.Errorf("one_of lists %d values; at most %d", len(values), MaxOneOfValues)
	}
	for i, v := range values {
		switch v.(type) {
		case string, float64, bool, int, int64:
		default:
			return fmt.Errorf("one_of item %d is %s; each must be a string, a number or a boolean", i+1, kind(v))
		}
		for _, earlier := range values[:i] {
			if sameScalar(earlier, v) {
				return fmt.Errorf("one_of lists %v twice", v)
			}
		}
	}
	return nil
}

func kind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "an object"
	case []any:
		return "a list"
	}
	return fmt.Sprintf("a %T", v)
}

// sameScalar compares two values through JSON, so 3 and 3.0 are one value.
func sameScalar(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	var da, db any
	return json.Unmarshal(ja, &da) == nil && json.Unmarshal(jb, &db) == nil && reflect.DeepEqual(da, db)
}
