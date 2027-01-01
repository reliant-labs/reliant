package adminaction

// Policy is what the app itself enforces for one admin procedure, on top of
// the control plane's checks. The zero Policy is the strictest: no
// impersonation, no dry runs, any role the control plane admitted.
type Policy struct {
	// Roles, when non-empty, are the operator roles that may run the
	// procedure; the token's roles must name at least one (defence in depth
	// behind the control plane's role check). Leave it empty when an env may
	// replace the proto's roles (KCL AdminActionPolicy.roles), or the app
	// would refuse an operator the env admits.
	Roles []string
	// Impersonate allows a token that runs "as" an app user (proto
	// AdminAction.impersonate). The env must allow it too
	// (InterceptorConfig.Impersonation).
	Impersonate bool
	// DryRun allows a dry-run token (proto AdminAction.dry_run); the handler
	// honours IsDryRun.
	DryRun bool
}

// Table is the app's admin procedures: the rpcs declaring
// (forge.v1.method).admin, which forge generates. A procedure it does not
// list is never served to an operator.
type Table interface {
	// Policy returns the policy of procedure ("/pkg.Service/Method"), and
	// false when it is not an admin action.
	Policy(procedure string) (Policy, bool)
}

// Procedures is a [Table] keyed by procedure.
type Procedures map[string]Policy

// Policy implements [Table].
func (p Procedures) Policy(procedure string) (Policy, bool) {
	pol, ok := p[procedure]
	return pol, ok
}

// ProcedureSet is a [Table] from the generated set of admin procedures
// (map[string]struct{}), each with the zero, strictest Policy.
type ProcedureSet map[string]struct{}

// Policy implements [Table].
func (s ProcedureSet) Policy(procedure string) (Policy, bool) {
	_, ok := s[procedure]
	return Policy{}, ok
}
