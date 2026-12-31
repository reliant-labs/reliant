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
// It is computed from a root and a Source (a loader of workflows and of the
// project's presets), so the run that records it, the admin dialog that
// previews it and any later caller read the same definitions the same way
// and agree.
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

	cfg "github.com/reliant-labs/reliant/internal/projectconfig"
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
	// until the run chooses it. It holds for a builtin's refs too.
	ReasonDynamicRef = "dynamic_ref"
	// ReasonUnresolvable: a ref names no workflow the loader can read, or one
	// that does not parse.
	ReasonUnresolvable = "unresolvable_ref"
	// ReasonTooLarge: the closure nests deeper than MaxDepth, or names more
	// than MaxRefs distinct workflows.
	ReasonTooLarge = "closure_too_large"
	// ReasonUnfrozen: a workflow or the project's presets in the closure were
	// read from a catalog that is not frozen for the run, so they could
	// change after the digest.
	ReasonUnfrozen = "unfrozen_catalog"
	// ReasonBuiltinRefsUserWorkflow: a builtin workflow runs a workflow that
	// is not a builtin. A builtin enters the digest by its ref alone, so what
	// it runs must be builtin too, or an edit to that workflow would go
	// unseen.
	ReasonBuiltinRefsUserWorkflow = "builtin_refs_user_workflow"
	// ReasonPresetsUnreadable: the closure uses presets and the pinned
	// project presets could not be read as a set, or the caller gave no way
	// to read them.
	ReasonPresetsUnreadable = "presets_unreadable"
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
// changes the builtin (owner, 2026-12-09); its own refs are still walked, and
// must be static and builtin. False: by its content like any other child.
const builtinChildByRef = true

// projectPresetsInClosure is the one switch for the project's presets. True:
// when the closure has a preset site (a node's presets, a spawn list, a router
// candidate, or any builtin child, which resolve presets), the pinned project
// presets, which override builtin ones and can change an agent's prompt,
// tools and skills, enter the digest as one entry. Builtin presets stay by
// name. False: presets are not part of the digest. Skills are not part of it
// either way.
const projectPresetsInClosure = true

// presetSetRef is the closure entry that stands for the project's presets.
const presetSetRef = "presets:"

// ErrUnfrozen is what a Source returns for a read from a catalog that is not
// frozen for the run (a run with no catalog pin reads the live one). Compute
// reports it as ReasonUnfrozen.
var ErrUnfrozen = errors.New("the workflow catalog is not frozen for this run")

// Loader resolves a ref the way the run does: the same sources, the same
// precedence, from the run's catalog pin. A builtin:// ref needs no catalog.
type Loader func(ctx context.Context, ref string) (*workflowref.Resolved, error)

// PresetLoader reads the project presets the run's catalog pin froze. A run
// with no project has none: it returns nil.
type PresetLoader func(ctx context.Context) ([]cfg.StoredPreset, error)

// Source is what a closure is read from. Presets must be set for any closure
// that has a preset site: a project with no presets (or no project) is a
// loader that returns nil, nil, never a nil loader, which fails closed with
// ReasonPresetsUnreadable.
type Source struct {
	Load    Loader
	Presets PresetLoader
}

// StoreSource reads a closure the way run start does (workflowsource.Resolve
// and PinnedPresets), frozen as FrozenOnly says.
func StoreSource(store workflowsource.Store, opts workflowsource.Options) Source {
	return FrozenOnly(Source{
		Load: func(ctx context.Context, ref string) (*workflowref.Resolved, error) {
			return workflowsource.Resolve(ctx, store, opts, ref)
		},
		Presets: func(ctx context.Context) ([]cfg.StoredPreset, error) {
			if opts.ProjectID == "" {
				return nil, nil
			}
			return workflowsource.PinnedPresets(ctx, store, opts.CatalogPin)
		},
	}, opts.CatalogPin, opts.ProjectID)
}

// FrozenOnly is src restricted to what a catalog pin freezes. Only a pin
// freezes the children and the presets of a run for its life, and only for a
// project; without one, any workflow but a builtin and any project's presets
// are read live and could change under the run, so the digest of them would
// not be true of it. Every caller that digests a run's definition applies it,
// so a preview and a recording agree.
func FrozenOnly(src Source, pin, projectID string) Source {
	if pin != "" && projectID != "" {
		return src
	}
	frozen := Source{
		Load: func(ctx context.Context, ref string) (*workflowref.Resolved, error) {
			if parsed, err := workflowref.Parse(ref); err == nil && parsed.Kind == workflowref.Builtin {
				return src.Load(ctx, ref)
			}
			return nil, ErrUnfrozen
		},
		Presets: src.Presets,
	}
	if projectID != "" {
		frozen.Presets = func(context.Context) ([]cfg.StoredPreset, error) { return nil, ErrUnfrozen }
	}
	return frozen
}

// Compute is the closure digest of root and every workflow it runs by ref.
//
// root is the definition the run's root ref resolved to; its YAML is hashed
// as it is, the exact bytes that were parsed into root.Workflow. The digest
// is "" with a reason when it cannot be computed (ReasonDynamicRef and the
// rest above): a caller that needs a digest must refuse. err is set only
// when the read itself failed (a store error, a cancelled context), which
// says nothing about the closure and is worth retrying.
func Compute(ctx context.Context, root *workflowref.Resolved, src Source) (digest, reason string, err error) {
	return compute(ctx, root, src, mode{builtinByRef: builtinChildByRef, projectPresets: projectPresetsInClosure})
}

type mode struct{ builtinByRef, projectPresets bool }

type entry struct{ ref, source, path, hash string }

// member is a workflow of the closure waiting to have its refs followed.
// refOnly marks a builtin that entered by its ref: what it runs must be
// builtin too.
type member struct {
	res     *workflowref.Resolved
	refOnly bool
}

func compute(ctx context.Context, root *workflowref.Resolved, src Source, m mode) (string, string, error) {
	if root == nil || root.Workflow == nil || src.Load == nil {
		return "", ReasonUnresolvable, nil
	}
	rootKey := root.Ref.Key()
	entries := []entry{{ref: rootKey, source: string(root.Source), path: pathOf(root), hash: cfg.DefinitionHash(root.YAML)}}
	seen := map[string]bool{rootKey: true}
	presetSite := HasPresetSite(root.Workflow)

	// Level by level, so a workflow's depth is its shortest path from the
	// root and the verdict never depends on the order refs are met in.
	level := []member{{res: root}}
	for depth := 1; len(level) > 0; depth++ {
		var next []member
		for _, parent := range level {
			for _, site := range RefSites(parent.res.Workflow) {
				if site.Expr {
					return "", ReasonDynamicRef, nil
				}
				parsed, err := workflowref.Parse(site.Ref)
				if err != nil {
					return "", ReasonUnresolvable, nil
				}
				if parent.refOnly && parsed.Kind != workflowref.Builtin {
					return "", ReasonBuiltinRefsUserWorkflow, nil
				}
				key := parsed.Key()
				if seen[key] {
					continue
				}
				seen[key] = true
				if depth > MaxDepth || len(seen)-1 > MaxRefs {
					return "", ReasonTooLarge, nil
				}
				child, err := src.Load(ctx, site.Ref)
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
				if child.Source == workflowref.SourceBuiltin && m.builtinByRef {
					presetSite = true
					entries = append(entries, e)
					next = append(next, member{res: child, refOnly: true})
					continue
				}
				e.hash = cfg.DefinitionHash(child.YAML)
				presetSite = presetSite || HasPresetSite(child.Workflow)
				entries = append(entries, e)
				next = append(next, member{res: child})
			}
		}
		level = next
	}

	if m.projectPresets && presetSite {
		if src.Presets == nil {
			return "", ReasonPresetsUnreadable, nil
		}
		presets, err := src.Presets(ctx)
		var storeErr *workflowsource.StoreError
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return "", "", ctx.Err()
		case errors.As(err, &storeErr):
			return "", "", err
		case errors.Is(err, ErrUnfrozen):
			return "", ReasonUnfrozen, nil
		default:
			return "", ReasonPresetsUnreadable, nil
		}
		if len(presets) > 0 {
			entries = append(entries, entry{ref: presetSetRef, source: string(workflowref.SourceProject), hash: presetSetHash(presets)})
		}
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

// presetSetHash is one hash of the project's presets: each by its name (the
// nested repo's included) and the hash of its bytes.
func presetSetHash(presets []cfg.StoredPreset) string {
	items := make([]entry, len(presets))
	for i, p := range presets {
		items[i] = entry{ref: p.QualifiedName(), hash: cfg.DefinitionHash([]byte(p.YAMLContent))}
	}
	return combine(items)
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
