// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// workflowStatusDeps is the WorkflowStatusActivity's deps over a store: the
// repository's own rows, and the run records over its ORM handle when the store
// is (or wraps) a *db.TestDB. A mock store brings its own MockRunRecords.
func workflowStatusDeps(repo WorkflowStatusStore) WorkflowStatusDeps {
	d := WorkflowStatusDeps{Repo: repo}
	if w, ok := repo.(TransitionMessageWriter); ok {
		d.Messages = w
	}
	if o, ok := repo.(orm.Context); ok {
		d.MachinePause = store.NewChatExtStore(o)
		d.Triggers = NewTriggerReads(o)
		d.Runs = NewRunRecords(o)
		d.Workflows = NewWorkflowRuns(o)
		d.Attention = NewAttentionRecorder(o)
		d.Pauser = store.NewTriggerWritesExtStore(o)
		d.RunEvents = runevents.NewStore(o)
		d.Sources = store.NewWorkflowExtStore(o)
	}
	return d
}

// readRunSource is the workflow source recorded on run id's row.
func readRunSource(ctx context.Context, repo interface{ ORM() *orm.Client }, id string) (*db.RunWorkflowSource, error) {
	raw, err := store.GetWorkflowSourceJSON(ctx, repo.ORM(), id)
	if err != nil {
		return nil, err
	}
	return db.DecodeRunWorkflowSource(raw)
}

// workflowRunsOf is the workflow roles over repo's ORM handle: a *db.TestDB, or a
// fake embedding one.
func workflowRunsOf(repo interface{ ORM() *orm.Client }) WorkflowRuns {
	return NewWorkflowRuns(repo.ORM())
}

// dbRepoOf is the *db.TestDB behind repo: the repo itself, or the one a test
// fake embeds. nil for a store with no database.
func dbRepoOf(repo any) *db.TestDB {
	switch r := repo.(type) {
	case *db.TestDB:
		return r
	case rowreads.Repo:
		d, _ := r.Context.(*db.TestDB)
		return d
	case *attemptCountingRepo:
		d, _ := r.Context.(*db.TestDB)
		return d
	}
	return nil
}

// approvalCreateDeps wires the approval lookup through the generated store.
func approvalCreateDeps(repo ApprovalCreateStore) ApprovalCreateDeps {
	d := ApprovalCreateDeps{Repo: repo}
	if r := dbRepoOf(repo); r != nil && r.ORM() != nil {
		d.ApprovalWrites = approvalwrite.NewFromRepo(r, db.ChatActivity(r))
	}
	if o, ok := repo.(orm.Context); ok {
		d.Approvals = store.NewApprovalExtStore(o)
		d.RunEvents = runevents.NewStore(o)
	}
	return d
}

// workspaceRowsOf is the workspace rows over repo's ORM handle: a *db.TestDB, or
// a fake embedding one. Anything else (a mock store, nil) has no database, so
// there are no rows to read.
func workspaceRowsOf(repo any) WorkspaceRows {
	if o, ok := repo.(orm.Context); ok {
		return NewWorkspaceRows(o)
	}
	return nil
}

// toolCallsOf is the tool-call roles over repo's ORM handle: a *db.TestDB, or a
// fake embedding one. Anything else (a mock store, nil) has no database, so
// there are no tool-call rows to read.
func toolCallsOf(repo any) ToolCalls {
	if o, ok := repo.(orm.Context); ok {
		return NewToolCalls(o)
	}
	return nil
}
