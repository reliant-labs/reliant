package release

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func componentsRelease(components map[string]string) Release {
	r := testsRelease(nil)
	r.ComponentVersions = components
	return r
}

func TestValidateComponentVersions(t *testing.T) {
	t.Parallel()
	many := map[string]string{}
	for i := 0; i <= MaxComponentVersions; i++ {
		many[fmt.Sprintf("c%d", i)] = "v1"
	}
	for _, tc := range []struct {
		name string
		in   map[string]string
		ok   bool
	}{
		{"none", nil, true},
		{"one", map[string]string{"reliant": "v1.60.0"}, true},
		{"dev stamp", map[string]string{"reliant": "v1.60.0-dev+abc123"}, true},
		{"name with punctuation", map[string]string{"a.b_c-d9": "1"}, true},
		{"longest name", map[string]string{strings.Repeat("a", 63): "1"}, true},
		{"longest version", map[string]string{"x": strings.Repeat("v", MaxComponentVersionLen)}, true},
		{"upper-case name", map[string]string{"Reliant": "v1"}, false},
		{"name starting with punctuation", map[string]string{"-reliant": "v1"}, false},
		{"empty name", map[string]string{"": "v1"}, false},
		{"name too long", map[string]string{strings.Repeat("a", 64): "1"}, false},
		{"name with a slash", map[string]string{"a/b": "1"}, false},
		{"empty version", map[string]string{"reliant": ""}, false},
		{"version too long", map[string]string{"x": strings.Repeat("v", MaxComponentVersionLen+1)}, false},
		{"version with a space", map[string]string{"reliant": "v1 .60"}, false},
		{"version with a newline", map[string]string{"reliant": "v1\n"}, false},
		{"version with a control character", map[string]string{"reliant": "v1\x00"}, false},
		{"version not UTF-8", map[string]string{"reliant": "v1\xff"}, false},
		{"too many", many, false},
	} {
		err := ValidateComponentVersions(tc.in)
		if tc.ok && err != nil {
			t.Errorf("%s: refused: %v", tc.name, err)
		}
		if !tc.ok && !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", tc.name, err)
		}
		// Release.Validate holds a release to the same rule.
		if err := componentsRelease(tc.in).Validate(); tc.ok != (err == nil) {
			t.Errorf("%s: Release.Validate = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

// Component versions are evidence, not identity: a re-cut that differs only
// in them is an idempotent retry, never a conflict.
func TestSameContentIgnoresComponentVersions(t *testing.T) {
	t.Parallel()
	a := componentsRelease(map[string]string{"reliant": "v1.60.0"})
	for _, b := range []Release{componentsRelease(nil), componentsRelease(map[string]string{"reliant": "v1.61.0"})} {
		if !a.SameContent(b) || CheckRecut(a, b) != nil {
			t.Fatalf("component versions %v vs %v made the releases differ", a.ComponentVersions, b.ComponentVersions)
		}
	}
}

func TestBackfillComponentVersions(t *testing.T) {
	t.Parallel()
	none := componentsRelease(nil)
	first := componentsRelease(map[string]string{"reliant": "v1.60.0"})
	second := componentsRelease(map[string]string{"reliant": "v1.61.0"})

	out, changed := BackfillComponentVersions(none, first)
	if !changed || out.ComponentVersions["reliant"] != "v1.60.0" {
		t.Fatalf("a release recorded without them was not filled: %v %v", changed, out.ComponentVersions)
	}
	// The filled map is the release's own, not the request's.
	first.ComponentVersions["reliant"] = "mutated"
	if out.ComponentVersions["reliant"] != "v1.60.0" {
		t.Fatal("the backfill aliases the request's map")
	}
	if _, changed := BackfillComponentVersions(out, second); changed {
		t.Fatal("a recorded value was replaced")
	}
	if _, changed := BackfillComponentVersions(out, none); changed {
		t.Fatal("a request without component versions changed the release")
	}
}

func TestVersionLabel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		components map[string]string
		want       string
	}{
		{nil, "v1.59.1-rc.1"},
		{map[string]string{"reliant": "v1.60.0"}, "v1.59.1-rc.1 (reliant v1.60.0)"},
		{map[string]string{"web": "v2", "api": "v3"}, "v1.59.1-rc.1 (api v3, web v2)"},
	} {
		if got := VersionLabel("v1.59.1-rc.1", tc.components); got != tc.want {
			t.Errorf("VersionLabel(%v) = %q, want %q", tc.components, got, tc.want)
		}
	}
}

// TestOlderDecoderIgnoresComponentVersions is the semver proof for
// Release.ComponentVersions: a release line carrying them decodes through
// a lenient reader that predates the field, and a release without them
// serializes as before. The strict snapshot-document decoder would refuse
// one, which is why a hosted cut sends them beside the document.
func TestOlderDecoderIgnoresComponentVersions(t *testing.T) {
	t.Parallel()
	r := componentsRelease(map[string]string{"reliant": "v1.60.0"})
	line, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(line, []byte(`"component_versions":{"reliant":"v1.60.0"}`)) {
		t.Fatalf("the line carries no component versions: %s", line)
	}
	var old preTestsRelease
	if err := json.Unmarshal(line, &old); err != nil || old.Version != r.Version {
		t.Fatalf("an older decoder refused the line: %v %+v", err, old)
	}
	plain, _ := json.Marshal(componentsRelease(nil))
	if bytes.Contains(plain, []byte("component_versions")) {
		t.Fatalf("a release without component versions names the field: %s", plain)
	}
	var back Release
	if err := json.Unmarshal(line, &back); err != nil || back.ComponentVersions["reliant"] != "v1.60.0" {
		t.Fatalf("round trip lost them: %v %v", err, back.ComponentVersions)
	}
}
