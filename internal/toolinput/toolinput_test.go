// Copyright (c) 2025 Reliant Labs
package toolinput

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func googleOptions() []Option {
	return OptionsFromChoices(
		[]string{"ALLOW_ONCE", "ALLOW_TOOL_ALWAYS", "DENY_ONCE"},
		[]string{"Allow once", "Always allow this tool", "Don't allow"},
	)
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	cases := map[string]*InputRequired{
		"vendor with options": {
			Source:       SourceVendor,
			Integration:  "google_drive",
			Tool:         "google_drive__create_file",
			Key:          "approval_choice",
			Title:        "Google Drive: Allow creating a file?",
			BodyMarkdown: "Create **report.txt** in My Drive",
			Options: []Option{
				{Value: "ALLOW_ONCE", Label: "Allow once", Description: "Just this call"},
				{Value: "DENY_ONCE", Label: "Don't allow", Denies: true},
			},
			RequestState: "opaque-vendor-state",
		},
		"reliant confirm": {
			Source:       SourceReliant,
			Integration:  "attio",
			Tool:         "attio__create_record",
			Key:          "confirm",
			Title:        "Attio: Create record",
			BodyMarkdown: "```json\n{\"name\":\"Acme\"}\n```",
			Options:      []Option{{Value: "ALLOW_ONCE", Label: "Allow once"}, {Value: "DENY_ONCE", Label: "Don't allow", Denies: true}},
			RequestState: ArgsHash("attio__create_record", map[string]any{"name": "Acme"}),
		},
		"no options": {Source: SourceVendor, Key: "approval_choice"},
		"reliant confirm with full arguments": {
			Source: SourceReliant, Integration: "ads", Tool: "ads__create_campaign", Key: "confirm",
			BodyMarkdown: "```json\n{\"name\": … (truncated)\n```", RequestState: "h",
			Arguments: "{\n  \"name\": \"Launch\"\n}",
		},
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			enc := Encode(want)
			got, ok := Decode(enc)
			if !ok {
				t.Fatalf("Decode(Encode) = !ok")
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("direct round trip:\n got %#v\nwant %#v", got, want)
			}

			// The metadata is persisted as JSON on the tool response.
			b, err := json.Marshal(enc)
			if err != nil {
				t.Fatal(err)
			}
			var back map[string]any
			if err := json.Unmarshal(b, &back); err != nil {
				t.Fatal(err)
			}
			got, ok = Decode(back)
			if !ok {
				t.Fatalf("Decode(JSON) = !ok; json %s", b)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("JSON round trip:\n got %#v\nwant %#v", got, want)
			}
		})
	}
}

func TestEncodeNil(t *testing.T) {
	if Encode(nil) != nil {
		t.Fatal("Encode(nil) != nil")
	}
}

func TestDecodeRejects(t *testing.T) {
	cases := map[string]map[string]any{
		"nil metadata":    nil,
		"no key":          {"other": 1},
		"not a map":       {MetadataKey: "x"},
		"unknown source":  {MetadataKey: map[string]any{"source": "who", "key": "k"}},
		"missing key":     {MetadataKey: map[string]any{"source": "vendor"}},
		"bad options":     {MetadataKey: map[string]any{"source": "vendor", "key": "k", "options": "ALLOW"}},
		"bad option item": {MetadataKey: map[string]any{"source": "vendor", "key": "k", "options": []any{"ALLOW"}}},
	}
	for name, md := range cases {
		t.Run(name, func(t *testing.T) {
			if ir, ok := Decode(md); ok {
				t.Fatalf("Decode = %#v, true; want false", ir)
			}
		})
	}
}

func TestResumes(t *testing.T) {
	r := &Resume{Source: SourceVendor, RequestState: "s", Key: "approval_choice", Decision: Decision{Action: ActionAccept, Value: "ALLOW_ONCE"}, Round: 1}
	ctx := WithResumes(context.Background(), map[string]*Resume{"call-1": r, "call-nil": nil})

	if got, ok := ResumeFor(ctx, "call-1"); !ok || got != r {
		t.Fatalf("ResumeFor(call-1) = %v, %v", got, ok)
	}
	for _, id := range []string{"call-2", "call-nil", ""} {
		if got, ok := ResumeFor(ctx, id); ok {
			t.Fatalf("ResumeFor(%q) = %v, true; want false", id, got)
		}
	}
	if got, ok := ResumeFor(context.Background(), "call-1"); ok {
		t.Fatalf("ResumeFor on a bare ctx = %v, true", got)
	}
}

func TestArgsHash(t *testing.T) {
	// The same arguments in different insertion orders, nested too.
	a := map[string]any{}
	a["title"] = "doc"
	a["parent"] = map[string]any{"z": 1, "a": []any{"x", map[string]any{"q": true, "b": nil}}}
	a["count"] = 3
	b := map[string]any{}
	b["count"] = 3.0 // JSON numbers decode as float64; the hash must not care
	b["parent"] = map[string]any{"a": []any{"x", map[string]any{"b": nil, "q": true}}, "z": 1}
	b["title"] = "doc"

	// A decoded copy of the same call, as the replay sees it.
	var c map[string]any
	if err := json.Unmarshal([]byte(`{"parent":{"z":1,"a":["x",{"q":true,"b":null}]},"count":3,"title":"doc"}`), &c); err != nil {
		t.Fatal(err)
	}

	h := ArgsHash("drive__create", a)
	if len(h) != 64 {
		t.Fatalf("ArgsHash length = %d, want 64 hex chars", len(h))
	}
	for i := 0; i < 20; i++ { // map iteration order is randomised per run
		if got := ArgsHash("drive__create", a); got != h {
			t.Fatalf("ArgsHash unstable: %s vs %s", got, h)
		}
	}
	if got := ArgsHash("drive__create", b); got != h {
		t.Fatalf("key order changed the hash: %s vs %s", got, h)
	}
	if got := ArgsHash("drive__create", c); got != h {
		t.Fatalf("decoded JSON changed the hash: %s vs %s", got, h)
	}

	differs := map[string]struct {
		tool string
		args map[string]any
	}{
		"other tool":  {"drive__delete", a},
		"other value": {"drive__create", map[string]any{"title": "doc2", "parent": a["parent"], "count": 3}},
		"missing arg": {"drive__create", map[string]any{"title": "doc", "parent": a["parent"]}},
	}
	for name, d := range differs {
		if ArgsHash(d.tool, d.args) == h {
			t.Errorf("%s: hash collided", name)
		}
	}

	if ArgsHash("t", nil) != ArgsHash("t", map[string]any{}) {
		t.Error("nil args should hash like empty args")
	}
	// A paused call's hash is in workflow state across deploys, so the
	// canonical form is pinned: sha256 of `["t",{"a":1,"html":"<a&b>"}]\n`.
	const golden = "7663fdf867e423242e1ff0521b3cbc07f9460a34b8d05bc7cfa5276bce8a37cd"
	if got := ArgsHash("t", map[string]any{"html": "<a&b>", "a": 1}); got != golden {
		t.Errorf("canonical form changed: ArgsHash = %s, want %s", got, golden)
	}
}

func TestOptionsFromChoices(t *testing.T) {
	got := OptionsFromChoices(
		[]string{"ALLOW_ONCE", "ALLOW_AUDIENCE_ALWAYS", "DENY_ONCE", "DENY_ALWAYS"},
		[]string{"Allow once", "", "Don't allow"},
	)
	want := []Option{
		{Value: "ALLOW_ONCE", Label: "Allow once"},
		{Value: "ALLOW_AUDIENCE_ALWAYS", Label: "ALLOW_AUDIENCE_ALWAYS"},
		{Value: "DENY_ONCE", Label: "Don't allow", Denies: true},
		{Value: "DENY_ALWAYS", Label: "DENY_ALWAYS", Denies: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
	if got := OptionsFromChoices(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("OptionsFromChoices(nil) = %#v, want empty", got)
	}
}

func TestDecisionFor(t *testing.T) {
	g := googleOptions()
	allDeny := []Option{{Value: "DENY_ONCE", Denies: true}}
	cases := []struct {
		name        string
		opts        []Option
		approved    bool
		actionTaken string
		timedOut    bool
		want        Decision
	}{
		{"approve with an allow value", g, true, "ALLOW_TOOL_ALWAYS", false, Decision{ActionAccept, "ALLOW_TOOL_ALWAYS"}},
		{"approve with the first allow value", g, true, "ALLOW_ONCE", false, Decision{ActionAccept, "ALLOW_ONCE"}},
		{"deny with a deny value", g, false, "DENY_ONCE", false, Decision{ActionAccept, "DENY_ONCE"}},
		{"deny with no value", g, false, "", false, Decision{Action: ActionDecline}},
		{"approve with no value (old client)", g, true, "", false, Decision{ActionAccept, "ALLOW_ONCE"}},
		{"timeout", g, false, "", true, Decision{Action: ActionCancel}},
		{"timeout wins over a value", g, true, "ALLOW_ONCE", true, Decision{Action: ActionCancel}},

		// Mismatches the handlers refuse; they must never grant more than ALLOW_ONCE.
		{"approve with a deny value", g, true, "DENY_ONCE", false, Decision{ActionAccept, "ALLOW_ONCE"}},
		{"approve with an unknown value", g, true, "ALLOW_EVERYTHING", false, Decision{ActionAccept, "ALLOW_ONCE"}},
		{"deny with an allow value", g, false, "ALLOW_TOOL_ALWAYS", false, Decision{Action: ActionDecline}},
		{"deny with an unknown value", g, false, "NOPE", false, Decision{Action: ActionDecline}},

		// First non-denying option, not the first option.
		{"approve, no value, deny listed first", []Option{{Value: "DENY_ONCE", Denies: true}, {Value: "ALLOW_ONCE"}}, true, "", false, Decision{ActionAccept, "ALLOW_ONCE"}},
		{"approve, no value, every option denies", allDeny, true, "", false, Decision{Action: ActionDecline}},

		{"no options, approve", nil, true, "", false, Decision{Action: ActionAccept}},
		{"no options, approve with a value", nil, true, "Deploy Now", false, Decision{ActionAccept, "Deploy Now"}},
		{"no options, deny", nil, false, "", false, Decision{Action: ActionDecline}},
		{"no options, timeout", nil, true, "", true, Decision{Action: ActionCancel}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecisionFor(tc.opts, tc.approved, tc.actionTaken, tc.timedOut); got != tc.want {
				t.Fatalf("DecisionFor = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestApprovalMetadata(t *testing.T) {
	ir := &InputRequired{
		Source:       SourceVendor,
		Key:          "approval_choice",
		BodyMarkdown: "Share **doc** with bob@example.com",
		Options: []Option{
			{Value: "ALLOW_ONCE", Label: "Allow once", Description: "d"},
			{Value: "DENY_ONCE", Label: "Don't allow", Denies: true},
		},
		RequestState: "secret-state",
	}
	b, err := json.Marshal(ApprovalMetadata(ir))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"body_markdown":"Share **doc** with bob@example.com","options":[` +
		`{"denies":false,"description":"d","label":"Allow once","value":"ALLOW_ONCE"},` +
		`{"denies":true,"description":"","label":"Don't allow","value":"DENY_ONCE"}]}`
	if string(b) != want {
		t.Fatalf("ApprovalMetadata JSON:\n got %s\nwant %s", b, want)
	}

	// The full arguments ride along only when the card carries them.
	b, err = json.Marshal(ApprovalMetadata(&InputRequired{Source: SourceReliant, Key: "confirm", BodyMarkdown: "cut", Arguments: `{"a":1}`}))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"arguments":"{\"a\":1}","body_markdown":"cut","options":[]}` {
		t.Errorf("with arguments: ApprovalMetadata JSON = %s", b)
	}

	for name, in := range map[string]*InputRequired{"nil": nil, "no options": {Source: SourceReliant, Key: "confirm"}} {
		b, err := json.Marshal(ApprovalMetadata(in))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != `{"body_markdown":"","options":[]}` {
			t.Errorf("%s: ApprovalMetadata JSON = %s", name, b)
		}
	}
}
