// Copyright (c) 2025 Reliant Labs

package app

import (
	"log/slog"

	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
)

// connectionGrants is the grants of host-pinned connections over repo
// (internal/connectiongrants): who may use a connection, the access
// requests and the digest an administrator reviews. It reads and writes
// nothing for a connection that is not host-pinned.
func connectionGrants(repo catalogreads.DB, pub core.UpdatePublisher, pins catalogpin.Service) (*connectiongrants.Service, error) {
	orm := repo
	return connectiongrants.New(connectiongrants.Deps{
		Connections:    store.NewConnectionExtStore(orm),
		Grants:         store.NewConnectionGrantExtStore(orm),
		Requests:       store.NewConnectionGrantRequestExtStore(orm),
		Drafts:         store.NewWorkflowDraftExtStore(orm),
		Projects:       store.NewProjectExtStore(orm),
		Runs:           store.NewWorkflowExtStore(orm),
		Chats:          store.NewChatsWithActivityExtStore(orm),
		Source:         catalogpin.Publishing(repo, pins, pub),
		Pins:           pins,
		Tx:             repo,
		Cards:          rowreads.Publishing(repo, pub),
		ApprovalWrites: approvalwrite.NewFromRepo(repo, activityOver(repo, pub)),
		Approvals:      store.NewApprovalExtStore(orm),
		Logger:         slog.Default(),
	})
}

// connectionGrantCards is approval.ConnectionGrantDecider over the grants
// service.
type connectionGrantCards struct{ *connectiongrants.Service }

// launchWorkflows is the trigger declarations resolved over repo: a firing
// pins its catalog, and every later read of the firing reads that pin,
// through pins (catalogpin).
func launchWorkflows(repo catalogreads.DB, pub core.UpdatePublisher, pins catalogpin.Service) triggers.LaunchWorkflows {
	return triggers.LaunchWorkflows{Repo: catalogpin.Publishing(repo, pins, pub), Pinner: pins}
}
