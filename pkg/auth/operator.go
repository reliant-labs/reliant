package auth

import "time"

// Operator is the person (or workflow token) running an admin action
// against a deployed app: an operator of the deployment, not a user of the
// app. The control plane vouches for them with a single-use operator token
// that forge/pkg/adminaction verifies; nothing else creates one.
//
// An operator is deliberately not a [Claims]: code that scopes rows by
// "the signed-in user" must never mistake an operator for a customer. A
// handler reads it with authn.GetOperator; authn.GetUser answers "no user"
// on an operator call unless the call impersonates a user, in which case the
// user's Claims carry the operator in [Claims.ImpersonatedBy].
type Operator struct {
	// Subject names who operates: "reliant:user:<uuid>" for a person,
	// "reliant:token:<id>" for a workflow or CLI token. When impersonating,
	// this is still the operator (the token's act.sub), never the user.
	Subject string
	// Email and Name describe the operator for logs and audit rows.
	Email string
	Name  string
	// Roles are the operator roles the control plane resolved for this
	// call ("support", "billing").
	Roles []string
	// Via says where the call came from: "console", "cli", "workflow" or
	// "agent". Informational.
	Via string
	// RunID is the control plane's admin-action run; BatchID groups the runs
	// of one bulk invocation.
	RunID   string
	BatchID string

	// ImpersonatedUserID, when set, is the app user the call runs as.
	ImpersonatedUserID string

	// Procedure is the one rpc the token authorizes ("/pkg.Service/Method").
	Procedure string
	// Reason is the operator's stated reason (at most 512 characters).
	Reason string
	// ApprovalID is the control plane's approval request, when the action
	// needed one.
	ApprovalID string
	// IdempotencyKey is the key the operator's client sent, for a handler
	// that dedupes.
	IdempotencyKey string
	// DryRun is true when the operator asked for a dry run.
	DryRun bool

	// Release and Instance are the release and pod the token was minted
	// for; TokenID is its jti, and ExpiresAt its exp.
	Release   string
	Instance  string
	TokenID   string
	ExpiresAt time.Time
}

// Impersonating reports whether the call runs as an app user.
func (o *Operator) Impersonating() bool { return o != nil && o.ImpersonatedUserID != "" }
