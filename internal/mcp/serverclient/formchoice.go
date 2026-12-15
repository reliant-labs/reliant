package serverclient

// Choice is one value of a single required string-enum form property (every
// Google approval); ParseFormChoice extracts them, labels from enumNames or oneOf[].title.
type Choice struct{ Value, Label string }

// ParseFormChoice reads an elicitation form's requestedSchema that asks for
// exactly one choice: an object with a single property, listed in required, of
// type string, whose values are an enum (labelled by the parallel enumNames,
// else by the values themselves) or a oneOf of {const, title}. It returns the
// property's key, its title (the question; else its description), and the
// choices in the server's order. ok is false for any other form: Reliant
// cannot show it.
func ParseFormChoice(schema map[string]any) (key, title string, choices []Choice, ok bool) {
	if t, has := schema["type"]; has && t != "object" {
		return "", "", nil, false
	}
	props, _ := schema["properties"].(map[string]any)
	if len(props) != 1 {
		return "", "", nil, false
	}
	var prop map[string]any
	for k, v := range props {
		key = k
		prop, _ = v.(map[string]any)
	}
	if prop == nil || !requires(schema, key) {
		return "", "", nil, false
	}
	if t, has := prop["type"]; has && t != "string" {
		return "", "", nil, false
	}
	if raw, has := prop["enum"]; has {
		choices, ok = enumChoices(raw, prop["enumNames"])
	} else if raw, has := prop["oneOf"]; has {
		choices, ok = oneOfChoices(raw)
	}
	if !ok || len(choices) == 0 || !distinct(choices) {
		return "", "", nil, false
	}
	title, _ = prop["title"].(string)
	if title == "" {
		title, _ = prop["description"].(string)
	}
	return key, title, choices, true
}

func requires(schema map[string]any, key string) bool {
	req, _ := schema["required"].([]any)
	for _, r := range req {
		if r == key {
			return true
		}
	}
	// A schema decoded into typed strings rather than []any.
	if reqs, ok := schema["required"].([]string); ok {
		for _, r := range reqs {
			if r == key {
				return true
			}
		}
	}
	return false
}

func enumChoices(rawValues, rawNames any) ([]Choice, bool) {
	values, ok := stringList(rawValues, false)
	if !ok {
		return nil, false
	}
	var names []string
	if rawNames != nil {
		if names, ok = stringList(rawNames, true); !ok || len(names) != len(values) {
			// Labels that do not pair one-to-one would mislabel a choice.
			return nil, false
		}
	}
	out := make([]Choice, len(values))
	for i, v := range values {
		label := v
		if names != nil && names[i] != "" {
			label = names[i]
		}
		out[i] = Choice{Value: v, Label: label}
	}
	return out, true
}

func oneOfChoices(raw any) ([]Choice, bool) {
	items, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]Choice, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok := m["const"].(string)
		if !ok {
			return nil, false
		}
		label, _ := m["title"].(string)
		if label == "" {
			label = v
		}
		out = append(out, Choice{Value: v, Label: label})
	}
	return out, true
}

// stringList reads a JSON array of strings, refusing empty ones unless
// allowEmpty.
func stringList(raw any, allowEmpty bool) ([]string, bool) {
	switch t := raw.(type) {
	case []string:
		for _, s := range t {
			if s == "" && !allowEmpty {
				return nil, false
			}
		}
		return t, true
	case []any:
		out := make([]string, len(t))
		for i, v := range t {
			s, ok := v.(string)
			if !ok || (s == "" && !allowEmpty) {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	}
	return nil, false
}

func distinct(choices []Choice) bool {
	seen := make(map[string]bool, len(choices))
	for _, c := range choices {
		if seen[c.Value] {
			return false
		}
		seen[c.Value] = true
	}
	return true
}
