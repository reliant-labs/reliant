// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// request_credential lets an agent ask for a secret a workflow needs, instead
// of asking the person to create one by hand (research
// design-approval-minted-credentials.md §5.3, "Agent tool (R2)"). It FILES a
// control-plane credential request and nothing else: the request is inert,
// carries no value, and grants nothing until an owner or admin of the chat's
// organization approves it, with one press in their Inbox, as themselves at
// control-plane. The agent never sees a secret value, and never waits: the
// result says the request is pending.
//
// Approving it puts the named workflow, at its current version (its closure
// digest), on the secret's access list, pinned to the hosts named here.

const ToolRequestCredential = "request_credential"

//nolint:gosec // G101: a tool description that mentions secrets, holding none
const requestCredentialDescription = `Ask an owner or admin of this chat's organization to let a workflow use a secret from the hosted secret store. This only FILES a request: it never returns, creates or changes a secret, and grants nothing by itself. The request appears in the admins' Inbox (and they are emailed); one of them approves or denies it as themselves. Do not wait for the answer: tell the person the request is pending, and run the workflow again once it is approved.

Use it when a workflow step that uses a declared secret (secrets: in the workflow YAML, used in an http/request@1 header or credential: {secret: NAME}) is refused because the workflow is not allowed to use it, or before a new workflow's first run. A refused run files the same request by itself.

Name exactly one workflow: workflow_id for a saved (account) workflow, or workflow_path for a project workflow file (relative to the project root). The request is for the workflow's current version: an edit after approval needs a new request. hosts are the only hosts the secret may be sent to (exact host names, https on port 443, no wildcards): name only the API hosts the workflow calls with it.`

// RequestCredentialParams is request_credential's input.
type RequestCredentialParams struct {
	Environment  string   `json:"environment" jsonschema:"description=The environment the secret lives in, as the workflow's secrets: declaration names it: project/name (e.g. reliant/prod) or an environment id."`
	SecretName   string   `json:"secret_name" jsonschema:"description=The secret's name, e.g. ATTIO_SECRET."`
	WorkflowID   string   `json:"workflow_id,omitempty" jsonschema:"description=The saved (account) workflow that will use the secret. Give this or workflow_path."`
	WorkflowPath string   `json:"workflow_path,omitempty" jsonschema:"description=The project workflow file that will use the secret, relative to the project root (e.g. .reliant/workflows/crm-sync.yaml). Give this or workflow_id."`
	Hosts        []string `json:"hosts" jsonschema:"description=The only hosts the secret may be sent to, 1 to 20 exact host names (e.g. api.attio.com)."`
	Reason       string   `json:"reason,omitempty" jsonschema:"description=Why the workflow needs it, in one or two plain sentences, shown to the admin who decides."`
}

// RequestCredentialMetadata is request_credential's structured result.
type RequestCredentialMetadata struct {
	RequestID string `json:"request_id,omitempty"`
	// Status is "pending" for a new request; an identical request already
	// filed is returned with its own status.
	Status string `json:"status,omitempty"`
	// Created is false when an identical request was already pending.
	Created   bool   `json:"created"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// SecretRequest is one agent request, with who asks taken from the calling
// chat, never from the model.
type SecretRequest struct {
	UserID, OrgID, ChatID, ProjectID string
	Environment, SecretName          string
	WorkflowID, WorkflowPath         string
	Hosts                            []string
	Reason                           string
}

// SecretRequestFiled is a filed request.
type SecretRequestFiled struct {
	RequestID string
	Created   bool
	Status    string
	ExpiresAt time.Time
}

// SecretRequester files an agent's secret request at control-plane, raises
// its card and tells the organization's admins. internal/app implements it
// over internal/secretrequests, which this package may not import.
type SecretRequester interface {
	RequestSecret(ctx context.Context, in SecretRequest) (SecretRequestFiled, error)
}

type requestCredentialTool struct {
	repo      runCallerStore
	requester SecretRequester
}

// NewRequestCredentialTool builds request_credential. A nil requester answers
// that secret requests are unavailable here (self-hosted, or the daemon
// runtime).
func NewRequestCredentialTool(repo runCallerStore, requester SecretRequester) Tool {
	return NewToolWrapper[RequestCredentialParams, ToolResponse](&requestCredentialTool{repo: repo, requester: requester})
}

func (t *requestCredentialTool) Name() string        { return ToolRequestCredential }
func (t *requestCredentialTool) Description() string { return requestCredentialDescription }

// RequiresPermission is false: filing is inert. The decision is a person's,
// at control-plane, never this call's.
func (t *requestCredentialTool) RequiresPermission(RequestCredentialParams) (bool, error) {
	return false, nil
}

func (t *requestCredentialTool) Execute(tc *rctx.ToolContext, p RequestCredentialParams) (ToolResponse, error) {
	if t.requester == nil {
		return NewTextErrorResponse("Secret requests are not available here: they need Reliant's hosted control plane."), nil
	}
	caller, failure := resolveRunCaller(tc, t.repo)
	if failure != nil {
		return *failure, nil
	}
	p.WorkflowID, p.WorkflowPath = strings.TrimSpace(p.WorkflowID), strings.TrimSpace(p.WorkflowPath)
	if (p.WorkflowID == "") == (p.WorkflowPath == "") {
		return NewTextErrorResponse("Name exactly one workflow: workflow_id (a saved workflow) or workflow_path (a project workflow file)."), nil
	}
	orgID := ptr.From(caller.chat.OrgID)
	if orgID == "" {
		return NewTextErrorResponse("This chat belongs to no organization, and a secret request is decided by an organization's owners and admins."), nil
	}
	filed, err := t.requester.RequestSecret(tc.Context, SecretRequest{
		UserID: caller.userID, OrgID: orgID, ChatID: caller.chat.ID, ProjectID: caller.chat.ProjectID,
		Environment: p.Environment, SecretName: strings.TrimSpace(p.SecretName),
		WorkflowID: p.WorkflowID, WorkflowPath: p.WorkflowPath, Hosts: p.Hosts, Reason: p.Reason,
	})
	if err != nil {
		return NewTextErrorResponse("The request was not filed: " + requestErrorText(err)), nil
	}
	meta := RequestCredentialMetadata{RequestID: filed.RequestID, Status: filed.Status, Created: filed.Created}
	if !filed.ExpiresAt.IsZero() {
		meta.ExpiresAt = filed.ExpiresAt.UTC().Format(time.RFC3339)
	}
	text := fmt.Sprintf("Filed request %s: %s may be used by the workflow once an owner or admin of the organization approves it in their Inbox. It is pending; nothing was granted yet.", filed.RequestID, p.SecretName)
	if !filed.Created {
		text = fmt.Sprintf("An identical request (%s) was already filed; its status is %s. Nothing new was filed.", filed.RequestID, filed.Status)
	}
	return WithResponseMetadata(NewTextResponse(text), meta), nil
}

// requestErrorText is what the model is told of a refused request: the
// refusal's own words for a caller-correctable one (an unknown environment, a
// malformed host, too many pending requests), and a generic line otherwise.
func requestErrorText(err error) string {
	switch svcerr.Code(err) {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeFailedPrecondition,
		connect.CodePermissionDenied, connect.CodeResourceExhausted, connect.CodeAlreadyExists:
		if msg := svcerr.ToConnect(err).Message(); msg != "" {
			return msg
		}
	}
	return "the control plane could not take it right now; try again later"
}
