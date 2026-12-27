package cli

// The control-plane half of `forge admin`: AdminActionsService
// (control-plane proto/services/admin_actions/v1/admin_actions.proto) over
// Connect JSON. forge vendors none of the control plane's protos, so the
// requests are built as protojson maps and the replies decoded into the
// narrow wire shapes below.
//
// The control plane is the authority on every action: what the running
// release offers, who may run it, whether it needs approval, and whether the
// control plane calls the app itself (a hosted env) or only `forge admin
// call` can reach it (a connected or self-managed cluster). forge sends what
// the person asked for and maps the answer onto the exit table; it pre-judges
// nothing the control plane would refuse anyway, except where asking costs a
// run (a missing reason, a missing typed confirmation).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
)

const (
	adminService                = "controlplane.v1.AdminActionsService/"
	procListAdminActions        = adminService + "ListAdminActions"
	procInvokeAdminAction       = adminService + "InvokeAdminAction"
	procMintOperatorToken       = adminService + "MintOperatorToken"
	procReportAdminActionResult = adminService + "ReportAdminActionResult"
	procGetAdminActionRun       = adminService + "GetAdminActionRun"
	procListAdminActionRuns     = adminService + "ListAdminActionRuns"
	procDecideAdminActionRun    = adminService + "DecideAdminActionRun"
)

// The control plane's refusal reasons forge branches on (the
// x-forge-error-reason header). The rest are shown as they come.
const (
	// reasonAdminCLIDelivered: InvokeAdminAction on an env the control plane
	// does not reach; `forge admin call` mints a token and calls the app
	// itself.
	reasonAdminCLIDelivered = "cli_delivered"
	// reasonAdminKeysUnavailable: the env's signing keys are not delivered to
	// the app yet, so no token can be minted.
	reasonAdminKeysUnavailable = "admin_keys_unavailable"
	// reasonAdminNoReadyPod: no pod of the action's workload is ready.
	reasonAdminNoReadyPod = "no_ready_pod"
)

// adminCaller is what `forge admin` needs from a control-plane client.
// *cloud.Client satisfies it.
type adminCaller interface {
	Call(ctx context.Context, procedure string, req, out any) error
}

// adminTarget is one env on its control plane.
type adminTarget struct {
	caller adminCaller
	// envID is the control plane's id of the env.
	envID string
	// machine is set when the credential is a CI identity, which never runs
	// or decides an action.
	machine bool
}

// adminOpen resolves env's control plane, the caller's credential and the
// control plane's id of the env. A variable so a test can substitute a fake
// control plane.
var adminOpen = func(ctx context.Context, env string) (adminTarget, error) {
	ep, cred, err := resolveCloudTarget(ctx, env, "")
	if err != nil {
		return adminTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("env %s: cannot reach its control plane: %v", env, err)}
	}
	client := cloud.NewClient(ep, cred)
	id, err := deploytarget.LookupHostedEnvironment(ctx, client, hostedProjectName(), env)
	if errors.Is(err, deploytarget.ErrHostedEnvironmentNotFound) {
		return adminTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("env %s does not exist on its control plane yet: nothing has been deployed to it, so it offers no admin action (%s env deploy %s)", env, Name(), env)}
	}
	if err != nil {
		return adminTarget{}, adminCloudError(env, err)
	}
	return adminTarget{caller: client, envID: id, machine: cred.Source == cloud.SourceCIIdentity}, nil
}

// ── wire shapes (protojson, lowerCamelCase) ─────────────────────────────

type wireAdminActions struct {
	Enabled           bool              `json:"enabled"`
	ReleaseID         string            `json:"releaseId"`
	Actions           []wireAdminAction `json:"actions"`
	CallerRoles       []string          `json:"callerRoles"`
	UnavailableReason string            `json:"unavailableReason"`
}

type wireAdminAction struct {
	Procedure          string            `json:"procedure"`
	Service            string            `json:"service"`
	Method             string            `json:"method"`
	Label              string            `json:"label"`
	Help               string            `json:"help"`
	Roles              []string          `json:"roles"`
	Subject            string            `json:"subject"`
	FromRow            map[string]string `json:"fromRow"`
	HiddenFields       []string          `json:"hiddenFields"`
	Confirm            string            `json:"confirm"`
	Reason             string            `json:"reason"`
	Idempotent         bool              `json:"idempotent"`
	Impersonate        bool              `json:"impersonate"`
	Dangerous          bool              `json:"dangerous"`
	SupportsDryRun     bool              `json:"supportsDryRun"`
	BulkMaxRows        int32             `json:"bulkMaxRows"`
	Mutating           bool              `json:"mutating"`
	RequestSchemaJSON  string            `json:"requestSchemaJson"`
	ResponseSchemaJSON string            `json:"responseSchemaJson"`
	SchemaDigest       string            `json:"schemaDigest"`
	Workload           string            `json:"workload"`
	RequiresApproval   bool              `json:"requiresApproval"`
	ApprovalsRequired  int32             `json:"approvalsRequired"`
	Invocable          bool              `json:"invocable"`
	WhyNot             string            `json:"whyNot"`
}

type wireAdminRun struct {
	ID            string `json:"id"`
	EnvironmentID string `json:"environmentId"`
	ReleaseID     string `json:"releaseId"`
	Workload      string `json:"workload"`
	Procedure     string `json:"procedure"`
	Label         string `json:"label"`
	Actor         struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"actor"`
	Via            string             `json:"via"`
	ActAsUserID    string             `json:"actAsUserId"`
	Reason         string             `json:"reason"`
	RequestSHA256  string             `json:"requestSha256"`
	IdempotencyKey string             `json:"idempotencyKey"`
	BatchID        string             `json:"batchId"`
	DryRun         bool               `json:"dryRun"`
	Status         string             `json:"status"`
	ConnectCode    string             `json:"connectCode"`
	ErrorMessage   string             `json:"errorMessage"`
	Pod            string             `json:"pod"`
	ReportedByCLI  bool               `json:"reportedByCli"`
	Approval       *wireAdminApproval `json:"approval"`
	CreatedAt      string             `json:"createdAt"`
	StartedAt      string             `json:"startedAt"`
	FinishedAt     string             `json:"finishedAt"`
}

type wireAdminApproval struct {
	ID              string `json:"id"`
	Required        int32  `json:"required"`
	RequesterCounts bool   `json:"requesterCounts"`
	Status          string `json:"status"`
	ExpiresAt       string `json:"expiresAt"`
	Decisions       []struct {
		UserID    string `json:"userId"`
		Email     string `json:"email"`
		Decision  string `json:"decision"`
		Reason    string `json:"reason"`
		DecidedAt string `json:"decidedAt"`
	} `json:"decisions"`
}

type wireAdminRunReply struct {
	Run          *wireAdminRun `json:"run"`
	ResponseJSON string        `json:"responseJson"`
}

type wireMintOperatorToken struct {
	Run *wireAdminRun `json:"run"`
	// Token is the operator token. It is sent to the app and nowhere else:
	// never printed, logged or put in a document.
	Token     string `json:"token"`
	ExpiresAt string `json:"expiresAt"`
	Namespace string `json:"namespace"`
	Port      int32  `json:"port"`
	Workload  string `json:"workload"`
}

type wireAdminRuns struct {
	Runs       []wireAdminRun `json:"runs"`
	NextCursor string         `json:"nextCursor"`
}

// ── documents (`--json`, snake_case) ────────────────────────────────────

// adminActionDoc is one action in `forge admin list --json`.
type adminActionDoc struct {
	Procedure         string            `json:"procedure"`
	Service           string            `json:"service"`
	Method            string            `json:"method"`
	Label             string            `json:"label"`
	Help              string            `json:"help,omitempty"`
	Roles             []string          `json:"roles"`
	Workload          string            `json:"workload,omitempty"`
	Subject           string            `json:"subject,omitempty"`
	FromRow           map[string]string `json:"from_row,omitempty"`
	HiddenFields      []string          `json:"hidden_fields,omitempty"`
	Confirm           string            `json:"confirm"`
	Reason            string            `json:"reason"`
	Idempotent        bool              `json:"idempotent"`
	Impersonate       bool              `json:"impersonate"`
	Dangerous         bool              `json:"dangerous"`
	SupportsDryRun    bool              `json:"supports_dry_run"`
	BulkMaxRows       int32             `json:"bulk_max_rows"`
	Mutating          bool              `json:"mutating"`
	RequiresApproval  bool              `json:"requires_approval"`
	ApprovalsRequired int32             `json:"approvals_required,omitempty"`
	Invocable         bool              `json:"invocable"`
	WhyNot            string            `json:"why_not,omitempty"`
	RequestSchema     json.RawMessage   `json:"request_schema,omitempty"`
	ResponseSchema    json.RawMessage   `json:"response_schema,omitempty"`
	SchemaDigest      string            `json:"schema_digest,omitempty"`
}

// adminRunDoc is one run in every `forge admin` document.
type adminRunDoc struct {
	ID             string            `json:"id"`
	Procedure      string            `json:"procedure"`
	Label          string            `json:"label,omitempty"`
	Status         string            `json:"status"`
	Workload       string            `json:"workload,omitempty"`
	ReleaseID      string            `json:"release_id,omitempty"`
	Actor          string            `json:"actor,omitempty"`
	ActorKind      string            `json:"actor_kind,omitempty"`
	Via            string            `json:"via,omitempty"`
	ActAsUserID    string            `json:"act_as_user_id,omitempty"`
	Reason         string            `json:"reason,omitempty"`
	RequestSHA256  string            `json:"request_sha256,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	BatchID        string            `json:"batch_id,omitempty"`
	DryRun         bool              `json:"dry_run,omitempty"`
	ConnectCode    string            `json:"connect_code,omitempty"`
	ErrorMessage   string            `json:"error_message,omitempty"`
	Pod            string            `json:"pod,omitempty"`
	ReportedByCLI  bool              `json:"reported_by_cli,omitempty"`
	Approval       *adminApprovalDoc `json:"approval,omitempty"`
	CreatedAt      string            `json:"created_at,omitempty"`
	StartedAt      string            `json:"started_at,omitempty"`
	FinishedAt     string            `json:"finished_at,omitempty"`
}

type adminApprovalDoc struct {
	ID              string             `json:"id"`
	Status          string             `json:"status"`
	Required        int32              `json:"required"`
	Approvals       int                `json:"approvals"`
	RequesterCounts bool               `json:"requester_counts"`
	ExpiresAt       string             `json:"expires_at,omitempty"`
	Decisions       []adminDecisionDoc `json:"decisions"`
}

type adminDecisionDoc struct {
	Email     string `json:"email,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Decision  string `json:"decision"`
	Reason    string `json:"reason,omitempty"`
	DecidedAt string `json:"decided_at,omitempty"`
}

// adminErrorDoc is a refusal or failure in a `--json` document.
type adminErrorDoc struct {
	ExitCode int    `json:"exit_code"`
	Code     string `json:"code,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Message  string `json:"message"`
}

// The run statuses a document carries (AdminActionRunStatus, lower snake).
const (
	adminStatusPendingApproval = "pending_approval"
	adminStatusQueued          = "queued"
	adminStatusRunning         = "running"
	adminStatusSucceeded       = "succeeded"
	adminStatusFailed          = "failed"
	adminStatusDeclined        = "declined"
	adminStatusExpired         = "expired"
	adminStatusCancelled       = "cancelled"
	adminStatusUnreported      = "unreported"
)

// adminRunStatuses are the statuses `forge admin runs --status` takes.
var adminRunStatuses = []string{
	adminStatusPendingApproval, adminStatusQueued, adminStatusRunning, adminStatusSucceeded, adminStatusFailed,
	adminStatusDeclined, adminStatusExpired, adminStatusCancelled, adminStatusUnreported,
}

// adminEnum is a protojson enum name without its prefix, lower snake: "" for
// the zero value.
func adminEnum(v, prefix string) string {
	w := strings.ToLower(strings.TrimPrefix(v, prefix))
	if w == "unspecified" {
		return ""
	}
	return w
}

func adminActionOf(a wireAdminAction) adminActionDoc {
	roles := a.Roles
	if roles == nil {
		roles = []string{}
	}
	d := adminActionDoc{
		Procedure: a.Procedure, Service: a.Service, Method: a.Method, Label: a.Label, Help: a.Help, Roles: roles,
		Workload: a.Workload, Subject: a.Subject, FromRow: a.FromRow, HiddenFields: a.HiddenFields,
		Confirm: adminEnum(a.Confirm, "ADMIN_ACTION_CONFIRM_"), Reason: adminEnum(a.Reason, "ADMIN_ACTION_REASON_"),
		Idempotent: a.Idempotent, Impersonate: a.Impersonate, Dangerous: a.Dangerous, SupportsDryRun: a.SupportsDryRun,
		BulkMaxRows: a.BulkMaxRows, Mutating: a.Mutating, RequiresApproval: a.RequiresApproval,
		ApprovalsRequired: a.ApprovalsRequired, Invocable: a.Invocable,
		WhyNot:       adminEnum(a.WhyNot, "ADMIN_ACTION_UNAVAILABLE_REASON_"),
		SchemaDigest: a.SchemaDigest,
	}
	if d.Confirm == "" {
		d.Confirm = "click"
	}
	if d.Reason == "" {
		d.Reason = "required"
	}
	if json.Valid([]byte(a.RequestSchemaJSON)) {
		d.RequestSchema = json.RawMessage(a.RequestSchemaJSON)
	}
	if json.Valid([]byte(a.ResponseSchemaJSON)) {
		d.ResponseSchema = json.RawMessage(a.ResponseSchemaJSON)
	}
	return d
}

func adminRunOf(r *wireAdminRun) *adminRunDoc {
	if r == nil {
		return nil
	}
	d := &adminRunDoc{
		ID: r.ID, Procedure: r.Procedure, Label: r.Label, Status: adminEnum(r.Status, "ADMIN_ACTION_RUN_STATUS_"),
		Workload: r.Workload, ReleaseID: r.ReleaseID, Actor: r.Actor.Name, ActorKind: r.Actor.Kind, Via: r.Via,
		ActAsUserID: r.ActAsUserID, Reason: r.Reason, RequestSHA256: r.RequestSHA256, IdempotencyKey: r.IdempotencyKey,
		BatchID: r.BatchID, DryRun: r.DryRun, ConnectCode: r.ConnectCode, ErrorMessage: r.ErrorMessage, Pod: r.Pod,
		ReportedByCLI: r.ReportedByCLI, CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
	}
	if d.Actor == "" {
		d.Actor = r.Actor.ID
	}
	if a := r.Approval; a != nil {
		ad := &adminApprovalDoc{ID: a.ID, Status: a.Status, Required: a.Required, RequesterCounts: a.RequesterCounts,
			ExpiresAt: a.ExpiresAt, Decisions: []adminDecisionDoc{}}
		for _, dec := range a.Decisions {
			kind := adminEnum(dec.Decision, "ADMIN_ACTION_DECISION_KIND_")
			if kind == "approve" {
				ad.Approvals++
			}
			ad.Decisions = append(ad.Decisions, adminDecisionDoc{Email: dec.Email, UserID: dec.UserID, Decision: kind, Reason: dec.Reason, DecidedAt: dec.DecidedAt})
		}
		d.Approval = ad
	}
	return d
}

// ── calls ───────────────────────────────────────────────────────────────

func listAdminActions(ctx context.Context, env string, t adminTarget) (wireAdminActions, error) {
	var w wireAdminActions
	if err := t.caller.Call(ctx, procListAdminActions, map[string]any{"environmentId": t.envID}, &w); err != nil {
		return w, adminCloudError(env, err)
	}
	return w, nil
}

func getAdminRun(ctx context.Context, env string, t adminTarget, runID string) (*wireAdminRun, error) {
	var w wireAdminRunReply
	if err := t.caller.Call(ctx, procGetAdminActionRun, map[string]any{"runId": runID}, &w); err != nil {
		return nil, adminCloudError(env, err)
	}
	if w.Run == nil {
		return nil, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the control plane answered no run for %s", runID)}
	}
	return w.Run, nil
}

// ── errors ──────────────────────────────────────────────────────────────

// adminFailure is a control-plane refusal or failure with its exit code. It
// keeps the *cloud.Error reachable, so a `--json` document carries the
// control plane's code and reason.
type adminFailure struct {
	code int
	msg  string
	err  error
}

func (e adminFailure) Error() string { return e.msg }
func (e adminFailure) Unwrap() error { return e.err }
func (e adminFailure) ExitCode() int { return e.code }

// adminUndeterminedPreconditions are the FailedPrecondition reasons that say
// the platform cannot run the action now, not that the request is wrong.
var adminUndeterminedPreconditions = map[string]bool{reasonAdminKeysUnavailable: true}

// adminCloudError maps a control-plane failure onto the exit table: 1 when
// the request was refused (no grant, no role, a missing reason or
// confirmation, the action gone or disabled, an approval not the caller's to
// make, a bad body); 2 when forge could not tell (unreachable, signed out,
// rate limited, keys not delivered, no ready pod, a control plane that does
// not serve admin actions yet).
func adminCloudError(env string, err error) error {
	if errors.Is(err, cloud.ErrHostedProjectUnavailable) {
		return adminFailure{code: exitWrong, msg: err.Error(), err: err}
	}
	var ce *cloud.Error
	if !errors.As(err, &ce) {
		return adminFailure{code: exitUndetermined, msg: fmt.Sprintf("the control plane could not be reached: %v", err), err: err}
	}
	// The control plane's own sentence, except where forge knows the fix: a
	// refused credential, or a 403 naming a scope the credential lacks.
	msg := ce.Message
	if _, missingScope := ce.MissingScope(); msg == "" || ce.Unauthenticated() || ce.Code == cloud.CodeUnauthenticated || missingScope {
		msg = ce.Error()
	}
	if ce.Reason != "" && !strings.Contains(msg, ce.Reason) {
		msg += " (" + ce.Reason + ")"
	}
	code := exitUndetermined
	switch ce.Code {
	case cloud.CodeInvalidArgument, cloud.CodePermissionDenied, "not_found", "out_of_range", "already_exists":
		code = exitWrong
	case cloud.CodeFailedPrecondition:
		if !adminUndeterminedPreconditions[ce.Reason] {
			code = exitWrong
		}
	case cloud.CodeUnimplemented:
		procedure := strings.TrimPrefix(ce.Procedure, "/")
		if procedure == "" {
			procedure = strings.TrimSuffix(adminService, "/")
		}
		msg = fmt.Sprintf("this control plane does not serve admin actions yet (%s is unimplemented): env %s's actions cannot be listed or run from here", procedure, env)
	}
	if ce.Unauthenticated() {
		code = exitUndetermined
	}
	return adminFailure{code: code, msg: msg, err: err}
}

// adminErrorOf is err as a `--json` error document.
func adminErrorOf(err error) *adminErrorDoc {
	d := &adminErrorDoc{ExitCode: exitWrong, Message: err.Error()}
	var coded interface{ ExitCode() int }
	if errors.As(err, &coded) {
		d.ExitCode = coded.ExitCode()
	}
	var ce *cloud.Error
	if errors.As(err, &ce) {
		d.Code, d.Reason = ce.Code, ce.Reason
	}
	return d
}
