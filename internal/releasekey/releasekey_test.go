package releasekey

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/semver"
)

func mustParse(t *testing.T, next, ledger string) Book {
	t.Helper()
	b, err := Parse(next, ledger)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func rootFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// What Next resolves to is the repo root's NEXT_VERSION, which
// scripts/release-forge.sh writes as the minor after a final release and leaves
// alone for a patch or a pre-release.
func TestNextFeatureIsNextVersion(t *testing.T) {
	if want := strings.TrimSpace(rootFile(t, "NEXT_VERSION")); current.next != want {
		t.Errorf("Next resolves to %s, NEXT_VERSION names %s", current.next, want)
	}
	for last, want := range map[string]string{"v1.49.0": "v1.50.0", "v1.49.2": "v1.50.0", "v1.50.0-rc.1": "v1.50.0", "v2.0.0": "v2.1.0"} {
		if got := nextFeature(last); got != want {
			t.Errorf("after %s: %s, want %s", last, got, want)
		}
	}
}

// The ledger names only releases already cut: at or before VERSION.
func TestLedgerNamesOnlyCutReleases(t *testing.T) {
	last := strings.TrimSpace(rootFile(t, "VERSION"))
	for k, v := range current.released {
		if semver.Compare(v, last) > 0 {
			t.Errorf("%s records %s %s as shipped in %s, past VERSION %s: only the release writes this file", LedgerFile, k.Kind, k.ID, v, last)
		}
	}
}

// forge#3874, replayed. v1.49.0 is tagged at a commit that carries early-rule;
// late-rule merges after the tag and before the bookkeeping, while
// NEXT_VERSION still names v1.49.0. The bookkeeping, built on the tagged tree,
// records early-rule alone, so late-rule is v1.50.0's, the release that first
// carries it, and v1.50.0's own bookkeeping records it there for good.
func TestAKeyMergedAfterTheTagShipsInTheNextRelease(t *testing.T) {
	resolve := func(b Book, id, wantV string, wantUnreleased bool) {
		t.Helper()
		if v, u := b.Resolve(LintRule, id, Next); v != wantV || u != wantUnreleased {
			t.Errorf("%s: resolved to %s (unreleased %v), want %s (%v)", id, v, u, wantV, wantUnreleased)
		}
	}
	early, late := Key{LintRule, "early-rule"}, Key{LintRule, "late-rule"}

	const ledger = "# header\n"
	tagged := mustParse(t, "v1.49.0", ledger)
	resolve(tagged, "early-rule", "v1.49.0", true) // what the v1.49.0 binary says

	ledger49, err := Record(ledger, "v1.49.0", []Key{early})
	if err != nil {
		t.Fatal(err)
	}
	main := mustParse(t, "v1.50.0", ledger49)
	resolve(main, "early-rule", "v1.49.0", false)
	resolve(main, "late-rule", "v1.50.0", true)

	ledger50, err := Record(ledger49, "v1.50.0", []Key{late})
	if err != nil {
		t.Fatal(err)
	}
	after := mustParse(t, "v1.51.0", ledger50)
	resolve(after, "early-rule", "v1.49.0", false)
	resolve(after, "late-rule", "v1.50.0", false)
	if want := "# header\nlint-rule early-rule v1.49.0\nlint-rule late-rule v1.50.0\n"; ledger50 != want {
		t.Errorf("ledger:\n%s\nwant:\n%s", ledger50, want)
	}
}

func TestResolveKeepsALiteralAndSeparatesKinds(t *testing.T) {
	b := mustParse(t, "v1.51.0", "codemod x v1.50.0\n")
	for _, tc := range []struct {
		kind, declared, want string
		unreleased           bool
	}{
		{Codemod, "v1.10.0", "v1.10.0", false},
		{Codemod, Next, "v1.50.0", false},
		{LintRule, Next, "v1.51.0", true},
	} {
		if v, u := b.Resolve(tc.kind, "x", tc.declared); v != tc.want || u != tc.unreleased {
			t.Errorf("%s x declared %s: got %s, %v; want %s, %v", tc.kind, tc.declared, v, u, tc.want, tc.unreleased)
		}
	}
}

func TestMalformedBooksAreRefused(t *testing.T) {
	for name, tc := range map[string]struct{ next, ledger string }{
		"next is not a version": {"soon", ""},
		"unknown kind":          {"v1.50.0", "playbook x v1.49.0\n"},
		"missing version":       {"v1.50.0", "codemod x\n"},
		"bad version":           {"v1.50.0", "codemod x 1.49.0\n"},
		"recorded twice":        {"v1.50.0", "codemod x v1.48.0\ncodemod x v1.49.0\n"},
	} {
		if _, err := Parse(tc.next, tc.ledger); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Record("", "v1.50.0-rc.1", nil); err == nil {
		t.Error("a pre-release was recorded: the final release is what a key ships in")
	}
	if _, err := Record("codemod x v1.49.0\n", "v1.50.0", []Key{{Codemod, "x"}}); err == nil {
		t.Error("a shipped key was recorded again")
	}
}

func TestNextMinor(t *testing.T) {
	for v, want := range map[string]string{"v1.10.0": "v1.11.0", "v1.10.3": "v1.11.0", "later": ""} {
		if got := NextMinor(v); got != want {
			t.Errorf("NextMinor(%s) = %q, want %q", v, got, want)
		}
	}
}
