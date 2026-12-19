// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"log/slog"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/approval"
	"github.com/reliant-labs/reliant/internal/handlers/inbox"
	"github.com/reliant-labs/reliant/internal/handlers/trigger"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/secretrequests"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// secretRequests is the requests of workflows to use a secret of the hosted
// secret store (internal/secretrequests): filed at control-plane as the
// asking person, with a token authority mints for them; decided there by an
// owner or admin of the organization, as themselves. nil when there is no
// control plane, or no authority or client to reach it: every consumer then
// says secret requests are unavailable.
func secretRequests(repo catalogreads.DB, pub core.UpdatePublisher, pins catalogpin.Service, authority tokenauthority.Authority, cp controlplane.Service) *secretrequests.Service {
	if repo == nil || authority == nil || cp == nil {
		return nil
	}
	versions, err := connectionGrants(repo, pub, pins)
	if err != nil {
		slog.Default().Warn("secret requests are DISABLED: the workflow version reader could not be built", "error", err)
		return nil
	}
	orm := repo
	svc, err := secretrequests.New(secretrequests.Deps{
		Minter:         authority,
		ControlPlane:   cp,
		Cards:          rowreads.Publishing(repo, pub),
		ApprovalWrites: approvalwrite.NewFromRepo(repo, activityOver(repo, pub)),
		Approvals:      store.NewApprovalExtStore(orm),
		Tx:             repo,
		Runs:           store.NewWorkflowExtStore(orm),
		Chats:          store.NewChatsWithActivityExtStore(orm),
		Sources:        store.NewWorkflowExtStore(orm),
		Drafts:         store.NewWorkflowDraftExtStore(orm),
		Versions:       versions,
		OrgAdmin:       authz.RequireOrgAdmin,
		Logger:         slog.Default(),
	})
	if err != nil {
		slog.Default().Warn("secret requests are DISABLED", "error", err)
		return nil
	}
	return svc
}

// workerSecretRequests is secretRequests for the worker: its own token
// authority over the control plane cfg names, and cp (signed as the internal
// service, for the admins' email). nil when self-hosted.
func workerSecretRequests(repo catalogreads.DB, pub core.UpdatePublisher, pins catalogpin.Service, cfg *configv1.ControlPlaneConfig, cp controlplane.Service) *secretrequests.Service {
	if !ControlPlaneEndpoint(cfg).Hosted() || cp == nil || repo == nil {
		return nil
	}
	authority, mode, err := tokenauthority.New(tokenauthority.Deps{ControlPlane: cfg, DB: repo})
	if err != nil || mode != tokenauthority.ModeControlPlane {
		slog.Default().Warn("secret requests are DISABLED on this worker: no control-plane token authority", "error", err)
		return nil
	}
	return secretRequests(repo, pub, pins, authority, cp)
}

// secretRequester is request_credential's tools.SecretRequester over the
// service.
type secretRequester struct{ svc *secretrequests.Service }

func (r secretRequester) RequestSecret(ctx context.Context, in tools.SecretRequest) (tools.SecretRequestFiled, error) {
	f, err := r.svc.FileForAgent(ctx, secretrequests.AgentInput{
		UserID: in.UserID, OrgID: in.OrgID, ChatID: in.ChatID, ProjectID: in.ProjectID,
		Environment: in.Environment, SecretName: in.SecretName,
		WorkflowID: in.WorkflowID, WorkflowPath: in.WorkflowPath, Hosts: in.Hosts, Reason: in.Reason,
	})
	if err != nil {
		return tools.SecretRequestFiled{}, err
	}
	return tools.SecretRequestFiled{RequestID: f.RequestID, Created: f.Created, Status: f.Status, ExpiresAt: f.ExpiresAt}, nil
}

// FileDeclaredSecrets files a saved workflow's mint: and request: asks
// (tools.DeclaredSecretFiler).
func (r secretRequester) FileDeclaredSecrets(ctx context.Context, in tools.DeclaredSecrets) ([]tools.DeclaredSecretFiled, error) {
	results, err := r.svc.FileDeclared(ctx, secretrequests.DeclaredInput{
		UserID: in.UserID, OrgID: in.OrgID, ChatID: in.ChatID, ProjectID: in.ProjectID,
		WorkflowID: in.WorkflowID, SavedVersion: in.SavedVersion, ToolCallID: in.ToolCallID, Asks: in.Asks,
	})
	if err != nil {
		return nil, err
	}
	out := make([]tools.DeclaredSecretFiled, 0, len(results))
	for _, res := range results {
		f := tools.DeclaredSecretFiled{Name: res.Ask.Name, Err: res.Err}
		if res.Filed != nil {
			f.RequestID, f.Satisfied, f.Created = res.Filed.RequestID, res.Filed.Satisfied, res.Filed.Created
		}
		out = append(out, f)
	}
	return out, nil
}

// toolSecretRequester is svc as request_credential's requester: an untyped
// nil when there is none.
func toolSecretRequester(svc *secretrequests.Service) tools.SecretRequester {
	if svc == nil {
		return nil
	}
	return secretRequester{svc}
}

// workerSecretRequestFiler is svc as the action step's filer: an untyped nil
// when there is none.
func workerSecretRequestFiler(svc *secretrequests.Service) handlers.SecretRequestFiler {
	if svc == nil {
		return nil
	}
	return svc
}

// approvalSecretRequests is svc as the approval service's reconciler: an
// untyped nil when there is none.
func approvalSecretRequests(svc *secretrequests.Service) approval.SecretRequestReconciler {
	if svc == nil {
		return nil
	}
	return svc
}

// inboxSecretRequests is svc as the Inbox's lister: an untyped nil when
// there is none.
func inboxSecretRequests(svc *secretrequests.Service) inbox.SecretRequests {
	if svc == nil {
		return nil
	}
	return svc
}

// triggerSecretAsks is svc as EnableWorkflow's filer: an untyped nil when
// there is none.
func triggerSecretAsks(svc *secretrequests.Service) trigger.SecretAskFiler {
	if svc == nil {
		return nil
	}
	return svc
}
