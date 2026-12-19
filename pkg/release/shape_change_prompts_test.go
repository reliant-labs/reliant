package release

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// promptChange is a prompt change: two variants, each naming its file.
func promptChange() ShapeChange {
	return ShapeChange{
		Type: ChangeTypeJSON, Default: "v3",
		Variants: map[string]json.RawMessage{
			"v3": json.RawMessage(`{"model":"claude-sonnet-5","prompt":"prompts/support/v3.md"}`),
			"v4": json.RawMessage(`{"model":"claude-sonnet-5","prompt":"prompts/support/v4.md"}`),
		},
		Prompts: map[string]ShapeChangePrompt{
			"v3": {Path: "prompts/support/v3.md", SHA256: strings.Repeat("a", 64), Bytes: 12000},
			"v4": {Path: "prompts/support/v4.md", SHA256: strings.Repeat("b", 64), Bytes: 13000},
		},
	}
}

func TestShapeChangePromptsValidate(t *testing.T) {
	if err := promptChange().validate("support-system-prompt"); err != nil {
		t.Fatalf("a valid prompt change: %v", err)
	}
	for name, mutate := range map[string]func(*ShapeChange){
		"not json": func(c *ShapeChange) {
			c.Type = ChangeTypeString
			c.Variants = map[string]json.RawMessage{"v3": json.RawMessage(`"a"`), "v4": json.RawMessage(`"b"`)}
		},
		"a variant without a file": func(c *ShapeChange) { delete(c.Prompts, "v4") },
		"a file for no variant": func(c *ShapeChange) {
			c.Prompts["v9"] = ShapeChangePrompt{Path: "p.md", SHA256: strings.Repeat("c", 64)}
			delete(c.Prompts, "v4")
		},
		"a path the variant does not name": func(c *ShapeChange) {
			p := c.Prompts["v4"]
			p.Path = "prompts/other.md"
			c.Prompts["v4"] = p
		},
		"a bad digest": func(c *ShapeChange) {
			p := c.Prompts["v4"]
			p.SHA256 = "ABC"
			c.Prompts["v4"] = p
		},
		"too large": func(c *ShapeChange) {
			p := c.Prompts["v4"]
			p.Bytes = MaxChangePromptBytes + 1
			c.Prompts["v4"] = p
		},
	} {
		c := promptChange()
		mutate(&c)
		if err := c.validate("support-system-prompt"); err == nil {
			t.Errorf("%s: validated", name)
		}
	}
}

func TestCheckChangePromptPath(t *testing.T) {
	for _, ok := range []string{"prompts/support/v4.md", "p.txt", "a/b-c_d.e/f"} {
		if err := CheckChangePromptPath(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/etc/passwd", "../secrets.md", "prompts/../x.md", "prompts//x.md", "prompts/x.md/", "./x.md", `prompts\x.md`, strings.Repeat("a", MaxChangePromptPath+1)} {
		if err := CheckChangePromptPath(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestChangePromptPath(t *testing.T) {
	if p, ok := ChangePromptPath(json.RawMessage(`{"prompt":"prompts/a.md","temperature":0.2}`)); !ok || p != "prompts/a.md" {
		t.Fatalf("= %q %v", p, ok)
	}
	for _, v := range []string{`"prompts/a.md"`, `{"prompt":3}`, `{"model":"x"}`, `[1]`} {
		if _, ok := ChangePromptPath(json.RawMessage(v)); ok {
			t.Errorf("%s: read a prompt path", v)
		}
	}
}

// TestChangePromptsAreAFeature: a reader without shape-change-prompts gets
// the change without its prompt files (the variants, which name them, still
// ship), a reader with it gets them, and a shape without prompts is
// untouched for either.
func TestChangePromptsAreAFeature(t *testing.T) {
	s := Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"support-system-prompt": promptChange(), "new-checkout": checkoutChange()}}
	old := (&BundleReader{Features: []string{BundleFeatureChanges, BundleFeatureChangePreviewURL}}).LimitShape(s)
	got := old.Changes["support-system-prompt"]
	if got.Prompts != nil || len(got.Variants) != 2 {
		t.Fatalf("a reader without the feature got %+v", got)
	}
	if s.Changes["support-system-prompt"].Prompts == nil {
		t.Fatal("LimitShape modified the shape it was given")
	}
	if full := (&BundleReader{Features: []string{BundleFeatureChanges, BundleFeatureChangePrompts}}).LimitShape(s); !reflect.DeepEqual(full.Changes, s.Changes) {
		t.Errorf("a reader of the feature lost the prompts: %+v", full.Changes)
	}
	plain := Shape{Kind: EnvSelfManaged, Changes: map[string]ShapeChange{"new-checkout": checkoutChange()}}
	if got := (&BundleReader{Features: []string{BundleFeatureChanges}}).LimitShape(plain); !reflect.DeepEqual(got, plain) {
		t.Errorf("a shape with no prompt change was changed: %+v", got)
	}
	// A change that is not a prompt change encodes as before the field.
	raw, _ := json.Marshal(checkoutChange())
	if strings.Contains(string(raw), "prompts") {
		t.Errorf("a plain change encodes a prompts key: %s", raw)
	}
}
