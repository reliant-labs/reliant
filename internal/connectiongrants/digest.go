// Copyright (c) 2025 Reliant Labs

package connectiongrants

import (
	"context"
	"errors"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

// runContext is what a workflow's closure resolves against: whose account
// workflows, in which project, on which machine's catalog. A run decides it
// (its chat); a grant made with no run names at most a project.
type runContext struct {
	userID    string
	projectID string
	daemonID  string
}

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
}

// Root is the workflow itself.
func (c *Closure) Root() *Definition { return &c.Defs[0] }

func (s *Service) runContextOf(ctx context.Context, runID string) (runContext, bool) {
	if runID == "" {
		return runContext{}, false
	}
	run, err := s.deps.Runs.LoadWorkflow(ctx, runID)
	if err != nil || run == nil {
		return runContext{}, false
	}
	chat, err := s.deps.Chats.GetChatRow(ctx, run.ChatID)
	if err != nil || chat == nil {
		return runContext{}, false
	}
	rc := runContext{userID: chat.UserID, projectID: chat.ProjectID}
	if !chat.NoMachine && chat.ActiveDaemonID != nil {
		rc.daemonID = *chat.ActiveDaemonID
	}
	return rc, true
}

// contextFor is the context a digest of p is computed in: the run's, when a
// run is named and found; else the project p names (a project workflow's
// own, or an account workflow's optional hint) and no one's account
// workflows but the workflow owner's.
func (s *Service) contextFor(ctx context.Context, p core.GrantPrincipal, runID, projectHint string) runContext {
	if rc, ok := s.runContextOf(ctx, runID); ok {
		return rc
	}
	rc := runContext{projectID: projectHint}
	if p.Source == core.WorkflowSourceProject {
		rc.projectID = p.ProjectID
	}
	return rc
}

// closureOf computes p's closure digest by the rules a run's root load uses:
// workflowsource.Resolve for every ref, over the catalog a run starting now
// would pin, through closuredigest.StoreSource's frozen-only rules. The
// digest is "" with a reason when it cannot be computed; err is a failure to
// READ and says nothing of the closure.
func (s *Service) closureOf(ctx context.Context, p core.GrantPrincipal, rc runContext) (*Closure, error) {
	if err := p.Validate(); err != nil && p.Digest == "" {
		// A principal asked about carries no digest yet: judge the rest.
		probe := p
		probe.Digest = "wfc1:probe"
		if err := probe.Validate(); err != nil {
			return nil, svcerr.InvalidArgument(err.Error())
		}
	}
	opts := workflowsource.Options{UserID: rc.userID, ProjectID: rc.projectID, DaemonID: rc.daemonID}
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
		ref, err = s.projectRef(ctx, p, rc.projectID)
		if err != nil {
			return nil, err
		}
		opts.ProjectID = p.ProjectID
		opts.ProjectFirst = true
	default:
		return nil, svcerr.InvalidArgument("a workflow is an account or a project workflow")
	}
	if opts.ProjectID != "" {
		pin, err := s.deps.Pins.PinProjectCatalog(ctx, db.CatalogPinScope{ProjectID: opts.ProjectID, DaemonID: opts.DaemonID, UserID: opts.UserID})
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
	digest, reason, err := closuredigest.Compute(ctx, root, inner)
	if err != nil {
		return nil, err
	}
	out.Digest, out.Reason = digest, reason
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
func (s *Service) projectRef(ctx context.Context, p core.GrantPrincipal, projectID string) (string, error) {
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
	_ = projectID
	return workflowref.ProjectScheme + entry.Address, nil
}

// identityOf is who a workflow principal is, without its digest: the key a
// grant, a request and a read gate compare.
func identityOf(p core.GrantPrincipal) string {
	return strings.Join([]string{p.Kind, p.Source, p.WorkflowID, p.ProjectID, p.Path}, "\x00")
}
