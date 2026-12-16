// Copyright (c) 2025 Reliant Labs

package app

import (
	"log/slog"

	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// connectionGrants is the grants of host-pinned connections over repo
// (internal/connectiongrants): who may use a connection, the access
// requests and the digest an administrator reviews. It reads and writes
// nothing for a connection that is not host-pinned.
func connectionGrants(repo *db.Repo) (*connectiongrants.Service, error) {
	orm := repo.ORM()
	return connectiongrants.New(connectiongrants.Deps{
		Connections:    store.NewConnectionExtStore(orm),
		Grants:         store.NewConnectionGrantExtStore(orm),
		Requests:       store.NewConnectionGrantRequestExtStore(orm),
		Drafts:         store.NewWorkflowDraftExtStore(orm),
		Projects:       store.NewProjectExtStore(orm),
		Runs:           store.NewWorkflowExtStore(orm),
		Chats:          store.NewChatsWithActivityExtStore(orm),
		Source:         rowreads.WithRepo(repo),
		Pins:           repo,
		Tx:             repo,
		Cards:          repo,
		ApprovalWrites: approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)),
		Approvals:      store.NewApprovalExtStore(orm),
		Logger:         slog.Default(),
	})
}

// connectionGrantCards is approval.ConnectionGrantDecider over the grants
// service.
type connectionGrantCards struct{ *connectiongrants.Service }
