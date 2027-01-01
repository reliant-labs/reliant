package cli

// `forge ml remediations`: reads the remediation actions the control plane
// proposed for an org's fleet (docs/proposals/ml-remediation.md §7.2), from
// controlplane.v1.MlRemediationService's ListMlRemediations and
// GetMlRemediation. Read-only: approving and declining stay in the console.
//
// forge calls the control plane through its own proto3-JSON Connect client
// (internal/cloud), so the wire structs below are the subset of
// controlplane.v1.MlRemediation forge reads; a field forge does not read is a
// field forge cannot break on.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cloud"
)

const (
	procListMlRemediations = "controlplane.v1.MlRemediationService/ListMlRemediations"
	procGetMlRemediation   = "controlplane.v1.MlRemediationService/GetMlRemediation"
)

// MLRemediationsSchema is the apiVersion of `forge ml remediations --json`
// and `forge ml remediations get --json`. Keys are only ever added.
const MLRemediationsSchema = "forge.dev/ml-remediations/v1"

// mlRemediationStates are the --state values, in the proto's order, with
// their wire names. Closed states are returned only with include_closed.
var mlRemediationStates = []struct {
	name, wire string
	closed     bool
}{
	{"proposed", "ML_REMEDIATION_STATE_PROPOSED", false},
	{"approved", "ML_REMEDIATION_STATE_APPROVED", false},
	{"declined", "ML_REMEDIATION_STATE_DECLINED", true},
	{"expired", "ML_REMEDIATION_STATE_EXPIRED", false},
	{"applied", "ML_REMEDIATION_STATE_APPLIED", true},
	{"failed", "ML_REMEDIATION_STATE_FAILED", true},
	{"suppressed", "ML_REMEDIATION_STATE_SUPPRESSED", true},
}

// mlRemediationStateName is the lowercase name of a wire state; an unknown
// value (a newer control plane's) is lowercased without its prefix.
func mlRemediationStateName(wire string) string {
	for _, s := range mlRemediationStates {
		if s.wire == wire {
			return s.name
		}
	}
	return strings.ToLower(strings.TrimPrefix(wire, "ML_REMEDIATION_STATE_"))
}

// Wire structs: proto3-JSON of controlplane.v1.MlRemediation.
type wireMlRemediationSubject struct {
	Kind      string `json:"kind,omitempty"`
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

type wireMlRemediationRun struct {
	UID       string `json:"uid,omitempty"`
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Attempt   int    `json:"attempt,omitempty"`
}

type wireMlRemediation struct {
	ID             string                    `json:"id,omitempty"`
	ClusterID      string                    `json:"clusterId,omitempty"`
	Env            string                    `json:"env,omitempty"`
	Rule           string                    `json:"rule,omitempty"`
	Action         string                    `json:"action,omitempty"`
	Subject        *wireMlRemediationSubject `json:"subject,omitempty"`
	Run            *wireMlRemediationRun     `json:"run,omitempty"`
	State          string                    `json:"state,omitempty"`
	Mode           string                    `json:"mode,omitempty"`
	PolicyDigest   string                    `json:"policyDigest,omitempty"`
	FindingID      string                    `json:"findingId,omitempty"`
	Commands       []string                  `json:"commands,omitempty"`
	Evidence       []string                  `json:"evidence,omitempty"`
	Needs          []string                  `json:"needs,omitempty"`
	Reason         string                    `json:"reason,omitempty"`
	CreatedAt      string                    `json:"createdAt,omitempty"`
	UpdatedAt      string                    `json:"updatedAt,omitempty"`
	ExpiresAt      string                    `json:"expiresAt,omitempty"`
	DecidedBy      string                    `json:"decidedBy,omitempty"`
	DecidedAt      string                    `json:"decidedAt,omitempty"`
	DecisionReason string                    `json:"decisionReason,omitempty"`
}

// MLRemediationSubject is the object an action acts on.
type MLRemediationSubject struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// MLRemediationRun is the run on the subject; all empty when none.
type MLRemediationRun struct {
	UID       string `json:"uid"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Attempt   int    `json:"attempt"`
}

// MLRemediationView is one action in the forge.dev/ml-remediations/v1
// document. Every key is always present (empty string, empty list); times
// are RFC 3339 or "".
type MLRemediationView struct {
	ID             string               `json:"id"`
	ClusterID      string               `json:"cluster_id"`
	Env            string               `json:"env"`
	Rule           string               `json:"rule"`
	Action         string               `json:"action"`
	Subject        MLRemediationSubject `json:"subject"`
	Run            MLRemediationRun     `json:"run"`
	State          string               `json:"state"`
	Mode           string               `json:"mode"`
	PolicyDigest   string               `json:"policy_digest"`
	FindingID      string               `json:"finding_id"`
	Commands       []string             `json:"commands"`
	Evidence       []string             `json:"evidence"`
	Needs          []string             `json:"needs"`
	Reason         string               `json:"reason"`
	CreatedAt      string               `json:"created_at"`
	UpdatedAt      string               `json:"updated_at"`
	ExpiresAt      string               `json:"expires_at"`
	DecidedBy      string               `json:"decided_by"`
	DecidedAt      string               `json:"decided_at"`
	DecisionReason string               `json:"decision_reason"`
}

// MLRemediationsDocument is `forge ml remediations --json`.
type MLRemediationsDocument struct {
	Schema string `json:"schema"`
	Env    string `json:"env"`
	OrgID  string `json:"org_id"`
	// Filters are the flags given: cluster, state ("" when unset).
	Cluster      string              `json:"cluster"`
	State        string              `json:"state"`
	Remediations []MLRemediationView `json:"remediations"`
}

// MLRemediationDocument is `forge ml remediations get --json`.
type MLRemediationDocument struct {
	Schema      string            `json:"schema"`
	Env         string            `json:"env"`
	OrgID       string            `json:"org_id"`
	Remediation MLRemediationView `json:"remediation"`
}

func viewMLRemediation(w wireMlRemediation) MLRemediationView {
	v := MLRemediationView{
		ID: w.ID, ClusterID: w.ClusterID, Env: w.Env, Rule: w.Rule, Action: w.Action,
		State: mlRemediationStateName(w.State), Mode: w.Mode, PolicyDigest: w.PolicyDigest,
		FindingID: w.FindingID, Reason: w.Reason, CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt,
		ExpiresAt: w.ExpiresAt, DecidedBy: w.DecidedBy, DecidedAt: w.DecidedAt,
		DecisionReason: w.DecisionReason,
		Commands:       nonNilStrings(w.Commands), Evidence: nonNilStrings(w.Evidence), Needs: nonNilStrings(w.Needs),
	}
	if w.Subject != nil {
		v.Subject = MLRemediationSubject(*w.Subject)
	}
	if w.Run != nil {
		v.Run = MLRemediationRun(*w.Run)
	}
	return v
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

type mlRemediationsOptions struct {
	env     string
	token   string
	cluster string
	state   string
	jsonOut bool
	stdout  io.Writer
}

// mlRemediationsClient resolves the env's control plane, credential and org.
// A var so tests point it at an httptest server.
var mlRemediationsClient = func(ctx context.Context, env, token string) (cloudCaller, string, error) {
	return clusterConnectClient(ctx, env, token)
}

func newMLRemediationsCmd() *cobra.Command {
	o := mlRemediationsOptions{}
	cmd := &cobra.Command{
		Use:   "remediations",
		Short: "List the remediation actions the control plane proposed for your clusters (read-only)",
		Long: `List the ML remediation actions the env's control plane holds for your org:
the proposals its planner made (cordon a node, replace and resume a run) and
their decisions, newest first. Read-only; approve and decline in the console.

Without --state it lists the open ones (proposed, expired, approved); a closed
--state (declined, applied, failed, suppressed) asks for closed ones too.

  --env      the env whose control plane to read (required)
  --cluster  only this cluster id
  --state    proposed | approved | declined | expired | applied | failed | suppressed
  --json     print the ` + MLRemediationsSchema + ` document: schema, env, org_id,
             cluster, state, remediations[] {id, cluster_id, env, rule, action,
             subject {kind, name, namespace}, run {uid, name, namespace,
             attempt}, state, mode, policy_digest, finding_id, commands,
             evidence, needs, reason, created_at, updated_at, expires_at,
             decided_by, decided_at, decision_reason}. Keys are only ever added.

Exit codes: 0 listed (an empty list included); 1 bad input; 2 the control
plane could not be read (unreachable, refused the credential, or predates
ML remediation).

Examples:
  forge ml remediations --env prod
  forge ml remediations --env prod --cluster gke_acme_h100 --state proposed --json
  forge ml remediations get 3f2a9c01 --env prod`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.stdout = cmd.OutOrStdout()
			return runMLRemediationsList(cmd.Context(), o)
		},
	}
	addMLRemediationsFlags(cmd, &o)
	cmd.Flags().StringVar(&o.cluster, "cluster", "", "only this cluster id")
	cmd.Flags().StringVar(&o.state, "state", "", "only this state: proposed, approved, declined, expired, applied, failed, suppressed")
	cmd.AddCommand(newMLRemediationsGetCmd())
	return cmd
}

func addMLRemediationsFlags(cmd *cobra.Command, o *mlRemediationsOptions) {
	cmd.Flags().StringVar(&o.env, "env", "", "Environment whose control plane to read (required)")
	cmd.Flags().StringVar(&o.token, "token", "", "Credential to use, ahead of the env var and the credentials file")
	cmd.Flags().BoolVar(&o.jsonOut, "json", false, "print the "+MLRemediationsSchema+" document on stdout")
}

func newMLRemediationsGetCmd() *cobra.Command {
	o := mlRemediationsOptions{}
	cmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Show one remediation action: its commands and evidence",
		Long: `Show one ML remediation action by its id (the full id, as the control plane
holds it): what it acts on, why, the kubectl commands that carry it out (each
with an explicit --context), the evidence and the permissions act mode would
need.

--json prints the ` + MLRemediationsSchema + ` document with one "remediation".

Exit codes: 0 shown; 1 no such action in your org, or bad input; 2 the
control plane could not be read.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.stdout = cmd.OutOrStdout()
			return runMLRemediationsGet(cmd.Context(), args[0], o)
		},
	}
	addMLRemediationsFlags(cmd, &o)
	return cmd
}

func mlRemediationsState(s string) (wire string, closed bool, err error) {
	if s == "" {
		return "", false, nil
	}
	for _, st := range mlRemediationStates {
		if st.name == strings.ToLower(strings.TrimSpace(s)) {
			return st.wire, st.closed, nil
		}
	}
	names := make([]string, 0, len(mlRemediationStates))
	for _, st := range mlRemediationStates {
		names = append(names, st.name)
	}
	return "", false, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--state %q is not a remediation state: one of %s", s, strings.Join(names, ", "))}
}

func runMLRemediationsList(ctx context.Context, o mlRemediationsOptions) error {
	wireState, closed, err := mlRemediationsState(o.state)
	if err != nil {
		return err
	}
	client, org, err := mlRemediationsConnect(ctx, o)
	if err != nil {
		return err
	}
	req := map[string]any{"orgId": org}
	if o.cluster != "" {
		req["clusterId"] = o.cluster
	}
	if closed {
		req["includeClosed"] = true
	}
	var resp struct {
		Remediations []wireMlRemediation `json:"remediations"`
	}
	if err := client.Call(ctx, procListMlRemediations, req, &resp); err != nil {
		return mlRemediationsCallError("list ML remediations", o.env, err)
	}
	doc := MLRemediationsDocument{Schema: MLRemediationsSchema, Env: o.env, OrgID: org,
		Cluster: o.cluster, State: strings.ToLower(strings.TrimSpace(o.state)), Remediations: []MLRemediationView{}}
	for _, w := range resp.Remediations {
		if wireState != "" && w.State != wireState {
			continue
		}
		doc.Remediations = append(doc.Remediations, viewMLRemediation(w))
	}
	if o.jsonOut {
		return writeJSONDocument(o.stdout, doc)
	}
	writeMLRemediationsTable(o.stdout, doc)
	return nil
}

func runMLRemediationsGet(ctx context.Context, id string, o mlRemediationsOptions) error {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 128 {
		return exitCodeError{code: exitWrong, msg: "a remediation id is 1 to 128 characters"}
	}
	client, org, err := mlRemediationsConnect(ctx, o)
	if err != nil {
		return err
	}
	var resp struct {
		Remediation *wireMlRemediation `json:"remediation"`
	}
	if err := client.Call(ctx, procGetMlRemediation, map[string]any{"orgId": org, "remediationId": id}, &resp); err != nil {
		var ce *cloud.Error
		if errors.As(err, &ce) && ce.HasCode("not_found") {
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf("no remediation %q in your org on env %s's control plane (list them with `forge ml remediations --env %s`)", id, o.env, o.env)}
		}
		return mlRemediationsCallError("get ML remediation "+id, o.env, err)
	}
	if resp.Remediation == nil {
		return exitCodeError{code: exitUndetermined, msg: "the control plane answered GetMlRemediation with no remediation"}
	}
	doc := MLRemediationDocument{Schema: MLRemediationsSchema, Env: o.env, OrgID: org, Remediation: viewMLRemediation(*resp.Remediation)}
	if o.jsonOut {
		return writeJSONDocument(o.stdout, doc)
	}
	writeMLRemediationDetail(o.stdout, doc.Remediation)
	return nil
}

// mlRemediationsConnect resolves the client; a failure to reach or
// authenticate is exit 2 (we could not look).
func mlRemediationsConnect(ctx context.Context, o mlRemediationsOptions) (cloudCaller, string, error) {
	if strings.TrimSpace(o.env) == "" {
		return nil, "", exitCodeError{code: exitWrong, msg: "--env is required: it names which control plane to read, from that env's forge.ControlPlane declaration"}
	}
	client, org, err := mlRemediationsClient(ctx, o.env, o.token)
	if err != nil {
		return nil, "", exitCodeError{code: exitUndetermined, msg: err.Error()}
	}
	return client, org, nil
}

// personOnlyFix is what to do when a control plane takes an action from a
// person only and refused the token presented. Under a host application there
// is no `forge login` to suggest.
func personOnlyFix() string {
	if cloud.HostSignsIn() {
		return "review them in the console"
	}
	return "run `forge login` and retry without --token or the token env var, or review them in the console"
}

// mlRemediationsCallError maps a failed call onto exit 2 with what to do.
//
// The control plane gives the reads to a person only: a machine credential is
// refused with reason "human_only", and a forge CLI login (rlci_) is refused
// with "cli_login_not_allowed" while its CLI-login table keeps the rpcs
// console-only. Both are named here, not hidden behind the server's prose.
func mlRemediationsCallError(what, env string, err error) error {
	var ce *cloud.Error
	if errors.As(err, &ce) {
		switch {
		case ce.HasReason("human_only"):
			return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: env %s's control plane gives ML remediations to a person only and refused this credential, a token (human_only): %s", what, env, personOnlyFix())}
		case ce.HasReason("cli_login_not_allowed"):
			return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: env %s's control plane does not admit a forge CLI login to ML remediations yet (cli_login_not_allowed): review them in the console until it does", what, env)}
		case ce.HasReason("FEATURE_NOT_ENTITLED"):
			return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: your org has no ML entitlement on env %s's control plane (ML remediation is early access, by request)", what, env)}
		case ce.HasCode("unimplemented") || ce.HTTPStatus == 404:
			return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: env %s's control plane predates ML remediation (%v)", what, env, err)}
		}
	}
	return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: %v", what, err)}
}

// mlShortID is the first 12 characters of an action id: enough to tell the
// planner's 32-hex ids apart in a table.
func mlShortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func mlRemediationSubjectText(s MLRemediationSubject) string {
	if s.Name == "" {
		return "-"
	}
	t := strings.ToLower(s.Kind) + "/" + s.Name
	if s.Namespace != "" {
		t = s.Namespace + "/" + t
	}
	return t
}

func mlRemediationRunText(r MLRemediationRun) string {
	if r.Name == "" {
		return "-"
	}
	t := r.Name
	if r.Namespace != "" {
		t = r.Namespace + "/" + t
	}
	return fmt.Sprintf("%s#%d", t, r.Attempt)
}

// mlRemediationWhen is the table's last column: when a decided action was
// decided, else when an open one expires.
func mlRemediationWhen(v MLRemediationView) string {
	if v.DecidedAt != "" {
		return "decided " + mlShortTime(v.DecidedAt)
	}
	if v.ExpiresAt != "" && (v.State == "proposed" || v.State == "expired") {
		return "expires " + mlShortTime(v.ExpiresAt)
	}
	return "-"
}

func mlShortTime(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format("2006-01-02 15:04Z")
}

func writeMLRemediationsTable(w io.Writer, doc MLRemediationsDocument) {
	if len(doc.Remediations) == 0 {
		fmt.Fprintf(w, "no ML remediations on env %s's control plane match\n", doc.Env)
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tRULE\tACTION\tSUBJECT\tRUN\tCLUSTER\tEXPIRES/DECIDED")
	for _, v := range doc.Remediations {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", mlShortID(v.ID), v.State, evalOrDash(v.Rule),
			evalOrDash(v.Action), mlRemediationSubjectText(v.Subject), mlRemediationRunText(v.Run),
			evalOrDash(v.ClusterID), mlRemediationWhen(v))
	}
	_ = tw.Flush()
}

func writeMLRemediationDetail(w io.Writer, v MLRemediationView) {
	fmt.Fprintf(w, "remediation %s\n", v.ID)
	rows := [][2]string{
		{"state", v.State}, {"rule", v.Rule}, {"action", v.Action},
		{"subject", mlRemediationSubjectText(v.Subject)}, {"run", mlRemediationRunText(v.Run)},
		{"cluster", v.ClusterID}, {"env", v.Env}, {"mode", v.Mode}, {"policy digest", v.PolicyDigest},
		{"finding", v.FindingID}, {"reason", v.Reason}, {"created", v.CreatedAt}, {"expires", v.ExpiresAt},
		{"decided by", v.DecidedBy}, {"decided at", v.DecidedAt}, {"decision reason", v.DecisionReason},
	}
	for _, r := range rows {
		if r[1] != "" && r[1] != "-" {
			fmt.Fprintf(w, "  %-16s %s\n", r[0]+":", r[1])
		}
	}
	for _, sec := range []struct {
		title string
		items []string
	}{{"commands", v.Commands}, {"evidence", v.Evidence}, {"needs (act mode)", v.Needs}} {
		fmt.Fprintf(w, "\n%s:\n", sec.title)
		if len(sec.items) == 0 {
			fmt.Fprintln(w, "  (none)")
		}
		for _, it := range sec.items {
			fmt.Fprintf(w, "  %s\n", it)
		}
	}
}
