package cli

// `forge admin`: list, run, follow and approve an env's admin actions, the
// rpcs the app declares with (forge.v1.method).admin (skill api-admin). The
// control plane's AdminActionsService does the deciding (admin_cloud.go);
// `call` reaches an env the control plane does not over a port-forward
// (admin_cluster.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
)

const adminExitCodes = `
Exit codes:
  0  done: listed; the action ran and succeeded; the decision was recorded
  1  refused or failed, with the reason: no admin:invoke grant or role, a
     missing reason or typed confirmation, the action gone or disabled, the
     app answered an error, the run was declined, expired or cancelled
  2  could not tell: the control plane unreachable or not serving admin
     actions yet (Unimplemented), signed out, rate limited, the env's keys
     not delivered, no ready pod, or the app's answer lost (outcome unknown)
  4  the run waits for approval (without --wait, or --wait timed out)
  9  a person must do it: run or decide from your own terminal, not CI`

func newAdminCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "admin",
		Short: "List, run and approve an env's admin actions (the rpcs your app declares with (forge.v1.method).admin)",
		Long: `Run an env's admin actions: the rpcs the app declares with
(forge.v1.method).admin, offered by the release the env runs.

  ` + "`admin list <env>`" + `                      what the running release offers, and whether you may run each
  ` + "`admin call <env> <action> --json '{…}' --reason \"<why>\"`" + `
  ` + "`admin runs <env>`" + `                      who ran what, and how it ended
  ` + "`admin approve|decline <env> <run-id> --reason \"<why>\"`" + `

The env's control plane decides everything: who may run an action (the
admin:invoke grant and one of the action's roles), whether it needs a reason,
a typed confirmation or another operator's approval, and it audits each run
before the app sees it. A hosted env's app is called by the control plane.
An env it does not reach (a connected or self-managed cluster) is called by
forge: the control plane mints a single-use operator token bound to one pod,
forge port-forwards to that pod's forge-admin port with your kube context,
calls it, and reports the outcome back. The token is never printed.

Running and deciding an action are a person's acts: refused under CI and with
a CI identity's credential (exit 9).` + adminExitCodes,
	}
	cmd.AddCommand(newAdminListCmd(), newAdminCallCmd(), newAdminRunsCmd(),
		newAdminDecideCmd("approve", "ADMIN_ACTION_DECISION_KIND_APPROVE"),
		newAdminDecideCmd("decline", "ADMIN_ACTION_DECISION_KIND_DECLINE"))
	return cmdutil.StrictGroup(cmd)
}

// writeAdminJSON writes doc, or err's error document when there is no doc.
func writeAdminJSON(out io.Writer, env string, doc any, err error) error {
	if doc == nil && err != nil {
		doc = struct {
			OK    bool           `json:"ok"`
			Env   string         `json:"env"`
			Error *adminErrorDoc `json:"error"`
		}{Env: env, Error: adminErrorOf(err)}
	}
	if werr := writeIndentedJSON(out, doc); werr != nil {
		return werr
	}
	return err
}

// ── list ────────────────────────────────────────────────────────────────

// adminListDoc is the `forge admin list --json` document.
type adminListDoc struct {
	OK            bool   `json:"ok"`
	Env           string `json:"env"`
	EnvironmentID string `json:"environment_id"`
	// Enabled is the env's forge.AdminActions enabled, in its running
	// release.
	Enabled   bool   `json:"enabled"`
	ReleaseID string `json:"release_id,omitempty"`
	// CallerRoles are the roles you hold in the env.
	CallerRoles []string `json:"caller_roles"`
	// UnavailableReason is why no action is invocable at all, when that is
	// the env's doing (no_capability, keys_not_delivered); "" otherwise.
	UnavailableReason string           `json:"unavailable_reason,omitempty"`
	Actions           []adminActionDoc `json:"actions"`
}

func newAdminListCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "list <env>",
		Short: "List the admin actions the env's running release offers, and whether you may run each",
		Long: `List the admin actions the env's running release offers: each action's
procedure, label, roles, confirmation, reason and approval policy, and
whether you may run it now (invocable) or why not (why_not: no_grant,
no_role, role_unheld, action_disabled, environment_disabled, no_capability,
keys_not_delivered).

--json prints {ok, env, environment_id, enabled, release_id, caller_roles,
unavailable_reason, actions: [{procedure, service, method, label, help,
roles, workload, subject, from_row, hidden_fields, confirm (click|typed),
reason (required|optional), idempotent, impersonate, dangerous,
supports_dry_run, bulk_max_rows, mutating, requires_approval,
approvals_required, invocable, why_not, request_schema, response_schema,
schema_digest}]}; a failure prints {ok: false, env, error: {exit_code, code,
reason, message}}.` + adminExitCodes,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			doc, err := runAdminList(cmd.Context(), args[0])
			if jsonOut {
				return writeAdminJSON(cmd.OutOrStdout(), args[0], nilIfNoDoc(doc), err)
			}
			if err != nil {
				return err
			}
			writeAdminList(cmd.OutOrStdout(), doc)
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the actions as a JSON document")
	return cmd
}

// nilIfNoDoc keeps a typed nil document from rendering as JSON null.
func nilIfNoDoc[T any](doc *T) any {
	if doc == nil {
		return nil
	}
	return doc
}

func runAdminList(ctx context.Context, env string) (*adminListDoc, error) {
	t, err := adminOpen(ctx, env)
	if err != nil {
		return nil, err
	}
	w, err := listAdminActions(ctx, env, t)
	if err != nil {
		return nil, err
	}
	doc := &adminListDoc{OK: true, Env: env, EnvironmentID: t.envID, Enabled: w.Enabled, ReleaseID: w.ReleaseID,
		CallerRoles: w.CallerRoles, UnavailableReason: adminEnum(w.UnavailableReason, "ADMIN_ACTION_UNAVAILABLE_REASON_"),
		Actions: []adminActionDoc{}}
	if doc.CallerRoles == nil {
		doc.CallerRoles = []string{}
	}
	for _, a := range w.Actions {
		doc.Actions = append(doc.Actions, adminActionOf(a))
	}
	return doc, nil
}

func writeAdminList(out io.Writer, doc *adminListDoc) {
	if !doc.Enabled {
		fmt.Fprintf(out, "%s does not enable admin actions: declare forge.AdminActions {enabled = True} in deploy/kcl/%s and deploy\n", doc.Env, doc.Env)
		return
	}
	roles := "none"
	if len(doc.CallerRoles) > 0 {
		roles = strings.Join(doc.CallerRoles, ", ")
	}
	fmt.Fprintf(out, "%s runs release %s; your roles there: %s\n", doc.Env, doc.ReleaseID, roles)
	if doc.UnavailableReason != "" {
		fmt.Fprintf(out, "no action can run now: %s\n", doc.UnavailableReason)
	}
	if len(doc.Actions) == 0 {
		fmt.Fprintln(out, "the release declares no admin action")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "\nACTION\tLABEL\tROLES\tYOU\tPOLICY")
	for _, a := range doc.Actions {
		you := "can run"
		if !a.Invocable {
			you = "no: " + a.WhyNot
		}
		var policy []string
		if a.Dangerous {
			policy = append(policy, "dangerous")
		}
		if a.Confirm == "typed" {
			policy = append(policy, "typed confirm")
		}
		if a.Reason == "required" {
			policy = append(policy, "reason")
		}
		if a.RequiresApproval {
			policy = append(policy, fmt.Sprintf("%d approval(s)", a.ApprovalsRequired))
		}
		if a.SupportsDryRun {
			policy = append(policy, "dry run")
		}
		if !a.Mutating {
			policy = append(policy, "read-only")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", strings.TrimPrefix(a.Procedure, "/"), a.Label, strings.Join(a.Roles, ","), you, strings.Join(policy, ", "))
	}
	_ = tw.Flush()
	fmt.Fprintf(out, "\nrun one: %s admin call %s <action> --json '{…}' --reason \"<why>\" (--json on list prints each request schema)\n", Name(), doc.Env)
}

// ── call ────────────────────────────────────────────────────────────────

func newAdminCallCmd() *cobra.Command {
	var (
		o              adminCallOptions
		jsonArg, file  string
		jsonOut        bool
		confirmAliased string
	)
	cmd := &cobra.Command{
		Use:   "call <env> <action> [--json '{…}' | --file request.json] --reason \"<why>\"",
		Short: "Run one admin action against the env, through its control plane",
		Long: `Run one admin action against the env. <action> is its procedure
(/shop.v1.OrderService/RefundOrder), its id (shop.v1.OrderService.RefundOrder),
OrderService.RefundOrder, or RefundOrder when no other service has it
(` + "`admin list <env>`" + ` names them).

The request body is the rpc's request message as Connect JSON: --json '{…}'
(@file reads a file, - reads stdin) or --file request.json; none sends {}.
It is sent byte for byte: the operator token binds its SHA-256.

The control plane admits the run (grant, role, reason, typed confirmation,
rate, idempotency, approvals) and audits it before the app is called. On a
hosted env it calls the app and returns the response. On an env it does not
reach, forge picks a ready pod of the action's workload (this checkout's KCL
names its cluster and namespace), the control plane mints a token bound to
that pod, forge calls the pod's forge-admin port over a port-forward and
reports the outcome; your kube context needs pods/portforward and
endpointslices there.

A run that needs approval exits 4 with its run id: another operator approves
it (` + "`admin approve`" + `). On a hosted env the control plane then runs it; on
a port-forward env re-run this command with the same body and the printed
--idempotency-key. --wait waits for the approval and, on a port-forward env,
runs it.

The app's response is printed on stdout (redacted by the app, and on a hosted
env again by the control plane); progress goes to stderr. --json-out prints
{ok, env, environment_id, procedure, transport (control-plane|port-forward),
idempotency_key, pod, run: {id, procedure, label, status, workload,
release_id, actor, via, reason, request_sha256, idempotency_key, dry_run,
connect_code, error_message, pod, reported_by_cli, approval: {id, status,
required, approvals, decisions}, created_at, started_at, finished_at},
response, reported, report_error, error: {exit_code, code, reason, message}}.` + adminExitCodes,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.env, o.action = args[0], args[1]
			if o.confirmEnv == "" {
				o.confirmEnv = confirmAliased
			}
			body, err := readAdminBody(jsonArg, file, cmd.InOrStdin())
			if err != nil {
				return err
			}
			o.body = body
			o.progress = cmd.ErrOrStderr()
			doc, err := runAdminCall(cmd.Context(), o)
			if jsonOut {
				return writeAdminJSON(cmd.OutOrStdout(), o.env, nilIfNoDoc(doc), err)
			}
			if doc != nil {
				writeAdminCall(cmd.OutOrStdout(), cmd.ErrOrStderr(), doc)
			}
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&jsonArg, "json", "", "The request message as Connect JSON; @file reads a file, - reads stdin")
	f.StringVar(&file, "file", "", "Read the request message (Connect JSON) from this file")
	f.StringVar(&o.reason, "reason", "", "Why you run it; required unless the action makes it optional (recorded on the run, never in platform events)")
	f.StringVar(&o.confirmEnv, "confirm-env", "", "The env's name, typed: required by an action that asks for a typed confirmation, and by a dangerous one")
	f.StringVar(&confirmAliased, "confirm", "", "Same as --confirm-env")
	f.StringVar(&o.idempotencyKey, "idempotency-key", "", "Repeating a key answers the earlier run instead of running again (default: a fresh key when the action needs approval or is idempotent)")
	f.StringVar(&o.asUser, "as-user", "", "Run as this app user (the action must declare impersonate and the env allow impersonation)")
	f.BoolVar(&o.dryRun, "dry-run", false, "Ask the handler to change nothing (the action must declare dry_run)")
	f.BoolVar(&o.wait, "wait", false, "When the run waits for approval, wait for the decision (and on a port-forward env, then run it)")
	f.DurationVar(&o.waitTimeout, "wait-timeout", 30*time.Minute, "With --wait: give up waiting after this long (exit 4)")
	f.BoolVar(&jsonOut, "json-out", false, "Print the run and the response as a JSON document")
	return cmd
}

func writeAdminCall(out, progress io.Writer, doc *adminCallDoc) {
	if doc.Run != nil && doc.OK {
		label := doc.Run.Label
		if label == "" {
			label = doc.Procedure
		}
		via := "by the control plane"
		if doc.Transport == "port-forward" {
			via = "over a port-forward to pod " + doc.Pod
		}
		fmt.Fprintf(progress, "run %s: %s %s in %s, called %s\n", doc.Run.ID, label, doc.Run.Status, doc.Env, via)
	}
	if len(doc.Response) > 0 {
		var v any
		if json.Unmarshal(doc.Response, &v) == nil {
			_ = writeIndentedJSON(out, v)
		}
	}
}

// ── runs ────────────────────────────────────────────────────────────────

// adminRunsDoc is the `forge admin runs --json` document.
type adminRunsDoc struct {
	OK            bool          `json:"ok"`
	Env           string        `json:"env"`
	EnvironmentID string        `json:"environment_id"`
	Runs          []adminRunDoc `json:"runs"`
	// NextCursor continues the list (--cursor); "" on the last page.
	NextCursor string `json:"next_cursor,omitempty"`
}

type adminRunsOptions struct {
	env, action, batch, cursor string
	statuses                   []string
	limit                      int
}

func newAdminRunsCmd() *cobra.Command {
	var (
		o       adminRunsOptions
		jsonOut bool
	)
	cmd := &cobra.Command{
		Use:   "runs <env>",
		Short: "List the env's admin action runs, newest first: who ran what, why, and how it ended",
		Long: `List the env's admin action runs, newest first: the action, its status,
who ran it and from where (console, cli, workflow, agent), the reason, the
pod, and the app's error code. A run never carries the response body.

--status narrows to statuses (repeatable or comma-separated): ` + strings.Join(adminRunStatuses, ", ") + `.

--json prints {ok, env, environment_id, runs: [<run, as admin call
--json-out>], next_cursor}; pass next_cursor to --cursor for the next page.` + adminExitCodes,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.env = args[0]
			doc, err := runAdminRuns(cmd.Context(), o)
			if jsonOut {
				return writeAdminJSON(cmd.OutOrStdout(), o.env, nilIfNoDoc(doc), err)
			}
			if err != nil {
				return err
			}
			writeAdminRuns(cmd.OutOrStdout(), doc)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.action, "action", "", "Only this action's runs (as admin call names it)")
	f.StringSliceVar(&o.statuses, "status", nil, "Only runs in these statuses")
	f.StringVar(&o.batch, "batch", "", "Only this batch's runs")
	f.StringVar(&o.cursor, "cursor", "", "Continue from an earlier page's next_cursor")
	f.IntVar(&o.limit, "limit", 50, "Runs per page (at most 200)")
	f.BoolVar(&jsonOut, "json", false, "Print the runs as a JSON document")
	return cmd
}

func runAdminRuns(ctx context.Context, o adminRunsOptions) (*adminRunsDoc, error) {
	if o.limit < 1 || o.limit > 200 {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--limit %d: use 1 to 200", o.limit)}
	}
	var statuses []string
	for _, s := range o.statuses {
		s = strings.ToLower(strings.TrimSpace(s))
		if !slices.Contains(adminRunStatuses, s) {
			return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--status %q: use %s", s, strings.Join(adminRunStatuses, ", "))}
		}
		statuses = append(statuses, "ADMIN_ACTION_RUN_STATUS_"+strings.ToUpper(s))
	}
	t, err := adminOpen(ctx, o.env)
	if err != nil {
		return nil, err
	}
	req := map[string]any{"environmentId": t.envID, "pageSize": o.limit}
	if o.action != "" {
		procedure := o.action
		if !strings.HasPrefix(procedure, "/") || strings.Count(procedure, "/") != 2 {
			list, err := listAdminActions(ctx, o.env, t)
			if err != nil {
				return nil, err
			}
			a, err := pickAdminAction(list.Actions, o.env, o.action)
			if err != nil {
				return nil, err
			}
			procedure = a.Procedure
		}
		req["procedure"] = procedure
	}
	if o.batch != "" {
		req["batchId"] = o.batch
	}
	if len(statuses) > 0 {
		req["statuses"] = statuses
	}
	if o.cursor != "" {
		req["cursor"] = o.cursor
	}
	var w wireAdminRuns
	if err := t.caller.Call(ctx, procListAdminActionRuns, req, &w); err != nil {
		return nil, adminCloudError(o.env, err)
	}
	doc := &adminRunsDoc{OK: true, Env: o.env, EnvironmentID: t.envID, Runs: []adminRunDoc{}, NextCursor: w.NextCursor}
	for i := range w.Runs {
		doc.Runs = append(doc.Runs, *adminRunOf(&w.Runs[i]))
	}
	return doc, nil
}

func writeAdminRuns(out io.Writer, doc *adminRunsDoc) {
	if len(doc.Runs) == 0 {
		fmt.Fprintf(out, "no admin action runs in %s\n", doc.Env)
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tCREATED\tSTATUS\tACTION\tBY\tVIA\tOUTCOME")
	for _, r := range doc.Runs {
		action := r.Label
		if action == "" {
			action = strings.TrimPrefix(r.Procedure, "/")
		}
		outcome := r.ConnectCode
		if r.Status == adminStatusPendingApproval && r.Approval != nil {
			outcome = fmt.Sprintf("%d of %d approvals", r.Approval.Approvals, r.Approval.Required)
		}
		if r.DryRun {
			action += " (dry run)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.CreatedAt, r.Status, action, r.Actor, r.Via, outcome)
	}
	_ = tw.Flush()
	if doc.NextCursor != "" {
		fmt.Fprintf(out, "\nmore: %s admin runs %s --cursor %s\n", Name(), doc.Env, doc.NextCursor)
	}
}

// ── approve / decline ───────────────────────────────────────────────────

// adminDecideDoc is the `forge admin approve|decline --json` document.
type adminDecideDoc struct {
	OK            bool         `json:"ok"`
	Env           string       `json:"env"`
	EnvironmentID string       `json:"environment_id"`
	Decision      string       `json:"decision"`
	Run           *adminRunDoc `json:"run"`
	// Response is the app's response when this decision reached quorum and
	// the control plane ran the action (a hosted env). Never stored.
	Response json.RawMessage `json:"response,omitempty"`
	Error    *adminErrorDoc  `json:"error,omitempty"`
}

func newAdminDecideCmd(verb, kind string) *cobra.Command {
	var (
		reason  string
		jsonOut bool
	)
	what := map[string]string{
		"approve": "Approve a run waiting for approval; on a hosted env the quorum's last approval runs it",
		"decline": "Decline a run waiting for approval; it closes DECLINED and nothing runs",
	}[verb]
	cmd := &cobra.Command{
		Use:   verb + " <env> <run-id> --reason \"<why>\"",
		Short: what,
		Long: what + `.

The run must be waiting for approval in <env> (` + "`admin runs <env> --status pending_approval`" + `
lists them). Whether your decision counts (four eyes: the requester's own
approval counts only when the env's approvals say requester_counts) and when
quorum is reached is the control plane's call. On a hosted env the decision
that reaches quorum runs the action at once and prints its response; on a
port-forward env the requester's ` + "`admin call`" + ` (re-run, or its --wait)
runs it.

--json prints {ok, env, environment_id, decision, run, response, error}.` + adminExitCodes,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			doc, err := runAdminDecide(cmd.Context(), args[0], args[1], verb, kind, reason)
			if jsonOut {
				return writeAdminJSON(cmd.OutOrStdout(), args[0], nilIfNoDoc(doc), err)
			}
			if doc != nil {
				writeAdminDecide(cmd.OutOrStdout(), doc)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Why you "+verb+" it (required; recorded on the decision)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the decision and the run as a JSON document")
	return cmd
}

func runAdminDecide(ctx context.Context, env, runID, verb, kind, reason string) (*adminDecideDoc, error) {
	what := strings.TrimSuffix(verb, "e") + "ing an admin action run"
	if err := adminPersonOnly(what, false); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return nil, exitCodeError{code: exitWrong, msg: "refused: pass --reason \"<why>\": a decision on a run is recorded with its reason"}
	}
	t, err := adminOpen(ctx, env)
	if err != nil {
		return nil, err
	}
	if err := adminPersonOnly(what, t.machine); err != nil {
		return nil, err
	}
	// Read the run first: a decision names the env it is made for, and the
	// person sees what they decide on.
	w, err := getAdminRun(ctx, env, t, runID)
	if err != nil {
		return nil, err
	}
	if w.EnvironmentID != "" && w.EnvironmentID != t.envID {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("refused: run %s is not a run of %s; nothing was decided", runID, env)}
	}
	if run := adminRunOf(w); run.Status != adminStatusPendingApproval {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("run %s is %s, not waiting for approval; nothing was decided", runID, run.Status)}
	}
	var reply wireAdminRunReply
	if err := t.caller.Call(ctx, procDecideAdminActionRun, map[string]any{"runId": runID, "decision": kind, "reason": strings.TrimSpace(reason)}, &reply); err != nil {
		return nil, adminCloudError(env, err)
	}
	doc := &adminDecideDoc{OK: true, Env: env, EnvironmentID: t.envID, Decision: verb, Run: adminRunOf(reply.Run)}
	if reply.ResponseJSON != "" && json.Valid([]byte(reply.ResponseJSON)) {
		doc.Response = json.RawMessage(reply.ResponseJSON)
	}
	if doc.Run != nil && doc.Run.Status == adminStatusFailed {
		doc.OK = false
		msg := fmt.Sprintf("your approval ran run %s, and it failed: the app answered %s: %s", doc.Run.ID, doc.Run.ConnectCode, doc.Run.ErrorMessage)
		doc.Error = &adminErrorDoc{ExitCode: exitWrong, Code: doc.Run.ConnectCode, Message: msg}
		return doc, exitCodeError{code: exitWrong, verdict: true, msg: msg}
	}
	return doc, nil
}

func writeAdminDecide(out io.Writer, doc *adminDecideDoc) {
	r := doc.Run
	if r == nil {
		fmt.Fprintf(out, "%sd\n", doc.Decision)
		return
	}
	label := r.Label
	if label == "" {
		label = r.Procedure
	}
	fmt.Fprintf(out, "%sd run %s (%s in %s): now %s", doc.Decision, r.ID, label, doc.Env, r.Status)
	if r.Approval != nil {
		fmt.Fprintf(out, ", %d of %d approvals", r.Approval.Approvals, r.Approval.Required)
	}
	fmt.Fprintln(out)
	if r.Status == adminStatusPendingApproval && r.Approval != nil && r.Approval.Status == "approved" {
		fmt.Fprintf(out, "approved: the requester's `%s admin call` with idempotency key %s (or its --wait) now runs it\n", Name(), r.IdempotencyKey)
	}
	if len(doc.Response) > 0 {
		var v any
		if json.Unmarshal(doc.Response, &v) == nil {
			_ = writeIndentedJSON(out, v)
		}
	}
}
