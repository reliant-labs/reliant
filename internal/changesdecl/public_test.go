package changesdecl

import (
	"strings"
	"testing"
)

func publicDecl(t *testing.T, version string) map[string]Change {
	t.Helper()
	// `version` after `changes`: the default is applied once both are read.
	d, err := Parse(FileName, []byte("changes:\n"+
		"  open:    {type: bool, default: a, variants: {a: true}, public: true}\n"+
		"  closed:  {type: bool, default: a, variants: {a: true}, public: false}\n"+
		"  silent:  {type: bool, default: a, variants: {a: true}}\n"+
		"version: "+version+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Change{}
	for _, c := range d.Changes {
		out[c.Key] = c
	}
	return out
}

// TestVersion2IsPrivateByDefault: only `public: true` publishes a change.
func TestVersion2IsPrivateByDefault(t *testing.T) {
	d := publicDecl(t, "2")
	for key, private := range map[string]bool{"open": false, "closed": true, "silent": true} {
		c := d[key]
		if c.Public == nil || c.Private() != private {
			t.Errorf("%s: public = %v, want private %v stated", key, c.Public, private)
		}
	}
}

// TestVersion1UnmarkedStaysPublic: a file written before the field keeps its
// meaning, and says nothing in the shape for a change it does not mark.
func TestVersion1UnmarkedStaysPublic(t *testing.T) {
	d := publicDecl(t, "1")
	if c := d["silent"]; c.Public != nil || c.Private() {
		t.Errorf("an unmarked version 1 change: public = %v, want unstated (public)", c.Public)
	}
	if !d["closed"].Private() || d["open"].Private() {
		t.Error("version 1 ignored a stated public:")
	}
}

func TestUnmarkedWarningSaysWhatIsExposed(t *testing.T) {
	d, err := Parse(FileName, []byte("version: 1\nchanges:\n  beta-accounts: {type: bool, default: a, variants: {a: true}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := UnmarkedWarning(d.Unmarked())
	for _, want := range []string{"beta-accounts", "anyone who can open a static site", "name, versions, values and audience list", "`version: 2`"} {
		if !strings.Contains(got, want) {
			t.Errorf("the warning does not say %q:\n%s", want, got)
		}
	}
	if UnmarkedWarning(nil) != "" {
		t.Error("warned about nothing")
	}
}

func TestPublicMustBeABool(t *testing.T) {
	for _, v := range []string{"yes", `"true"`, "1", "~"} {
		_, err := Parse(FileName, []byte("version: 2\nchanges:\n  k: {type: bool, default: a, variants: {a: true}, public: "+v+"}\n"))
		if err == nil || !strings.Contains(err.Error(), "public must be true or false") {
			t.Errorf("public: %s = %v, want refused", v, err)
		}
	}
}
