package changesdecl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

const example = `version: 1
changes:
  new-checkout:
    description: Shorter checkout flow
    type: bool            # bool | string | number | json
    default: control      # a variant name
    variants:
      control: false
      treatment: true
  hero.copy:
    type: string
    default: a
    variants:
      a: Ship faster
      b: "Deploy in one command"
  max_items:
    type: number
    default: low
    variants:
      low: 10
      high: 2.5e2
  theme:
    type: json
    default: v1
    variants:
      v1: {accent: blue, radius: 4}
      v2: [1, "x"]
`

func TestParseTheExample(t *testing.T) {
	d, err := Parse(FileName, []byte(example))
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, c := range d.Changes {
		keys = append(keys, c.Key)
	}
	if want := []string{"new-checkout", "hero.copy", "max_items", "theme"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v (file order)", keys, want)
	}
	checkout := d.Changes[0]
	if checkout.Description != "Shorter checkout flow" || checkout.Type != release.ChangeTypeBool || checkout.Default != "control" || checkout.Line != 3 {
		t.Errorf("new-checkout = %+v", checkout)
	}
	if want := []Variant{{"control", json.RawMessage(`false`)}, {"treatment", json.RawMessage(`true`)}}; !reflect.DeepEqual(checkout.Variants, want) {
		t.Errorf("variants = %s, want them in file order", checkout.Variants)
	}
	if got := string(d.Changes[3].DefaultValue()); got != `{"accent":"blue","radius":4}` {
		t.Errorf("theme default = %s", got)
	}
	if got := string(d.Changes[2].Variants[1].Value); got != `250` {
		t.Errorf("max_items high = %s, want 250", got)
	}

	// The shape it projects is one every reader validates.
	shape := release.Shape{Kind: release.EnvSelfManaged, Changes: d.Shape()}
	if err := shape.Validate(); err != nil {
		t.Fatalf("the projected shape does not validate: %v", err)
	}
	raw, err := json.Marshal(shape.Canonical().Changes["new-checkout"])
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"bool","default":"control","variants":{"control":false,"treatment":true},"description":"Shorter checkout flow"}`; string(raw) != want {
		t.Errorf("shape change = %s\nwant          %s", raw, want)
	}
}

// TestParseRefusesWithFileAndLine: every problem is reported, each with the
// line it is on.
func TestParseRefusesWithFileAndLine(t *testing.T) {
	cases := map[string]struct {
		yaml string
		want []string
	}{
		"no version":              {"changes: {}\n", []string{"changes.yaml:1: version is missing"}},
		"wrong version":           {"version: 3\n", []string{`changes.yaml:1: version "3" is not supported`}},
		"unknown top-level field": {"version: 1\nflags: {}\n", []string{`changes.yaml:2: unknown field "flags"`}},
		"bad key": {"version: 1\nchanges:\n  New_Checkout:\n    type: bool\n    default: a\n    variants: {a: true}\n",
			[]string{`changes.yaml:3: change key "New_Checkout" is invalid`}},
		"bad type": {"version: 1\nchanges:\n  k:\n    type: int\n    default: a\n    variants: {a: 1}\n",
			[]string{`changes.yaml:4: change "k": type "int" is not bool, string, number or json`}},
		"missing type": {"version: 1\nchanges:\n  k:\n    default: a\n    variants: {a: 1}\n",
			[]string{`changes.yaml:4: change "k": type is missing`}},
		"default not a variant": {"version: 1\nchanges:\n  k:\n    type: bool\n    default: on\n    variants:\n      control: false\n      treatment: true\n",
			[]string{`changes.yaml:5: change "k": default "on" is not one of its variants (control, treatment)`}},
		"missing default": {"version: 1\nchanges:\n  k:\n    type: bool\n    variants: {a: true}\n",
			[]string{`change "k": default is missing`}},
		"value of the wrong type": {"version: 1\nchanges:\n  k:\n    type: bool\n    default: a\n    variants:\n      a: false\n      b: \"yes\"\n",
			[]string{`changes.yaml:8: change "k": variant "b" is "yes", not a bool (the change's type is bool)`}},
		"null value": {"version: 1\nchanges:\n  k:\n    type: json\n    default: a\n    variants:\n      a: ~\n",
			[]string{`changes.yaml:7: change "k": variant "a" is null`}},
		"infinite number": {"version: 1\nchanges:\n  k:\n    type: number\n    default: a\n    variants:\n      a: .inf\n",
			[]string{`changes.yaml:7: change "k": variant "a" is not a JSON value`}},
		"bad variant name": {"version: 1\nchanges:\n  k:\n    type: bool\n    default: a\n    variants:\n      a: true\n      B: false\n",
			[]string{`changes.yaml:8: change "k": variant name "B" is invalid`}},
		"no variants": {"version: 1\nchanges:\n  k:\n    type: bool\n    default: a\n    variants: {}\n",
			[]string{`changes.yaml:6: change "k": variants must be a non-empty mapping`}},
		"unknown change field": {"version: 1\nchanges:\n  k:\n    type: bool\n    default: a\n    variants: {a: true}\n    rollout: 50\n",
			[]string{`changes.yaml:7: change "k": unknown field "rollout"`}},
		"duplicate key": {"version: 1\nchanges:\n  k: {type: bool, default: a, variants: {a: true}}\n  k: {type: bool, default: a, variants: {a: true}}\n",
			[]string{`changes.yaml:4: changes declares "k" twice`}},
		"colliding names": {"version: 1\nchanges:\n  new-checkout: {type: bool, default: a, variants: {a: true}}\n  new_checkout: {type: bool, default: a, variants: {a: true}}\n",
			[]string{`changes.yaml:4: change "new_checkout": its Go name NewCheckout is also "new-checkout"'s`}},
		"two problems": {"version: 1\nchanges:\n  a: {type: int, default: x, variants: {x: 1}}\n  b: {type: bool, default: y, variants: {x: true}}\n",
			[]string{`changes.yaml:3: change "a": type "int"`, `changes.yaml:4: change "b": default "y" is not one of its variants (x)`}},
		"not yaml": {"version: [1\n", []string{"changes.yaml: yaml:"}},
		"a second document": {"version: 1\nchanges: {}\n---\nversion: 1\nchanges:\n  k: {type: bool, default: a, variants: {a: true}}\n",
			[]string{"changes.yaml:3: a second YAML document"}},
	}
	for name, tc := range cases {
		_, err := Parse(FileName, []byte(tc.yaml))
		if err == nil {
			t.Errorf("%s: parsed, want a refusal", name)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error does not contain %q:\n%v", name, w, err)
			}
		}
	}
}

// A bare trailing `---` is no second document.
func TestParseAcceptsATrailingDocumentMarker(t *testing.T) {
	if _, err := Parse(FileName, []byte("version: 1\nchanges: {}\n---\n")); err != nil {
		t.Fatal(err)
	}
}

func TestParseAcceptsAnEmptyChangesList(t *testing.T) {
	for _, src := range []string{"version: 1\n", "version: 1\nchanges:\n", "version: 1\nchanges: {}\n"} {
		d, err := Parse(FileName, []byte(src))
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		if d.Shape() != nil {
			t.Errorf("%q: shape = %v, want nil", src, d.Shape())
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	d, err := Load(dir)
	if d != nil || err != nil {
		t.Fatalf("absent file: got %v, %v; want nil, nil", d, err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(example), 0o644); err != nil {
		t.Fatal(err)
	}
	if d, err := Load(dir); err != nil || len(d.Changes) != 4 {
		t.Fatalf("Load = %+v, %v", d, err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("version: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "changes.yaml:1:") {
		t.Fatalf("Load of an invalid file = %v", err)
	}
}

func TestNames(t *testing.T) {
	for key, want := range map[string][2]string{
		"new-checkout":  {"NewCheckout", "newCheckout"},
		"hero.copy":     {"HeroCopy", "heroCopy"},
		"max_items":     {"MaxItems", "maxItems"},
		"api.url":       {"APIURL", "apiUrl"},
		"checkout-v2":   {"CheckoutV2", "checkoutV2"},
		"delete":        {"Delete", "deleteChange"},
		"new":           {"New", "newChange"},
		"x":             {"X", "x"},
		"a--b":          {"AB", "aB"},
		"user-id-label": {"UserIDLabel", "userIdLabel"},
	} {
		if got := GoName(key); got != want[0] {
			t.Errorf("GoName(%q) = %q, want %q", key, got, want[0])
		}
		if got := TSName(key); got != want[1] {
			t.Errorf("TSName(%q) = %q, want %q", key, got, want[1])
		}
	}
}

// TestParsePreviewURL: preview_url is optional, kept as written, and carried
// into the shape; a change without one projects exactly as before.
func TestParsePreviewURL(t *testing.T) {
	src := "version: 1\nchanges:\n" +
		"  hero-copy:\n    type: string\n    default: control\n    preview_url: \"https://reliantlabs.io/?hero={variant}\"\n    variants: {control: Ship faster, bold: Deploy now}\n" +
		"  ranking:\n    type: bool\n    default: control\n    variants: {control: false, treatment: true}\n"
	d, err := Parse(FileName, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Changes[0].PreviewURL; got != "https://reliantlabs.io/?hero={variant}" {
		t.Errorf("hero-copy preview_url = %q", got)
	}
	if got := d.Changes[1].PreviewURL; got != "" {
		t.Errorf("ranking declares no preview_url, got %q", got)
	}
	shape := release.Shape{Kind: release.EnvSelfManaged, Changes: d.Shape()}
	if err := shape.Validate(); err != nil {
		t.Fatalf("the projected shape does not validate: %v", err)
	}
	if got := shape.Changes["hero-copy"].PreviewURL; got != "https://reliantlabs.io/?hero={variant}" {
		t.Errorf("shape preview_url = %q", got)
	}
	raw, err := json.Marshal(shape.Canonical().Changes["ranking"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "preview_url") {
		t.Errorf("a change without a preview URL carries the key: %s", raw)
	}
}

// TestParseRefusesABadPreviewURL: each refusal names the file, the line of
// the value and the change, and says how to fix it.
func TestParseRefusesABadPreviewURL(t *testing.T) {
	doc := func(value string) string {
		return "version: 1\nchanges:\n  hero-copy:\n    type: bool\n    default: a\n    preview_url: " + value + "\n    variants: {a: true}\n"
	}
	const at = `changes.yaml:6: change "hero-copy": preview_url `
	for name, tc := range map[string]struct{ value, want string }{
		"no placeholder": {`https://example.com/?hero=bold`, at + "must contain {variant}, where each variant's name goes (e.g. https://example.com/?hero={variant}); " +
			"a change with no page to show (a backend change) leaves preview_url out"},
		"other placeholder": {`"https://example.com/{name}?v={variant}"`, at + `has the placeholder "{name}"`},
		"stray brace":       {`"https://example.com/{variant}}"`, at + `has a stray "}"`},
		"javascript":        {`"javascript:alert({variant})"`, at + "must be an absolute http or https URL"},
		"relative":          {`"/checkout?v={variant}"`, at + "must be an absolute http or https URL"},
		"user info":         {`"https://bob:pw@example.com/{variant}"`, at + "carries user info"},
		"too long":          {`"https://example.com/{variant}?` + strings.Repeat("x", release.MaxChangePreviewURL) + `"`, at + "is 2078 bytes (at most 2048)"},
		"empty":             {`""`, at + "is empty"},
		"a mapping":         {`{url: x}`, `changes.yaml:6: change "hero-copy": preview_url must be a string`},
		"a list":            {`[x]`, `changes.yaml:6: change "hero-copy": preview_url must be a string`},
		"null":              {`~`, `changes.yaml:6: change "hero-copy": preview_url must be a string`},
	} {
		_, err := Parse(FileName, []byte(doc(tc.value)))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error containing %q", name, err, tc.want)
		}
	}
	if _, err := Parse(FileName, []byte(doc("https://example.com/?v={variant}\n    url: x"))); err == nil ||
		!strings.Contains(err.Error(), `unknown field "url" (expected description, type, default, variants, public, preview_url, prompts)`) {
		t.Errorf("an unknown field does not list preview_url: %v", err)
	}
}

const promptExample = `version: 1
changes:
  support-system-prompt:
    type: json
    prompts: true
    default: v3
    variants:
      v3: {prompt: prompts/support/v3.md, model: claude-sonnet-5, temperature: 0.2}
      v4: {prompt: prompts/support/v4.md, model: claude-sonnet-5, temperature: 0.2}
`

// TestLoadResolvesPromptFiles: a prompt change's variants name files the
// release carries; Load content-addresses each one into the shape.
func TestLoadResolvesPromptFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(FileName, promptExample)
	write("prompts/support/v3.md", "You are a support agent.\n")
	write("prompts/support/v4.md", strings.Repeat("You are a careful support agent. ", 400)) // > 8 KiB
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	sc := d.Shape()["support-system-prompt"]
	if len(sc.Prompts) != 2 || sc.Prompts["v3"].Path != "prompts/support/v3.md" || sc.Prompts["v4"].Bytes <= release.MaxChangeValueBytes {
		t.Fatalf("prompts = %+v", sc.Prompts)
	}
	if len(sc.Prompts["v3"].SHA256) != 64 {
		t.Fatalf("v3 digest = %q", sc.Prompts["v3"].SHA256)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, Changes: d.Shape()}).Validate(); err != nil {
		t.Fatalf("the shape a prompt change makes does not validate: %v", err)
	}

	// A changed file is a new digest; a missing one is refused with its line.
	before := sc.Prompts["v3"].SHA256
	write("prompts/support/v3.md", "You are a terse support agent.\n")
	d, err = Load(dir)
	if err != nil || d.Shape()["support-system-prompt"].Prompts["v3"].SHA256 == before {
		t.Fatalf("an edited prompt kept its digest: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "prompts", "support", "v4.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), `changes.yaml:3: change "support-system-prompt": variant "v4"`) || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("a missing prompt file: %v", err)
	}
}

func TestParseRefusesABadPromptChange(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"not json": {`version: 1
changes:
  p:
    type: string
    prompts: true
    default: a
    variants:
      a: prompts/a.md
`, "prompts: true needs type json"},
		"no prompt member": {`version: 1
changes:
  p:
    type: json
    prompts: true
    default: a
    variants:
      a: {model: x}
`, `must be an object whose "prompt" member`},
		"escapes the repo": {`version: 1
changes:
  p:
    type: json
    prompts: true
    default: a
    variants:
      a: {prompt: ../secrets.md}
`, "not a clean path inside the repository"},
		"prompts not a bool": {`version: 1
changes:
  p:
    type: json
    prompts: yes please
    default: a
    variants:
      a: {prompt: a.md}
`, "prompts must be true or false"},
	} {
		_, err := Parse(FileName, []byte(tc.yaml))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	// Without prompts: true the same value is a plain json change.
	if _, err := Parse(FileName, []byte(`version: 1
changes:
  p:
    type: json
    default: a
    variants:
      a: {prompt: ../anything}
`)); err != nil {
		t.Errorf("a plain json change was checked as a prompt change: %v", err)
	}
}
