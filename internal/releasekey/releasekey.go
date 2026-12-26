// Package releasekey answers "which release does this ship in?" for what
// forge keys to a release before that release exists: a lint rollout row
// (internal/cli/lint) and a codemod (internal/codemod).
//
// A pull request cannot know the answer. NEXT_VERSION, which it used to copy,
// is wrong between a release's tag and the `chore: release` bookkeeping that
// moves it, and a release tags a commit main already has, so a change merged
// after that commit misses the tag. forge#3785 and forge#3874 were keyed to a
// release tagged minutes before they merged; their guards passed, and every
// later release was refused (control-plane#2405).
//
// So the change declares Next, and the release answers:
//
//   - until a release records the key, Next is NEXT_VERSION: the minor after
//     the last release, whose VERSION internal/buildinfo already embeds, so
//     there is no second copy to keep in step. In the tagged commit that is the
//     version being cut, since a release past NEXT_VERSION is refused;
//   - the bookkeeping commit, a child of the tagged commit, records every Next
//     key of that tree in released.txt under the version cut. Those are the
//     keys the tag carries. One merged after the tagged commit is not in that
//     tree, stays unrecorded, and moves on with NEXT_VERSION.
//
//forge:exclude-contract: pure functions over embedded files, no collaborator to substitute
package releasekey

import (
	_ "embed"
	"fmt"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/buildinfo"
)

// Next is the version a key declares until a release has shipped it.
const Next = "NEXT_VERSION"

// LedgerFile is the ledger's path from the module root.
const LedgerFile = "internal/releasekey/released.txt"

// The kinds of key the ledger holds.
const (
	LintRule = "lint-rule"
	Codemod  = "codemod"
)

// Key names one declaration.
type Key struct{ Kind, ID string }

// Book is the next feature release and the ledger of what already shipped.
type Book struct {
	next     string
	released map[Key]string
}

//go:embed released.txt
var releasedFile string

// current is this build's book. What it reads is embedded and tested, so a
// malformed file is a broken build, not an input to report.
var current = func() Book {
	b, err := Parse(nextFeature(buildinfo.PublishedFloor()), releasedFile)
	if err != nil {
		panic(err)
	}
	return b
}()

// Resolve is Book.Resolve on this build's book.
func Resolve(kind, id, declared string) (version string, unreleased bool) {
	return current.Resolve(kind, id, declared)
}

// nextFeature is NEXT_VERSION after the release last
// (TestNextFeatureIsNextVersion): the minor after it, or, when last is a
// pre-release, the release it leads to.
func nextFeature(last string) string {
	if pre := semver.Prerelease(last); pre != "" {
		return strings.TrimSuffix(semver.Canonical(last), pre)
	}
	return NextMinor(last)
}

// Parse reads a ledger beside next, the next feature release.
func Parse(next, ledger string) (Book, error) {
	b := Book{next: next, released: map[Key]string{}}
	if !semver.IsValid(b.next) {
		return Book{}, fmt.Errorf("the next feature release is %q, not a vX.Y.Z version", b.next)
	}
	for i, line := range strings.Split(ledger, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 || (f[0] != LintRule && f[0] != Codemod) || !semver.IsValid(f[2]) {
			return Book{}, fmt.Errorf("%s:%d: %q is not \"<kind> <id> <version>\"", LedgerFile, i+1, line)
		}
		k := Key{Kind: f[0], ID: f[1]}
		if have, dup := b.released[k]; dup {
			return Book{}, fmt.Errorf("%s:%d: %s %s is already recorded as %s", LedgerFile, i+1, k.Kind, k.ID, have)
		}
		b.released[k] = f[2]
	}
	return b, nil
}

// Resolve is the release a key declared as declared ships in: declared itself
// when it names one, else the release the ledger records, else NEXT_VERSION,
// and then unreleased is true.
func (b Book) Resolve(kind, id, declared string) (version string, unreleased bool) {
	if declared != Next {
		return declared, false
	}
	if v, ok := b.released[Key{Kind: kind, ID: id}]; ok {
		return v, false
	}
	return b.next, true
}

// Record is ledger with keys recorded as shipped in version, in the order
// given. Recording a key twice is an error: its first release stands.
func Record(ledger, version string, keys []Key) (string, error) {
	if !semver.IsValid(version) || semver.Prerelease(version) != "" {
		return "", fmt.Errorf("%q is not a final vX.Y.Z release", version)
	}
	var out strings.Builder
	out.WriteString(ledger)
	if ledger != "" && !strings.HasSuffix(ledger, "\n") {
		out.WriteString("\n")
	}
	for _, k := range keys {
		fmt.Fprintf(&out, "%s %s %s\n", k.Kind, k.ID, version)
	}
	if _, err := Parse(version, out.String()); err != nil {
		return "", err
	}
	return out.String(), nil
}

// NextMinor is the minor release after v (v1.10.2 → v1.11.0), or "" when v is
// not a vX.Y.Z version.
func NextMinor(v string) string {
	var major, minor, patch int
	if _, err := fmt.Sscanf(v, "v%d.%d.%d", &major, &minor, &patch); err != nil {
		return ""
	}
	return fmt.Sprintf("v%d.%d.0", major, minor+1)
}
