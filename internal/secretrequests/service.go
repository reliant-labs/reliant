// Copyright (c) 2025 Reliant Labs

// Package secretrequests is how a workflow asks for a secret of the hosted
// secret store and an organization's owner or admin answers, with one press
// (research design-approval-minted-credentials.md §5, PR R2).
//
// control-plane owns the request (SecretStoreService.RequestCredential,
// credential_requests): an agent's request_credential, or a workflow step
// whose secret control-plane refused because the workflow is not on the
// secret's access list, files one there, as the person whose chat or run
// asked, with a short-lived token minted for that person in that run's
// organization. Reliant then raises a card in the chat that asked (an
// informational approval, min_role org_admin), lists it in the Inbox of the
// organization's owners and admins, and asks control-plane to email them.
//
// Only a person decides, and that is control-plane's to prove: the approver's
// browser calls DecideCredentialRequest at control-plane with the approver's
// own sign-in session (control-plane refuses every token, a personal one
// included), with step-up on a protected environment. Reliant never holds or
// forwards a credential that can decide. Approve or Deny on the card then
// reads the request's state back from control-plane (Reconcile) and closes
// the card to what control-plane says, never to what the caller claims.
//
//forge:exclude-contract: hand-built over consumer-declared interfaces by internal/app; its callers declare the slice they use
package secretrequests

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The error reasons a refusal carries (x-forge-error-reason).
const (
	// ReasonStillPending: Approve or Deny on a card whose request
	// control-plane still holds as pending. The person decides it at
	// control-plane first (the app's card does that, as them).
	ReasonStillPending = "secret_request_still_pending"
	// ReasonUnavailable: secret requests need a control plane.
	ReasonUnavailable = "secret_request_unavailable"
)

// filerTokenTTL is how long the token a request is filed or read with lives.
const filerTokenTTL = 5 * time.Minute

// filerTokenName names that token: Rotate keeps one live row per person and
// organization.
const filerTokenName = "Reliant: secret requests (server)"

// filerTokenScopes is the token's authority. Filing and reading one's own
// requests needs no scope at control-plane; a token needs at least one, and
// obs:read is every member's.
var filerTokenScopes = []fat.Scope{fat.ScopeObsRead}

// Minter mints a short-lived token acting as a person in an organization.
// tokenauthority.Authority satisfies it.
type Minter interface {
	MintForUser(ctx context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error)
}

// ControlPlane files and reads credential requests, and emails an
// organization's admins. controlplane.Service satisfies it.
type ControlPlane interface {
	RequestCredential(ctx context.Context, token string, in controlplane.CredentialRequestInput) (controlplane.CredentialRequest, bool, error)
	GetCredentialRequest(ctx context.Context, token, environmentID, id string) (controlplane.CredentialRequest, error)
	NotifyOrgCredentialRequested(ctx context.Context, n controlplane.OrgCredentialRequestedNotice) (bool, error)
}

// ApprovalWriter raises and resolves the card, announcing the chat activity
// it changes. approvalwrite.Service satisfies it.
type ApprovalWriter interface {
	CreateApproval(ctx context.Context, approval *core.Approval) error
	UpdateApprovalStatus(ctx context.Context, id string, status int32, denialReason *string, actionTaken *string, metadata *string) error
}

// Cards marks a card's chat unread and announces the card on its feed.
// rowreads.Repo satisfies it.
type Cards interface {
	UpdateChatUnread(ctx context.Context, chatID string, unread bool, reason string) error
	CreateChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error
}

// Approvals reads cards. store.ApprovalExtStore satisfies it.
type Approvals interface {
	GetApproval(ctx context.Context, id string) (*core.Approval, error)
	GetApprovalByEntityID(ctx context.Context, entityID string) (*core.Approval, error)
	ListPendingSecretRequestCards(ctx context.Context, orgIDs []string, limit int) ([]*core.Approval, error)
}

// Tx runs a function in a transaction the stores join. *orm.Client satisfies
// it.
type Tx interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error
}

// Runs reads a run. store.WorkflowExtStore satisfies it.
type Runs interface {
	LoadWorkflow(ctx context.Context, id string) (*core.Workflow, error)
}

// Chats reads a chat. store.ChatsWithActivityExtStore satisfies it.
type Chats interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
}

// Sources reads where a run's definitions came from: the db.RunWorkflowSource
// JSON on its workflows row (db.DecodeRunWorkflowSource).
// store.WorkflowExtStore satisfies it.
type Sources interface {
	GetWorkflowSourceJSON(ctx context.Context, id string) (*string, error)
}

// Drafts reads saved workflows. store.WorkflowDraftExtStore satisfies it.
type Drafts interface {
	LoadWorkflowDraft(ctx context.Context, id string) (*core.WorkflowDraft, error)
	FindWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*core.WorkflowDraft, error)
}

// Versions computes a workflow's current version.
// *connectiongrants.Service satisfies it.
type Versions interface {
	WorkflowVersionOf(ctx context.Context, p core.GrantPrincipal, projectHint string) (connectiongrants.WorkflowVersion, error)
}

// Deps are the collaborators.
type Deps struct {
	Minter       Minter
	ControlPlane ControlPlane
	Cards        Cards
	// ApprovalWrites raises and closes the cards (approvalwrite.Service).
	ApprovalWrites ApprovalWriter
	Approvals      Approvals
	Tx             Tx
	Runs           Runs
	Chats          Chats
	// Sources and Drafts name the workflow of a refused run (FileRefusal).
	// forge:optional-dep
	Sources Sources
	// forge:optional-dep
	Drafts Drafts
	// Versions pins the workflow an agent names (File with a principal and
	// no digest).
	// forge:optional-dep
	Versions Versions
	// OrgAdmin judges, live, that userID is an owner or admin of orgID as a
	// person: authz.RequireOrgAdmin.
	OrgAdmin func(ctx context.Context, userID, orgID string) error
	// forge:optional-dep
	Logger *slog.Logger
	// forge:optional-dep
	Now func() time.Time
}

// Service files credential requests, shows them, and closes their cards.
type Service struct {
	deps Deps
	log  *slog.Logger
}

// New returns the service over deps.
func New(deps Deps) (*Service, error) {
	switch {
	case deps.Minter == nil, deps.ControlPlane == nil, deps.Cards == nil, deps.ApprovalWrites == nil, deps.Approvals == nil, deps.Tx == nil,
		deps.Runs == nil, deps.Chats == nil, deps.OrgAdmin == nil:
		return nil, errors.New("secretrequests: Minter, ControlPlane, Cards, ApprovalWrites, Approvals, Tx, Runs, Chats and OrgAdmin are required")
	}
	log := deps.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{deps: deps, log: log.With("component", "secret_requests")}, nil
}

func (s *Service) now() time.Time {
	if s.deps.Now == nil {
		return time.Now().UTC()
	}
	return s.deps.Now().UTC()
}

// token mints the short-lived token userID files and reads orgID's requests
// with. control-plane clips it to what the person holds there, and refuses
// one for an organization they are not a live member of.
func (s *Service) token(ctx context.Context, userID, orgID string) (string, error) {
	expires := s.now().Add(filerTokenTTL)
	minted, err := s.deps.Minter.MintForUser(ctx, accesstokenclient.MintRequest{
		UserID: userID, OrgID: orgID, Name: filerTokenName, Scopes: filerTokenScopes, ExpiresAt: &expires, Rotate: true,
	})
	if err != nil {
		return "", err
	}
	return minted.Plaintext, nil
}
