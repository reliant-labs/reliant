package cli

// `forge admin call`: run one admin action. The control plane admits it
// (grant, role, reason, confirmation, rate, idempotency, approvals) and
// audits it before anything reaches the app; then either it calls the app
// itself (a hosted env) or, for an env it does not reach, it answers
// FailedPrecondition cli_delivered and forge mints a pod-bound token and
// calls the app over a port-forward (admin_cluster.go).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/cloud"
)

// adminMaxBodyBytes is InvokeAdminActionRequest.request_json's bound.
const adminMaxBodyBytes = 64 << 10

type adminCallOptions struct {
	env, action    string
	body           []byte
	reason         string
	idempotencyKey string
	confirmEnv     string
	asUser         string
	dryRun         bool
	wait           bool
	waitTimeout    time.Duration
	// progress takes the lines a person watching needs (stderr).
	progress io.Writer
}

// adminCallDoc is the `forge admin call --json-out` document.
type adminCallDoc struct {
	OK            bool   `json:"ok"`
	Env           string `json:"env"`
	EnvironmentID string `json:"environment_id,omitempty"`
	Procedure     string `json:"procedure,omitempty"`
	// Transport is "control-plane" (the control plane called the app) or
	// "port-forward" (forge did, with a token the control plane minted).
	Transport      string `json:"transport,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Pod is the pod forge called (port-forward only).
	Pod string       `json:"pod,omitempty"`
	Run *adminRunDoc `json:"run,omitempty"`
	// Response is the app's response, redacted by the app (and, through the
	// control plane, again by it). Present only on success.
	Response json.RawMessage `json:"response,omitempty"`
	// Reported says whether the control plane recorded the outcome
	// (port-forward only); a run never reported shows UNREPORTED.
	Reported    *bool          `json:"reported,omitempty"`
	ReportError string         `json:"report_error,omitempty"`
	Error       *adminErrorDoc `json:"error,omitempty"`
}

// adminPersonOnly refuses running or deciding an action from CI or with a CI
// identity's credential: both are a person's acts, audited as theirs.
func adminPersonOnly(what string, machine bool) error {
	if !buildinfo.IsCI() && !machine {
		return nil
	}
	return exitCodeError{code: exitNeedsHuman, msg: fmt.Sprintf(
		"refused: %s is a person's act, and this is a CI run or a CI identity's credential; nothing was run or decided.\n"+
			"A person runs it from their own terminal, signed in with `%s login`, or in the Forge console", what, Name())}
}

// readAdminBody is the request body: --file, --json (literal, @file or - for
// stdin), else "{}". It is sent byte for byte (the token binds its SHA-256),
// so it is only trimmed and checked to be one JSON object.
func readAdminBody(jsonArg, file string, stdin io.Reader) ([]byte, error) {
	var raw []byte
	var err error
	switch {
	case jsonArg != "" && file != "":
		return nil, exitCodeError{code: exitWrong, msg: "give the request body once: --json or --file, not both"}
	case file != "":
		raw, err = os.ReadFile(file)
	case jsonArg == "-":
		raw, err = io.ReadAll(io.LimitReader(stdin, adminMaxBodyBytes+1))
	case strings.HasPrefix(jsonArg, "@"):
		raw, err = os.ReadFile(strings.TrimPrefix(jsonArg, "@"))
	case jsonArg != "":
		raw = []byte(jsonArg)
	default:
		raw = []byte("{}")
	}
	if err != nil {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("read the request body: %v", err)}
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) > adminMaxBodyBytes {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("the request body is over %d bytes", adminMaxBodyBytes)}
	}
	if !json.Valid(raw) || len(raw) == 0 || raw[0] != '{' {
		return nil, exitCodeError{code: exitWrong, msg: "the request body must be one JSON object, the rpc's request message as Connect JSON (e.g. '{\"orderId\":\"o-1\"}')"}
	}
	return raw, nil
}

// pickAdminAction finds the action name names: its procedure
// ("/pkg.Service/Method" or without the slash), its id ("pkg.Service.Method"),
// "Service.Method", or the bare method when only one service has it.
func pickAdminAction(actions []wireAdminAction, env, name string) (wireAdminAction, error) {
	name = strings.TrimSpace(name)
	var hits []wireAdminAction
	for _, a := range actions {
		short := a.Service[strings.LastIndex(a.Service, ".")+1:]
		for _, form := range []string{a.Procedure, strings.TrimPrefix(a.Procedure, "/"), a.Service + "." + a.Method, short + "." + a.Method, short + "/" + a.Method, a.Method} {
			if form != "" && form == name {
				hits = append(hits, a)
				break
			}
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	names := func(as []wireAdminAction) string {
		var out []string
		for _, a := range as {
			out = append(out, a.Procedure)
		}
		sort.Strings(out)
		if len(out) == 0 {
			return "none"
		}
		return strings.Join(out, ", ")
	}
	if len(hits) > 1 {
		return wireAdminAction{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%q names %d actions in %s (%s): give the service too", name, len(hits), env, names(hits))}
	}
	return wireAdminAction{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("env %s's running release offers no admin action %q; it offers: %s (`%s admin list %s`)", env, name, names(actions), Name(), env)}
}

// adminWhyNot explains an action the caller may not invoke, with its exit
// code: 2 when it is the platform's doing (no capability, keys not yet
// delivered), 1 otherwise.
func adminWhyNot(env string, a wireAdminAction) error {
	why := adminEnum(a.WhyNot, "ADMIN_ACTION_UNAVAILABLE_REASON_")
	code := exitWrong
	var msg string
	switch why {
	case "no_grant":
		msg = fmt.Sprintf("you hold no admin:invoke grant for %s: an org owner or admin grants it in the console", env)
	case "no_role":
		msg = fmt.Sprintf("you hold none of its roles in %s (%s): forge.AdminActions roles in deploy/kcl/%s say who holds each", env, strings.Join(a.Roles, ", "), env)
	case "role_unheld":
		msg = fmt.Sprintf("nobody holds any of its roles in %s (%s): declare members in forge.AdminActions roles in deploy/kcl/%s", env, strings.Join(a.Roles, ", "), env)
	case "action_disabled":
		msg = fmt.Sprintf("%s's KCL disables it", env)
	case "environment_disabled":
		msg = fmt.Sprintf("%s does not enable admin actions (forge.AdminActions {enabled = True} in deploy/kcl/%s, then deploy)", env, env)
	case "no_capability":
		code, msg = exitUndetermined, fmt.Sprintf("this control plane cannot run admin actions for %s's runtime", env)
	case "keys_not_delivered":
		code, msg = exitUndetermined, fmt.Sprintf("%s's signing keys are not delivered to the app yet", env)
	default:
		msg = "the control plane says it is not invocable (" + why + ")"
	}
	return exitCodeError{code: code, msg: fmt.Sprintf("refused: you cannot run %s in %s now: %s", a.Procedure, env, msg)}
}

// newIdempotencyKey is a fresh key for a run that needs one.
func newIdempotencyKey() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "cli-" + hex.EncodeToString(b[:])
}

func runAdminCall(ctx context.Context, o adminCallOptions) (*adminCallDoc, error) {
	if o.progress == nil {
		o.progress = io.Discard
	}
	if err := adminPersonOnly("running an admin action", false); err != nil {
		return nil, err
	}
	t, err := adminOpen(ctx, o.env)
	if err != nil {
		return nil, err
	}
	if err := adminPersonOnly("running an admin action", t.machine); err != nil {
		return nil, err
	}
	list, err := listAdminActions(ctx, o.env, t)
	if err != nil {
		return nil, err
	}
	if !list.Enabled {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("refused: %s does not enable admin actions: declare forge.AdminActions {enabled = True} in deploy/kcl/%s and deploy", o.env, o.env)}
	}
	a, err := pickAdminAction(list.Actions, o.env, o.action)
	if err != nil {
		return nil, err
	}
	if !a.Invocable {
		return nil, adminWhyNot(o.env, a)
	}
	// What the control plane would refuse without running anything, asked
	// here so the person is not sent round twice.
	if adminEnum(a.Reason, "ADMIN_ACTION_REASON_") != "optional" && strings.TrimSpace(o.reason) == "" {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("refused: %s needs a reason: pass --reason \"<why>\" (it is recorded on the run)", a.Procedure)}
	}
	if (adminEnum(a.Confirm, "ADMIN_ACTION_CONFIRM_") == "typed" || a.Dangerous) && o.confirmEnv == "" {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("refused: %s needs the env's name typed: pass --confirm-env %s", a.Procedure, o.env)}
	}
	if o.dryRun && !a.SupportsDryRun {
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("refused: %s does not honour a dry run (its proto does not declare dry_run)", a.Procedure)}
	}
	// A run that needs approval is executed later from the same key and
	// body, so it always carries a key; so does an idempotent action.
	if o.idempotencyKey == "" && (a.RequiresApproval || a.Idempotent) {
		o.idempotencyKey = newIdempotencyKey()
	}
	doc := &adminCallDoc{Env: o.env, EnvironmentID: t.envID, Procedure: a.Procedure, IdempotencyKey: o.idempotencyKey, Transport: "control-plane"}
	req := adminInvocation(t, list.ReleaseID, a, o)
	req["via"] = "cli"
	var reply wireAdminRunReply
	err = t.caller.Call(ctx, procInvokeAdminAction, req, &reply)
	var ce *cloud.Error
	if errors.As(err, &ce) && ce.Reason == reasonAdminCLIDelivered {
		doc.Transport = "port-forward"
		return runAdminCallCluster(ctx, t, list, a, o, doc)
	}
	if err != nil {
		return nil, adminCloudError(o.env, err)
	}
	doc.Run = adminRunOf(reply.Run)
	if reply.ResponseJSON != "" && json.Valid([]byte(reply.ResponseJSON)) {
		doc.Response = json.RawMessage(reply.ResponseJSON)
	}
	if o.wait && doc.Run != nil && !adminRunSettled(doc.Run.Status) {
		r, timedOut, werr := waitAdminRun(ctx, o, t, doc.Run, func(r *adminRunDoc) bool { return adminRunSettled(r.Status) })
		if r != nil {
			doc.Run = r
		}
		if werr != nil {
			return doc, werr
		}
		if timedOut {
			fmt.Fprintf(o.progress, "--wait gave up after %s\n", o.waitTimeout)
		} else if doc.Run.Status == adminStatusSucceeded {
			fmt.Fprintln(o.progress, "the approver's decision executed the run; its response went to them and is not stored")
		}
	}
	return doc, adminRunVerdict(o.env, doc)
}

// adminInvocation is the body InvokeAdminAction and MintOperatorToken share.
func adminInvocation(t adminTarget, releaseID string, a wireAdminAction, o adminCallOptions) map[string]any {
	req := map[string]any{
		"environmentId": t.envID,
		"procedure":     a.Procedure,
		"requestJson":   string(o.body),
		"releaseId":     releaseID,
	}
	if r := strings.TrimSpace(o.reason); r != "" {
		req["reason"] = r
	}
	if o.idempotencyKey != "" {
		req["idempotencyKey"] = o.idempotencyKey
	}
	if o.confirmEnv != "" {
		req["confirmEnv"] = o.confirmEnv
	}
	if o.asUser != "" {
		req["actAsUserId"] = o.asUser
	}
	if o.dryRun {
		req["dryRun"] = true
	}
	return req
}

// runAdminCallCluster is the port-forward path: pick a ready pod, have the
// control plane mint a token bound to it, call it, report the outcome.
func runAdminCallCluster(ctx context.Context, t adminTarget, list wireAdminActions, a wireAdminAction, o adminCallOptions, doc *adminCallDoc) (*adminCallDoc, error) {
	place, err := adminClusterPlacement(ctx, o.env, a.Workload)
	if err != nil {
		return nil, err
	}
	kube, err := adminKubeOpen(place.kubeContext)
	if err != nil {
		return nil, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("env %s: %v", o.env, err)}
	}
	for mints := 0; ; mints++ {
		// The pod is chosen before the mint: the token is bound to it.
		pod, err := adminReadyPod(ctx, kube, place, o.env, a.Workload)
		if err != nil {
			return nil, err
		}
		req := adminInvocation(t, list.ReleaseID, a, o)
		req["pod"] = pod.Pod
		var m wireMintOperatorToken
		if err := t.caller.Call(ctx, procMintOperatorToken, req, &m); err != nil {
			return nil, adminCloudError(o.env, err)
		}
		doc.Run = adminRunOf(m.Run)
		if doc.Run == nil {
			return nil, exitCodeError{code: exitUndetermined, msg: "the control plane minted no run"}
		}
		if m.Token == "" {
			// Waiting for approval, or a repeat of a run already started
			// (a token is minted once per run).
			if mints > 0 || !o.wait || doc.Run.Status != adminStatusPendingApproval {
				return doc, adminRunVerdict(o.env, doc)
			}
			r, timedOut, werr := waitAdminRun(ctx, o, t, doc.Run, func(r *adminRunDoc) bool {
				return r.Status != adminStatusPendingApproval || r.Approval == nil || r.Approval.Status != "pending"
			})
			if r != nil {
				doc.Run = r
			}
			if werr != nil {
				return doc, werr
			}
			if timedOut || doc.Run.Status != adminStatusPendingApproval || doc.Run.Approval == nil || doc.Run.Approval.Status != "approved" {
				return doc, adminRunVerdict(o.env, doc)
			}
			fmt.Fprintf(o.progress, "run %s is approved; minting its token\n", doc.Run.ID)
			continue
		}
		if (m.Namespace != "" && m.Namespace != place.namespace) || (m.Workload != "" && m.Workload != a.Workload) {
			return doc, finishAdminCluster(ctx, t, o, doc, pod.Pod, adminAppOutcome{
				code: "failed_precondition", notCalled: true,
				message: fmt.Sprintf("not called: the control plane places the action in %s/%s, this checkout's KCL in %s/%s", m.Namespace, m.Workload, place.namespace, a.Workload),
			})
		}
		fmt.Fprintf(o.progress, "calling %s on pod %s/%s (run %s)\n", a.Procedure, place.namespace, pod.Pod, doc.Run.ID)
		return doc, finishAdminCluster(ctx, t, o, doc, pod.Pod, adminPost(ctx, kube, adminAppCall{
			namespace: place.namespace, pod: pod, procedure: a.Procedure, body: o.body,
			token: m.Token, idempotencyKey: o.idempotencyKey, dryRun: o.dryRun,
		}))
	}
}

// finishAdminCluster reports the outcome to the control plane and turns it
// into the command's.
func finishAdminCluster(ctx context.Context, t adminTarget, o adminCallOptions, doc *adminCallDoc, pod string, out adminAppOutcome) error {
	doc.Pod = pod
	r, err := reportAdminResult(ctx, t, doc.Run.ID, pod, out)
	reported := err == nil
	doc.Reported = &reported
	if err != nil {
		doc.ReportError = adminCloudError(o.env, err).Error()
		fmt.Fprintf(o.progress, "warning: the control plane did not record the outcome (%s); run %s shows UNREPORTED\n", doc.ReportError, doc.Run.ID)
	} else if r != nil {
		doc.Run = adminRunOf(r)
	}
	if out.code == "" {
		doc.OK = true
		doc.Response = out.response
		return nil
	}
	code, msg := exitWrong, fmt.Sprintf("run %s failed: the app answered %s: %s", doc.Run.ID, out.code, out.message)
	if out.notCalled || out.unknown {
		code, msg = exitUndetermined, fmt.Sprintf("run %s: %s", doc.Run.ID, out.message)
	}
	doc.Error = &adminErrorDoc{ExitCode: code, Code: out.code, Message: msg}
	return exitCodeError{code: code, verdict: true, msg: msg}
}

// adminRunSettled reports whether a run has ended or can no longer move
// without a person.
func adminRunSettled(status string) bool {
	switch status {
	case adminStatusPendingApproval, adminStatusQueued, adminStatusRunning:
		return false
	}
	return true
}

// adminWaitPoll is how often --wait reads the run; adminWaitAfter waits.
// Variables so a test need not wait.
var (
	adminWaitPoll  = 5 * time.Second
	adminWaitAfter = time.After
	adminWaitNow   = time.Now
)

// waitAdminRun reads run until done says so or --wait-timeout passes.
func waitAdminRun(ctx context.Context, o adminCallOptions, t adminTarget, run *adminRunDoc, done func(*adminRunDoc) bool) (*adminRunDoc, bool, error) {
	deadline := adminWaitNow().Add(o.waitTimeout)
	if run.Status == adminStatusPendingApproval {
		fmt.Fprintf(o.progress, "run %s waits for approval; waiting up to %s (another operator: %s admin approve %s %s --reason \"<why>\")\n", run.ID, o.waitTimeout, Name(), o.env, run.ID)
	}
	for {
		select {
		case <-ctx.Done():
			return run, false, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("stopped waiting for run %s: %v", run.ID, ctx.Err())}
		case <-adminWaitAfter(adminWaitPoll):
		}
		w, err := getAdminRun(ctx, o.env, t, run.ID)
		if err != nil {
			return run, false, err
		}
		run = adminRunOf(w)
		if done(run) {
			return run, false, nil
		}
		if adminWaitNow().After(deadline) {
			return run, true, nil
		}
	}
}

// adminRunVerdict is the exit a run's status gives the command, recorded in
// doc: 0 succeeded; 4 waiting for approval; 1 failed, declined, expired or
// cancelled; 2 still running, queued or never reported.
func adminRunVerdict(env string, doc *adminCallDoc) error {
	r := doc.Run
	if r == nil {
		return exitCodeError{code: exitUndetermined, msg: "the control plane answered no run"}
	}
	var code int
	var msg string
	switch r.Status {
	case adminStatusSucceeded:
		doc.OK = true
		return nil
	case adminStatusPendingApproval:
		code = exitRefused
		have, need := 0, int32(0)
		if r.Approval != nil {
			have, need = r.Approval.Approvals, r.Approval.Required
		}
		msg = fmt.Sprintf("run %s waits for approval (%d of %d): another operator approves it with `%s admin approve %s %s --reason \"<why>\"`", r.ID, have, need, Name(), env, r.ID)
		if doc.Transport == "port-forward" {
			msg += fmt.Sprintf("; then re-run this command with the same body and --idempotency-key %s (or pass --wait now) to run it", r.IdempotencyKey)
		} else {
			msg += "; the control plane runs it once approved (--wait waits for that)"
		}
	case adminStatusFailed:
		code, msg = exitWrong, fmt.Sprintf("run %s failed: the app answered %s: %s", r.ID, r.ConnectCode, r.ErrorMessage)
	case adminStatusDeclined, adminStatusExpired, adminStatusCancelled:
		code, msg = exitWrong, fmt.Sprintf("run %s was %s; nothing ran", r.ID, r.Status)
	case adminStatusRunning, adminStatusQueued:
		code, msg = exitUndetermined, fmt.Sprintf("run %s is %s: `%s admin runs %s` shows how it ends", r.ID, r.Status, Name(), env)
	default:
		code, msg = exitUndetermined, fmt.Sprintf("run %s is %s: whether the action ran is unknown", r.ID, r.Status)
	}
	doc.Error = &adminErrorDoc{ExitCode: code, Code: r.ConnectCode, Message: msg}
	return exitCodeError{code: code, verdict: true, msg: msg}
}
