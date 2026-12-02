// Copyright (c) 2025 Reliant Labs
package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// protoEnumValues is the value names of enum in a vendored proto, sorted.
func protoEnumValues(t *testing.T, src, enum string) []string {
	t.Helper()
	body := regexp.MustCompile(`(?s)enum ` + enum + ` \{(.*?)\n\}`).FindStringSubmatch(src)
	require.NotNil(t, body, "the vendored contract declares enum %s", enum)
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^\s+(\w+) = \d+;`).FindAllStringSubmatch(body[1], -1) {
		out = append(out, m[1])
	}
	sort.Strings(out)
	return out
}

func vendoredEngineMetering(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/engine_metering_internal.proto")
	require.NoError(t, err)
	src := string(raw)
	require.Contains(t, src, "package controlplane.v1;")
	require.Contains(t, src, "service EngineMeteringInternalService {")
	return src
}

// The client speaks the contract control-plane serves: the paths of
// EngineMeteringInternalService's AdmitEngineRun and GetEngineUsage, the
// internal-service bearer, the protojson field names, enums by name and
// int64s as proto3 JSON strings.
func TestEngineUsage_SpeaksTheVendoredContract(t *testing.T) {
	src := vendoredEngineMetering(t)
	require.Contains(t, src, "rpc AdmitEngineRun(AdmitEngineRunRequest) returns (AdmitEngineRunResponse);")
	require.Contains(t, src, "rpc GetEngineUsage(GetEngineUsageRequest) returns (GetEngineUsageResponse);")
	assert.Equal(t, []string{"orgId"}, protoFields(t, src, "AdmitEngineRunRequest"))
	assert.Equal(t, []string{"admitted", "balanceUsdNanos", "nodeExecutionRateUsdNanos", "reason"}, protoFields(t, src, "AdmitEngineRunResponse"))
	assert.Equal(t, []string{"endTime", "groupBy", "orgId", "pageSize", "pageToken", "startTime"}, protoFields(t, src, "GetEngineUsageRequest"))
	assert.Equal(t, []string{"day", "endUserId", "engineAppId", "inputTokens", "llmCalls", "llmCostUsdNanos", "model",
		"nodeExecutionCostUsdNanos", "nodeExecutions", "outputTokens", "runId", "totalCostUsdNanos"}, protoFields(t, src, "EngineUsageRow"))
	assert.Equal(t, []string{"nextPageToken", "rows"}, protoFields(t, src, "GetEngineUsageResponse"))

	// Every enum name the client sends or reads is one the contract declares.
	reasons := protoEnumValues(t, src, "EngineAdmissionReason")
	for name := range engineAdmissionReasonNames {
		assert.Contains(t, reasons, name)
	}
	assert.Len(t, engineAdmissionReasonNames, len(reasons), "every admission reason is mapped")
	dims := protoEnumValues(t, src, "EngineUsageGroupBy")
	for _, name := range engineUsageGroupByNames {
		assert.Contains(t, dims, name)
	}
	assert.Len(t, engineUsageGroupByNames, len(dims)-1, "every dimension but UNSPECIFIED is mapped")

	var paths, bearers []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths, bearers = append(paths, r.URL.Path), append(bearers, r.Header.Get("Authorization"))
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		bodies = append(bodies, body)
		switch r.URL.Path {
		case "/controlplane.v1.EngineMeteringInternalService/AdmitEngineRun":
			_, _ = w.Write([]byte(`{"reason":"ENGINE_ADMISSION_REASON_WALLET_INSUFFICIENT","balanceUsdNanos":"1500","nodeExecutionRateUsdNanos":"2000"}`))
		default:
			_, _ = w.Write([]byte(`{"rows":[
				{"endUserId":"eu-1","model":"claude-sonnet-4-5","llmCostUsdNanos":"300","llmCalls":"2","inputTokens":"1000",
				 "outputTokens":"50","totalCostUsdNanos":"300"},
				{"endUserId":"eu-1","nodeExecutions":"3","nodeExecutionCostUsdNanos":"6000","totalCostUsdNanos":"6000"}],
				"nextPageToken":"p2"}`))
		}
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s")})

	a, err := c.AdmitEngineRun(context.Background(), "org-a")
	require.NoError(t, err)
	assert.Equal(t, EngineAdmission{Reason: EngineAdmissionWalletInsufficient, BalanceUSDNanos: 1500, NodeExecutionRateUSDNanos: 2000}, a)

	page, err := c.GetEngineUsage(context.Background(), EngineUsageQuery{
		OrgID: "org-a", Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		GroupBy: []EngineUsageGroupBy{EngineUsageByEndUser, EngineUsageByModel}, PageSize: 50_000, PageToken: "p1",
	})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"/controlplane.v1.EngineMeteringInternalService/AdmitEngineRun",
		"/controlplane.v1.EngineMeteringInternalService/GetEngineUsage",
	}, paths)
	assert.Equal(t, []string{"Bearer signed-s", "Bearer signed-s"}, bearers)
	assert.Equal(t, map[string]any{"orgId": "org-a"}, bodies[0])
	assert.Equal(t, map[string]any{
		"orgId": "org-a", "startTime": "2026-11-01T00:00:00Z", "endTime": "2026-12-01T00:00:00Z",
		"groupBy":   []any{"ENGINE_USAGE_GROUP_BY_END_USER", "ENGINE_USAGE_GROUP_BY_MODEL"},
		"pageSize":  float64(MaxEngineUsagePageSize), // clamped to control-plane's max
		"pageToken": "p1",
	}, bodies[1])
	assert.Equal(t, EngineUsagePage{Rows: []EngineUsageRow{
		{EndUserID: "eu-1", Model: "claude-sonnet-4-5", LLMCostUSDNanos: 300, LLMCalls: 2, InputTokens: 1000, OutputTokens: 50, TotalCostUSDNanos: 300},
		{EndUserID: "eu-1", NodeExecutions: 3, NodeExecutionCostUSDNanos: 6000, TotalCostUSDNanos: 6000},
	}, NextPageToken: "p2"}, page)
}

// An admitted answer carries no reason; a reason by number, or one this
// build does not know, still decodes.
func TestAdmitEngineRun_Answers(t *testing.T) {
	answer := `{"admitted":true,"balanceUsdNanos":"9000","nodeExecutionRateUsdNanos":"2000"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s")})

	a, err := c.AdmitEngineRun(context.Background(), "org-a")
	require.NoError(t, err)
	assert.Equal(t, EngineAdmission{Admitted: true, BalanceUSDNanos: 9000, NodeExecutionRateUSDNanos: 2000}, a)

	answer = `{"reason":1}`
	a, err = c.AdmitEngineRun(context.Background(), "org-a")
	require.NoError(t, err)
	assert.Equal(t, EngineAdmission{Reason: EngineAdmissionRateNotConfigured}, a)

	answer = `{"reason":"ENGINE_ADMISSION_REASON_PLAN_SUSPENDED"}`
	a, err = c.AdmitEngineRun(context.Background(), "org-a")
	require.NoError(t, err)
	assert.False(t, a.Admitted)
	assert.Equal(t, EngineAdmissionReasonUnknown, a.Reason)

	_, err = c.AdmitEngineRun(context.Background(), "")
	require.Error(t, err, "an Engine run is always some org's")
}

// A control plane without the service (404, Unimplemented), or no identity
// to sign with, is ErrEngineUsageUnsupported; another refusal keeps its code.
func TestEngineUsage_Refusals(t *testing.T) {
	status, answer := http.StatusNotFound, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s")})
	q := EngineUsageQuery{OrgID: "org-a", Start: time.Now().Add(-time.Hour), End: time.Now(), GroupBy: []EngineUsageGroupBy{EngineUsageByRun}}

	_, err := c.AdmitEngineRun(context.Background(), "org-a")
	require.ErrorIs(t, err, ErrEngineUsageUnsupported)
	_, err = c.GetEngineUsage(context.Background(), q)
	require.ErrorIs(t, err, ErrEngineUsageUnsupported)

	status, answer = http.StatusNotImplemented, `{"code":"unimplemented","message":"no"}`
	_, err = c.GetEngineUsage(context.Background(), q)
	require.ErrorIs(t, err, ErrEngineUsageUnsupported)

	status, answer = http.StatusBadRequest, `{"code":"invalid_argument","message":"the window is longer than 400 days"}`
	_, err = c.GetEngineUsage(context.Background(), q)
	var refused *ProjectOrgMoveError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "invalid_argument", refused.Code)

	unsigned := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}})
	_, err = unsigned.AdmitEngineRun(context.Background(), "org-a")
	require.ErrorIs(t, err, ErrEngineUsageUnsupported)
	_, err = unsigned.GetEngineUsage(context.Background(), q)
	require.ErrorIs(t, err, ErrEngineUsageUnsupported)

	_, err = c.GetEngineUsage(context.Background(), EngineUsageQuery{OrgID: "org-a"})
	require.Error(t, err, "a query with no dimension")
	_, err = c.GetEngineUsage(context.Background(), EngineUsageQuery{GroupBy: q.GroupBy})
	require.Error(t, err, "a query of no org")
}
