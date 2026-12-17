// Copyright (c) 2026 Reliant Labs

package memory

import (
	"fmt"
	"regexp"
	"slices"
)

// Namespace is which workflow's memory a fact is: relevance, never security
// (MEMORY_DESIGN.md §3.6). Scope decides who may see a fact; the namespace
// decides which kind of work it is for.
type Namespace = string

// The built-in namespaces. Any other valid name is a custom namespace: it
// exists as soon as a fact is filed in it.
const (
	NamespaceGeneral  Namespace = "general"
	NamespaceRoutine  Namespace = "routine"
	NamespacePRReview Namespace = "pr-review"
	NamespaceGTM      Namespace = "gtm"
	NamespaceSEO      Namespace = "seo"
)

// MaxReadNamespaces bounds a read set (memory_thread_policies'
// cardinality CHECK says the same).
const MaxReadNamespaces = 8

// BuiltinNamespace is a namespace Reliant ships, with what the UI shows for it.
type BuiltinNamespace struct {
	Name        Namespace
	DisplayName string
	Description string
}

// BuiltinNamespaces is the registry, in the order the Memory page lists them.
var BuiltinNamespaces = []BuiltinNamespace{
	{NamespaceGeneral, "General", "What every chat may draw on: preferences, project and repo facts, decisions."},
	{NamespaceRoutine, "Daily routine", "The daily brief and routine workflows: notes, what to surface, review pauses."},
	{NamespacePRReview, "PR review", "Review workflows: what reviewers here insist on, recurring findings."},
	{NamespaceGTM, "GTM", "Go-to-market workflows: tone, audience, positioning choices."},
	{NamespaceSEO, "SEO", "SEO work: keywords, pages, what was tried."},
}

// namespacePattern is the DB CHECK on every namespace column, verbatim.
var namespacePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidNamespace reports whether name may name a namespace.
func ValidNamespace(name string) bool { return namespacePattern.MatchString(name) }

// IsBuiltinNamespace reports whether name is one Reliant ships.
func IsBuiltinNamespace(name string) bool {
	return slices.ContainsFunc(BuiltinNamespaces, func(b BuiltinNamespace) bool { return b.Name == name })
}

// ValidateNamespaces checks a read set: at least one, at most
// MaxReadNamespaces, each valid, none repeated.
func ValidateNamespaces(names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("memory: a read set names at least one namespace")
	}
	if len(names) > MaxReadNamespaces {
		return fmt.Errorf("memory: a read set names at most %d namespaces, got %d", MaxReadNamespaces, len(names))
	}
	for i, n := range names {
		if !ValidNamespace(n) {
			return fmt.Errorf("memory: %q is not a namespace name (lowercase letters, digits and '-', starting with a letter, at most 32)", n)
		}
		if slices.Contains(names[:i], n) {
			return fmt.Errorf("memory: namespace %q is named twice", n)
		}
	}
	return nil
}

// Policy is where a run's memory reads from and writes to: the workflow's or
// preset's `memory:` block, resolved.
type Policy struct {
	// Read is the read set in priority order; it always contains Write.
	Read []Namespace
	// Write is where remember and consolidation file new facts.
	Write Namespace
}

// DefaultPolicy is a run that declares nothing: general only, as before
// namespaces existed.
func DefaultPolicy() Policy {
	return Policy{Read: []Namespace{NamespaceGeneral}, Write: NamespaceGeneral}
}

// PolicySpec is the `memory:` block as written in YAML; every key optional.
type PolicySpec struct {
	// Namespace is the shorthand: write it, and read it then general.
	Namespace string
	Read      []string
	Write     string
}

// ResolvePolicy turns a spec into a Policy. An empty spec is DefaultPolicy.
// `namespace: X` alone is write X, read [X, general]; an explicit read set
// must contain the write namespace (read: [gtm] without general is strict
// isolation, and allowed).
func ResolvePolicy(spec PolicySpec) (Policy, error) {
	if spec.Namespace == "" && spec.Write == "" && len(spec.Read) == 0 {
		return DefaultPolicy(), nil
	}
	write := spec.Write
	if write == "" {
		write = spec.Namespace
	}
	if spec.Namespace != "" && spec.Write != "" && spec.Namespace != spec.Write {
		return Policy{}, fmt.Errorf("memory: namespace %q and write %q disagree; name one", spec.Namespace, spec.Write)
	}
	read := slices.Clone(spec.Read)
	if len(read) == 0 {
		switch write {
		case "":
			return Policy{}, fmt.Errorf("memory: a read set needs a namespace or write to go with it")
		case NamespaceGeneral:
			read = []string{NamespaceGeneral}
		default:
			read = []string{write, NamespaceGeneral}
		}
	}
	if write == "" {
		write = read[0]
	}
	if !ValidNamespace(write) {
		return Policy{}, fmt.Errorf("memory: %q is not a namespace name", write)
	}
	if err := ValidateNamespaces(read); err != nil {
		return Policy{}, err
	}
	if !slices.Contains(read, write) {
		return Policy{}, fmt.Errorf("memory: read %v must contain write %q", read, write)
	}
	return Policy{Read: read, Write: write}, nil
}
