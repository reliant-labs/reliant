// Copyright (c) 2025 Reliant Labs

package workflowcatalog

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// maxNameLen bounds a catalog name and a label.
const maxNameLen = 64

// LatestLabel is the selector a bare name means: the newest version that is
// not deprecated. It cannot be set as a label.
const LatestLabel = "latest"

var (
	labelPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]*$`)
	// versionLike is what reads as a version, valid or not ("v0", "v-1"):
	// never a label.
	versionLike = regexp.MustCompile(`^v?[-+]?[0-9]+$`)
)

// ValidateName checks a catalog name: a workflow slug (workflowref.Slug of
// itself), with no repo qualifier, of at most 64 characters.
func ValidateName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("a published workflow needs a name")
	case len(name) > maxNameLen:
		return fmt.Errorf("workflow name %q is longer than %d characters", name, maxNameLen)
	case strings.Contains(name, "/") || workflowref.Slug(name) != name:
		return fmt.Errorf("workflow name %q is not a slug (lowercase letters, digits and dashes)", name)
	}
	return nil
}

// ValidateLabel checks a promote label: lowercase, starting with a letter,
// of letters, digits, '-', '_' and '.', at most 64 characters, never
// "latest", and never a version ("v3").
func ValidateLabel(label string) error {
	switch {
	case label == "":
		return fmt.Errorf("a label cannot be empty")
	case len(label) > maxNameLen:
		return fmt.Errorf("label %q is longer than %d characters", label, maxNameLen)
	case !labelPattern.MatchString(label):
		return fmt.Errorf("label %q must start with a lowercase letter and hold only lowercase letters, digits, '-', '_' and '.'", label)
	case label == LatestLabel:
		return fmt.Errorf("label %q is reserved: a bare name already resolves to the newest version", label)
	}
	if versionLike.MatchString(label) {
		return fmt.Errorf("label %q reads as a version number", label)
	}
	return nil
}

// Ref is a parsed catalog reference: "name", "name@v3" (or "name@3"), or
// "name@label".
type Ref struct {
	Name string
	// Version is the version a "name@v3" names; 0 otherwise.
	Version int
	// Label is the label a "name@label" names; "" otherwise (a bare name, or
	// "name@latest").
	Label string
}

// String is the ref's canonical spelling.
func (r Ref) String() string {
	switch {
	case r.Version > 0:
		return fmt.Sprintf("%s@v%d", r.Name, r.Version)
	case r.Label != "":
		return r.Name + "@" + r.Label
	}
	return r.Name
}

// ParseRef parses a catalog reference.
func ParseRef(raw string) (Ref, error) {
	s := strings.TrimSpace(raw)
	name, selector, hasSelector := strings.Cut(s, "@")
	if err := ValidateName(name); err != nil {
		return Ref{}, err
	}
	ref := Ref{Name: name}
	if !hasSelector {
		return ref, nil
	}
	if v, ok := parseVersion(selector); ok {
		ref.Version = v
		return ref, nil
	}
	if versionLike.MatchString(selector) {
		return Ref{}, fmt.Errorf("workflow ref %q: versions start at v1", raw)
	}
	if selector == LatestLabel {
		return ref, nil
	}
	if err := ValidateLabel(selector); err != nil {
		return Ref{}, fmt.Errorf("workflow ref %q: %w", raw, err)
	}
	ref.Label = selector
	return ref, nil
}

// parseVersion reads "v3" or "3" as version 3.
func parseVersion(s string) (int, bool) {
	digits := strings.TrimPrefix(s, "v")
	if digits == "" || digits != strings.TrimLeft(digits, "+-") {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}
