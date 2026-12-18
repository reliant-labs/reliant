package release

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A release's ComponentVersions record the versions of the separately
// versioned products it ships: a control plane whose release train ships a
// product with its own release line records {"reliant": "v1.60.0"} on its
// own v1.59.1-rc.1, so whoever reads the release sees the pair. They are
// EVIDENCE about the release, never its identity: [Release.SameContent]
// ignores them, and a ledger records them when the release has none and
// never replaces them ([BackfillComponentVersions]).

// MaxComponentVersions is the most component versions one release records.
const MaxComponentVersions = 16

// MaxComponentVersionLen is the longest component version, in bytes.
const MaxComponentVersionLen = 128

// componentNamePattern is a component's name: lower-case, starting with a
// letter or digit, at most 63 bytes.
var componentNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// ValidComponentName reports whether name may name a component version.
func ValidComponentName(name string) bool { return componentNamePattern.MatchString(name) }

// ValidateComponentVersions checks a release's component versions: at most
// [MaxComponentVersions] entries, each name [ValidComponentName], each
// version non-empty, at most [MaxComponentVersionLen] bytes of UTF-8 with no
// whitespace or control characters. A violation wraps [ErrInvalid].
func ValidateComponentVersions(m map[string]string) error {
	if len(m) > MaxComponentVersions {
		return fmt.Errorf("%w: %d component versions, at most %d", ErrInvalid, len(m), MaxComponentVersions)
	}
	for _, name := range componentNames(m) {
		if !ValidComponentName(name) {
			return fmt.Errorf("%w: component name %q: want lower-case letters, digits, '.', '_' or '-', starting with a letter or digit, at most 63 bytes", ErrInvalid, name)
		}
		if err := validateComponentVersion(m[name]); err != nil {
			return fmt.Errorf("%w: component %q: %v", ErrInvalid, name, err)
		}
	}
	return nil
}

func validateComponentVersion(v string) error {
	switch {
	case v == "":
		return fmt.Errorf("version is empty")
	case len(v) > MaxComponentVersionLen:
		return fmt.Errorf("version is %d bytes, at most %d", len(v), MaxComponentVersionLen)
	case !utf8.ValidString(v):
		return fmt.Errorf("version %q is not UTF-8", v)
	case strings.IndexFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0:
		return fmt.Errorf("version %q holds whitespace or a control character", v)
	}
	return nil
}

// ComponentVersionsLabel renders component versions for a person, sorted by
// name: "reliant v1.60.0", or "a v1, b v2"; "" when there are none.
func ComponentVersionsLabel(m map[string]string) string {
	parts := make([]string, 0, len(m))
	for _, name := range componentNames(m) {
		parts = append(parts, name+" "+m[name])
	}
	return strings.Join(parts, ", ")
}

// VersionLabel is a release version with the component versions it ships,
// as a person reads them: "v1.59.1-rc.1 (reliant v1.60.0)", or the version
// alone when it records none.
func VersionLabel(version string, components map[string]string) string {
	if label := ComponentVersionsLabel(components); label != "" {
		return version + " (" + label + ")"
	}
	return version
}

// BackfillComponentVersions is the rule a ledger applies when a release is
// cut again: the requested component versions are recorded only when the
// existing release records none. A recorded value is never replaced — it
// is evidence of what the first cut shipped. changed reports whether out
// differs from existing.
func BackfillComponentVersions(existing, requested Release) (out Release, changed bool) {
	if len(existing.ComponentVersions) > 0 || len(requested.ComponentVersions) == 0 {
		return existing, false
	}
	out = existing
	out.ComponentVersions = cloneComponentVersions(requested.ComponentVersions)
	return out, true
}

func cloneComponentVersions(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func componentNames(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
