package release

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func checkoutChange() ShapeChange {
	return ShapeChange{
		Type: ChangeTypeBool, Default: "control", Description: "Shorter checkout flow",
		Variants: map[string]json.RawMessage{"control": json.RawMessage(`false`), "treatment": json.RawMessage(`true`)},
	}
}

// TestShapeChangesValidate: a declared change has a valid key, a known type,
// 1..32 well-named variants whose values all have that type, and a default
// that is one of them.
func TestShapeChangesValidate(t *testing.T) {
	ok := map[string]ShapeChange{
		"new-checkout": checkoutChange(),
		"hero.copy":    {Type: ChangeTypeString, Default: "a", Variants: map[string]json.RawMessage{"a": json.RawMessage(`"Ship it"`)}},
		"max_items":    {Type: ChangeTypeNumber, Default: "low", Variants: map[string]json.RawMessage{"low": json.RawMessage(`10`), "high": json.RawMessage(`2.5e2`)}},
		"theme":        {Type: ChangeTypeJSON, Default: "v1", Variants: map[string]json.RawMessage{"v1": json.RawMessage(`{"accent": "blue"}`), "v2": json.RawMessage(`[1, "x"]`)}},
	}
	if err := (Shape{Kind: EnvSelfManaged, Changes: ok}).Validate(); err != nil {
		t.Fatalf("valid changes refused: %v", err)
	}

	with := func(edit func(*ShapeChange)) ShapeChange { c := checkoutChange(); edit(&c); return c }
	bad := map[string]struct {
		key string
		c   ShapeChange
	}{
		"key with a capital":        {"New-checkout", checkoutChange()},
		"key with a separator":      {"a|b", checkoutChange()},
		"key starting with a digit": {"1x", checkoutChange()},
		"unknown type":              {"k", with(func(c *ShapeChange) { c.Type = "int" })},
		"no variants":               {"k", with(func(c *ShapeChange) { c.Variants = nil })},
		"default not a variant":     {"k", with(func(c *ShapeChange) { c.Default = "off" })},
		"variant name invalid":      {"k", with(func(c *ShapeChange) { c.Variants["Treatment"] = json.RawMessage(`true`) })},
		"bool given a string":       {"k", with(func(c *ShapeChange) { c.Variants["treatment"] = json.RawMessage(`"true"`) })},
		"null value":                {"k", with(func(c *ShapeChange) { c.Variants["treatment"] = json.RawMessage(`null`) })},
		"malformed value":           {"k", with(func(c *ShapeChange) { c.Variants["treatment"] = json.RawMessage(`{`) })},
		"number overflows":          {"k", ShapeChange{Type: ChangeTypeNumber, Default: "a", Variants: map[string]json.RawMessage{"a": json.RawMessage(`1e999`)}}},
		"number given a string":     {"k", ShapeChange{Type: ChangeTypeNumber, Default: "a", Variants: map[string]json.RawMessage{"a": json.RawMessage(`"1"`)}}},
		"string given a number":     {"k", ShapeChange{Type: ChangeTypeString, Default: "a", Variants: map[string]json.RawMessage{"a": json.RawMessage(`1`)}}},
		"description too long":      {"k", with(func(c *ShapeChange) { c.Description = strings.Repeat("x", MaxChangeDescription+1) })},
		"value too large":           {"k", ShapeChange{Type: ChangeTypeString, Default: "a", Variants: map[string]json.RawMessage{"a": json.RawMessage(`"` + strings.Repeat("x", MaxChangeValueBytes) + `"`)}}},
	}
	for name, tc := range bad {
		err := (Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{tc.key: tc.c}}).Validate()
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}

	many := map[string]ShapeChange{}
	for i := 0; i <= MaxShapeChanges; i++ {
		many["k"+strings.Repeat("x", i%60)+string(rune('a'+i%26))+string(rune('a'+i/26))] = checkoutChange()
	}
	if len(many) <= MaxShapeChanges {
		t.Fatalf("fixture built %d changes, want more than %d", len(many), MaxShapeChanges)
	}
	if err := (Shape{Kind: EnvSelfManaged, Changes: many}).Validate(); !errors.Is(err, ErrInvalid) {
		t.Errorf("%d changes: got %v, want ErrInvalid", len(many), err)
	}
}

// TestShapeChangesCanonical: values are compacted, so two spellings of one
// declaration hash the same, and no changes is the absence of the key.
func TestShapeChangesCanonical(t *testing.T) {
	spaced := Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"theme": {
		Type: ChangeTypeJSON, Default: "v1", Variants: map[string]json.RawMessage{"v1": json.RawMessage("{ \"accent\" : \"blue\" }")},
	}}}
	got := spaced.Canonical().Changes["theme"].Variants["v1"]
	if string(got) != `{"accent":"blue"}` {
		t.Errorf("canonical value = %s, want it compacted", got)
	}
	if string(spaced.Changes["theme"].Variants["v1"]) == string(got) {
		t.Fatal("Canonical modified the shape it was given")
	}
	empty := Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{}}.Canonical()
	raw, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Changes != nil || strings.Contains(string(raw), `"changes"`) {
		t.Errorf("a shape declaring no change carries a changes key: %s", raw)
	}
}

// TestChangesAreAFeature: a reader that predates Shape.Changes is sent the
// shape without them (its strict decoder would refuse the whole shape), a
// reader of the feature gets them whole, and the shape given is unmodified.
func TestChangesAreAFeature(t *testing.T) {
	s := Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"new-checkout": checkoutChange()}}
	if old := (&BundleReader{Features: []string{BundleFeaturePreview}}).LimitShape(s); old.Changes != nil {
		t.Errorf("a reader without the feature was sent the changes: %+v", old.Changes)
	}
	if s.Changes == nil {
		t.Fatal("LimitShape modified the shape it was given")
	}
	if got := (&BundleReader{Features: []string{BundleFeatureChanges}}).LimitShape(s); !reflect.DeepEqual(got.Changes, s.Changes) {
		t.Errorf("a reader of the feature lost changes: %+v", got.Changes)
	}
	if !s.HasOptionalParts() {
		t.Error("a shape declaring changes reports no optional parts")
	}
	if (Shape{Kind: EnvSelfManaged}).HasOptionalParts() {
		t.Error("a shape declaring no change reports optional parts")
	}
}

// TestShapeChangesRoundTripTheBundleDocument: the documented JSON of a
// declared change, through the strict bundle decoder and back.
func TestShapeChangesRoundTripTheBundleDocument(t *testing.T) {
	doc := fullBundleDoc()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	const want = `"changes":{"new-checkout":{"type":"bool","default":"control","variants":{"control":false,"treatment":true},"description":"Shorter checkout flow"}}`
	if !strings.Contains(string(raw), want) {
		t.Errorf("the document does not carry the change as documented; want %s in\n%s", want, raw)
	}
	back, err := DecodeBundleDoc(raw)
	if err != nil {
		t.Fatalf("the document no longer decodes: %v", err)
	}
	if !reflect.DeepEqual(back.Shape.Changes, doc.Shape.Changes) {
		t.Errorf("round trip changed the changes:\n got %+v\nwant %+v", back.Shape.Changes, doc.Shape.Changes)
	}
}

// TestCheckChangePreviewURL: a preview URL is an absolute http(s) URL with a
// host and no user info, holding {variant} and no other brace.
func TestCheckChangePreviewURL(t *testing.T) {
	for _, u := range []string{
		"https://reliantlabs.io/?hero={variant}",
		"http://localhost:3000/checkout/{variant}",
		"https://{variant}.preview.example.com/",
		"https://example.com/{variant}?compare={variant}#top",
		"https://example.com/?a=%7Bliteral%7D&v={variant}",
		"HTTPS://example.com/{variant}",
	} {
		if err := CheckChangePreviewURL(u); err != nil {
			t.Errorf("%q refused: %v", u, err)
		}
	}
	for name, tc := range map[string]struct{ u, want string }{
		"empty":             {"", "is empty"},
		"no placeholder":    {"https://example.com/?hero=bold", "must contain {variant}"},
		"other placeholder": {"https://example.com/{name}?v={variant}", `placeholder "{name}"`},
		"stray open brace":  {"https://example.com/{variant}?x={", `stray "{"`},
		"stray close brace": {"https://example.com/{variant}}", `stray "}"`},
		"javascript scheme": {"javascript:alert('{variant}')", "absolute http or https URL"},
		"data scheme":       {"data:text/html,{variant}", "absolute http or https URL"},
		"relative":          {"/checkout?v={variant}", "absolute http or https URL"},
		"scheme-relative":   {"//example.com/{variant}", "absolute http or https URL"},
		"no host":           {"https:///{variant}", "has no host"},
		"user info":         {"https://admin:hunter2@example.com/{variant}", "user info"},
		"bare user":         {"https://bob@example.com/{variant}", "user info"},
		"not a URL":         {"https://[::1/{variant}", "is not a URL"},
		"control character": {"https://example.com/{variant}\n", "is not a URL"},
		"not UTF-8":         {"https://example.com/{variant}\xff", "UTF-8"},
		"too long":          {"https://example.com/{variant}?" + strings.Repeat("x", MaxChangePreviewURL), "bytes (at most 2048)"},
	} {
		err := CheckChangePreviewURL(tc.u)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %q: got %v, want an error containing %q", name, tc.u, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error repeats the password: %v", name, err)
		}
	}
}

// TestChangePreviewURLFor: every {variant} gets the name, escaped as one URL
// component, the way the console's encodeURIComponent does.
func TestChangePreviewURLFor(t *testing.T) {
	for _, tc := range []struct{ template, variant, want string }{
		{"https://reliantlabs.io/?hero={variant}", "bold", "https://reliantlabs.io/?hero=bold"},
		{"https://x.test/{variant}/{variant}", "v2_b-c", "https://x.test/v2_b-c/v2_b-c"},
		{"https://x.test/{variant}?q={variant}", "a b&c/d+e", "https://x.test/a%20b%26c%2Fd%2Be?q=a%20b%26c%2Fd%2Be"},
	} {
		if got := ChangePreviewURLFor(tc.template, tc.variant); got != tc.want {
			t.Errorf("ChangePreviewURLFor(%q, %q) = %q, want %q", tc.template, tc.variant, got, tc.want)
		}
	}
}

// TestShapeChangePreviewURLValidates: the shape refuses what the checker
// refuses, and a change without a preview URL is valid as it always was.
func TestShapeChangePreviewURLValidates(t *testing.T) {
	c := checkoutChange()
	c.PreviewURL = "https://example.com/checkout?v={variant}"
	if err := (Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"new-checkout": c}}).Validate(); err != nil {
		t.Fatalf("a valid preview URL refused: %v", err)
	}
	c.PreviewURL = "https://example.com/checkout"
	err := (Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"new-checkout": c}}).Validate()
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `shape change "new-checkout" preview_url must contain {variant}`) {
		t.Errorf("a preview URL without {variant}: got %v, want ErrInvalid naming the change", err)
	}
}

// TestChangePreviewURLIsAFeature: a reader that decodes changes but predates
// preview_url is sent every change without it (its strict decoder would
// refuse the whole shape), a reader of the feature gets it, and the shape
// given is unmodified.
func TestChangePreviewURLIsAFeature(t *testing.T) {
	previewed := checkoutChange()
	previewed.PreviewURL = "https://example.com/checkout?v={variant}"
	s := Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"new-checkout": previewed, "hero.copy": checkoutChange()}}

	old := (&BundleReader{Features: []string{BundleFeatureChanges}}).LimitShape(s)
	if len(old.Changes) != 2 {
		t.Fatalf("a reader of changes lost a change: %+v", old.Changes)
	}
	for key, c := range old.Changes {
		if c.PreviewURL != "" {
			t.Errorf("a reader without the feature was sent %q's preview URL", key)
		}
		want := s.Changes[key]
		want.PreviewURL = ""
		if !reflect.DeepEqual(c, want) {
			t.Errorf("%q: limited to %+v, want only the preview URL removed (%+v)", key, c, want)
		}
	}
	if s.Changes["new-checkout"].PreviewURL == "" {
		t.Fatal("LimitShape modified the shape it was given")
	}
	if got := (&BundleReader{Features: []string{BundleFeatureChanges, BundleFeatureChangePreviewURL}}).LimitShape(s); !reflect.DeepEqual(got.Changes, s.Changes) {
		t.Errorf("a reader of the feature lost the preview URL: %+v", got.Changes)
	}
	if none := (&BundleReader{Features: []string{BundleFeatureChangePreviewURL}}).LimitShape(s); none.Changes != nil {
		t.Errorf("a reader that predates changes was sent them: %+v", none.Changes)
	}
	plain := Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"new-checkout": checkoutChange()}}
	if got := (&BundleReader{Features: []string{BundleFeatureChanges}}).LimitShape(plain); !reflect.DeepEqual(got, plain) {
		t.Errorf("a shape with no preview URL was changed for a reader without the feature: %+v", got)
	}
}

// TestChangePreviewURLKeepsOldReaders is the semver proof: a change without a
// preview URL encodes byte for byte as before the field existed (so its shape
// hashes the same), and a reader built before it — a strict decoder of the
// old ShapeChange — accepts the shape forge sends a reader without the
// feature.
func TestChangePreviewURLKeepsOldReaders(t *testing.T) {
	raw, err := json.Marshal(checkoutChange())
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"bool","default":"control","variants":{"control":false,"treatment":true},"description":"Shorter checkout flow"}`; string(raw) != want {
		t.Errorf("a change without a preview URL encodes as\n%s\nwant (as before the field)\n%s", raw, want)
	}

	type oldShapeChange struct {
		Type        string                     `json:"type"`
		Default     string                     `json:"default"`
		Variants    map[string]json.RawMessage `json:"variants"`
		Description string                     `json:"description,omitempty"`
	}
	strict := func(raw []byte) error {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		var v map[string]oldShapeChange
		return dec.Decode(&v)
	}
	previewed := checkoutChange()
	previewed.PreviewURL = "https://example.com/checkout?v={variant}"
	s := Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"new-checkout": previewed}}
	full, err := json.Marshal(s.Changes)
	if err != nil {
		t.Fatal(err)
	}
	if strict(full) == nil {
		t.Fatal("the old strict reader accepted preview_url: the fixture proves nothing")
	}
	limited, err := json.Marshal((&BundleReader{Features: []string{BundleFeatureChanges}}).LimitShape(s).Changes)
	if err != nil {
		t.Fatal(err)
	}
	if err := strict(limited); err != nil {
		t.Errorf("the old strict reader refuses the limited changes: %v\n%s", err, limited)
	}
}
