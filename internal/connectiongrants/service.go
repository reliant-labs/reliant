// Copyright (c) 2025 Reliant Labs

// Package connectiongrants is who may use a grants-mode connection, and how
// that is decided: an administrator grants one version of a workflow (a
// closure digest), a run that is refused files a request, and an
// administrator approves exactly what they reviewed.
//
// Every entry point derives the connection's owner from the connection's own
// row and judges the caller against THAT owner (an organization's owners and
// admins, signed in as people; the connection's owner for a personal one).
// Nothing a request names (an organization, a request or grant id) is trusted
// further than the connection it resolves to.
//
//forge:exclude-contract: hand-built over consumer-declared interfaces by internal/app; its callers declare the slice they use
package connectiongrants

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

// The error reasons a refusal carries (x-forge-error-reason).
const (
	// ReasonDigestChanged: the workflow's current digest is not the one the
	// administrator reviewed.
	ReasonDigestChanged = "connection_grant_digest_changed"
	// ReasonRequestStale: the workflow changed after the request was made.
	ReasonRequestStale = "connection_grant_request_stale"
	// ReasonReviewedDigestMismatch: the digest the administrator reviewed is
	// not the request's, or not the workflow's current one.
	ReasonReviewedDigestMismatch = "connection_grant_reviewed_digest_mismatch"
	// ReasonDigestUnavailable: the workflow has no digest, so it cannot be
	// granted (it runs workflows chosen at run time, for one).
	ReasonDigestUnavailable = "connection_grant_digest_unavailable"
	// ReasonReviewRequired: an approval names no reviewed digest. A request is
	// approved only against the version the administrator was shown.
	ReasonReviewRequired = "connection_grant_review_required"
)

// Store reads and writes, each declared by the one thing this package asks.

// ConnectionStore reads connections. store.ConnectionExtStore satisfies it.
type ConnectionStore interface {
	// GetLiveConnection reads a live connection whoever owns it.
	GetLiveConnection(ctx context.Context, id string) (*core.Connection, error)
	ListOwnedConnections(ctx context.Context, owner core.ConnectionOwner, integrationID string) ([]*core.Connection, error)
}

// GrantStore is the grants. store.ConnectionGrantExtStore satisfies it.
type GrantStore interface {
	CreateGrant(ctx context.Context, g *core.ConnectionGrant) error
	ListGrants(ctx context.Context, connectionID string, includeRevoked bool) ([]core.ConnectionGrant, error)
	MatchGrant(ctx context.Context, connectionID string, p core.GrantPrincipal) (*core.ConnectionGrant, error)
	HasLiveWorkflowGrantFrom(ctx context.Context, connectionID string, p core.GrantPrincipal, requestedBy string) (bool, error)
	RevokeGrant(ctx context.Context, connectionID, grantID, revokedBy string) (*core.ConnectionGrant, error)
	SupersedeGrant(ctx context.Context, g *core.ConnectionGrant) (*core.ConnectionGrant, error)
}

// RequestStore is the access requests. store.ConnectionGrantRequestExtStore
// satisfies it.
type RequestStore interface {
	UpsertGrantRequest(ctx context.Context, r *core.ConnectionGrantRequest) (*core.ConnectionGrantRequest, bool, error)
	GrantRequestConnectionID(ctx context.Context, id string) (string, error)
	LockPendingGrantRequest(ctx context.Context, connectionID, id string) (bool, error)
	HasPendingGrantRequestBy(ctx context.Context, connectionID string, p core.GrantPrincipal, requestedBy string) (bool, error)
	GetGrantRequest(ctx context.Context, connectionID, id string) (*core.ConnectionGrantRequest, error)
	ListGrantRequests(ctx context.Context, f core.GrantRequestFilter) ([]core.ConnectionGrantRequest, error)
	DecideGrantRequest(ctx context.Context, connectionID, id, status, decidedBy string) (*core.ConnectionGrantRequest, error)
}

// DraftStore reads saved workflows. store.WorkflowDraftExtStore satisfies it.
type DraftStore interface {
	LoadWorkflowDraft(ctx context.Context, id string) (*core.WorkflowDraft, error)
	FindWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*core.WorkflowDraft, error)
}

// ProjectStore reads a project. store.ProjectExtStore satisfies it.
type ProjectStore interface {
	GetProject(ctx context.Context, id string) (*core.Project, error)
}

// Runs reads the run a request names, and the chat it ran in.
// store.WorkflowExtStore and store.ChatExtStore satisfy it together.
type Runs interface {
	LoadWorkflow(ctx context.Context, id string) (*core.Workflow, error)
}

// Chats reads a chat as a run sees it (its origin and launch included).
// store.ChatsWithActivityExtStore satisfies it.
type Chats interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
}

// Pinner pins the project's workflow catalog as a run starting now would.
// catalogpin.Service satisfies it.
type Pinner interface {
	PinProjectCatalog(ctx context.Context, scope db.CatalogPinScope) (string, error)
}

// Tx runs a function in a transaction every store call below joins.
// *orm.Client satisfies it.
type Tx interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error
}

// ApprovalWriter raises and resolves the card, announcing the chat activity
// it changes. approvalwrite.Service satisfies it.
type ApprovalWriter interface {
	CreateApproval(ctx context.Context, approval *core.Approval) error
	UpdateApprovalStatus(ctx context.Context, id string, status int32, denialReason *string, actionTaken *string, metadata *string) error
}

// Cards marks the card's chat unread and announces the card on its feed.
// rowreads.Repo satisfies it.
type Cards interface {
	UpdateChatUnread(ctx context.Context, chatID string, unread bool, reason string) error
	CreateChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error
}

// ApprovalLookup finds the card raised for a request by its entity id.
// store.ApprovalExtStore satisfies it.
type ApprovalLookup interface {
	GetApprovalByEntityID(ctx context.Context, entityID string) (*core.Approval, error)
}

// Deps are the collaborators. Cards, ApprovalWrites and Approvals are
// optional: without them no card is raised or closed (the request itself is
// unaffected).
type Deps struct {
	Connections ConnectionStore
	Grants      GrantStore
	Requests    RequestStore
	Drafts      DraftStore
	Projects    ProjectStore
	Runs        Runs
	Chats       Chats
	// Source is what a workflow resolves against: catalogpin.Repo.
	Source workflowsource.Store
	Pins   Pinner
	Tx     Tx
	// forge:optional-dep
	Cards Cards
	// forge:optional-dep
	ApprovalWrites ApprovalWriter
	// forge:optional-dep
	Approvals ApprovalLookup
	// forge:optional-dep
	Logger *slog.Logger
	// Now is the clock; New sets time.Now when it is nil.
	// forge:optional-dep
	Now func() time.Time
}

// Service decides, makes, lists and revokes connection grants.
type Service struct {
	deps Deps
	log  *slog.Logger
}

// New returns the service over deps.
func New(deps Deps) (*Service, error) {
	switch {
	case deps.Connections == nil, deps.Grants == nil, deps.Requests == nil, deps.Drafts == nil, deps.Projects == nil,
		deps.Runs == nil, deps.Chats == nil, deps.Source == nil, deps.Pins == nil, deps.Tx == nil:
		return nil, errors.New("connectiongrants: Connections, Grants, Requests, Drafts, Projects, Runs, Chats, Source, Pins and Tx are required")
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	log := deps.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{deps: deps, log: log.With("component", "connection_grants")}, nil
}

func (s *Service) now() time.Time {
	if s.deps.Now == nil {
		return time.Now().UTC()
	}
	return s.deps.Now().UTC()
}

// Authorization.

// administered is the connection id names, once the caller is shown to
// administer it: an owner or admin of its organization (a person), or its
// owner for a personal one. The organization is read from the connection's
// row, never from orgHint, which only has to agree with it: a request that
// names another organization finds no connection.
//
// A connection that is gone, and one orgHint contradicts, are NotFound. A
// membership lookup that could not be answered is Unavailable, never an
// allow. mutates also demands a person for a personal connection's owner
// (an organization's administrators are always people).
func (s *Service) administered(ctx context.Context, caller, id, orgHint string, mutates bool) (*core.Connection, error) {
	conn, err := s.connection(ctx, id, orgHint)
	if err != nil {
		return nil, err
	}
	if conn.OwnerKind == core.ConnectionOwnerOrg {
		return conn, s.requireAdmin(ctx, caller, conn.OrgID)
	}
	if !authz.CanAccessPersonal(ctx, caller, conn.UserID) {
		return nil, notFoundConnection()
	}
	if mutates {
		if err := requirePerson(ctx, "manage who may use a connection"); err != nil {
			return nil, err
		}
	}
	return conn, nil
}

// administeredByRole is administered without the person check: the connection
// id names, once the caller is shown to hold the administrator's role on it
// whatever credential they present. Whoever does not is NotFound, so an agent
// credential learns nothing of a connection (or a request of one) its person
// does not administer; a caller who does is judged a person next (requirePerson).
func (s *Service) administeredByRole(ctx context.Context, caller, id, orgHint string) (*core.Connection, error) {
	conn, err := s.connection(ctx, id, orgHint)
	if err != nil {
		return nil, err
	}
	if conn.OwnerKind != core.ConnectionOwnerOrg {
		if !authz.CanAccessPersonal(ctx, caller, conn.UserID) {
			return nil, notFoundConnection()
		}
		return conn, nil
	}
	switch err := authz.RequireOrgAdminRole(ctx, caller, deref(conn.OrgID)); {
	case err == nil:
		return conn, nil
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return nil, svcerr.WithCause(svcerr.Unavailable("could not check your role in the organization; try again"), err)
	default:
		return nil, notFoundConnection()
	}
}

// connection reads the live connection id and checks orgHint, when set,
// names its organization.
func (s *Service) connection(ctx context.Context, id, orgHint string) (*core.Connection, error) {
	if id == "" {
		return nil, notFoundConnection()
	}
	conn, err := s.deps.Connections.GetLiveConnection(ctx, id)
	if err != nil {
		if errors.Is(err, core.ErrConnectionNotFound) {
			return nil, notFoundConnection()
		}
		return nil, err
	}
	if orgHint != "" && (conn.OwnerKind != core.ConnectionOwnerOrg || deref(conn.OrgID) != orgHint) {
		return nil, notFoundConnection()
	}
	return conn, nil
}

func notFoundConnection() error { return svcerr.NotFound("connection") }

// requireAdmin is an owner or admin of org, signed in as a person, read from
// control-plane now.
func (s *Service) requireAdmin(ctx context.Context, caller string, org *string) error {
	if err := requirePerson(ctx, "manage an organization's connections"); err != nil {
		return err
	}
	switch err := authz.RequireOrgAdmin(ctx, caller, deref(org)); {
	case err == nil:
		return nil
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return svcerr.WithCause(svcerr.Unavailable("could not check your role in the organization; try again"), err)
	default:
		return svcerr.WithCause(svcerr.PermissionDenied("only an owner or admin of the organization can manage who may use its connections"), err)
	}
}

// requirePerson refuses a credential an agent or script can hold, with the
// reason human_only.
func requirePerson(ctx context.Context, action string) error {
	if auth.RequirePerson(ctx, action) != nil {
		return svcerr.WithReason(svcerr.PermissionDenied(
			"only a person signed in to the Reliant app can "+action+"; this request was made with a credential an agent or a script can hold (such as the CLI login)"),
			orgs.ReasonHumanOnly)
	}
	return nil
}

// member is a live member of the connection's organization, or its owner.
func (s *Service) member(ctx context.Context, caller string, conn *core.Connection) error {
	if conn.OwnerKind != core.ConnectionOwnerOrg {
		if !authz.CanAccessPersonal(ctx, caller, conn.UserID) {
			return notFoundConnection()
		}
		return nil
	}
	switch err := authz.OrgMemberDenial(ctx, caller, deref(conn.OrgID)); {
	case err == nil:
		return nil
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return svcerr.WithCause(svcerr.Unavailable("could not check organization membership; try again"), err)
	default:
		return svcerr.WithCause(svcerr.PermissionDenied("you are not a member of the organization that owns this connection"), err)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// txOptions is how this package's transactions run: one attempt at READ
// COMMITTED, as the store's own writes (their consistency comes from row
// locks and an advisory lock, not from snapshot isolation). It names
// store.RetryTxAborted as every repository transaction does; with one
// attempt nothing is re-run.
var txOptions = orm.ReadCommitted.WithRetryOn(store.RetryTxAborted)
