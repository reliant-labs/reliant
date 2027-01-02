// Copyright (c) 2025 Reliant Labs

package core

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// Who may use a connection (connections.access_mode).
const (
	// ConnectionAccessOwner is the rule every connection follows: its owner,
	// and for an org connection the org's members, may use it.
	ConnectionAccessOwner = "owner"
	// ConnectionAccessGrants adds a grant: only a granted principal may use it.
	ConnectionAccessGrants = "grants"
)

// The kinds of principal a grant is for.
const (
	GrantPrincipalWorkflow      = "workflow"
	GrantPrincipalAttendedAgent = "attended_agent"
)

// Where a granted workflow is defined.
const (
	WorkflowSourceAccount = "account"
	WorkflowSourceProject = "project"
)

// The states of an access request.
const (
	GrantRequestPending  = "pending"
	GrantRequestApproved = "approved"
	GrantRequestDenied   = "denied"
	// GrantRequestStale: the workflow changed after the request was made.
	GrantRequestStale = "stale"
)

// ConnectionEvent kinds, outcomes and reasons beyond the original set.
const (
	ConnectionEventDenied           = "denied"
	ConnectionEventSent             = "sent"
	ConnectionEventGrantCreated     = "grant_created"
	ConnectionEventGrantRevoked     = "grant_revoked"
	ConnectionEventGrantRequested   = "grant_requested"
	ConnectionEventGrantDenied      = "grant_denied"
	ConnectionOutcomeAllowed        = "allowed"
	ConnectionOutcomeDenied         = "denied"
	ConnectionOutcomeSent           = "sent"
	ConnectionOutcomeError          = "error"
	ConnectionReasonNotGranted      = "not_granted"
	ConnectionReasonHostNotAllowed  = "host_not_allowed"
	ConnectionReasonNoRunSource     = "no_run_source"
	ConnectionReasonDynamicRef      = "dynamic_ref"
	ConnectionReasonUnpinnedExpired = "unpinned_expired"
	// ConnectionReasonOutsideOrg: a member named their organization's
	// connection in a use outside that organization.
	ConnectionReasonOutsideOrg = "outside_org"
)

var (
	// ErrGrantNotFound: no such grant on that connection.
	ErrGrantNotFound = svcerr.NotFound("connection grant")
	// ErrGrantLive: the principal already holds a live grant on the
	// connection.
	ErrGrantLive = svcerr.AlreadyExists("the connection already has a live grant for that principal")
	// ErrGrantConnectionNotGrantsMode: grants exist only for a live
	// connection whose access mode is "grants".
	ErrGrantConnectionNotGrantsMode = svcerr.FailedPrecondition("the connection does not take grants")
	// ErrGrantRequestNotFound: no such access request.
	ErrGrantRequestNotFound = svcerr.NotFound("connection grant request")
	// ErrGrantRequestNotPending: the request was already decided.
	ErrGrantRequestNotPending = svcerr.FailedPrecondition("the access request has already been decided")
)

// GrantPrincipal is who a grant is for, and the identity a use is matched
// against. A workflow is one workflow at one version (Digest). The JSON form
// is what connection_events.principal stores.
type GrantPrincipal struct {
	// Kind is GrantPrincipalWorkflow or GrantPrincipalAttendedAgent.
	Kind string `json:"kind"`
	// Source is WorkflowSourceAccount or WorkflowSourceProject (workflows
	// only).
	Source string `json:"source,omitempty"`
	// WorkflowID identifies an account workflow.
	WorkflowID string `json:"workflow_id,omitempty"`
	// ProjectID and Path identify a project workflow.
	ProjectID string `json:"project_id,omitempty"`
	Path      string `json:"path,omitempty"`
	// Digest is the workflow's definition digest.
	Digest string `json:"digest,omitempty"`
}

// Validate reports why p cannot be stored as a grant's principal, mirroring
// the table's CHECK.
func (p GrantPrincipal) Validate() error {
	switch p.Kind {
	case GrantPrincipalAttendedAgent:
		if p.Source != "" || p.WorkflowID != "" || p.ProjectID != "" || p.Path != "" || p.Digest != "" {
			return fmt.Errorf("an attended agent principal carries no workflow")
		}
		return nil
	case GrantPrincipalWorkflow:
	default:
		return fmt.Errorf("unknown principal kind %q", p.Kind)
	}
	if p.Digest == "" {
		return fmt.Errorf("a workflow principal needs a definition digest")
	}
	switch p.Source {
	case WorkflowSourceAccount:
		if p.WorkflowID == "" || p.ProjectID != "" || p.Path != "" {
			return fmt.Errorf("an account workflow principal needs exactly a workflow id")
		}
	case WorkflowSourceProject:
		if p.ProjectID == "" || p.Path == "" || p.WorkflowID != "" {
			return fmt.Errorf("a project workflow principal needs exactly a project id and path")
		}
		if !validProjectPath(p.Path) {
			return fmt.Errorf("a project workflow path must be a clean relative path inside the project")
		}
	default:
		return fmt.Errorf("unknown workflow source %q", p.Source)
	}
	return nil
}

// ConnectionGrant lets one principal use a connection until it is revoked.
type ConnectionGrant struct {
	ID           string
	ConnectionID string
	Principal    GrantPrincipal
	GrantedBy    string
	// RequestID is the access request the grant approved.
	RequestID string
	CreatedAt time.Time
	RevokedAt *time.Time
	RevokedBy string
}

// Live reports whether the grant has not been revoked.
func (g *ConnectionGrant) Live() bool { return g.RevokedAt == nil }

// ConnectionGrantRequest asks a connection's administrators to grant one
// version of a workflow.
type ConnectionGrantRequest struct {
	ID           string
	ConnectionID string
	// Workflow is always a workflow principal.
	Workflow    GrantPrincipal
	RequestedBy string
	RunID       string
	// OwnerConsentBy records the owner's explicit ask without replacing the
	// original requester, run or resolution context on a deduplicated request.
	OwnerConsentBy string
	// Context is what the request's digest was computed in; an approval
	// recomputes in it. It is not part of the request's identity.
	Context   GrantRequestContext
	Status    string
	DecidedBy string
	DecidedAt *time.Time
	CreatedAt time.Time
}

// GrantRequestContext is what a workflow's closure digest resolves against:
// whose account workflows, in which project, on which machine's catalog, and
// with which precedence between them. A run decides it (its chat); the zero
// value is a valid context (no project, no machine).
type GrantRequestContext struct {
	// UserID owns the run; their own workflows shadow the project's unless
	// ProjectFirst.
	UserID    string
	ProjectID string
	DaemonID  string
	// ProjectFirst is an automation's precedence.
	ProjectFirst bool
	// DraftRoot is the one workflow a builder test run may load as a draft.
	DraftRoot string
}

// GrantRequestFilter selects access requests, newest first.
type GrantRequestFilter struct {
	// ConnectionIDs are the connections whose requests may be listed: the
	// ones the caller has established it administers. Empty lists nothing,
	// never every connection's.
	ConnectionIDs []string
	// Status keeps one state; empty keeps every state.
	Status string
	// Limit is the page size (100 when unset or above 500).
	Limit int
	// Before continues after a page: the last request's CreatedAt and ID.
	BeforeCreatedAt time.Time
	BeforeID        string
}

// ConnectionEventFilter selects a connection's audit rows, newest first.
type ConnectionEventFilter struct {
	ConnectionID string
	// UserID keeps one person's rows; empty keeps everyone's (an
	// administrator's view).
	UserID string
	Kinds  []string
	// Since keeps rows at or after it.
	Since *time.Time
	RunID string
	// BeforeID keeps rows with a smaller id: the keyset cursor.
	BeforeID int64
	// Limit is the page size (100 when unset or above 500).
	Limit int
}

// validProjectPath reports whether p is a repo-relative path in its one
// canonical spelling: a grant for "wf/x.yaml" must never be matched by, or
// stand for, "./wf/x.yaml" or "wf/../wf/x.yaml".
func validProjectPath(p string) bool {
	if p == "" || p == "." || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || path.Clean(p) != p {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}
