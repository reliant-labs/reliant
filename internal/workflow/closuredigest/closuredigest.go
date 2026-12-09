// Copyright (c) 2025 Reliant Labs

// Package closuredigest is the one digest of a workflow definition and
// every workflow it runs by ref.
//
// A grant (or an approval) that names a workflow must bind everything that
// workflow can run, not just its own text: a child it refs can send what the
// parent could not. The closure digest covers the root and each sub-workflow
// it names, transitively, as the run's catalog pin resolves them, so it stays
// true for the run's whole life, and it changes when any of them is edited.
//
// It is computed from a root and a Loader, so the run that records it, the
// admin dialog that previews it and any later caller read the same
// definitions the same way and agree.
//
//forge:exclude-contract: pure function over values and a caller-supplied Loader; no I/O of its own and nothing to substitute
package closuredigest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"strings"

	cfg "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

// Prefix names the digest's version. A different encoding gets a new prefix,
// so two versions never compare equal.
const Prefix = "wfc1:"

// The reasons Compute returns with an empty digest. An empty digest with no
// reason never happens: a caller that sees "" can always say why.
const (
	// ReasonDynamicRef: a ref is built at run time (an expression, or a
	// router candidate with a template), so the workflow it runs is not known
	// until the run chooses it.
	ReasonDynamicRef = "dynamic_ref"
	// ReasonUnresolvable: a ref names no workflow the loader can read, or one
	// that does not parse.
	ReasonUnresolvable = "unresolvable_ref"
	// ReasonTooLarge: the closure nests deeper than MaxDepth, or names more
	// than MaxRefs distinct workflows.
	ReasonTooLarge = "closure_too_large"
	// ReasonUnfrozen: a workflow in the closure was read from a catalog that
	// is not frozen for the run, so it could change after the digest.
	ReasonUnfrozen = "unfrozen_catalog"
)

const (
	// MaxDepth bounds how deeply refs are followed: the root's refs are
	// level 1.
	MaxDepth = 8
	// MaxRefs bounds how many distinct workflows, the root's refs and their
	// descendants, one closure names.
	MaxRefs = 32
)

// builtinChildByRef is the one switch for how a builtin:// child enters the
// digest. True: by its ref alone, so an approval survives a release that
// changes the builtin (owner, 2026-12-09). False: by its content like any
// other child, and its own refs are followed.
const builtinChildByRef = true

// ErrUnfrozen is what a Loader returns for a ref it cannot read from a
// catalog frozen for the run (a run with no catalog pin reads the live one).
// Compute reports it as ReasonUnfrozen.
var ErrUnfrozen = errors.New("the workflow catalog is not frozen for this run")

// Loader resolves a ref the way the run does: the same sources, the same
// precedence, from the run's catalog pin. A builtin:// ref needs no catalog.
type Loader func(ctx context.Context, ref string) (*workflowref.Resolved, error)

// Compute is the closure digest of root and every workflow it runs by ref.
//
// root is the definition the run's root ref resolved to; its YAML is hashed
// as it is, the exact bytes that were parsed into root.Workflow. The digest
// is "" with a reason when it cannot be computed (ReasonDynamicRef and the
// rest above): a caller that needs a digest must refuse. err is set only
// when the read itself failed (a store error, a cancelled context), which
// says nothing about the closure and is worth retrying.
func Compute(ctx context.Context, root *workflowref.Resolved, load Loader) (digest, reason string, err error) {
	return compute(ctx, root, load, builtinChildByRef)
}

// StoreLoader is the Loader that resolves refs by the one rule every surface
// shares (workflowsource.Resolve): from the pin in opts when it has one.
func StoreLoader(store workflowsource.Store, opts workflowsource.Options) Loader {
	return func(ctx context.Context, ref string) (*workflowref.Resolved, error) {
		return workflowsource.Resolve(ctx, store, opts, ref)
	}
}

type entry struct{ ref, source, path, hash string }

func compute(ctx context.Context, root *workflowref.Resolved, load Loader, builtinByRef bool) (string, string, error) {
	if root == nil || root.Workflow == nil || load == nil {
		return "", ReasonUnresolvable, nil
	}
	rootKey := root.Ref.Key()
	entries := []entry{{ref: rootKey, source: string(root.Source), path: pathOf(root), hash: cfg.DefinitionHash(root.YAML)}}
	seen := map[string]bool{rootKey: true}

	// Level by level, so a workflow's depth is its shortest path from the
	// root and the verdict never depends on the order refs are met in.
	level := []*workflowref.Resolved{root}
	for depth := 1; len(level) > 0; depth++ {
		var next []*workflowref.Resolved
		for _, parent := range level {
			for _, site := range RefSites(parent.Workflow) {
				if site.Expr {
					return "", ReasonDynamicRef, nil
				}
				key := workflowref.RefKey(site.Ref)
				if seen[key] {
					continue
				}
				seen[key] = true
				if depth > MaxDepth || len(seen)-1 > MaxRefs {
					return "", ReasonTooLarge, nil
				}
				child, err := load(ctx, site.Ref)
				switch {
				case err != nil:
					var storeErr *workflowsource.StoreError
					switch {
					case ctx.Err() != nil:
						return "", "", ctx.Err()
					case errors.As(err, &storeErr):
						return "", "", err
					case errors.Is(err, ErrUnfrozen):
						return "", ReasonUnfrozen, nil
					}
					return "", ReasonUnresolvable, nil
				case child == nil || child.Workflow == nil:
					return "", ReasonUnresolvable, nil
				}
				e := entry{ref: key, source: string(child.Source), path: pathOf(child)}
				if child.Source == workflowref.SourceBuiltin && builtinByRef {
					entries = append(entries, e)
					continue
				}
				e.hash = cfg.DefinitionHash(child.YAML)
				entries = append(entries, e)
				next = append(next, child)
			}
		}
		level = next
	}
	return Prefix + combine(entries), "", nil
}

// pathOf is the project file a project workflow came from, relative to the
// project root; "" for any other source.
func pathOf(r *workflowref.Resolved) string {
	if r.Source != workflowref.SourceProject {
		return ""
	}
	return workflowref.ProjectRelative(r.Path)
}

// combine hashes the entries in sorted order. Each field is length-prefixed,
// so no value, a NUL or a delimiter in a ref included, can run into the next
// field or entry.
func combine(entries []entry) string {
	encoded := make([]string, len(entries))
	for i, e := range entries {
		var b strings.Builder
		for _, field := range [...]string{e.ref, e.source, e.path, e.hash} {
			b.WriteString(strconv.Itoa(len(field)))
			b.WriteByte(':')
			b.WriteString(field)
		}
		encoded[i] = b.String()
	}
	sort.Strings(encoded)
	sum := sha256.New()
	for _, e := range encoded {
		sum.Write([]byte(e))
	}
	return hex.EncodeToString(sum.Sum(nil))
}
