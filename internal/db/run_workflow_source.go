package db

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/store"
)

// RunSourceKind is where a run's project definitions came from.
type RunSourceKind string

const (
	// RunSourceMachine is one machine's synced files: the run's machine, or
	// the one its trigger was admitted against.
	RunSourceMachine RunSourceKind = "machine"
	// RunSourceUnion is every machine's synced files, the newest push of each
	// file winning: a run with no machine, or on one that never synced the
	// project.
	RunSourceUnion RunSourceKind = "union"
	// RunSourceNone is a run with no project: it resolves builtins and its
	// owner's account workflows only.
	RunSourceNone RunSourceKind = "none"
)

// RunWorkflowSource is where a run's definitions come from (#1829 stage 1c),
// as the run's root load describes it and its "started" status records it:
// the catalog the load pinned, which every later load of the run (children,
// presets, loop bodies, a restart) reads. A root load that carries the run's
// pin (a continue-as-new successor, a restart from a checkpoint) records the
// same source again, which changes nothing; a successor that starts the
// definitions afresh (a late wake) pins anew and records its own. It is a
// copy of what the pin names, so it outlives the pinned snapshot.
//
// Later sources (a git commit, a published version) are new kinds; a reader
// that does not know a kind still reads its pin and root.
type RunWorkflowSource struct {
	Kind RunSourceKind `json:"kind"`
	// CatalogPin names the catalog snapshot every load of the run resolves
	// its project workflows and presets against (workflow_catalog_snapshots;
	// db.Repo.PinProjectCatalog). Empty for RunSourceNone.
	CatalogPin string `json:"catalog_pin,omitempty"`
	// DaemonID is the machine whose files the catalog holds
	// (RunSourceMachine only).
	DaemonID string `json:"daemon_id,omitempty"`
	// Repos is the git state DaemonID's files were synced from, as the
	// machine reported it; nil when it reported none.
	Repos []config.SyncedRepoState `json:"repos,omitempty"`
	// Root is the definition the run's root ref resolved to.
	Root RunRootDefinition `json:"root"`
	// ApprovalDecider is the root definition's `approval.decider`
	// (Workflow.approval, Reliant Engine §4.4): "end_user", "org_member", or
	// "" when it declares none. It governs every approval of the run, and the
	// API reads it here when one is decided (store.RunApprovalDeciders).
	ApprovalDecider string `json:"approval_decider,omitempty"`
}

// The values of RunWorkflowSource.ApprovalDecider, and of a workflow's
// `approval.decider`.
const (
	// ApprovalDeciderEndUser is today's rules, and the default: the chat's
	// owner decides in the app, and an Engine run's end user through Engine.
	ApprovalDeciderEndUser = "end_user"
	// ApprovalDeciderOrgMember is a live member of the run's org, as a
	// person in the app; Engine refuses its end users.
	ApprovalDeciderOrgMember = "org_member"
)

// RunRootDefinition is the definition a run's root ref resolved to.
type RunRootDefinition struct {
	// Ref is the workflow ref the run started with.
	Ref string `json:"ref"`
	// Source is where it resolved: "builtin", "project" or "user"
	// (workflowref.Source).
	Source string `json:"source"`
	// Path is the project workflow's file, relative to the project root
	// (Source "project" only).
	Path string `json:"path,omitempty"`
	// ContentHash is config.DefinitionHash of the definition's raw bytes.
	ContentHash string `json:"content_hash,omitempty"`
	// ClosureDigest is the digest of the root definition and every workflow
	// it runs, resolved from the run's catalog pin. Empty when it was not
	// computed, or cannot be (a sub-workflow chosen at run time).
	ClosureDigest string `json:"closure_digest,omitempty"`
	// ClosureReason is why ClosureDigest is empty (closuredigest.Reason*), or
	// "source_unavailable" when the source could not be described at all. A
	// grant is refused with it. Empty when there is a digest.
	ClosureReason string `json:"closure_reason,omitempty"`
	// ProjectID is the project the run's chat belongs to, as the root load
	// resolved against it. A grant for a project file binds it.
	ProjectID string `json:"project_id,omitempty"`
	// DraftID is the account workflow's id (Source "user" only): the saved
	// workflow whose bytes the root load parsed. A grant for an account
	// workflow binds it, not the slug the ref names. Empty when it could not
	// be pinned to those bytes.
	DraftID string `json:"draft_id,omitempty"`
}

// RecordRunWorkflowSource stores where a run's definitions come from.
// changed is false when the run already recorded exactly this source, or
// when no run has this id.
func (r *Repo) RecordRunWorkflowSource(ctx context.Context, workflowID string, src RunWorkflowSource) (changed bool, err error) {
	if workflowID == "" {
		return false, fmt.Errorf("workflow ID cannot be empty")
	}
	encoded, err := json.Marshal(src)
	if err != nil {
		return false, fmt.Errorf("encode the workflow source of run %s: %w", workflowID, err)
	}
	return store.RecordWorkflowSource(ctx, r.ORM(), workflowID, string(encoded))
}

// GetRunWorkflowSource is where a run's definitions come from; nil when the
// run recorded none (it started before runs recorded one).
func (r *Repo) GetRunWorkflowSource(ctx context.Context, workflowID string) (*RunWorkflowSource, error) {
	raw, err := store.GetWorkflowSourceJSON(ctx, r.ORM(), workflowID)
	if err != nil || raw == nil {
		return nil, err
	}
	var src RunWorkflowSource
	if err := json.Unmarshal([]byte(*raw), &src); err != nil {
		return nil, fmt.Errorf("read the workflow source of run %s: %w", workflowID, err)
	}
	return &src, nil
}
