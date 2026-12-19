// Copyright (c) 2025 Reliant Labs
package db

import (
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdrafts"
)

// The sentinels and row shapes callers name through package db: each is the
// owning package's, re-exported under the name its callers already use.

// ErrDaemonOwnedByAnotherUser is returned when a daemon write names an id whose
// row (or attachment) already belongs to a different user. Ownership is
// immutable once the row exists.
var ErrDaemonOwnedByAnotherUser = svcerr.PermissionDenied("daemon is owned by another user")

// ErrDaemonRequiresBoundToken is returned when an unbound write (a daemon
// connecting with a login token) names an id its owner's row reserves for
// daemon-bound credentials (Daemon.RequiresBoundToken).
var ErrDaemonRequiresBoundToken = svcerr.PermissionDenied("daemon id is reserved for daemon-bound credentials")

// ChatMove is a chat's move to another project (chatwrite.Service.MoveChatToProject).
type ChatMove = store.ChatMove

// HandledNodeFailure is a node of an ended run whose last attempt failed.
type HandledNodeFailure = store.HandledNodeFailure

// OrgRead is the org a write's decision read from one row (store.OrgRead):
// the write re-checks it under its owner's org lock.
type OrgRead = store.OrgRead

// ErrOrgChanged refuses a write whose org decision a backfill changed before
// it committed (store.ErrOrgChanged).
var ErrOrgChanged = store.ErrOrgChanged

// ErrWorkflowSlugTaken reports that the owner already has a workflow with the
// slug (workflowdrafts.ErrSlugTaken).
var ErrWorkflowSlugTaken = workflowdrafts.ErrSlugTaken

// ErrWorkflowDraftVersionConflict reports that a draft was written since the
// version the caller read (workflowdrafts.ErrVersionConflict).
var ErrWorkflowDraftVersionConflict = workflowdrafts.ErrVersionConflict

// WorkflowDraftsBySlug is one user's drafts of a set of slugs
// (workflowdrafts.DraftsBySlug).
type WorkflowDraftsBySlug = workflowdrafts.DraftsBySlug
