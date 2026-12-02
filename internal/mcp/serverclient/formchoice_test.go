package serverclient

import (
	"encoding/json"
	"reflect"
	"testing"
)

// googleCreateEventSchema is the requestedSchema of Google's documented
// create_event approval (developers.google.com/workspace/guides/mcp-elicitation),
// verbatim, decoded as the SDK decodes it.
const googleCreateEventSchema = `{
  "type": "object",
  "required": ["approval_choice"],
  "properties": {
    "approval_choice": {
      "type": "string",
      "title": "Allow Cymbal Agent to use create_event for these recipients?",
      "enum": ["ALLOW_ONCE", "ALLOW_AUDIENCE_ALWAYS", "ALLOW_TOOL_ALWAYS", "DENY_ONCE"],
      "enumNames": ["Allow once", "Always allow for these recipients", "Always allow this tool", "Don't allow"]
    }
  }
}`

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestParseFormChoiceGoogleApproval(t *testing.T) {
	key, title, choices, ok := ParseFormChoice(decode(t, googleCreateEventSchema))
	if !ok {
		t.Fatal("Google's approval schema did not parse")
	}
	if key != "approval_choice" || title != "Allow Cymbal Agent to use create_event for these recipients?" {
		t.Errorf("key, title = %q, %q", key, title)
	}
	want := []Choice{
		{"ALLOW_ONCE", "Allow once"},
		{"ALLOW_AUDIENCE_ALWAYS", "Always allow for these recipients"},
		{"ALLOW_TOOL_ALWAYS", "Always allow this tool"},
		{"DENY_ONCE", "Don't allow"},
	}
	if !reflect.DeepEqual(choices, want) {
		t.Errorf("choices = %v, want %v", choices, want)
	}
}

func TestParseFormChoice(t *testing.T) {
	cases := []struct {
		name    string
		schema  string
		ok      bool
		title   string
		choices []Choice
	}{
		{name: "destructive: allow once and deny only", ok: true, title: "Delete?",
			schema:  `{"type":"object","required":["approval_choice"],"properties":{"approval_choice":{"type":"string","title":"Delete?","enum":["ALLOW_ONCE","DENY_ONCE"],"enumNames":["Allow once","Don't allow"]}}}`,
			choices: []Choice{{"ALLOW_ONCE", "Allow once"}, {"DENY_ONCE", "Don't allow"}}},
		{name: "oneOf with titles", ok: true, title: "Pick",
			schema:  `{"type":"object","required":["c"],"properties":{"c":{"type":"string","title":"Pick","oneOf":[{"const":"A","title":"Alpha"},{"const":"B"}]}}}`,
			choices: []Choice{{"A", "Alpha"}, {"B", "B"}}},
		{name: "enum without enumNames labels by value", ok: true, title: "Why?",
			schema:  `{"type":"object","required":["c"],"properties":{"c":{"type":"string","description":"Why?","enum":["X","Y"]}}}`,
			choices: []Choice{{"X", "X"}, {"Y", "Y"}}},
		{name: "enumNames of another length", schema: `{"type":"object","required":["c"],"properties":{"c":{"type":"string","enum":["X","Y"],"enumNames":["x"]}}}`},
		{name: "two properties", schema: `{"type":"object","required":["a","b"],"properties":{"a":{"type":"string","enum":["X"]},"b":{"type":"string","enum":["Y"]}}}`},
		{name: "not required", schema: `{"type":"object","properties":{"c":{"type":"string","enum":["X"]}}}`},
		{name: "not a string", schema: `{"type":"object","required":["c"],"properties":{"c":{"type":"number","enum":[1,2]}}}`},
		{name: "free text", schema: `{"type":"object","required":["c"],"properties":{"c":{"type":"string"}}}`},
		{name: "empty enum", schema: `{"type":"object","required":["c"],"properties":{"c":{"type":"string","enum":[]}}}`},
		{name: "duplicate values", schema: `{"type":"object","required":["c"],"properties":{"c":{"type":"string","enum":["X","X"]}}}`},
		{name: "empty value", schema: `{"type":"object","required":["c"],"properties":{"c":{"type":"string","enum":["X",""]}}}`},
		{name: "not an object", schema: `{"type":"array","required":["c"],"properties":{"c":{"type":"string","enum":["X"]}}}`},
		{name: "no properties", schema: `{"type":"object"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, title, choices, ok := ParseFormChoice(decode(t, tc.schema))
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !ok {
				return
			}
			if title != tc.title || !reflect.DeepEqual(choices, tc.choices) {
				t.Errorf("title, choices = %q, %v; want %q, %v", title, choices, tc.title, tc.choices)
			}
		})
	}
	if _, _, _, ok := ParseFormChoice(nil); ok {
		t.Error("nil schema parsed")
	}
}
