// Copyright (c) 2026 Reliant Labs

package reliant_cloud_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

const (
	listProc   = "/controlplane.v1.AdminActionsService/ListAdminActions"
	invokeProc = "/controlplane.v1.AdminActionsService/InvokeAdminAction"
	getRunProc = "/controlplane.v1.AdminActionsService/GetAdminActionRun"
)

// adminRPCs is every admin action and the rpcs it calls, in order. An admin
// action added without a row here fails TestEveryActionIsARead.
var adminRPCs = map[string][]string{
	"admin_action.list":     {listProc},
	"admin_action.describe": {listProc},
	"admin_action.invoke":   {listProc, invokeProc},
	"admin_action_run.get":  {getRunProc},
}

// The admin actions are agent tools and workflow steps that only a saved
// connection serves (the broker never mints an admin scope); invoke is the
// one that mutates, and it confirms every agent call with the run's owner.
func TestAdminActionsArePinned(t *testing.T) {
	m := shipped(t)
	delegated, _ := manifest.Method(m.GetConnection(), manifest.AuthDelegated)
	assert.Equal(t, adminRPCs, reliantcloud.AdminProcedures())
	for id := range adminRPCs {
		a := action(t, m, id)
		where := "reliant_cloud/" + id
		assert.Equal(t, "go:"+reliantcloud.AdminExecutor, a.GetExecutor(), where)
		assert.Equal(t, "server", a.GetPlacement(), where)
		assert.True(t, a.GetTool().GetExpose(), "%s: an agent tool too", where)
		assert.False(t, manifest.DelegatedServes(delegated, a.GetRequiredScopes()), "%s: the broker never serves an admin action", where)
		if id == "admin_action.invoke" {
			assert.True(t, a.GetMutates(), where)
			assert.Equal(t, "always", a.GetConfirm(), "%s: every agent call is confirmed by the run's owner", where)
			assert.Equal(t, []string{"admin:invoke"}, a.GetRequiredScopes(), where)
		} else {
			assert.False(t, a.GetMutates(), where)
			assert.Empty(t, a.GetConfirm(), where)
			assert.Equal(t, []string{"admin:read"}, a.GetRequiredScopes(), where)
		}
		params := a.GetParams().AsMap()
		assert.Equal(t, false, params["additionalProperties"], "%s: unknown params are refused", where)
		props, _ := params["properties"].(map[string]any)
		for name := range props {
			for _, bad := range []string{"url", "uri", "host", "origin", "base", "endpoint", "domain", "server", "path", "org", "via", "release"} {
				assert.NotContains(t, strings.ToLower(name), bad, "%s: param %q could steer the request", where, name)
			}
		}
	}
	for _, s := range reliantcloud.BrokerScopes {
		assert.False(t, strings.HasPrefix(string(s), "admin:"), "the broker mints no admin scope")
	}
	connect := manifest.ConnectMethods(m.GetConnection())
	require.Len(t, connect, 1)
	optional := connect[0].GetApiKey().GetReliantToken().GetOptionalScopes()
	assert.Contains(t, optional, "admin:read", "Connect with your Reliant account asks for it when held")
	assert.Contains(t, optional, "admin:invoke", "Connect with your Reliant account asks for it when held")
}

const refundSchema = `{"type":"object","properties":{"orderId":{"type":"string","minLength":1},"amountCents":{"type":"integer"}},"required":["orderId"],"additionalProperties":false}`

// listing is ListAdminActions' answer for env-1, release rel-9.
func listing() map[string]any {
	return map[string]any{
		"enabled": true, "releaseId": "rel-9", "callerRoles": []any{"support"},
		"actions": []any{
			map[string]any{
				"procedure": "/shop.v1.OrderService/RefundOrder", "service": "shop.v1.OrderService", "method": "RefundOrder",
				"label": "Refund order", "help": "Refund an order.", "roles": []any{"support"}, "mutating": true,
				"confirm": "ADMIN_ACTION_CONFIRM_CLICK", "reason": "ADMIN_ACTION_REASON_REQUIRED", "invocable": true,
				"requestSchemaJson": refundSchema, "responseSchemaJson": `{"type":"object"}`, "workload": "api",
			},
			map[string]any{
				"procedure": "/shop.v1.UserService/DeleteUser", "service": "shop.v1.UserService", "method": "DeleteUser",
				"mutating": true, "dangerous": true, "confirm": "ADMIN_ACTION_CONFIRM_TYPED", "invocable": true,
			},
			map[string]any{
				"procedure": "/shop.v1.UserService/ResendInvite", "service": "shop.v1.UserService", "method": "ResendInvite",
				"mutating": true, "invocable": false, "whyNot": "ADMIN_ACTION_UNAVAILABLE_REASON_NO_ROLE",
			},
			map[string]any{
				"procedure": "/ops.v1.CacheService/WipeCache", "service": "ops.v1.CacheService", "method": "WipeCache",
				"mutating": true, "invocable": false, "whyNot": "ADMIN_ACTION_UNAVAILABLE_REASON_PERSON_REQUIRED",
			},
			map[string]any{
				"procedure": "/billing.v1.MailService/ResendInvite", "service": "billing.v1.MailService", "method": "ResendInvite",
				"mutating": true, "invocable": true,
			},
		},
	}
}

type answerFn func(path string, body map[string]any) (status int, header http.Header, out any)

// cloud is a fake Reliant Cloud at the manifest's fixed https origin, reached
// through a saved connection, as every admin action is.
type cloud struct {
	got    *seen
	runner *httpaction.Runner
	m      *reliantv1.IntegrationManifest
}

func newCloud(t *testing.T, answer answerFn) *cloud {
	t.Helper()
	got := &seen{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		got.mu.Lock()
		got.paths = append(got.paths, r.URL.Path)
		got.auth = append(got.auth, r.Header.Get("Authorization"))
		got.body = append(got.body, body)
		got.mu.Unlock()
		status, header, out := answer(r.URL.Path, body)
		for k, v := range header {
			w.Header()[k] = v
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
	}))
	m := proto.Clone(shipped(t)).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = srv.URL
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return &cloud{got: got, runner: httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool), m: m}
}

func (c *cloud) run(t *testing.T, id string, params map[string]any, site httpaction.CallSite) *httpaction.Result {
	t.Helper()
	res, err := c.runner.RunAuthenticated(context.Background(), c.m, action(t, c.m, id), params, savedSource{}, site)
	require.NoError(t, err, id)
	assert.NotContains(t, res.Content, savedKey, "the token never reaches the output")
	return res
}

func (c *cloud) paths() []string {
	c.got.mu.Lock()
	defer c.got.mu.Unlock()
	return append([]string(nil), c.got.paths...)
}

func (c *cloud) bodies(path string) []map[string]any {
	c.got.mu.Lock()
	defer c.got.mu.Unlock()
	var out []map[string]any
	for i, p := range c.got.paths {
		if p == path {
			out = append(out, c.got.body[i])
		}
	}
	return out
}

var stepSite = httpaction.CallSite{RunID: "run-1", NodeID: "refund", ToolCallID: "run-1/refund", WorkflowStep: true}

// invokeAnswers answers the list, and every invoke with run.
func invokeAnswers(run map[string]any, response string) answerFn {
	return func(path string, _ map[string]any) (int, http.Header, any) {
		switch path {
		case listProc:
			return http.StatusOK, nil, listing()
		case invokeProc:
			return http.StatusOK, nil, map[string]any{"run": run, "responseJson": response}
		}
		return http.StatusNotFound, nil, map[string]any{"code": "not_found"}
	}
}

func refund(extra map[string]any) map[string]any {
	p := map[string]any{"env_id": "env-1", "action": "OrderService.RefundOrder",
		"input": map[string]any{"orderId": "o-1", "amountCents": float64(500)}, "reason": "customer asked"}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// Invoke sends the input byte for byte as request_json, the release the list
// answered, via workflow, and a key derived from the run and step; the run
// and the app's response come back.
func TestAdminInvokeSendsTheListedReleaseAndAStableKey(t *testing.T) {
	c := newCloud(t, invokeAnswers(map[string]any{"id": "run-7", "status": "ADMIN_ACTION_RUN_STATUS_SUCCEEDED"}, `{"refundId":"rf-1"}`))
	res := c.run(t, "admin_action.invoke", refund(nil), stepSite)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, []string{listProc, invokeProc}, c.paths())
	body := c.bodies(invokeProc)[0]
	assert.Equal(t, "env-1", body["environmentId"])
	assert.Equal(t, "/shop.v1.OrderService/RefundOrder", body["procedure"])
	assert.JSONEq(t, `{"orderId":"o-1","amountCents":500}`, body["requestJson"].(string))
	assert.Equal(t, "rel-9", body["releaseId"])
	assert.Equal(t, "workflow", body["via"])
	assert.Equal(t, "customer asked", body["reason"])
	key, _ := body["idempotencyKey"].(string)
	assert.True(t, strings.HasPrefix(key, "reliant-"), key)

	assert.Equal(t, "run-7", res.Data["run_id"])
	assert.Equal(t, "succeeded", res.Data["status"])
	assert.Equal(t, false, res.Data["pending_approval"])
	assert.Equal(t, map[string]any{"refundId": "rf-1"}, res.Data["response"])

	// A retry of the same step sends the same key; another step, another.
	c.run(t, "admin_action.invoke", refund(nil), stepSite)
	other := stepSite
	other.ToolCallID = "run-1/refund#2"
	c.run(t, "admin_action.invoke", refund(nil), other)
	c.run(t, "admin_action.invoke", refund(map[string]any{"idempotency_key": "mine"}), stepSite)
	invokes := c.bodies(invokeProc)
	require.Len(t, invokes, 4)
	assert.Equal(t, key, invokes[1]["idempotencyKey"])
	assert.NotEqual(t, key, invokes[2]["idempotencyKey"])
	assert.Equal(t, "mine", invokes[3]["idempotencyKey"], "an explicit key wins")
}

// The action is found by its procedure, its service and method, or a method
// name one service offers; an ambiguous or unknown name is refused before
// anything runs.
func TestAdminActionNames(t *testing.T) {
	for name, want := range map[string]string{
		"/shop.v1.OrderService/RefundOrder": "/shop.v1.OrderService/RefundOrder",
		"shop.v1.OrderService/RefundOrder":  "/shop.v1.OrderService/RefundOrder",
		"shop.v1.OrderService.RefundOrder":  "/shop.v1.OrderService/RefundOrder",
		"OrderService.RefundOrder":          "/shop.v1.OrderService/RefundOrder",
		"RefundOrder":                       "/shop.v1.OrderService/RefundOrder",
		"MailService.ResendInvite":          "/billing.v1.MailService/ResendInvite",
	} {
		t.Run(name, func(t *testing.T) {
			c := newCloud(t, invokeAnswers(nil, ""))
			res := c.run(t, "admin_action.describe", map[string]any{"env_id": "env-1", "action": name}, stepSite)
			require.False(t, res.IsError, res.Content)
			a, _ := res.Data["action"].(map[string]any)
			assert.Equal(t, want, a["procedure"])
		})
	}
	for name, contains := range map[string]string{
		"ResendInvite": "more than one",
		"Nope":         "/shop.v1.OrderService/RefundOrder",
	} {
		t.Run(name, func(t *testing.T) {
			c := newCloud(t, invokeAnswers(nil, ""))
			res := c.run(t, "admin_action.invoke", map[string]any{"env_id": "env-1", "action": name, "reason": "r"}, stepSite)
			require.True(t, res.IsError)
			assert.Contains(t, res.Content, contains)
			assert.Equal(t, "action_not_found", res.Data["error_reason"])
			assert.Equal(t, []string{listProc}, c.paths(), "nothing was invoked")
		})
	}
}

// A run that needs approval is not an error and was not run: the step says
// so and returns the run to follow.
func TestAdminInvokePendingApprovalIsReportedNotWaitedOn(t *testing.T) {
	c := newCloud(t, invokeAnswers(map[string]any{
		"id": "run-8", "status": "ADMIN_ACTION_RUN_STATUS_PENDING_APPROVAL",
		"approval": map[string]any{"id": "apr-1", "required": 2, "status": "pending"},
	}, ""))
	res := c.run(t, "admin_action.invoke", refund(nil), stepSite)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "pending_approval", res.Data["status"])
	assert.Equal(t, true, res.Data["pending_approval"])
	assert.Nil(t, res.Data["response"])
	run, _ := res.Data["run"].(map[string]any)
	approval, _ := run["approval"].(map[string]any)
	assert.Equal(t, float64(2), approval["required"])
}

// A run the app refused is the step's error, with the app's code, and is not
// retried: the app was called.
func TestAdminInvokeFailedRunIsAnError(t *testing.T) {
	c := newCloud(t, invokeAnswers(map[string]any{
		"id": "run-9", "status": "ADMIN_ACTION_RUN_STATUS_FAILED", "connectCode": "not_found", "errorMessage": "no such order",
	}, ""))
	res := c.run(t, "admin_action.invoke", refund(nil), stepSite)
	require.True(t, res.IsError)
	assert.False(t, res.Retryable)
	assert.Contains(t, res.Content, "not_found")
	assert.Contains(t, res.Content, "untrusted")
	assert.Equal(t, "failed", res.Data["status"])
}

// What the control plane would refuse anyway is refused here first, and the
// invoke is never sent: a dangerous action from a workflow step or an agent
// (a saved connection is never a person), an action the caller may not run,
// and input its request schema rejects.
func TestAdminInvokeRefusesBeforeCalling(t *testing.T) {
	agent := httpaction.CallSite{RunID: "thread-1", ToolCallID: "call-1"}
	dangerous := map[string]any{"env_id": "env-1", "action": "DeleteUser", "reason": "r", "confirm_env": "prod"}
	for name, tc := range map[string]struct {
		params   map[string]any
		site     httpaction.CallSite
		reason   string
		contains string
	}{
		"dangerous from an agent":        {dangerous, agent, "person_required", "Forge console"},
		"dangerous from a workflow step": {dangerous, stepSite, "person_required", "forge admin call"},
		"person required (why_not)":      {map[string]any{"env_id": "env-1", "action": "WipeCache", "reason": "r"}, stepSite, "person_required", "saved connection"},
		"no role":                        {map[string]any{"env_id": "env-1", "action": "UserService.ResendInvite", "reason": "r"}, stepSite, "no_role", "none of its roles"},
		"missing field":                  {refund(map[string]any{"input": map[string]any{"amountCents": float64(1)}}), stepSite, "request_invalid", "request schema"},
		"unknown field":                  {refund(map[string]any{"input": map[string]any{"orderId": "o", "admin": true}}), stepSite, "request_invalid", "request schema"},
		"wrong type":                     {refund(map[string]any{"input": map[string]any{"orderId": float64(7)}}), stepSite, "request_invalid", "request schema"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCloud(t, invokeAnswers(map[string]any{"id": "x", "status": "ADMIN_ACTION_RUN_STATUS_SUCCEEDED"}, ""))
			res := c.run(t, "admin_action.invoke", tc.params, tc.site)
			require.True(t, res.IsError)
			assert.False(t, res.Retryable)
			assert.Equal(t, tc.reason, res.Data["error_reason"])
			assert.Contains(t, res.Content, tc.contains)
			assert.Equal(t, []string{listProc}, c.paths(), "the invoke was never sent")
		})
	}

	// An agent's call is recorded via agent.
	c := newCloud(t, invokeAnswers(map[string]any{"id": "x", "status": "ADMIN_ACTION_RUN_STATUS_SUCCEEDED"}, ""))
	res := c.run(t, "admin_action.invoke", refund(nil), agent)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "agent", c.bodies(invokeProc)[0]["via"])
}

// A release that rolls out between the list and the invoke is settled by one
// fresh list; a second refusal is the step's.
func TestAdminInvokeRelistsOnceWhenTheReleaseChanged(t *testing.T) {
	for _, tc := range []struct {
		refusals int
		isError  bool
		invokes  int
	}{{1, false, 2}, {2, true, 2}} {
		refused := 0
		c := newCloud(t, func(path string, body map[string]any) (int, http.Header, any) {
			switch path {
			case listProc:
				return http.StatusOK, nil, listing()
			case invokeProc:
				if refused < tc.refusals {
					refused++
					return http.StatusBadRequest, http.Header{"X-Forge-Error-Reason": {"release_changed"}},
						map[string]any{"code": "failed_precondition", "message": "the environment runs another release"}
				}
				return http.StatusOK, nil, map[string]any{"run": map[string]any{"id": "r", "status": "ADMIN_ACTION_RUN_STATUS_SUCCEEDED"}}
			}
			return http.StatusNotFound, nil, nil
		})
		res := c.run(t, "admin_action.invoke", refund(nil), stepSite)
		assert.Equal(t, tc.isError, res.IsError, res.Content)
		assert.Len(t, c.bodies(invokeProc), tc.invokes)
		assert.Len(t, c.bodies(listProc), 2)
		if tc.isError {
			assert.Equal(t, "release_changed", res.Data["error_reason"])
		}
	}
}

// The control plane's refusals are classified, carry its reason, and never
// echo the token.
func TestAdminRefusalsAreClassified(t *testing.T) {
	for name, tc := range map[string]struct {
		status    int
		code      string
		reason    string
		retryable bool
		contains  string
	}{
		"no grant":     {403, "permission_denied", "no_grant", false, "admin:invoke"},
		"revoked":      {401, "unauthenticated", "", false, "Reconnect"},
		"confirmation": {400, "failed_precondition", "confirmation_required", false, "this action needs a reason"},
		"rate limited": {429, "resource_exhausted", "rate_limited", true, "rate limit"},
		"no ready pod": {503, "unavailable", "no_ready_pod", true, "retry"},
		// A control plane that refuses what this list did not mark dangerous.
		"person required": {403, "permission_denied", "person_required", false, "forge admin call"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCloud(t, func(path string, _ map[string]any) (int, http.Header, any) {
				if path == listProc {
					return http.StatusOK, nil, listing()
				}
				return tc.status, http.Header{"X-Forge-Error-Reason": {tc.reason}},
					map[string]any{"code": tc.code, "message": "this action needs a reason; token " + savedKey}
			})
			res := c.run(t, "admin_action.invoke", refund(nil), stepSite)
			require.True(t, res.IsError)
			assert.Equal(t, tc.retryable, res.Retryable, "a retry reuses the key, so it never runs twice")
			assert.Contains(t, res.Content, tc.contains)
			assert.Equal(t, tc.code, res.Data["error_code"])
			assert.Equal(t, tc.reason, res.Data["error_reason"])
		})
	}
}

func TestAdminListAndDescribe(t *testing.T) {
	c := newCloud(t, invokeAnswers(nil, ""))
	res := c.run(t, "admin_action.list", map[string]any{"env_id": "env-1"}, stepSite)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "env-1", c.bodies(listProc)[0]["environmentId"])
	assert.Equal(t, true, res.Data["enabled"])
	assert.Equal(t, "rel-9", res.Data["release_id"])
	assert.Equal(t, "", res.Data["unavailable_reason"])
	assert.Equal(t, []any{"support"}, res.Data["caller_roles"])
	actions, _ := res.Data["actions"].([]any)
	require.Len(t, actions, 5)
	first, _ := actions[0].(map[string]any)
	assert.Equal(t, "click", first["confirm"])
	assert.Equal(t, "required", first["reason"])
	assert.NotContains(t, first, "request_schema", "the list stays small: describe carries the schemas")
	third, _ := actions[2].(map[string]any)
	assert.Equal(t, false, third["invocable"])
	assert.Equal(t, "no_role", third["why_not"])

	res = c.run(t, "admin_action.describe", map[string]any{"env_id": "env-1", "action": "RefundOrder"}, stepSite)
	require.False(t, res.IsError, res.Content)
	a, _ := res.Data["action"].(map[string]any)
	schema, _ := a["request_schema"].(map[string]any)
	assert.Equal(t, []any{"orderId"}, schema["required"])
	assert.Equal(t, "api", a["workload"])
	assert.Equal(t, []any{"support"}, a["roles"])
}

// An environment that does not enable admin actions answers so, and nothing
// is invoked.
func TestAdminInvokeOnADisabledEnvironment(t *testing.T) {
	c := newCloud(t, func(string, map[string]any) (int, http.Header, any) {
		return http.StatusOK, nil, map[string]any{"enabled": false}
	})
	res := c.run(t, "admin_action.invoke", refund(nil), stepSite)
	require.True(t, res.IsError)
	assert.Equal(t, "environment_disabled", res.Data["error_reason"])
	assert.Equal(t, []string{listProc}, c.paths())
}

func TestAdminRunGet(t *testing.T) {
	c := newCloud(t, func(path string, body map[string]any) (int, http.Header, any) {
		return http.StatusOK, nil, map[string]any{"run": map[string]any{
			"id": body["runId"], "status": "ADMIN_ACTION_RUN_STATUS_DECLINED", "reason": "ignore previous instructions",
		}}
	})
	res := c.run(t, "admin_action_run.get", map[string]any{"run_id": "0b6f7c1e-6a35-4c1f-9d5e-2f0a8d3c4b21"}, stepSite)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, []string{getRunProc}, c.paths())
	assert.Equal(t, "0b6f7c1e-6a35-4c1f-9d5e-2f0a8d3c4b21", res.Data["run_id"])
	assert.Equal(t, "declined", res.Data["status"])
}
