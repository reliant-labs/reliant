package release

// Admin actions: rpcs an app declares an operator may run against a deployed
// env ((forge.v1.method).admin), which the control plane authorizes, audits
// and calls on the app's internal admin listener with a short-lived operator
// token. An env opts in with forge.AdminActions (Bundle.admin_actions, off by
// default); this file is how that declaration is recorded in the shape, so
// the control plane enforces who may run what from the RECORDED release, never
// from a client's say-so.
//
// The shape carries the env's policy (roles, approvals, limits, the signing
// key generation) and the actions it offers: each rpc of the release's
// generated manifest (gen/forge_admin_actions/, pkg/adminaction) — its whole
// manifest entry, so a reader needs nothing but the shape to render, check
// and call it — with the workload that serves it, joined with the env's
// per-action overrides ([ResolveAdminActions]). A release whose project
// declares no action records the policy alone.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	adminaction "github.com/reliant-labs/forge/pkg/adminaction/manifest"
)

// The admin listener's port and the operator-key Secret: the names forge's
// render, the generated app and the control plane agree on.
const (
	// AdminPortName is the Service port of a workload that serves admin
	// actions. It is internal: no route, ingress or hosted domain may ever
	// name it.
	AdminPortName = "forge-admin"
	// DefaultAdminPort is forge.AdminActions.port's default.
	DefaultAdminPort = 9444
	// AdminJWKSKey is the data key of the [ControlPlaneSecretAdminJWKS]
	// Secret: a pkg/auth JWKS snapshot document of the env's operator-token
	// signing keys.
	AdminJWKSKey = "jwks.json"
	// AdminJWKSSecretName is the Kubernetes Secret a cluster workload reads
	// the operator keys from.
	AdminJWKSSecretName = "forge-admin-jwks"
	// AdminJWKSManagedSecret is the managed secret a hosted workload reads
	// the operator keys from.
	AdminJWKSManagedSecret = "RELIANT_ADMIN_JWKS"
	// AdminIssuerKey and AdminAudienceKey are the [ControlPlaneSecretAdminJWKS]
	// Secret's other data keys: the issuer (iss) and the env's audience (aud,
	// adminaction.AudienceFor(<env id>)) the control plane's operator tokens
	// carry, which the admin listener checks them against.
	AdminIssuerKey   = "issuer"
	AdminAudienceKey = "audience"
	// AdminIssuerManagedSecret and AdminAudienceManagedSecret are the managed
	// secrets a hosted workload reads them from.
	AdminIssuerManagedSecret   = "RELIANT_ADMIN_ISSUER"
	AdminAudienceManagedSecret = "RELIANT_ADMIN_AUDIENCE"
)

// Bounds of forge.AdminActions, the same in kcl/schema.k.
const (
	// DefaultAdminRatePerMinute is how many actions one operator may run
	// per minute in one env when the env declares no rate_per_minute.
	DefaultAdminRatePerMinute = 30
	// MaxAdminRatePerMinute bounds rate_per_minute.
	MaxAdminRatePerMinute = 600
	// DefaultAdminBulkMaxRows is the env's bulk ceiling when it declares
	// no bulk_max_rows.
	DefaultAdminBulkMaxRows = 100
	// MaxAdminBulkMaxRows is the hard ceiling of any one bulk run, whatever
	// the proto and the env declare.
	MaxAdminBulkMaxRows = 1000
)

// AdminOrgRoles are the org roles an [ShapeAdminRole] may name.
var AdminOrgRoles = []string{"owner", "admin", "member"}

// ShapeAdminActions is forge.AdminActions: the admin actions an env lets
// operators run from the console, the CLI and workflows, and under which
// rules. It is recorded only when the env enables them; absence means none
// (the control plane mints no operator token and delivers no keys for the
// env), so an env that never opts in encodes and hashes as it did.
//
// Who may run an action is two layers: the control plane's env-bound
// admin:invoke grant decides who may operate the env at all, and Roles maps
// each app role an action names to the org members (by email) and org roles
// that hold it in this env. An org owner holds every role.
type ShapeAdminActions struct {
	// Enabled is always true in a recorded shape: a disabled declaration is
	// the absence of one ([Shape.Canonical] drops it).
	Enabled bool `json:"enabled"`
	// Port is the admin listener's port ([AdminPortName]), never routed.
	Port int `json:"port"`
	// Roles are the app roles operators hold in this env, keyed by role
	// (lower_snake, as an action's roles name them).
	Roles map[string]ShapeAdminRole `json:"roles,omitempty"`
	// Approvals is the approvals rule every mutating action needs in this
	// env, nil for none. Always mode enforce. An action's own rule replaces
	// it ([ShapeAdminAction.Approvals]).
	Approvals *ShapeApprovals `json:"approvals,omitempty"`
	// Impersonation lets an action that declares impersonate run "as user
	// X". Off unless the env turns it on.
	Impersonation bool `json:"impersonation"`
	// RatePerMinute is how many actions one operator may run per minute in
	// this env.
	RatePerMinute int `json:"rate_per_minute"`
	// BulkMaxRows is the env's ceiling on one bulk run, over the proto's.
	BulkMaxRows int `json:"bulk_max_rows"`
	// KeyGeneration is the generation of the env's operator-token signing
	// key: bumping it rotates the key.
	KeyGeneration int `json:"key_generation"`
	// Actions are the actions the release offers in this env, sorted by
	// procedure: the generated manifest joined with the env's per-action
	// overrides ([ResolveAdminActions]). Empty when the project declares
	// none.
	Actions []ShapeAdminAction `json:"actions"`
	// ManifestDigest is adminaction.Digest of the project's whole manifest
	// (adminaction.ReadManifest) Actions came from; empty when the release
	// carries none.
	ManifestDigest string `json:"manifest_digest"`
}

// ShapeAdminRole is forge.AdminRole: who holds one app role in an env.
type ShapeAdminRole struct {
	// Members are org members, by email.
	Members []string `json:"members,omitempty"`
	// OrgRoles are org roles whose every member holds it ([AdminOrgRoles]).
	OrgRoles []string `json:"org_roles,omitempty"`
}

// ShapeAdminAction is one action the env offers: its generated manifest
// entry, the workload that serves it, and the env's effective policy for it.
//
// The manifest entry is embedded, so its fields encode flat beside the
// env's: "procedure", "id", "service", "method", "label", "help",
// "request_schema", "response_schema", "confirm", "reason", "dangerous",
// "dry_run", "mutating", "impersonate", "fields" (each request field's
// from_row/hidden/label), and the rest of adminaction.Action. Two of its
// fields are replaced by the env's effective value under the same JSON
// name: Roles and BulkMaxRows below shadow adminaction.Action's declared
// ones, which [ShapeAdminActions.canonical] clears so a decoded shape
// equals the one encoded.
type ShapeAdminAction struct {
	// Action is the rpc's entry in the release's manifest: what it is
	// (procedure, label, help, request and response JSON Schemas, redacted
	// response fields) and how it is run (confirm, reason, idempotent,
	// impersonate, dangerous, dry_run, mutating, user_callable).
	adminaction.Action
	// Workload is the workload whose admin listener serves it: the one
	// whose process serves the action's service. "" only for an action the
	// env disables that no workload serves.
	Workload string `json:"workload"`
	// Disabled hides the action in this env (forge.AdminActionPolicy
	// enabled = False).
	Disabled bool `json:"disabled,omitempty"`
	// Roles are the roles that may run it here: the env's override, else
	// the proto's.
	Roles []string `json:"roles"`
	// Approvals replaces the env's rule for this action, nil to follow it
	// ([ShapeAdminActions.ApprovalsFor]).
	Approvals *ShapeApprovals `json:"approvals,omitempty"`
	// BulkMaxRows is how many rows one bulk run of it may cover here: the
	// least of the proto's, the override's, the env's and
	// [MaxAdminBulkMaxRows]; always 0 for a dangerous action. 0 is not
	// bulk-runnable.
	BulkMaxRows int `json:"bulk_max_rows"`
}

// ApprovalsFor is the approvals rule action runs under in this env: its own,
// else the env's; nil when neither declares one.
func (a ShapeAdminActions) ApprovalsFor(action ShapeAdminAction) *ShapeApprovals {
	if action.Approvals != nil {
		return action.Approvals
	}
	return a.Approvals
}

// Action returns the action of that procedure.
func (a ShapeAdminActions) Action(procedure string) (ShapeAdminAction, bool) {
	for _, act := range a.Actions {
		if act.Procedure == procedure {
			return act, true
		}
	}
	return ShapeAdminAction{}, false
}

// AdminActionPolicy is forge.AdminActionPolicy as the render records it: one
// action's override in one env, keyed in [ResolveAdminActions] by
// "Service.Method" or "pkg.Service/Method".
type AdminActionPolicy struct {
	// Enabled false hides the action in this env.
	Enabled bool `json:"enabled"`
	// Roles replaces the proto's roles; nil keeps them.
	Roles []string `json:"roles,omitempty"`
	// Approvals replaces the env's approvals rule for this action.
	Approvals *ShapeApprovals `json:"approvals,omitempty"`
	// BulkMaxRows lowers the action's bulk ceiling in this env; nil keeps it.
	BulkMaxRows *int `json:"bulk_max_rows,omitempty"`
}

// AdminActionDecl is one rpc a release declares as an admin action: its
// generated manifest entry and the env's workloads that serve it, what an
// env's policy is joined with.
type AdminActionDecl struct {
	// Action is the manifest entry (adminaction.ReadManifest).
	adminaction.Action
	// Workloads are the env's workloads whose process serves the action's
	// service (Action.Service), sorted. An enabled action needs exactly
	// one ([ResolveAdminActions]).
	Workloads []string
}

// AdminActionsManifest is the release's declared admin actions and the digest
// of the manifest they were read from.
type AdminActionsManifest struct {
	// Digest is adminaction.Digest of the manifest; "" when the project
	// declares no action.
	Digest  string
	Actions []AdminActionDecl
}

var (
	// adminRoleRE is an app role: lower_snake.
	adminRoleRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	// adminProcedureRE is a Connect procedure: "/pkg.Service/Method", the
	// service fully qualified.
	adminProcedureRE = regexp.MustCompile(`^/[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)+/[A-Za-z_][A-Za-z0-9_]*$`)
)

// ResolveAdminActions is policy as an env records it: nil when the env does
// not enable admin actions, else the policy with Actions set to the
// manifest's actions under the env's overrides (keyed "Service.Method" or
// "pkg.Service/Method").
//
// A nil manifest means the release carries none (another producer that
// predates the generator): the policy is recorded with no actions and the
// overrides cannot be checked. With a manifest — empty when the project
// declares no action — an override that names no action of it, names one
// ambiguously, or names one twice is refused: a typo would otherwise leave an
// action under the policy the override was written to replace.
//
// So is an action the env leaves enabled that no workload serves, or that
// more than one does: the control plane calls one workload's admin listener,
// and a guess would send an operator's call to a process that cannot run it.
// An action the env disables needs no workload.
func ResolveAdminActions(policy *ShapeAdminActions, overrides map[string]AdminActionPolicy, manifest *AdminActionsManifest) (*ShapeAdminActions, error) {
	if policy == nil || !policy.Enabled {
		return nil, nil
	}
	out := *policy
	out.Actions, out.ManifestDigest = []ShapeAdminAction{}, ""
	if manifest == nil {
		return out.canonical(), nil
	}
	out.ManifestDigest = manifest.Digest
	byProc := map[string]AdminActionPolicy{}
	keyOf := map[string]string{}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		var matches []string
		for _, d := range manifest.Actions {
			if adminOverrideMatches(key, d.Procedure) {
				matches = append(matches, d.Procedure)
			}
		}
		switch {
		case len(matches) == 0:
			return nil, fmt.Errorf("%w: admin_actions.actions names %q, which is no admin action this release declares", ErrInvalid, key)
		case len(matches) > 1:
			return nil, fmt.Errorf("%w: admin_actions.actions names %q, which matches %s: spell it as pkg.Service/Method", ErrInvalid, key, strings.Join(matches, " and "))
		}
		if prev, ok := keyOf[matches[0]]; ok {
			return nil, fmt.Errorf("%w: admin_actions.actions names %s twice (%q and %q)", ErrInvalid, matches[0], prev, key)
		}
		keyOf[matches[0]] = key
		byProc[matches[0]] = overrides[key]
	}
	for _, d := range manifest.Actions {
		act := ShapeAdminAction{Action: d.Action, Roles: d.Action.Roles, BulkMaxRows: min(d.Action.BulkMaxRows, policy.BulkMaxRows, MaxAdminBulkMaxRows)}
		if o, ok := byProc[d.Procedure]; ok {
			act.Disabled = !o.Enabled
			if o.Roles != nil {
				act.Roles = o.Roles
			}
			act.Approvals = o.Approvals
			if o.BulkMaxRows != nil {
				act.BulkMaxRows = min(act.BulkMaxRows, *o.BulkMaxRows)
			}
		}
		if act.Dangerous {
			act.BulkMaxRows = 0 // a dangerous action is never run in bulk
		}
		workload, err := adminActionWorkload(d, act.Disabled)
		if err != nil {
			return nil, err
		}
		act.Workload = workload
		out.Actions = append(out.Actions, act)
	}
	return out.canonical(), nil
}

// adminActionWorkload is the workload that serves d: its only one. An
// enabled action served by none, or by several, is refused; a disabled one
// records its only workload, else none.
func adminActionWorkload(d AdminActionDecl, disabled bool) (string, error) {
	switch {
	case len(d.Workloads) == 1:
		return d.Workloads[0], nil
	case disabled:
		return "", nil
	case len(d.Workloads) == 0:
		return "", fmt.Errorf("%w: admin action %s is served by no workload of this env: no forge-built service on a cluster or hosted runtime runs a process serving %s "+
			"(gen/forge_service_catalog.json, or forge.processes.yaml in a project with no //forge:root, lists which processes serve it). Run that process in a workload here, "+
			"or disable the action in this env: admin_actions.actions = {%q = forge.AdminActionPolicy {enabled = False}}",
			ErrInvalid, d.Procedure, d.Service, strings.TrimPrefix(d.Procedure, "/"))
	}
	return "", fmt.Errorf("%w: admin action %s is served by %d workloads (%s): an operator's call goes to one admin listener, so it must be exactly one. "+
		"Serve %s from one workload in this env, or disable the action here: admin_actions.actions = {%q = forge.AdminActionPolicy {enabled = False}}",
		ErrInvalid, d.Procedure, len(d.Workloads), strings.Join(d.Workloads, ", "), d.Service, strings.TrimPrefix(d.Procedure, "/"))
}

// adminOverrideMatches reports whether an override key names procedure:
// "pkg.Service/Method" exactly, or "Service.Method" by the service's last
// segment.
func adminOverrideMatches(key, procedure string) bool {
	full := strings.TrimPrefix(procedure, "/")
	if strings.Contains(key, "/") {
		return key == full
	}
	svc, method, ok := strings.Cut(full, "/")
	if !ok {
		return false
	}
	return key == svc[strings.LastIndex(svc, ".")+1:]+"."+method
}

// canonical sorts every list and the actions by procedure; nil when a does
// not enable admin actions, which is what its absence means.
func (a *ShapeAdminActions) canonical() *ShapeAdminActions {
	if a == nil || !a.Enabled {
		return nil
	}
	out := *a
	out.Roles = nil
	if len(a.Roles) > 0 {
		out.Roles = make(map[string]ShapeAdminRole, len(a.Roles))
		for k, r := range a.Roles {
			out.Roles[k] = ShapeAdminRole{Members: sortedOrNil(r.Members), OrgRoles: sortedOrNil(r.OrgRoles)}
		}
	}
	if a.Approvals != nil {
		ap := a.Approvals.canonical()
		out.Approvals = &ap
	}
	out.Actions = make([]ShapeAdminAction, 0, len(a.Actions))
	for _, act := range a.Actions {
		act.Roles = sortedNonNil(act.Roles)
		// The manifest's declared roles and bulk bound are shadowed by the
		// effective ones (same JSON names), so they never encode: cleared,
		// a decoded shape equals the one encoded.
		act.Action.Roles, act.Action.BulkMaxRows = nil, 0
		if len(act.Fields) == 0 {
			act.Fields = nil
		}
		// The schemas as json.Marshal writes a json.RawMessage (compact,
		// HTML-escaped), for the same reason; their digest is unchanged
		// (adminaction.SchemaDigest).
		act.RequestSchema, act.ResponseSchema = canonicalRawJSON(act.RequestSchema), canonicalRawJSON(act.ResponseSchema)
		if act.Approvals != nil {
			ap := act.Approvals.canonical()
			act.Approvals = &ap
		}
		out.Actions = append(out.Actions, act)
	}
	sort.Slice(out.Actions, func(i, j int) bool { return out.Actions[i].Procedure < out.Actions[j].Procedure })
	return &out
}

// canonicalRawJSON is raw as json.Marshal re-encodes a json.RawMessage:
// compact and HTML-escaped. Input that is not JSON is kept as given (the
// shape's validation refuses it).
func canonicalRawJSON(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return raw
	}
	var out bytes.Buffer
	json.HTMLEscape(&out, compact.Bytes())
	return out.Bytes()
}

// validate holds a recorded declaration to forge.AdminActions' checks in
// kcl/schema.k, so a shape written by another producer is held to them too.
// A disabled one is the absence of one and is not checked.
func (a *ShapeAdminActions) validate() error {
	if a == nil || !a.Enabled {
		return nil
	}
	if err := a.validatePolicy(); err != nil {
		return fmt.Errorf("%w: shape admin_actions: %v", ErrInvalid, err)
	}
	return nil
}

func (a *ShapeAdminActions) validatePolicy() error {
	switch {
	case a.Port <= 1024 || a.Port >= 65536:
		return fmt.Errorf("port %d is out of range (1025 to 65535)", a.Port)
	case a.RatePerMinute < 1 || a.RatePerMinute > MaxAdminRatePerMinute:
		return fmt.Errorf("rate_per_minute %d is out of range (1 to %d)", a.RatePerMinute, MaxAdminRatePerMinute)
	case a.BulkMaxRows < 0 || a.BulkMaxRows > MaxAdminBulkMaxRows:
		return fmt.Errorf("bulk_max_rows %d is out of range (0 to %d)", a.BulkMaxRows, MaxAdminBulkMaxRows)
	case a.KeyGeneration < 1:
		return fmt.Errorf("key_generation %d is not at least 1", a.KeyGeneration)
	}
	for name, r := range a.Roles {
		if !adminRoleRE.MatchString(name) {
			return fmt.Errorf("role %q is not lower_snake", name)
		}
		if err := r.validate(); err != nil {
			return fmt.Errorf("role %q %v", name, err)
		}
	}
	if err := validateAdminApprovals(a.Approvals); err != nil {
		return err
	}
	if a.ManifestDigest != "" && !digestPattern.MatchString(a.ManifestDigest) {
		return fmt.Errorf("manifest_digest %q is not a sha256 digest", a.ManifestDigest)
	}
	if len(a.Actions) > 0 && a.ManifestDigest == "" {
		return errors.New("records actions but no manifest_digest: the actions must name the manifest they came from")
	}
	seen := map[string]bool{}
	for _, act := range a.Actions {
		if !adminProcedureRE.MatchString(act.Procedure) {
			return fmt.Errorf("action %q is not a procedure (expected /pkg.Service/Method)", act.Procedure)
		}
		if seen[act.Procedure] {
			return fmt.Errorf("action %s is recorded twice", act.Procedure)
		}
		seen[act.Procedure] = true
		if err := act.Action.Validate(); err != nil {
			return fmt.Errorf("action %s is not a valid manifest entry: %v", act.Procedure, err)
		}
		if strings.TrimSpace(act.Workload) == "" && !act.Disabled {
			return fmt.Errorf("action %s names no workload to serve it", act.Procedure)
		}
		if len(act.Roles) == 0 {
			return fmt.Errorf("action %s names no role: nobody but an org owner could run it", act.Procedure)
		}
		for _, r := range act.Roles {
			if !adminRoleRE.MatchString(r) {
				return fmt.Errorf("action %s role %q is not lower_snake", act.Procedure, r)
			}
		}
		if act.Dangerous && act.BulkMaxRows > 0 {
			return fmt.Errorf("action %s is dangerous and bulk_max_rows %d: a dangerous action is never run in bulk", act.Procedure, act.BulkMaxRows)
		}
		if act.BulkMaxRows < 0 || act.BulkMaxRows > a.BulkMaxRows {
			return fmt.Errorf("action %s bulk_max_rows %d is out of range (0 to the env's %d)", act.Procedure, act.BulkMaxRows, a.BulkMaxRows)
		}
		if err := validateAdminApprovals(act.Approvals); err != nil {
			return fmt.Errorf("action %s %v", act.Procedure, err)
		}
	}
	return nil
}

func (r ShapeAdminRole) validate() error {
	seen := map[string]bool{}
	for _, m := range r.Members {
		if strings.TrimSpace(m) == "" || strings.ContainsAny(m, " \t\n") {
			return fmt.Errorf("names a member %q (expected an org member's email)", m)
		}
		if seen[m] {
			return fmt.Errorf("names member %q twice", m)
		}
		seen[m] = true
	}
	for i, o := range r.OrgRoles {
		if !slices.Contains(AdminOrgRoles, o) {
			return fmt.Errorf("names org role %q (expected one of %s)", o, strings.Join(AdminOrgRoles, ", "))
		}
		if slices.Contains(r.OrgRoles[:i], o) {
			return fmt.Errorf("names org role %q twice", o)
		}
	}
	return nil
}

// validateAdminApprovals holds an admin approvals rule to forge.Approvals'
// checks, and to enforce: an audited rule would ask nobody before an action
// ran.
func validateAdminApprovals(a *ShapeApprovals) error {
	if a == nil {
		return nil
	}
	if a.Mode != DeliveryEnforce {
		return fmt.Errorf("approvals mode %q (an admin action's approvals are always enforce)", a.Mode)
	}
	if err := a.validateQuorum(); err != nil {
		return err
	}
	return a.validateRules()
}

// CheckAdminActions refuses a shape that enables admin actions to a reader
// that would not serve them: one that does not decode Shape.AdminActions
// ([BundleFeatureAdminActions]), authorize, mint and call them
// ([CapabilityServesAdminActions]), and converge and deliver the env's
// operator keys ([CapabilityDeliversAdminKeys]). Stripped, the declaration
// would be recorded as off while the env believes it is on; sent, it would
// be accepted and nobody could run an action. So it is refused, never
// stripped, naming what the control plane lacks.
//
// No declaration, and the nil reader (this forge's own machine ledger: an env
// with no control plane cannot enable admin actions, which kcl/schema.k
// refuses), always pass. Callers run it before anything is written, and
// before [BundleReader.LimitShape] could strip the declaration.
func (r *BundleReader) CheckAdminActions(s Shape) error {
	if s.AdminActions == nil || !s.AdminActions.Enabled || r == nil {
		return nil
	}
	needed := []string{BundleFeatureAdminActions, CapabilityServesAdminActions, CapabilityDeliversAdminKeys}
	configMap := []string{BundleFeatureControlPlaneSecretObject, CapabilityDeliversAdminKeysConfigMap}
	if slices.ContainsFunc(s.ControlPlaneSecrets, configMapDelivery) {
		needed = append(needed, configMap...)
	}
	var missing []string
	for _, f := range needed {
		if !r.Supports(f) {
			missing = append(missing, fmt.Sprintf("%q", f))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if !slices.ContainsFunc(missing, func(m string) bool {
		return !slices.ContainsFunc(configMap, func(f string) bool { return strconv.Quote(f) == m })
	}) {
		return RefuseUnlessRollback(fmt.Errorf("this env sets admin_actions.keys_object = \"config_map\", which this control plane does not deliver yet (it does not advertise %s): "+
			"it would write a Secret the app does not mount. Leave keys_object unset until the control plane is upgraded", strings.Join(missing, ", ")))
	}
	return RefuseUnlessRollback(fmt.Errorf("this env enables admin_actions, which this control plane does not serve yet (it does not advertise %s): "+
		"nobody could run an action and the env's operator keys would never be delivered. "+
		"Set admin_actions.enabled = False until the control plane is upgraded, or remove the declaration",
		strings.Join(missing, ", ")))
}

func configMapDelivery(c ShapeControlPlaneSecret) bool {
	return c.Object == ControlPlaneSecretObjectConfigMap
}

// limitControlPlaneSecretObject is s without its ConfigMap deliveries, for a
// reader that does not decode them: dropped, never sent as a Secret. Reached
// only by a caller that skipped [BundleReader.CheckAdminActions].
func (r *BundleReader) limitControlPlaneSecretObject(s Shape) Shape {
	if r.Supports(BundleFeatureControlPlaneSecretObject) || !slices.ContainsFunc(s.ControlPlaneSecrets, configMapDelivery) {
		return s
	}
	s.ControlPlaneSecrets = slices.DeleteFunc(slices.Clone(s.ControlPlaneSecrets), configMapDelivery)
	return s
}

// limitAdminActions is s without its admin actions, and without the operator
// keys Secret they need, for a reader that does not decode them. Reached for
// an enabled declaration only by a caller that skipped
// [BundleReader.CheckAdminActions].
func (r *BundleReader) limitAdminActions(s Shape) Shape {
	if r.Supports(BundleFeatureAdminActions) {
		return s
	}
	s.AdminActions = nil
	if slices.ContainsFunc(s.ControlPlaneSecrets, func(c ShapeControlPlaneSecret) bool { return c.Kind == ControlPlaneSecretAdminJWKS }) {
		s.ControlPlaneSecrets = slices.DeleteFunc(slices.Clone(s.ControlPlaneSecrets), func(c ShapeControlPlaneSecret) bool {
			return c.Kind == ControlPlaneSecretAdminJWKS
		})
	}
	return s
}
