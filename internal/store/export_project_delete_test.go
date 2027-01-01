// Copyright (c) 2025 Reliant Labs
package store

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"
)

// DeleteUserProjectInSlices is DeleteUserProject with its thinning slices
// sized messages and rows, so a test crosses slice boundaries with a few
// rows.
func DeleteUserProjectInSlices(ctx context.Context, db orm.Context, id, userID string, messages, rows int) error {
	sizes := defaultProjectDeleteSizes
	sizes.messages, sizes.rows = messages, rows
	return deleteUserProject(ctx, db, id, userID, nil, sizes)
}

// DeleteClaimedProjectInSlices is DeleteClaimedProject with slices of rows.
// before runs ahead of each of the purge's transactions and of the renewal in
// front of it, once the transaction before it is committed.
func DeleteClaimedProjectInSlices(ctx context.Context, db orm.Context, hold *ProjectPurgeHold, rows int, before func()) error {
	sizes := defaultProjectDeleteSizes
	sizes.rows = rows
	return deleteUserProject(ctx, beforeTxDB{heldDB{db, hold}, before}, hold.claim.ProjectID, hold.claim.OwnerUserID, hold, sizes)
}

type beforeTxDB struct {
	orm.Context
	before func()
}

func (d beforeTxDB) RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error {
	d.before()
	return d.Context.RunTx(ctx, policy, f)
}

// WorktreeUpdateSliceSQL removes a slice of the updates that name a project's
// worktrees: ?0 the project, ?1 the slice's rows.
const WorktreeUpdateSliceSQL = worktreeUpdateSliceSQL

// ChatIndexTx is the transaction each thinning slice of a project's delete, and
// each batch of its chats and worktrees, runs in.
func ChatIndexTx(ctx context.Context, db orm.Context, f func(ctx context.Context) error) error {
	return chatIndexTx(ctx, db, f)
}

// ProjectDeleteSliceSQL is the statement of each thinning slice by what it
// removes: ?0 a batch's chats, ?1 the slice's rows, ?2 the project.
func ProjectDeleteSliceSQL() map[string]string {
	out := map[string]string{"messages": listMessageSliceSQL}
	for _, step := range chatThinSteps {
		out[step.name] = step.sql
	}
	return out
}

// ProjectDeleteBatchSQL is each statement of a chat batch's own transaction by
// what it removes: ?0 the batch's chats. A chat deleted on its own
// (RemoveChat) runs the same statements, with SingleChatPurgeSQL's in place of
// projectChatPurgeSteps'.
func ProjectDeleteBatchSQL() map[string]string {
	out := map[string]string{"chats": deleteChatsSQL}
	for _, step := range append(chatPurgeSteps[:len(chatPurgeSteps):len(chatPurgeSteps)], projectChatPurgeSteps...) {
		out[step.name] = step.sql
	}
	return out
}

// ProjectDeleteMessageSliceSQL is each statement of a message slice by what it
// removes: ?0 the slice's messages.
func ProjectDeleteMessageSliceSQL() map[string]string {
	out := map[string]string{}
	for _, step := range messageThinSteps {
		out[step.name] = step.sql
	}
	return out
}

// SingleChatPurgeSQL is each statement only a chat deleted on its own runs, by
// what it removes: ?0 the chat.
func SingleChatPurgeSQL() map[string]string {
	out := map[string]string{}
	for _, step := range singleChatPurgeSteps {
		out[step.name] = step.sql
	}
	return out
}

// SetProjectDeleteAfterThin installs f as the hook DeleteUserProject runs
// between thinning a batch of chats and deleting it, and returns the restore.
// f gets every delete's project id; a test acts only on its own.
func SetProjectDeleteAfterThin(f func(ctx context.Context, projectID string)) (restore func()) {
	prev := projectDeleteAfterThin.Swap(&f)
	return func() { projectDeleteAfterThin.Store(prev) }
}

// SetProjectDeleteBeforeFinal installs f as the hook DeleteUserProject runs
// between its batch loops and the project row's transaction, for the external
// tests, and returns the restore. f gets every delete's project id; a test
// acts only on its own.
func SetProjectDeleteBeforeFinal(f func(ctx context.Context, projectID string)) (restore func()) {
	prev := projectDeleteBeforeFinal.Swap(&f)
	return func() { projectDeleteBeforeFinal.Store(prev) }
}

// DigestEventKey is the digest form of a trigger event's key.
var DigestEventKey = digestEventKey
