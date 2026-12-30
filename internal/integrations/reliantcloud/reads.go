// Copyright (c) 2026 Reliant Labs

package reliantcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	cpcommon "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	alertingv1 "github.com/reliant-labs/reliant/gen/controlplane/services/alerting/v1"
	alertingconnect "github.com/reliant-labs/reliant/gen/controlplane/services/alerting/v1/controlplanev1connect"
	deployv1 "github.com/reliant-labs/reliant/gen/controlplane/services/deploy/v1"
	deployconnect "github.com/reliant-labs/reliant/gen/controlplane/services/deploy/v1/controlplanev1connect"
	issuesv1 "github.com/reliant-labs/reliant/gen/controlplane/services/issues/v1"
	issuesconnect "github.com/reliant-labs/reliant/gen/controlplane/services/issues/v1/controlplanev1connect"
	obsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/observability/v1"
	obsconnect "github.com/reliant-labs/reliant/gen/controlplane/services/observability/v1/controlplanev1connect"
	testsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/tests/v1"
	testsconnect "github.com/reliant-labs/reliant/gen/controlplane/services/tests/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// The reliant_cloud read actions (catalog/reliant_cloud/actions/*.yaml): one
// Go executor, ReadExecutor, behind every one of them, because a read must
// reach THIS deployment's control plane, which is an in-cluster or loopback
// http origin the declarative runner (https and public hosts only, by design)
// would refuse.
//
//   - Each action is one control-plane READ rpc (reads), its request built
//     from the action's params as the vendored message, its answer decoded
//     as the vendored response (unknown fields dropped) and returned as the
//     output the manifest's output.schema describes. An action whose answer
//     cannot be read on its own makes a second READ rpc before it (read.first)
//     and composes the two (vulnerability.go).
//   - Authenticated by the broker's credential (ControlPlaneTarget), the call
//     goes to the configured control plane through the broker's client.
//     Authenticated by anything else (a saved connection: a pasted token on a
//     self-hosted deployment, or a step that names one), it goes to the
//     manifest's fixed base_url through the guarded runner, as before.
//   - Nothing is written: every rpc in reads is a List or Get (pinned by the
//     catalog test), and no write scope is ever minted.

// ReadExecutor is the go: executor every reliant_cloud read action names.
const ReadExecutor = "reliant_cloud.read"

// maxReadBytes bounds one answer.
const maxReadBytes = 5 << 20

func init() { httpaction.Executors().MustRegister(ReadExecutor, executeRead) }

// read is one action: its rpc, its request built from params in org, and the
// empty response it decodes into.
type read struct {
	procedure string
	request   func(p params, org string) (proto.Message, error)
	response  func() proto.Message
	// output names the response's (JSON) fields the action returns, under
	// its own snake_case keys, with the value an absent one returns.
	output []field
	// first, when set, is a read made before this one, and compose builds
	// the output from both answers in place of output. A refusal of either
	// is the step's; so is the message compose refuses with.
	first   *read
	compose func(p params, org string, first, main proto.Message) (data map[string]any, refused string)
}

type field struct {
	key, json string
	absent    any
}

// Procedures returns every action id and the rpc it calls.
func Procedures() map[string]string {
	out := make(map[string]string, len(reads))
	for id, r := range reads {
		out[id] = r.procedure
	}
	return out
}

// FirstProcedures returns, for each action that reads twice, the rpc it calls
// before its own.
func FirstProcedures() map[string]string {
	out := map[string]string{}
	for id, r := range reads {
		if r.first != nil {
			out[id] = r.first.procedure
		}
	}
	return out
}

func executeRead(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	op, ok := reads[call.Action.GetId()]
	if !ok {
		return nil, fmt.Errorf("reliant_cloud/%s: no read is registered for it", call.Action.GetId())
	}
	if call.Credential == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "Reliant Cloud reads need your Reliant account or a saved connection"}
	}
	origin, client, err := target(call)
	if err != nil {
		return nil, err
	}
	p, org := params(call.Params), call.Credential.Params()[OrgParam]
	ask := func(r read) (proto.Message, *httpaction.Result, error) {
		return askControlPlane(ctx, call, origin, client, r, p, org)
	}
	var first proto.Message
	if op.first != nil {
		answer, failed, err := ask(*op.first)
		if err != nil || failed != nil {
			return failed, err
		}
		first = answer
	}
	out, failed, err := ask(op)
	if err != nil || failed != nil {
		return failed, err
	}
	var data map[string]any
	if op.compose != nil {
		composed, refused := op.compose(p, org, first, out)
		if refused != "" {
			return &httpaction.Result{IsError: true, StatusCode: http.StatusNotFound, Host: origin.Host, Content: refused}, nil
		}
		data = composed
	} else if data, err = shape(out, op.output); err != nil {
		return nil, err
	}
	return &httpaction.Result{Data: data, StatusCode: http.StatusOK, Host: origin.Host, Pages: 1}, nil
}

// askControlPlane makes one of an action's reads: the rpc's answer, or the
// step's failure as a result (the control plane refused or could not be read)
// or an error (the call could not be made).
func askControlPlane(ctx context.Context, call httpaction.ExecutorCall, origin *url.URL, client *http.Client, op read, p params, org string) (proto.Message, *httpaction.Result, error) {
	msg, err := op.request(p, org)
	if err != nil {
		return nil, nil, err
	}
	body, err := protojson.Marshal(msg)
	if err != nil {
		return nil, nil, fmt.Errorf("reliant_cloud/%s: encoding the request: %w", call.Action.GetId(), err)
	}
	u := *origin
	u.Path = strings.TrimRight(u.Path, "/") + op.procedure
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	if err := call.Credential.Apply(req); err != nil {
		return nil, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &httpaction.Result{IsError: true, Retryable: true, Host: u.Host,
			Content: "could not reach Reliant Cloud: " + call.Credential.Scrub(err.Error())}, nil
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReadBytes+1))
	if err != nil {
		return nil, &httpaction.Result{IsError: true, Retryable: true, Host: u.Host, StatusCode: resp.StatusCode,
			Content: "Reliant Cloud's answer could not be read; retry"}, nil
	}
	if len(raw) > maxReadBytes {
		return nil, &httpaction.Result{IsError: true, Host: u.Host, StatusCode: resp.StatusCode,
			Content: "Reliant Cloud's answer is larger than 5 MiB: narrow the read (fewer environments, a smaller page)"}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, refusal(resp.StatusCode, raw, u.Host), nil
	}
	out := op.response()
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, out); err != nil {
		return nil, &httpaction.Result{IsError: true, Host: u.Host, StatusCode: resp.StatusCode,
			Content: "Reliant Cloud's answer was not the " + op.procedure + " response"}, nil
	}
	return out, nil, nil
}

// target is where a call goes and what carries it: the configured control
// plane for the broker's credential, else the manifest's fixed base_url
// through the guarded runner, held to the credential's own host rule.
func target(call httpaction.ExecutorCall) (*url.URL, *http.Client, error) {
	if t, ok := call.Credential.(ControlPlaneTarget); ok {
		return t.Origin(), t.Client(), nil
	}
	base, err := url.Parse(call.Manifest.GetConnection().GetBaseUrl())
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return nil, nil, fmt.Errorf("reliant_cloud: base_url %q is not an https URL", call.Manifest.GetConnection().GetBaseUrl())
	}
	if hp, ok := call.Credential.(httpaction.HostPolicy); ok {
		if err := hp.AllowsURL(base); err != nil {
			return nil, nil, err
		}
	}
	if call.Runner == nil {
		return nil, nil, errors.New("reliant_cloud: no runner to read through")
	}
	// The guarded client, copied with its own no-redirect policy, so a
	// saved token never rides a hop the runner did not judge.
	c := *call.Runner.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return base, &c, nil
}

// refusal is a non-200 answer as the step's error, classified by its Connect
// code: the caller's access is final, the control plane's trouble retryable.
func refusal(status int, raw []byte, host string) *httpaction.Result {
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &e)
	detail := e.Message
	if detail == "" {
		detail = e.Code
	}
	if detail == "" {
		detail = http.StatusText(status)
	}
	res := &httpaction.Result{IsError: true, StatusCode: status, Host: host}
	switch {
	case e.Code == "unauthenticated" || status == http.StatusUnauthorized:
		res.Content = "Reliant Cloud refused the credential (" + detail + "). A saved connection named by the step was revoked or expired: reconnect it, or omit it to read as yourself."
	case e.Code == "permission_denied" || status == http.StatusForbidden:
		res.Content = "Reliant Cloud refused the read (" + detail + "). Your account lacks the permission it needs in this organization " +
			"(obs:read for issues, alerts, traces, release health and analytics; deploy:read for environments, promotions and deploy attempts; " +
			"tests:read for coverage and tests; vuln:read for vulnerability findings), or the environment is not one you can read."
	case e.Code == "not_found" || status == http.StatusNotFound:
		res.Content = "Reliant Cloud returned not found (" + detail + "): the issue, project, environment, release or file does not exist in this organization."
	case e.Code == "resource_exhausted" || status == http.StatusTooManyRequests:
		res.Retryable = true
		res.Content = "Reliant Cloud's query limit was reached; retry after backing off."
	case e.Code == "unavailable" || e.Code == "internal" || e.Code == "deadline_exceeded" || e.Code == "unknown" || e.Code == "aborted" || status >= 500:
		res.Retryable = true
		res.Content = fmt.Sprintf("Reliant Cloud failed on its side (HTTP %d): %s; retry.", status, detail)
	default:
		res.Content = fmt.Sprintf("Reliant Cloud refused the request (HTTP %d): %s.", status, detail)
	}
	return res
}

// shape is the response as the action's output: protojson's (camelCase)
// fields under the action's keys.
func shape(msg proto.Message, output []field) (map[string]any, error) {
	raw, err := protojson.Marshal(msg)
	if err != nil {
		return nil, err
	}
	var all map[string]any
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(output))
	for _, f := range output {
		if v, ok := all[f.json]; ok {
			out[f.key] = v
		} else {
			out[f.key] = f.absent
		}
	}
	return out, nil
}

// params reads an action's validated params (JSON-decoded: numbers are
// float64).
type params map[string]any

func (p params) str(k string) (string, bool) {
	s, ok := p[k].(string)
	return s, ok && s != ""
}

func (p params) opt(k string) *string {
	if s, ok := p.str(k); ok {
		return &s
	}
	return nil
}

func (p params) strs(k string) []string {
	list, _ := p[k].([]any)
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (p params) num(k string) (float64, bool) {
	switch v := p[k].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

func (p params) int32(k string, def int32) int32 {
	if v, ok := p.num(k); ok {
		return int32(v)
	}
	return def
}

func (p params) hours(k string, def int32) *durationpb.Duration {
	return durationpb.New(time.Duration(p.int32(k, def)) * time.Hour)
}

func orgPtr(org string) *string {
	if org == "" {
		return nil
	}
	return &org
}

func last(d *durationpb.Duration) *cpcommon.RelativeWindow { return &cpcommon.RelativeWindow{Last: d} }

func queryScope(p params, org string, window *durationpb.Duration) *obsv1.QueryScope {
	return &obsv1.QueryScope{
		OrgId: org, ProjectId: p.opt("project"), EnvIds: p.strs("env_ids"), Services: p.strs("services"),
		TimeRange: &obsv1.TimeRange{Relative: last(window)},
	}
}

func enumOf[E ~int32](p params, k string, values map[string]E) (*E, error) {
	s, ok := p.str(k)
	if !ok {
		return nil, nil
	}
	v, ok := values[s]
	if !ok {
		return nil, fmt.Errorf("invalid params: %s %q is not one of the allowed values", k, s)
	}
	return &v, nil
}

var issueStatuses = map[string]cpcommon.IssueStatus{
	"new": cpcommon.IssueStatus_ISSUE_STATUS_NEW, "unresolved": cpcommon.IssueStatus_ISSUE_STATUS_UNRESOLVED,
	"regressed": cpcommon.IssueStatus_ISSUE_STATUS_REGRESSED, "resolved": cpcommon.IssueStatus_ISSUE_STATUS_RESOLVED,
	"ignored": cpcommon.IssueStatus_ISSUE_STATUS_IGNORED,
}

var reads = map[string]read{
	"vulnerability.list": vulnerabilityList,
	"environment.list": {
		procedure: deployconnect.DeployServiceListEnvironmentsProcedure,
		request: func(p params, org string) (proto.Message, error) {
			kind, err := enumOf(p, "kind", map[string]cpcommon.DeployEnvironmentKind{
				"persistent": cpcommon.DeployEnvironmentKind_DEPLOY_ENVIRONMENT_KIND_PERSISTENT,
				"preview":    cpcommon.DeployEnvironmentKind_DEPLOY_ENVIRONMENT_KIND_PREVIEW,
			})
			return &deployv1.ListDeployEnvironmentsRequest{OrgId: orgPtr(org), Project: p.opt("project"), Kind: kind}, err
		},
		response: func() proto.Message { return &deployv1.ListDeployEnvironmentsResponse{} },
		output:   []field{{"environments", "environments", []any{}}},
	},
	"issue.list": {
		procedure: issuesconnect.IssuesServiceListIssuesProcedure,
		request: func(p params, org string) (proto.Message, error) {
			var statuses []cpcommon.IssueStatus
			for _, s := range p.strs("statuses") {
				v, ok := issueStatuses[s]
				if !ok {
					return nil, fmt.Errorf("invalid params: status %q is not one of the allowed values", s)
				}
				statuses = append(statuses, v)
			}
			sort, err := enumOf(p, "sort", map[string]issuesv1.IssueSort{
				"last_seen": issuesv1.IssueSort_ISSUE_SORT_LAST_SEEN_DESC, "first_seen": issuesv1.IssueSort_ISSUE_SORT_FIRST_SEEN_DESC,
				"events": issuesv1.IssueSort_ISSUE_SORT_EVENTS_DESC, "affected": issuesv1.IssueSort_ISSUE_SORT_AFFECTED_DESC,
			})
			if err != nil {
				return nil, err
			}
			req := &issuesv1.ListIssuesRequest{
				Scope: &issuesv1.IssueScope{
					OrgId: org, ProjectId: p.opt("project"), EnvIds: p.strs("env_ids"), Services: p.strs("services"),
					TimeRange: &issuesv1.IssueTimeRange{Relative: last(p.hours("window_hours", 24))},
				},
				Statuses: statuses, Text: p.opt("text"), PageSize: p.int32("page_size", 50),
			}
			if sort != nil {
				req.Sort = *sort
			}
			if t, ok := p.str("page_token"); ok {
				req.PageToken = t
			}
			return req, nil
		},
		response: func() proto.Message { return &issuesv1.ListIssuesResponse{} },
		output:   []field{{"issues", "issues", []any{}}, {"next_page_token", "nextPageToken", ""}},
	},
	"issue.get": {
		procedure: issuesconnect.IssuesServiceGetIssueProcedure,
		request: func(p params, _ string) (proto.Message, error) {
			id, _ := p.str("issue_id")
			return &issuesv1.GetIssueRequest{IssueId: id, TimeRange: &issuesv1.IssueTimeRange{Relative: last(p.hours("window_hours", 24))}}, nil
		},
		response: func() proto.Message { return &issuesv1.GetIssueResponse{} },
		output: []field{
			{"issue", "issue", map[string]any{}}, {"latest_event", "latestEvent", nil}, {"frames", "frames", []any{}},
			{"first_release", "firstRelease", nil}, {"by_version", "byVersion", []any{}}, {"incident_issue_ids", "incidentIssueIds", []any{}},
		},
	},
	"alert.list": {
		procedure: alertingconnect.AlertingServiceListAlertsProcedure,
		request: func(p params, org string) (proto.Message, error) {
			return &alertingv1.ListAlertsRequest{OrgId: org, EnvId: p.opt("env_id")}, nil
		},
		response: func() proto.Message { return &alertingv1.ListAlertsResponse{} },
		output:   []field{{"alerts", "alerts", []any{}}},
	},
	"alert.history": {
		procedure: alertingconnect.AlertingServiceListAlertHistoryProcedure,
		request: func(p params, org string) (proto.Message, error) {
			return &alertingv1.ListAlertHistoryRequest{OrgId: org, EnvId: p.opt("env_id"),
				Lookback: p.hours("lookback_hours", 24), Limit: p.int32("limit", 100)}, nil
		},
		response: func() proto.Message { return &alertingv1.ListAlertHistoryResponse{} },
		output:   []field{{"events", "events", []any{}}},
	},
	"service.overview": {
		procedure: obsconnect.ObservabilityServiceGetServiceOverviewProcedure,
		request: func(p params, org string) (proto.Message, error) {
			return &obsv1.GetServiceOverviewRequest{Scope: queryScope(p, org, p.hours("window_hours", 24)), GroupBy: p.strs("group_by")}, nil
		},
		response: func() proto.Message { return &obsv1.GetServiceOverviewResponse{} },
		output:   []field{{"services", "services", []any{}}, {"unavailable_sections", "unavailableSections", []any{}}},
	},
	"trace.list": {
		procedure: obsconnect.ObservabilityServiceListTracesProcedure,
		request: func(p params, org string) (proto.Message, error) {
			order, err := enumOf(p, "order", map[string]obsv1.TraceOrder{
				"slowest": obsv1.TraceOrder_TRACE_ORDER_DURATION_DESC, "newest": obsv1.TraceOrder_TRACE_ORDER_NEWEST,
			})
			if err != nil {
				return nil, err
			}
			req := &obsv1.ListTracesRequest{Scope: queryScope(p, org, p.hours("window_hours", 24)), RootSpanName: p.opt("root_span_name"),
				Order: order, PageSize: p.int32("page_size", 20)}
			if b, ok := p["errors_only"].(bool); ok {
				req.ErrorsOnly = &b
			}
			if v, ok := p.num("min_duration_ms"); ok {
				req.MinDurationMs = &v
			}
			if t, ok := p.str("page_token"); ok {
				req.PageToken = t
			}
			return req, nil
		},
		response: func() proto.Message { return &obsv1.ListTracesResponse{} },
		output:   []field{{"traces", "traces", []any{}}, {"red", "red", nil}, {"next_page_token", "nextPageToken", ""}},
	},
	"promotion.list": {
		procedure: deployconnect.DeployServiceListPromotionsProcedure,
		request: func(p params, org string) (proto.Message, error) {
			env, _ := p.str("env_id")
			limit := p.int32("limit", 20)
			return &deployv1.ListDeployPromotionsRequest{EnvironmentId: env, OrgId: orgPtr(org), Limit: &limit,
				ReleaseVersion: p.opt("release_version"), BeforePromotionId: p.opt("before_promotion_id")}, nil
		},
		response: func() proto.Message { return &deployv1.ListDeployPromotionsResponse{} },
		output:   []field{{"promotions", "promotions", []any{}}, {"next_before_promotion_id", "nextBeforePromotionId", ""}},
	},
	"deploy_attempt.list": {
		procedure: deployconnect.DeployServiceListDeployAttemptsProcedure,
		request: func(p params, org string) (proto.Message, error) {
			project, _ := p.str("project")
			return &deployv1.ListDeployAttemptsRequest{Project: project, OrgId: orgPtr(org), EnvironmentName: p.opt("environment"),
				BeforeId: p.opt("before_id"), Limit: p.int32("limit", 20)}, nil
		},
		response: func() proto.Message { return &deployv1.ListDeployAttemptsResponse{} },
		output:   []field{{"attempts", "attempts", []any{}}},
	},
	"release_health.get": {
		procedure: obsconnect.ObservabilityServiceGetReleaseHealthProcedure,
		request: func(p params, org string) (proto.Message, error) {
			env, _ := p.str("env_id")
			// The scope names exactly one environment; its time range is
			// required by the message but ignored: the windows come from the
			// promotion.
			req := &obsv1.GetReleaseHealthRequest{Scope: &obsv1.QueryScope{OrgId: org, EnvIds: []string{env},
				TimeRange: &obsv1.TimeRange{Relative: last(durationpb.New(time.Hour))}}}
			if id, ok := p.str("promotion_id"); ok {
				req.Subject = &obsv1.GetReleaseHealthRequest_PromotionId{PromotionId: id}
			} else if v, ok := p.str("release_version"); ok {
				req.Subject = &obsv1.GetReleaseHealthRequest_ReleaseVersion{ReleaseVersion: v}
			}
			return req, nil
		},
		response: func() proto.Message { return &obsv1.GetReleaseHealthResponse{} },
		output: []field{
			{"verdict", "verdict", nil}, {"promotion", "promotion", nil}, {"after_complete", "afterComplete", false},
			{"findings", "findings", []any{}}, {"services", "services", []any{}}, {"new_issues", "newIssues", []any{}},
			{"regressed_issues", "regressedIssues", []any{}}, {"firing_alerts", "firingAlerts", []any{}}, {"not_evaluated", "notEvaluated", []any{}},
		},
	},
	"release_tests.get": {
		procedure: testsconnect.TestsServiceGetReleaseTestsProcedure,
		request: func(p params, org string) (proto.Message, error) {
			project, _ := p.str("project")
			version, _ := p.str("version")
			return &testsv1.GetReleaseTestsRequest{Project: project, Version: version, OrgId: orgPtr(org)}, nil
		},
		response: func() proto.Message { return &testsv1.GetReleaseTestsResponse{} },
		output: []field{
			{"release_version", "releaseVersion", ""}, {"git_commit", "gitCommit", ""}, {"status", "status", ""}, {"reason", "reason", ""},
			{"report", "report", nil}, {"previous_release_version", "previousReleaseVersion", ""},
			{"coverage_delta_percent", "coverageDeltaPercent", nil}, {"new_failures", "newFailures", []any{}}, {"new_flakes", "newFlakes", []any{}},
		},
	},
	"file_coverage.get": {
		procedure: testsconnect.TestsServiceGetFileCoverageProcedure,
		request: func(p params, org string) (proto.Message, error) {
			project, _ := p.str("project")
			file, _ := p.str("file")
			req := &testsv1.GetFileCoverageRequest{Project: project, Path: file, OrgId: orgPtr(org), BaseSha: p.opt("compare_to")}
			switch {
			case p.opt("git_commit") != nil:
				req.Target = &testsv1.GetFileCoverageRequest_GitCommit{GitCommit: *p.opt("git_commit")}
			case p.opt("release_version") != nil:
				req.Target = &testsv1.GetFileCoverageRequest_ReleaseVersion{ReleaseVersion: *p.opt("release_version")}
			case p.opt("env_id") != nil:
				req.Target = &testsv1.GetFileCoverageRequest_EnvironmentId{EnvironmentId: *p.opt("env_id")}
			default:
				return nil, errors.New("invalid params: give one of git_commit, release_version or env_id")
			}
			return req, nil
		},
		response: func() proto.Message { return &testsv1.GetFileCoverageResponse{} },
		output: []field{
			{"git_commit", "gitCommit", ""}, {"path", "path", ""}, {"lang", "lang", ""},
			{"coverage", "coverage", nil}, {"lines", "lines", []any{}}, {"dirty", "dirty", false},
		},
	},
	"flaky.list": {
		procedure: testsconnect.TestsServiceListFlakyTestsProcedure,
		request: func(p params, org string) (proto.Message, error) {
			state, err := enumOf(p, "state", map[string]testsv1.TestFlakeState{
				"suspected": testsv1.TestFlakeState_TEST_FLAKE_STATE_SUSPECTED, "flaky": testsv1.TestFlakeState_TEST_FLAKE_STATE_FLAKY,
				"quarantined": testsv1.TestFlakeState_TEST_FLAKE_STATE_QUARANTINED, "healthy": testsv1.TestFlakeState_TEST_FLAKE_STATE_HEALTHY,
			})
			if err != nil {
				return nil, err
			}
			req := &testsv1.ListFlakyTestsRequest{Projects: p.strs("projects"), OrgId: orgPtr(org), State: state, PageSize: p.int32("page_size", 100)}
			if v, ok := p.num("min_score"); ok {
				req.MinScore = &v
			}
			if t, ok := p.str("page_token"); ok {
				req.PageToken = t
			}
			return req, nil
		},
		response: func() proto.Message { return &testsv1.ListFlakyTestsResponse{} },
		output:   []field{{"tests", "tests", []any{}}, {"next_page_token", "nextPageToken", ""}},
	},
	"user_activity.get": {
		procedure: obsconnect.ObservabilityServiceGetUserActivityProcedure,
		request: func(p params, org string) (proto.Message, error) {
			window := durationpb.New(time.Duration(p.int32("window_days", 1)) * 24 * time.Hour)
			scope := queryScope(p, org, window)
			scope.Services = nil
			return &obsv1.GetUserActivityRequest{Scope: scope, SeriesDays: p.int32("series_days", 0)}, nil
		},
		response: func() proto.Message { return &obsv1.GetUserActivityResponse{} },
		output:   []field{{"envs", "envs", []any{}}},
	},
}
