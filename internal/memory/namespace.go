// Copyright (c) 2026 Reliant Labs

package memory

import "github.com/reliant-labs/reliant/internal/memory/mempolicy"

// The namespace vocabulary and the `memory:` policy live in the leaf package
// mempolicy, which the preset and workflow packages read without the store;
// these are its names in this package.

// Namespace is which workflow's memory a fact is: relevance, never security
// (MEMORY_DESIGN.md §3.6).
type Namespace = mempolicy.Namespace

// The built-in namespaces.
const (
	NamespaceGeneral  = mempolicy.NamespaceGeneral
	NamespaceRoutine  = mempolicy.NamespaceRoutine
	NamespacePRReview = mempolicy.NamespacePRReview
	NamespaceGTM      = mempolicy.NamespaceGTM
	NamespaceSEO      = mempolicy.NamespaceSEO
)

// MaxReadNamespaces bounds a read set.
const MaxReadNamespaces = mempolicy.MaxReadNamespaces

// BuiltinNamespace is a namespace Reliant ships, with what the UI shows for it.
type BuiltinNamespace = mempolicy.BuiltinNamespace

// BuiltinNamespaces returns the registry, in the order the Memory page lists them.
func BuiltinNamespaces() []BuiltinNamespace {
	return append([]BuiltinNamespace(nil), mempolicy.BuiltinNamespaces...)
}

// Policy is where a run's memory reads from and writes to.
type Policy = mempolicy.Policy

// PolicySpec is the `memory:` block as written in YAML.
type PolicySpec = mempolicy.PolicySpec

// ValidNamespace reports whether name may name a namespace.
func ValidNamespace(name string) bool { return mempolicy.ValidNamespace(name) }

// IsBuiltinNamespace reports whether name is one Reliant ships.
func IsBuiltinNamespace(name string) bool { return mempolicy.IsBuiltinNamespace(name) }

// ValidateNamespaces checks a read set.
func ValidateNamespaces(names []string) error { return mempolicy.ValidateNamespaces(names) }

// DefaultPolicy is general only.
func DefaultPolicy() Policy { return mempolicy.DefaultPolicy() }

// ResolvePolicy turns a spec into a Policy (mempolicy.ResolvePolicy).
func ResolvePolicy(spec PolicySpec) (Policy, error) { return mempolicy.ResolvePolicy(spec) }
