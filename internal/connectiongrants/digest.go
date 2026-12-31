// Copyright (c) 2025 Reliant Labs

package connectiongrants

import (
	"context"
	"errors"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	cfg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

// Definition is one workflow definition of a digest's closure, as authored.
type Definition struct {
	Ref    string
	Source workflowref.Source
	Path   string
	YAML   string
	// Draft is the saved workflow of a Source user definition.
	Draft *core.WorkflowDraft
	// Workflow is the parsed definition.
	Resolved *workflowref.Resolved
}

// Closure is a workflow and every non-builtin workflow it runs, with the
// digest a run of it would record.
type Closure struct {
	// Defs is the root first, then each non-builtin workflow it runs.
	Defs []Definition
	// Digest is the closure digest; empty with Reason when it cannot be
	// computed.
	Digest string
	Reason string
	// Name is the root's display name.
	Name string
	// OwnerID is whose account workflows the closure resolved against, and
	// ProjectID the project whose catalog it was pinned to.
	OwnerID   string
	ProjectID string
	// PresetsCovered is whether the digest includes the project's presets
	// (the closure has a place a preset is chosen), and Presets the ones it
	// covered: each by name and the hash of its definition.
	PresetsCovered bool
	Presets        []Preset
}

// Preset is one project preset a digest covers.
type Preset struct {
	Name        string
	ContentHash string
	// YAML is the definition as the pinned catalog holds it.
	YAML string
}

// Root is the workflow itself.
func (c *Closure) Root() *Definition { return &c.Defs[0] }

// runContextOf is the context a run resolves its workflows in: its chat's,
// by the rules a run's own workflow load uses (workflowsource.ChatOptions).
// found is false when there is no such run or chat; any other failure to read
// is an error, never a default.
func (s *Service) runContextOf(ctx context.Context, runID string) (rc core.GrantRequestContext, found bool, err error) {
	if runID == "" {
		return rc, false, nil
	}
	run, err := s.deps.Runs.LoadWorkflow(ctx, runID)
	switch {
	case err != nil && svcerr.IsNotFound(err), err == nil && run == nil:
		return rc, false, nil
	case err != nil:
		return rc, false, err
	}
	chat, err := s.deps.Chats.GetChat(ctx, run.ChatID)
	switch {
	case err != nil && (errors.Is(err, core.ErrChatNotFound) || svcerr.IsNotFound(err)), err == nil && chat == nil:
		return rc, false, nil
	case err != nil:
		return rc, false, err
	}
	return contextOfChat(chat), true, nil
}

func contextOfChat(chat *core.Chat) core.GrantRequestContext {
	o := workflowsource.ChatOptions(chat)
	return core.GrantRequestContext{UserID: o.UserID, ProjectID: o.ProjectID, DaemonID: o.DaemonID, ProjectFirst: o.ProjectFirst, DraftRoot: o.DraftRoot}
}

// contextFor is the context a digest of p is computed in: the run's, when a
// run is named and found; else the project p names (a project workflow's own,
// or an account workflow's optional hint); a project workflow's children
// resolve project-first. An unreadable run is an error: it is never silently
// replaced by this default.
func (s *Service) contextFor(ctx context.Context, p core.GrantPrincipal, runID, projectHint string) (core.GrantRequestContext, error) {
	rc, found, err := s.runContextOf(ctx, runID)
	if err != nil {
		return rc, wrapRead(err)
	}
	if found {
		return rc, nil
	}
	rc = core.GrantRequestContext{ProjectID: projectHint}
	if p.Source == core.WorkflowSourceProject {
		rc.ProjectID, rc.ProjectFirst = p.ProjectID, true
	}
	return rc, nil
}

// closureOf computes p's closure digest by the rules a run's root load uses:
// workflowsource.Resolve for every ref, in rc (whose workflows, which
// project, which machine, which precedence), over the catalog a run starting
// now with that scope would pin, through closuredigest.StoreSource's
// frozen-only rules. The catalog is pinned afresh each time, never reused
// from the run that filed a request: the digest is of what a run would load
// now, which is what makes a changed workflow stale. A project's workflows are
// the machine's own catalog when rc names a machine, else the union of
// every machine's (workflowsource.Options.DaemonID). The digest is "" with a
// reason when it cannot be computed; err is a failure to READ and says
// nothing of the closure.
func (s *Service) closureOf(ctx context.Context, p core.GrantPrincipal, rc core.GrantRequestContext) (*Closure, error) {
	// The principal asked about has no digest yet (that is what is computed):
	// judge the rest of it.
	probe := p
	probe.Digest = "wfc1:probe"
	if err := probe.Validate(); err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	opts := workflowsource.Options{UserID: rc.UserID, ProjectID: rc.ProjectID, DaemonID: rc.DaemonID, ProjectFirst: rc.ProjectFirst, DraftRoot: rc.DraftRoot}
	var ref string
	var draft *core.WorkflowDraft
	switch p.Source {
	case core.WorkflowSourceAccount:
		d, err := s.deps.Drafts.LoadWorkflowDraft(ctx, p.WorkflowID)
		if err != nil {
			if svcerr.IsNotFound(err) {
				return nil, svcerr.NotFound("workflow")
			}
			return nil, err
		}
		draft = d
		// The workflow is its owner's, so its children resolve as theirs, as
		// a run of it does (only an owner runs a saved workflow).
		opts.UserID = d.UserID
		ref = d.Slug
	case core.WorkflowSourceProject:
		var err error
		ref, err = s.projectRef(ctx, p)
		if err != nil {
			return nil, err
		}
		opts.ProjectID = p.ProjectID
	default:
		return nil, svcerr.InvalidArgument("a workflow is an account or a project workflow")
	}
	if opts.ProjectID != "" {
		pin, err := s.deps.Pins.PinProjectCatalog(ctx, db.CatalogPinScope{
			ProjectID: opts.ProjectID, DaemonID: opts.DaemonID, UserID: opts.UserID, DraftRoot: workflowref.ProjectSlug(opts.DraftRoot),
		})
		if err != nil {
			return nil, err
		}
		opts.CatalogPin = pin
	}
	root, err := workflowsource.Resolve(ctx, s.deps.Source, opts, ref)
	if err != nil {
		var store *workflowsource.StoreError
		if errors.As(err, &store) {
			return nil, err
		}
		return &Closure{Reason: closuredigest.ReasonUnresolvable}, nil
	}
	// Shadowing never inherits a grant: the workflow named must be the one
	// the ref resolved to.
	switch p.Source {
	case core.WorkflowSourceAccount:
		if root.Source != workflowref.SourceUser {
			return &Closure{Reason: "shadowed"}, nil
		}
	case core.WorkflowSourceProject:
		if root.Source != workflowref.SourceProject || workflowref.ProjectRelative(root.Path) != p.Path {
			return &Closure{Reason: "shadowed"}, nil
		}
	}

	out := &Closure{Defs: []Definition{definitionOf(root, draft)}, Name: root.Workflow.GetName(), OwnerID: opts.UserID, ProjectID: opts.ProjectID}
	if draft != nil {
		out.Name = draft.Name
	}
	inner := closuredigest.StoreSource(s.deps.Source, opts)
	load := inner.Load
	inner.Load = func(ctx context.Context, ref string) (*workflowref.Resolved, error) {
		r, err := load(ctx, ref)
		if err == nil && r != nil && r.Source != workflowref.SourceBuiltin {
			out.Defs = append(out.Defs, definitionOf(r, nil))
		}
		return r, err
	}
	if presets := inner.Presets; presets != nil {
		inner.Presets = func(ctx context.Context) ([]cfg.StoredPreset, error) {
			out.PresetsCovered = true
			list, err := presets(ctx)
			for _, p := range list {
				out.Presets = append(out.Presets, Preset{Name: p.QualifiedName(), ContentHash: cfg.DefinitionHash([]byte(p.YAMLContent)), YAML: p.YAMLContent})
			}
			return list, err
		}
	}
	digest, reason, err := closuredigest.Compute(ctx, root, inner)
	if err != nil {
		return nil, err
	}
	out.Digest, out.Reason = digest, reason
	if digest == "" {
		out.PresetsCovered, out.Presets = false, nil
	}
	return out, nil
}

func definitionOf(r *workflowref.Resolved, draft *core.WorkflowDraft) Definition {
	d := Definition{Ref: r.Ref.Key(), Source: r.Source, YAML: string(r.YAML), Draft: draft, Resolved: r}
	if r.Source == workflowref.SourceProject {
		d.Path = workflowref.ProjectRelative(r.Path)
	}
	return d
}

// projectRef is the ref that addresses the project workflow p names, found by
// its file in the project's synced catalog.
func (s *Service) projectRef(ctx context.Context, p core.GrantPrincipal) (string, error) {
	index, err := workflowsource.ProjectIndex(ctx, s.deps.Source, p.ProjectID)
	if err != nil {
		return "", err
	}
	repo, rest, ok := workflowref.SplitRelativePath(p.Path)
	if !ok {
		return "", svcerr.InvalidArgument("the path is not a project workflow file")
	}
	location := rest
	if repo != "" {
		location = p.Path
	}
	entry := index.EntryAt(location)
	if entry == nil || entry.Problem != nil || entry.Address == "" {
		return "", svcerr.NotFound("workflow")
	}
	return workflowref.ProjectScheme + entry.Address, nil
}

// identityOf is who a workflow principal is, without its digest: the key a
// grant, a request and a read gate compare.
func identityOf(p core.GrantPrincipal) string {
	return strings.Join([]string{p.Kind, p.Source, p.WorkflowID, p.ProjectID, p.Path}, "\x00")
}
