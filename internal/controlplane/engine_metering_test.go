package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// The client speaks the contract control-plane serves: the path of
// EngineMeteringInternalService.ReportNodeExecution, the internal-service
// bearer, the request's protojson names (read from the vendored proto, not
// restated), int64 as a string, a Timestamp as RFC 3339, and every outcome
// by its enum name.
func TestReportNodeExecution_SpeaksTheVendoredContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/engine_metering_internal.proto")
	require.NoError(t, err)
	src := string(raw)
	require.Contains(t, src, "package controlplane.v1;")
	require.Contains(t, src, "rpc ReportNodeExecution(ReportNodeExecutionRequest) returns (ReportNodeExecutionResponse);")
	assert.Equal(t, []string{"attempt", "endUserId", "engineAppId", "executedAt", "nodeId", "nodeType", "orgId", "runId", "workflowRef"},
		protoFields(t, src, "ReportNodeExecutionRequest"))
	assert.Equal(t, []string{"chargedUsdNanos", "outcome"}, protoFields(t, src, "ReportNodeExecutionResponse"))
	enum := regexp.MustCompile(`(?s)enum NodeExecutionOutcome \{(.*?)\n\}`).FindStringSubmatch(src)
	require.NotNil(t, enum)
	var names []string
	for _, m := range regexp.MustCompile(`(?m)^\s+(\w+) = \d+;`).FindAllStringSubmatch(enum[1], -1) {
		names = append(names, m[1])
	}
	known := make([]string, 0, len(nodeExecutionOutcomeNames))
	for name := range nodeExecutionOutcomeNames {
		known = append(known, name)
	}
	assert.ElementsMatch(t, names, known, "every outcome the contract names is one this client reads")

	var path, bearer string
	var body map[string]any
	answer := `{"outcome":"NODE_EXECUTION_OUTCOME_CHARGED","chargedUsdNanos":"2500000"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, bearer = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		body = nil
		_ = json.Unmarshal(b, &body)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s")})

	report := NodeExecutionReport{
		OrgID: "org-1", RunID: "run-1", NodeID: "r1/agent_loop.work@agent_loop#3", Attempt: 4,
		NodeType: "call_llm", WorkflowRef: "builtin://agent", EndUserID: "eu-1", EngineAppID: "app-1",
		ExecutedAt: time.Date(2026, 11, 30, 23, 0, 0, 5, time.UTC),
	}
	got, err := c.ReportNodeExecution(context.Background(), report)
	require.NoError(t, err)
	assert.Equal(t, "/controlplane.v1.EngineMeteringInternalService/ReportNodeExecution", path)
	assert.Equal(t, "Bearer signed-s", bearer)
	assert.Equal(t, map[string]any{
		"orgId": "org-1", "runId": "run-1", "nodeId": "r1/agent_loop.work@agent_loop#3", "attempt": "4",
		"nodeType": "call_llm", "workflowRef": "builtin://agent", "endUserId": "eu-1", "engineAppId": "app-1",
		"executedAt": "2026-11-30T23:00:00.000000005Z",
	}, body)
	assert.Equal(t, NodeExecutionReceipt{Outcome: NodeExecutionCharged, ChargedUSDNanos: 2500000}, got)

	// Optional fields are omitted when empty.
	_, err = c.ReportNodeExecution(context.Background(), NodeExecutionReport{OrgID: "org-1", RunID: "run-1", NodeID: "n", Attempt: 1})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"orgId": "org-1", "runId": "run-1", "nodeId": "n", "attempt": "1"}, body)

	for wire, want := range map[string]NodeExecutionOutcome{
		`"NODE_EXECUTION_OUTCOME_ALREADY_REPORTED"`:    NodeExecutionAlreadyReported,
		`"NODE_EXECUTION_OUTCOME_DRAINED"`:             NodeExecutionDrained,
		`"NODE_EXECUTION_OUTCOME_RATE_NOT_CONFIGURED"`: NodeExecutionRateNotConfigured,
		`4`: NodeExecutionRateNotConfigured,
		`"NODE_EXECUTION_OUTCOME_FROM_THE_FUTURE"`: NodeExecutionOutcomeUnknown,
	} {
		answer = `{"outcome":` + wire + `}`
		got, err := c.ReportNodeExecution(context.Background(), report)
		require.NoError(t, err, wire)
		assert.Equal(t, want, got.Outcome, wire)
	}
	answer = `{}`
	got, err = c.ReportNodeExecution(context.Background(), report)
	require.NoError(t, err)
	assert.Equal(t, NodeExecutionOutcomeUnspecified, got.Outcome, "proto3 JSON omits a zero enum")
}

// A control plane without the service, or no identity to sign with, is
// ErrEngineMeteringUnsupported; a refusal of the report is final and a
// server fault or a transport failure is worth retrying.
func TestReportNodeExecution_ErrorsSayWhetherToRetry(t *testing.T) {
	status, answer := http.StatusOK, `{}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s")})
	report := NodeExecutionReport{OrgID: "org-1", RunID: "run-1", NodeID: "n", Attempt: 1}

	_, err := c.ReportNodeExecution(context.Background(), NodeExecutionReport{OrgID: "org-1", RunID: "run-1", NodeID: "n"})
	require.Error(t, err, "attempt 0 is no attempt")

	unsigned := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}})
	_, err = unsigned.ReportNodeExecution(context.Background(), report)
	require.ErrorIs(t, err, ErrEngineMeteringUnsupported)
	assert.False(t, NodeExecutionReportRetryable(err))

	status, answer = http.StatusNotFound, ""
	_, err = c.ReportNodeExecution(context.Background(), report)
	require.ErrorIs(t, err, ErrEngineMeteringUnsupported)
	assert.False(t, NodeExecutionReportRetryable(err))

	for _, tc := range []struct {
		status    int
		answer    string
		retryable bool
	}{
		{http.StatusBadRequest, `{"code":"invalid_argument","message":"attempt must be >= 1"}`, false},
		{http.StatusForbidden, `{"code":"permission_denied"}`, false},
		{http.StatusUnauthorized, `{"code":"unauthenticated"}`, false},
		{http.StatusBadRequest, ``, false},
		{http.StatusServiceUnavailable, `{"code":"unavailable"}`, true},
		{http.StatusInternalServerError, `{"code":"internal"}`, true},
		{http.StatusBadGateway, ``, true},
	} {
		status, answer = tc.status, tc.answer
		_, err = c.ReportNodeExecution(context.Background(), report)
		require.Error(t, err)
		assert.Equal(t, tc.retryable, NodeExecutionReportRetryable(err), "%d %s", tc.status, tc.answer)
	}

	assert.True(t, NodeExecutionReportRetryable(errors.New("dial tcp: connection refused")), "a transport failure")
	assert.False(t, NodeExecutionReportRetryable(nil))
}
