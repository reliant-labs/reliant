package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cloud"
)

// A CREDENTIAL REQUEST asks for authority over one hosted secret on behalf of a
// workflow; a person decides it. Anyone in the env's org may file one (a person,
// an agent or a workflow with a token), and it is inert until an org owner or
// admin approves it with a person-authenticated `forge secret requests
// --approve`. Approving a GRANT puts the workflow on the secret's access list;
// approving a MINT also has the control plane mint a control-plane access token
// with the requested scopes into the secret, and rotate it from then on. The
// requests live on the control plane (SecretStoreService); forge files, lists
// and decides them, and never sees a value.

const (
	procRequestCredential       = "controlplane.v1.SecretStoreService/RequestCredential"
	procListCredentialRequests  = "controlplane.v1.SecretStoreService/ListCredentialRequests"
	procDecideCredentialRequest = "controlplane.v1.SecretStoreService/DecideCredentialRequest"
	procCancelCredentialRequest = "controlplane.v1.SecretStoreService/CancelCredentialRequest"

	credentialKindPrefix   = "CREDENTIAL_REQUEST_KIND_"
	credentialStatusPrefix = "CREDENTIAL_REQUEST_STATUS_"
	mintedStatusPrefix     = "MINTED_CREDENTIAL_STATUS_"

	// reasonCredentialRequestStale: an approval named a digest that is not
	// the request's. reasonCredentialRequestNotPending: the request was
	// already decided, cancelled or expired.
	reasonCredentialRequestStale      = "credential_request_stale"
	reasonCredentialRequestNotPending = "credential_request_not_pending"
)

// hostedCredentialRequests is the credential-request half of a hosted secret
// store, asserted on the writer like hostedSecretAccess.
type hostedCredentialRequests interface {
	RequestCredential(ctx context.Context, in credentialRequestInput) (credentialRequestDoc, bool, error)
	ListCredentialRequests(ctx context.Context, statuses []string, id string) ([]credentialRequestDoc, error)
	DecideCredentialRequest(ctx context.Context, id string, approve bool, reviewedDigest, note string) (credentialRequestDoc, *mintedCredentialDoc, error)
	CancelCredentialRequest(ctx context.Context, id string) (credentialRequestDoc, error)
}

// credentialRequestInput is what `forge secret request` files.
type credentialRequestInput struct {
	SecretName string
	Principal  credentialPrincipal
	Scopes     []string
	TTLDays    int
	Reason     string
	RunID      string
}

// kind is "mint" when the request names scopes, else "grant".
func (in credentialRequestInput) kind() string {
	if len(in.Scopes) > 0 {
		return "mint"
	}
	return "grant"
}

// credentialPrincipal is the workflow a request asks authority for, with the
// binding its access entry will carry.
type credentialPrincipal struct {
	Kind             string   `json:"kind"`
	ProjectID        string   `json:"project_id"`
	WorkflowName     string   `json:"workflow_name"`
	WorkflowSource   string   `json:"workflow_source,omitempty"`
	WorkflowRef      string   `json:"workflow_ref,omitempty"`
	DefinitionDigest string   `json:"definition_digest,omitempty"`
	AllowedHosts     []string `json:"allowed_hosts"`
}

// credentialRequestDoc is one request in the shape `forge secret request
// --json` and `forge secret requests --json` emit. Nothing in it can carry a
// secret value.
type credentialRequestDoc struct {
	ID                 string              `json:"id"`
	SecretName         string              `json:"secret_name"`
	Kind               string              `json:"kind"`
	Status             string              `json:"status"`
	Principal          credentialPrincipal `json:"principal"`
	Scopes             []string            `json:"scopes"`
	TTLDays            int                 `json:"ttl_days,omitempty"`
	Reason             string              `json:"reason,omitempty"`
	RunID              string              `json:"run_id,omitempty"`
	RequestedByUserID  string              `json:"requested_by_user_id,omitempty"`
	RequestedByTokenID string              `json:"requested_by_token_id,omitempty"`
	DecidedBy          string              `json:"decided_by,omitempty"`
	DecidedAt          string              `json:"decided_at,omitempty"`
	DecisionNote       string              `json:"decision_note,omitempty"`
	CreatedAt          string              `json:"created_at,omitempty"`
	ExpiresAt          string              `json:"expires_at,omitempty"`
}

// mintedCredentialDoc is the credential an approved MINT created: ids,
// versions and times, never a value.
type mintedCredentialDoc struct {
	ID             string   `json:"id"`
	SecretName     string   `json:"secret_name"`
	Status         string   `json:"status"`
	Scopes         []string `json:"scopes"`
	TTLDays        int      `json:"ttl_days,omitempty"`
	StoreVersion   int      `json:"store_version,omitempty"`
	TokenExpiresAt string   `json:"token_expires_at,omitempty"`
	NextRotationAt string   `json:"next_rotation_at,omitempty"`
	Failures       int      `json:"failures,omitempty"`
	LastFailure    string   `json:"last_failure,omitempty"`
}

// The proto3-JSON wire forms of the control plane's messages.
type credentialPrincipalWire struct {
	Kind             string   `json:"kind"`
	ProjectID        string   `json:"projectId"`
	WorkflowName     string   `json:"workflowName"`
	WorkflowSource   string   `json:"workflowSource,omitempty"`
	WorkflowRef      string   `json:"workflowRef,omitempty"`
	DefinitionDigest string   `json:"definitionDigest,omitempty"`
	AllowedHosts     []string `json:"allowedHosts,omitempty"`
}

type credentialRequestWire struct {
	ID                 string                  `json:"id"`
	SecretName         string                  `json:"secretName"`
	Kind               string                  `json:"kind"`
	Principal          credentialPrincipalWire `json:"principal"`
	Reason             string                  `json:"reason"`
	RunID              string                  `json:"runId"`
	RequestedByUserID  string                  `json:"requestedByUserId"`
	RequestedByTokenID string                  `json:"requestedByTokenId"`
	Status             string                  `json:"status"`
	DecidedBy          string                  `json:"decidedBy"`
	DecidedAt          string                  `json:"decidedAt"`
	DecisionNote       string                  `json:"decisionNote"`
	CreatedAt          string                  `json:"createdAt"`
	ExpiresAt          string                  `json:"expiresAt"`
	Scopes             []string                `json:"scopes"`
	TTLDays            int                     `json:"ttlDays"`
}

type mintedCredentialWire struct {
	ID             string   `json:"id"`
	SecretName     string   `json:"secretName"`
	Status         string   `json:"status"`
	Scopes         []string `json:"scopes"`
	TTLDays        int      `json:"ttlDays"`
	StoreVersion   int      `json:"storeVersion"`
	TokenExpiresAt string   `json:"tokenExpiresAt"`
	NextRotationAt string   `json:"nextRotationAt"`
	Failures       int      `json:"failures"`
	LastFailure    string   `json:"lastFailure"`
}

// enumWord turns a proto enum name into its lower-case word:
// CREDENTIAL_REQUEST_KIND_MINT -> mint. An enum this forge does not know
// keeps its own word, so a newer control plane's value still reads.
func enumWord(v, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(v, prefix))
}

func (w credentialRequestWire) doc() credentialRequestDoc {
	p := w.Principal
	return credentialRequestDoc{
		ID: w.ID, SecretName: w.SecretName,
		Kind:   enumWord(w.Kind, credentialKindPrefix),
		Status: enumWord(w.Status, credentialStatusPrefix),
		Principal: credentialPrincipal{
			Kind: p.Kind, ProjectID: p.ProjectID, WorkflowName: p.WorkflowName,
			WorkflowSource: p.WorkflowSource, WorkflowRef: p.WorkflowRef, DefinitionDigest: p.DefinitionDigest,
			AllowedHosts: nonNil(p.AllowedHosts),
		},
		Scopes: nonNil(w.Scopes), TTLDays: w.TTLDays, Reason: w.Reason, RunID: w.RunID,
		RequestedByUserID: w.RequestedByUserID, RequestedByTokenID: w.RequestedByTokenID,
		DecidedBy: w.DecidedBy, DecidedAt: w.DecidedAt, DecisionNote: w.DecisionNote,
		CreatedAt: w.CreatedAt, ExpiresAt: w.ExpiresAt,
	}
}

func (w *mintedCredentialWire) doc() *mintedCredentialDoc {
	if w == nil || w.ID == "" {
		return nil
	}
	return &mintedCredentialDoc{
		ID: w.ID, SecretName: w.SecretName, Status: enumWord(w.Status, mintedStatusPrefix),
		Scopes: nonNil(w.Scopes), TTLDays: w.TTLDays, StoreVersion: w.StoreVersion,
		TokenExpiresAt: w.TokenExpiresAt, NextRotationAt: w.NextRotationAt,
		Failures: w.Failures, LastFailure: w.LastFailure,
	}
}

func (w cloudSecretWriter) RequestCredential(ctx context.Context, in credentialRequestInput) (credentialRequestDoc, bool, error) {
	req := map[string]any{
		"environmentId": w.environmentID,
		"secretName":    in.SecretName,
		"kind":          credentialKindPrefix + strings.ToUpper(in.kind()),
		"principal":     credentialPrincipalWire(in.Principal),
		"reason":        in.Reason,
		"runId":         in.RunID,
	}
	if len(in.Scopes) > 0 {
		req["scopes"] = in.Scopes
		req["ttlDays"] = in.TTLDays
	}
	var resp struct {
		Request credentialRequestWire `json:"request"`
		Created bool                  `json:"created"`
	}
	if err := w.client.Call(ctx, procRequestCredential, req, &resp); err != nil {
		return credentialRequestDoc{}, false, err
	}
	return resp.Request.doc(), resp.Created, nil
}

func (w cloudSecretWriter) ListCredentialRequests(ctx context.Context, statuses []string, id string) ([]credentialRequestDoc, error) {
	wire := make([]string, 0, len(statuses))
	for _, s := range statuses {
		wire = append(wire, credentialStatusPrefix+strings.ToUpper(s))
	}
	var resp struct {
		Requests []credentialRequestWire `json:"requests"`
	}
	req := map[string]any{"environmentId": w.environmentID, "statuses": wire, "requestId": id}
	if err := w.client.Call(ctx, procListCredentialRequests, req, &resp); err != nil {
		return nil, err
	}
	out := make([]credentialRequestDoc, 0, len(resp.Requests))
	for _, r := range resp.Requests {
		out = append(out, r.doc())
	}
	return out, nil
}

func (w cloudSecretWriter) DecideCredentialRequest(ctx context.Context, id string, approve bool, reviewedDigest, note string) (credentialRequestDoc, *mintedCredentialDoc, error) {
	decision := "CREDENTIAL_DECISION_DENY"
	if approve {
		decision = "CREDENTIAL_DECISION_APPROVE"
	}
	var resp struct {
		Request credentialRequestWire `json:"request"`
		Minted  *mintedCredentialWire `json:"minted"`
	}
	req := map[string]any{"environmentId": w.environmentID, "requestId": id, "decision": decision, "reviewedDigest": reviewedDigest, "note": note}
	if err := w.client.Call(ctx, procDecideCredentialRequest, req, &resp); err != nil {
		return credentialRequestDoc{}, nil, err
	}
	return resp.Request.doc(), resp.Minted.doc(), nil
}

func (w cloudSecretWriter) CancelCredentialRequest(ctx context.Context, id string) (credentialRequestDoc, error) {
	var resp struct {
		Request credentialRequestWire `json:"request"`
	}
	if err := w.client.Call(ctx, procCancelCredentialRequest, map[string]any{"environmentId": w.environmentID, "requestId": id}, &resp); err != nil {
		return credentialRequestDoc{}, err
	}
	return resp.Request.doc(), nil
}

// openHostedCredentialRequests opens the credential-request half of the env's
// control-plane secret store. It never creates the env: a request is for a
// secret, and a secret lives in an env the control plane already has.
func openHostedCredentialRequests(ctx context.Context, envName string) (hostedCredentialRequests, cloud.Endpoint, error) {
	w, ep, err := openControlPlaneSecretWriter(ctx, envName, false, "credential requests are")
	if err != nil {
		return nil, ep, err
	}
	reqs, ok := w.(hostedCredentialRequests)
	if !ok {
		return nil, ep, fmt.Errorf("the secret store of env %q does not support credential requests", envName)
	}
	return reqs, ep, nil
}

// credentialRequestFailure is a failed credential-request call, carrying the
// exit code the verbs document. Unwrap keeps the control plane's code and
// reason in a --json error document.
type credentialRequestFailure struct {
	code int
	msg  string
	err  error
}

func (f *credentialRequestFailure) Error() string { return f.msg }
func (f *credentialRequestFailure) Unwrap() error { return f.err }
func (f *credentialRequestFailure) ExitCode() int { return f.code }

// credentialRequestError classifies err from a credential-request call:
//
//   - 2 (exitUndetermined): the control plane was not reached, or refused the
//     credential itself (sign in again);
//   - 9 (exitNeedsHuman): deciding was refused for want of a person — a
//     signed-in owner or admin holding secret:write, with a fresh step-up on
//     a protected env, using their own terminal;
//   - 1 (exitWrong): every other refusal (an invalid request, an unknown
//     scope, a request no longer pending, a stale digest, a control plane
//     that predates credential requests).
func credentialRequestError(envName string, deciding bool, err error) error {
	var ce *cloud.Error
	if !errors.As(err, &ce) {
		return &credentialRequestFailure{code: exitUndetermined, msg: err.Error(), err: err}
	}
	switch {
	case ce.Unauthenticated() || ce.HasCode(cloud.CodeUnauthenticated) || ce.HasCode(cloud.CodeUnavailable) || ce.HasCode(cloud.CodeDeadlineExceeded):
		return &credentialRequestFailure{code: exitUndetermined, msg: ce.Error(), err: ce}
	case ce.HasCode(cloud.CodeUnimplemented):
		return &credentialRequestFailure{code: exitWrong, err: ce, msg: fmt.Sprintf(
			"the control plane at %s does not serve credential requests yet (it predates them)\n"+
				"fix: grant the access directly instead: %s secret allow --env %s --workflow <name> --project <id> <NAME>", ce.Endpoint, Name(), envName)}
	case deciding && (ce.HasCode(cloud.CodePermissionDenied) || ce.HasReason(reasonStepUpRequired)):
		return &credentialRequestFailure{code: exitNeedsHuman, err: ce, msg: ce.Error() + "\n" +
			"a credential request is decided by a PERSON: an org owner or admin signed in to Reliant, holding secret:write " +
			"(and a fresh step-up code on a protected env); a token cannot decide one.\n" + credentialDecisionHandoff}

	}
	return &credentialRequestFailure{code: exitWrong, msg: ce.Error(), err: ce}
}

// Opening also performs local rendering and configuration validation. Only
// authentication and transport failures belong to exit 2 at this stage.
func credentialRequestOpenError(envName string, err error) error {
	var ce *cloud.Error
	var ne net.Error
	var ue *url.Error
	if errors.As(err, &ce) || errors.Is(err, cloud.ErrNoCredential) ||
		errors.As(err, &ne) || errors.As(err, &ue) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return credentialRequestError(envName, false, err)
	}
	return err
}

// secretRequestReport is the `forge secret request --json` document.
type secretRequestReport struct {
	Env     string               `json:"env"`
	Created bool                 `json:"created"`
	Request credentialRequestDoc `json:"request"`
}

func runSecretRequest(ctx context.Context, envName string, in credentialRequestInput, jsonOut bool, out io.Writer) error {
	reqs, ep, err := openHostedCredentialRequests(ctx, envName)
	if errors.Is(err, errHostedEnvNotFound) {
		return &credentialRequestFailure{code: exitWrong, err: err, msg: fmt.Sprintf(
			"hosted env %q is unknown to the control plane, so it has no secret to request\n"+
				"fix: deploy it, or create the secret first: %s secret set --env %s %s", envName, Name(), envName, in.SecretName)}
	}
	if err != nil {
		return credentialRequestOpenError(envName, err)
	}
	r, created, err := reqs.RequestCredential(ctx, in)
	if err != nil {
		return credentialRequestError(envName, false, err)
	}
	if jsonOut {
		return writeIndentedJSON(out, secretRequestReport{Env: envName, Created: created, Request: r})
	}
	if created {
		fmt.Fprintf(out, "filed %s request %s for %s in hosted env %q at %s\n", r.Kind, r.ID, r.SecretName, envName, ep.URL)
	} else {
		fmt.Fprintf(out, "an identical %s request is already pending: %s (%s in hosted env %q at %s)\n", r.Kind, r.ID, r.SecretName, envName, ep.URL)
	}
	writeCredentialRequest(out, r, "  ")
	fmt.Fprintf(out, "\nnothing is granted until an org owner or admin approves it in their own terminal:\n  %s secret requests --env %s --approve %s\n", Name(), envName, r.ID)
	fmt.Fprintln(out, credentialDecisionHandoff)
	return nil
}

// secretRequestsReport is the `forge secret requests --json` document. Action
// is set (approve, deny or cancel) when the command decided one request;
// Minted is the credential an approved mint created.
type secretRequestsReport struct {
	Env      string                 `json:"env"`
	Action   string                 `json:"action,omitempty"`
	Requests []credentialRequestDoc `json:"requests"`
	Minted   *mintedCredentialDoc   `json:"minted,omitempty"`
}

type secretRequestsOptions struct {
	statuses       []string
	id             string
	approve        string
	deny           string
	cancel         string
	reviewedDigest string
	note           string
	jsonOut        bool
	stepUp         bool
}

// stepUpCredentialDecision runs only in a person's terminal. The code is
// consumed locally and is never included in output or the decision request.
// The grant CompleteStepUp records belongs to the calling person and this
// environment alone, for 15 minutes; DecideCredentialRequest's approval on a
// protected environment requires exactly that grant.
func (w cloudSecretWriter) stepUpCredentialDecision(ctx context.Context, out io.Writer) error {
	if !lifecycleInteractive() {
		return &credentialRequestFailure{code: exitNeedsHuman, msg: credentialDecisionHandoff}
	}
	var challenge struct {
		SentTo string `json:"sentTo"`
	}
	if err := w.client.Call(ctx, "controlplane.v1.SecretStoreService/BeginStepUp", map[string]any{"environmentId": w.environmentID}, &challenge); err != nil {
		return err
	}
	fmt.Fprintf(out, "Enter the one-time step-up code emailed to %s: ", challenge.SentTo)
	code, err := readStepUpCode(lifecycleStdin)
	if err != nil {
		return fmt.Errorf("read step-up code: %w", err)
	}
	if code == "" {
		return errors.New("no step-up code was entered; nothing was decided")
	}
	if err := w.client.Call(ctx, "controlplane.v1.SecretStoreService/CompleteStepUp", map[string]any{"environmentId": w.environmentID, "code": code}, nil); err != nil {
		return stepUpCompletionError(err)
	}
	return nil
}

// stepUpCompletionError classifies a failed CompleteStepUp. The control plane
// answers a wrong, expired, used or exhausted code with PermissionDenied (one
// answer for all four): that is exit 9, a person re-runs --step-up for a new
// code. Every other error is returned as it is, for runSecretRequests to
// classify like any credential-request call (an outage or a refused
// credential is exit 2), so it is never mistaken for a bad code.
func stepUpCompletionError(err error) error {
	var ce *cloud.Error
	if errors.As(err, &ce) && ce.HasCode(cloud.CodePermissionDenied) && !ce.Unauthenticated() {
		return &credentialRequestFailure{code: exitNeedsHuman, err: ce, msg: ce.Error() + "\n" +
			"the step-up code was not accepted; nothing was decided. Re-run --step-up for a new code"}
	}
	return err
}

func runSecretRequests(ctx context.Context, envName string, o secretRequestsOptions, out io.Writer) error {
	report := secretRequestsReport{Env: envName, Requests: []credentialRequestDoc{}}
	action, id := o.action()
	reqs, ep, err := openHostedCredentialRequests(ctx, envName)
	switch {
	case errors.Is(err, errHostedEnvNotFound) && action == "":
		// A read: an env the control plane has not seen has no requests.
	case errors.Is(err, errHostedEnvNotFound):
		return &credentialRequestFailure{code: exitWrong, err: err, msg: fmt.Sprintf("hosted env %q is unknown to the control plane: it has no request %s", envName, id)}
	case err != nil:
		return credentialRequestOpenError(envName, err)
	default:
		switch action {
		case "approve", "deny":
			if o.stepUp {
				stepper, ok := reqs.(interface {
					stepUpCredentialDecision(context.Context, io.Writer) error
				})
				if !ok {
					return fmt.Errorf("the secret store does not support step-up")
				}
				if err := stepper.stepUpCredentialDecision(ctx, out); err != nil {
					var failure *credentialRequestFailure
					if errors.As(err, &failure) {
						return err
					}
					return credentialRequestError(envName, true, err)
				}
			}
			r, minted, err := reqs.DecideCredentialRequest(ctx, id, action == "approve", o.reviewedDigest, o.note)
			if err != nil {
				return credentialRequestError(envName, true, err)
			}
			report.Action, report.Requests, report.Minted = action, []credentialRequestDoc{r}, minted
		case "cancel":
			r, err := reqs.CancelCredentialRequest(ctx, id)
			if err != nil {
				return credentialRequestError(envName, false, err)
			}
			report.Action, report.Requests = action, []credentialRequestDoc{r}
		default:
			if report.Requests, err = reqs.ListCredentialRequests(ctx, o.statuses, o.id); err != nil {
				return credentialRequestError(envName, false, err)
			}
		}
	}
	if o.jsonOut {
		return writeIndentedJSON(out, report)
	}
	if action != "" {
		r := report.Requests[0]
		fmt.Fprintf(out, "request %s for %s in hosted env %q is now %s\n", r.ID, r.SecretName, envName, r.Status)
		writeCredentialRequest(out, r, "  ")
		if m := report.Minted; m != nil {
			fmt.Fprintf(out, "  minted credential %s: %s", m.ID, m.Status)
			if m.StoreVersion > 0 {
				fmt.Fprintf(out, ", store version %d", m.StoreVersion)
			}
			if m.NextRotationAt != "" {
				fmt.Fprintf(out, ", next rotation %s", m.NextRotationAt)
			}
			fmt.Fprintln(out)
		}
		return nil
	}
	where := ""
	if ep.URL != "" {
		where = " at " + ep.URL
	}
	fmt.Fprintf(out, "credential requests in hosted env %q%s\n\n", envName, where)
	if len(report.Requests) == 0 {
		fmt.Fprintln(out, "no requests")
		return nil
	}
	for i, r := range report.Requests {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintf(out, "%s  %s  %s  %s\n", r.ID, r.Status, r.Kind, r.SecretName)
		writeCredentialRequest(out, r, "  ")
	}
	return nil
}

func (o secretRequestsOptions) action() (string, string) {
	switch {
	case o.approve != "":
		return "approve", o.approve
	case o.deny != "":
		return "deny", o.deny
	case o.cancel != "":
		return "cancel", o.cancel
	}
	return "", ""
}

// writeCredentialRequest prints a request's principal and authority, the
// hosts first: they are where the secret may be sent.
func writeCredentialRequest(out io.Writer, r credentialRequestDoc, indent string) {
	p := r.Principal
	fmt.Fprintf(out, "%shosts:    %s\n", indent, strings.Join(p.AllowedHosts, ", "))
	fmt.Fprintf(out, "%sworkflow: %q (project %s, %s %s)\n", indent, p.WorkflowName, p.ProjectID, p.WorkflowSource, p.WorkflowRef)
	if p.DefinitionDigest != "" {
		fmt.Fprintf(out, "%sdigest:   %s\n", indent, p.DefinitionDigest)
	}
	if len(r.Scopes) > 0 {
		fmt.Fprintf(out, "%sscopes:   %s (each token lives %d days)\n", indent, strings.Join(r.Scopes, ", "), r.TTLDays)
	}
	if r.Reason != "" {
		fmt.Fprintf(out, "%sreason:   %s\n", indent, r.Reason)
	}
	if r.ExpiresAt != "" && r.Status == "pending" {
		fmt.Fprintf(out, "%sexpires:  %s\n", indent, r.ExpiresAt)
	}
	if r.DecidedBy != "" {
		fmt.Fprintf(out, "%sdecided:  by %s at %s\n", indent, r.DecidedBy, r.DecidedAt)
	}
}

func writeIndentedJSON(out io.Writer, doc any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

const credentialDecisionHandoff = `A person must use their own terminal, outside the agent/CI credential environment:
  forge login
  forge secret requests --env <env> --id <id>
Review the workflow, hosts, scopes and digest, then run:
  forge secret requests --env <env> --approve <id> --reviewed-digest <digest>
(or --deny <id>). For a protected env add --step-up and enter the emailed
one-time code at the prompt. Never give the code or a credential to an agent.`

const credentialRequestExitCodes = `
Exit codes:
  0  done: filed (or an identical request was already pending), listed, decided
  1  the input was invalid, or the control plane refused it (an unknown scope,
     a request no longer pending, a stale digest, a control plane that
     predates credential requests)
  2  the control plane could not be reached, or refused the credential
     (sign in again: forge login)`

// secretRequestFlags are `forge secret request`'s flags as given.
type secretRequestFlags struct {
	env, workflow, project, source, ref, digest, reason, runID string
	hosts, scopes                                              []string
	ttlDays                                                    int
	ttlSet, jsonOut                                            bool
}

func newSecretRequestCmd() *cobra.Command {
	var f secretRequestFlags
	cmd := &cobra.Command{
		Use:   "request --env <environment> --workflow <name> --project <id> --workflow-ref <ref> --host <host> [--scopes <s,...>] <NAME>",
		Short: "Ask an org admin to let a workflow use a hosted secret, or to mint a token into it",
		Args:  cobra.ExactArgs(1),
		Long: `File a credential request: ask for a workflow to be allowed to use the hosted
secret NAME. Nothing is granted until a PERSON (an org owner or admin) approves
it with a person-authenticated 'forge secret requests --approve'. A request
carries no value; anyone in the env's org may file one, an agent included.

Without --scopes it is a GRANT: approving puts the workflow on the secret's
access list (as 'forge secret allow' does), bound to the workflow definition
and the hosts named here. With --scopes it is a MINT: approving also has the
control plane mint a control-plane access token with those scopes into NAME
and rotate it every two thirds of --ttl-days, with no further approval. The
approver must hold every scope.

  forge secret request --env prod --workflow crm-sync --project <id> \
      --workflow-ref .reliant/workflows/crm-sync.yaml --host api.attio.com ATTIO_SECRET
  forge secret request --env prod --workflow growth-review --project <id> \
      --workflow-ref .reliant/workflows/growth-review.yaml --host api.reliantlabs.io \
      --scopes obs:read,deploy:read CP_READ

Filing is idempotent: an identical pending request is returned, not doubled.
A pending request expires after 7 days.

` + credentialDecisionHandoff + `

--json prints {"env", "created", "request"}; request is the shape
'forge secret requests --json' lists.
` + credentialRequestExitCodes,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			usage := "request --env <env> --workflow <name> --project <id> --workflow-ref <ref> --host <host> " + name
			envName, err := requireSecretEnv(f.env, usage)
			if err != nil {
				return err
			}
			if f.workflow, err = requireAccessWorkflow(f.workflow, usage); err != nil {
				return err
			}
			if f.project, err = requireAccessProject(f.project, usage); err != nil {
				return err
			}
			f.ttlSet = cmd.Flags().Changed("ttl-days")
			in, err := f.input(name)
			if err != nil {
				return err
			}
			return runSecretRequest(cmd.Context(), envName, in, f.jsonOut, cmd.OutOrStdout())
		},
	}
	addSecretEnvFlag(cmd, &f.env)
	addAccessPrincipalFlags(cmd, &f.workflow, &f.project)
	cmd.Flags().StringVar(&f.source, "workflow-source", "project", `Where the workflow is defined: "project" (a file in the project) or "account" (an account workflow)`)
	cmd.Flags().StringVar(&f.ref, "workflow-ref", "", "The workflow's repo-relative path (project) or draft id (account) (required)")
	cmd.Flags().StringVar(&f.digest, "digest", "", `Bind the grant to one version of the workflow ("wfc1:" + 64 hex)`)
	cmd.Flags().StringArrayVar(&f.hosts, "host", nil, "A host the secret may be sent to, port 443 (repeatable; at least one)")
	cmd.Flags().StringSliceVar(&f.scopes, "scopes", nil, "Mint a control-plane token with these scopes into NAME (comma-separated, e.g. obs:read,deploy:read)")
	cmd.Flags().IntVar(&f.ttlDays, "ttl-days", 0, "With --scopes: days each minted token lives, 1..90 (default 30)")
	cmd.Flags().StringVar(&f.reason, "reason", "", "Why it is needed, shown to the approver")
	cmd.Flags().StringVar(&f.runID, "run-id", "", "The run filing the request, when a run does")
	cmd.Flags().BoolVar(&f.jsonOut, "json", false, "Emit machine-readable JSON")
	return cmd
}

// input validates what the control plane would refuse anyway, so the fix
// names a flag rather than a proto field.
func (f secretRequestFlags) input(name string) (credentialRequestInput, error) {
	bad := func(format string, a ...any) (credentialRequestInput, error) {
		return credentialRequestInput{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf(format, a...)}
	}
	source, ref := strings.TrimSpace(f.source), strings.TrimSpace(f.ref)
	workflow, hosts, scopes, ttlDays, ttlSet := f.workflow, f.hosts, f.scopes, f.ttlDays, f.ttlSet
	if source != "project" && source != "account" {
		return bad("--workflow-source must be \"project\" or \"account\", got %q", source)
	}
	if ref == "" {
		return bad("--workflow-ref is required: the workflow's repo-relative path (e.g. .reliant/workflows/%s.yaml), or an account workflow's draft id", workflow)
	}
	var cleanHosts []string
	for _, h := range hosts {
		if h = strings.TrimSpace(h); h != "" {
			cleanHosts = append(cleanHosts, h)
		}
	}
	if len(cleanHosts) == 0 {
		return bad("--host is required: name every host the secret may be sent to (repeat --host; 1 to 20, exact names, port 443)")
	}
	var cleanScopes []string
	for _, s := range scopes {
		if s = strings.TrimSpace(s); s != "" {
			cleanScopes = append(cleanScopes, s)
		}
	}
	if ttlSet && len(cleanScopes) == 0 {
		return bad("--ttl-days applies to a mint: add --scopes, or drop --ttl-days")
	}
	if ttlSet && (ttlDays < 1 || ttlDays > 90) {
		return bad("--ttl-days must be 1..90, got %d", ttlDays)
	}
	return credentialRequestInput{
		SecretName: name,
		Principal: credentialPrincipal{
			Kind: secretPrincipalWorkflow, ProjectID: f.project, WorkflowName: workflow,
			WorkflowSource: source, WorkflowRef: ref, DefinitionDigest: strings.TrimSpace(f.digest), AllowedHosts: cleanHosts,
		},
		Scopes: cleanScopes, TTLDays: ttlDays, Reason: f.reason, RunID: f.runID,
	}, nil
}

func newSecretRequestsCmd() *cobra.Command {
	var (
		env string
		o   secretRequestsOptions
	)
	cmd := &cobra.Command{
		Use:   "requests --env <environment> [--status <s>]... [--approve|--deny|--cancel <id>]",
		Short: "List a hosted env's credential requests, or decide one",
		Args:  cobra.NoArgs,
		Long: `List the credential requests of a hosted env (newest first), or decide one.
An org owner or admin sees every request; anyone else sees the ones they filed.
Metadata only; values are never printed.

  forge secret requests --env prod
  forge secret requests --env prod --status pending --json
  forge secret requests --env prod --approve <id> [--reviewed-digest wfc1:...] [--note "..."]
  forge secret requests --env prod --deny <id> --note "use the read-only key"
  forge secret requests --env prod --cancel <id>

Deciding is a PERSON's act: an org owner or admin holding secret:write, with a
fresh step-up on a protected env. The control plane refuses a token, so from
an agent or CI the answer is exit 9: hand off to the person, never their token
or code. ` + credentialDecisionHandoff + `

--reviewed-digest is the workflow version you reviewed; it must equal
the request's digest when it binds one (a mismatch is refused as stale).
Cancel withdraws a pending request you filed (or any, as an admin).

--json prints {"env", "action", "requests", "minted"}: action and minted only
when deciding (minted is the credential an approved mint created).
` + credentialRequestExitCodes + `
  9  (--approve, --deny) a person must decide it in their own terminal,
     signed in as an org owner or admin`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			envName, err := requireSecretEnv(env, "requests --env <env>")
			if err != nil {
				return err
			}
			n := 0
			for _, v := range []string{o.approve, o.deny, o.cancel} {
				if v != "" {
					n++
				}
			}
			switch {
			case o.stepUp && (o.approve == "" && o.deny == "" || o.jsonOut):
				return exitCodeError{code: exitWrong, msg: "--step-up requires --approve or --deny, in an interactive terminal without --json"}
			case n > 1:
				return exitCodeError{code: exitWrong, msg: "--approve, --deny and --cancel each decide one request: give one"}
			case n == 1 && (len(o.statuses) > 0 || o.id != ""):
				return exitCodeError{code: exitWrong, msg: "--status and --id filter the list; they do not combine with --approve, --deny or --cancel"}
			case n == 0 && (o.reviewedDigest != "" || o.note != ""):
				return exitCodeError{code: exitWrong, msg: "--reviewed-digest and --note go with --approve or --deny"}
			case o.cancel != "" && (o.reviewedDigest != "" || o.note != ""):
				return exitCodeError{code: exitWrong, msg: "--cancel takes no --reviewed-digest or --note"}
			}
			for _, s := range o.statuses {
				switch s {
				case "pending", "approved", "denied", "expired", "cancelled":
				default:
					return exitCodeError{code: exitWrong, msg: fmt.Sprintf("--status %q: want pending, approved, denied, expired or cancelled", s)}
				}
			}
			return runSecretRequests(cmd.Context(), envName, o, cmd.OutOrStdout())
		},
	}
	addSecretEnvFlag(cmd, &env)
	cmd.Flags().StringArrayVar(&o.statuses, "status", nil, "Keep requests in this status: pending, approved, denied, expired, cancelled (repeatable)")
	cmd.Flags().StringVar(&o.id, "id", "", "Show only the request with this id")
	cmd.Flags().StringVar(&o.approve, "approve", "", "Approve the pending request with this id")
	cmd.Flags().StringVar(&o.deny, "deny", "", "Deny the pending request with this id")
	cmd.Flags().StringVar(&o.cancel, "cancel", "", "Withdraw the pending request with this id")
	cmd.Flags().BoolVar(&o.stepUp, "step-up", false, "With --approve or --deny: email and prompt for a protected environment's one-time code (person's terminal only)")
	cmd.Flags().StringVar(&o.reviewedDigest, "reviewed-digest", "", "With --approve: the workflow digest you reviewed (the request's, when it binds one)")
	cmd.Flags().StringVar(&o.note, "note", "", "With --approve or --deny: a note for the filer")
	cmd.Flags().BoolVar(&o.jsonOut, "json", false, "Emit machine-readable JSON")
	return cmd
}
