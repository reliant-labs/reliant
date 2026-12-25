package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// EngineMeteringInternalService (control-plane), withheld from the exported
// contract: Connect unary over plain HTTP+JSON, signed with this process's
// internal-service identity. TestEngineUsage_SpeaksTheVendoredContract pins
// the paths, field names and enum names against
// testdata/engine_metering_internal.proto.
const (
	admitEngineRunPath = "/controlplane.v1.EngineMeteringInternalService/AdmitEngineRun"
	getEngineUsagePath = "/controlplane.v1.EngineMeteringInternalService/GetEngineUsage"
)

// MaxEngineUsagePageSize is the most rows one GetEngineUsage page may ask
// for (control-plane's max page_size); a larger ask is clamped there.
const MaxEngineUsagePageSize = 10000

// engineUsageMaxBody bounds one GetEngineUsage answer: a full page of
// MaxEngineUsagePageSize rows is a few megabytes of JSON.
const engineUsageMaxBody = 32 << 20

// ErrEngineUsageUnsupported is a control plane without
// EngineMeteringInternalService (404, or Unimplemented), or an adapter with
// no internal-service identity to call it with. AdmitEngineRun and
// GetEngineUsage both answer it.
var ErrEngineUsageUnsupported = errors.New("controlplane: Engine admission and usage are not available")

// EngineAdmissionReason is why control-plane refused an Engine run.
type EngineAdmissionReason int

const (
	// EngineAdmissionReasonNone: admitted, or no reason given.
	EngineAdmissionReasonNone EngineAdmissionReason = iota
	// EngineAdmissionRateNotConfigured: the org has no Engine contract
	// rate, so a node execution cannot be priced.
	EngineAdmissionRateNotConfigured
	// EngineAdmissionWalletInsufficient: the org's wallet holds less than
	// one node execution at its rate.
	EngineAdmissionWalletInsufficient
	// EngineAdmissionReasonUnknown: a reason this build does not know (a
	// newer control plane).
	EngineAdmissionReasonUnknown
)

var engineAdmissionReasonNames = map[string]EngineAdmissionReason{
	"ENGINE_ADMISSION_REASON_UNSPECIFIED":         EngineAdmissionReasonNone,
	"ENGINE_ADMISSION_REASON_RATE_NOT_CONFIGURED": EngineAdmissionRateNotConfigured,
	"ENGINE_ADMISSION_REASON_WALLET_INSUFFICIENT": EngineAdmissionWalletInsufficient,
}

// engineAdmissionReasonNumbers is the same enum by number: proto3 JSON
// parsers accept either, so a server may send either.
var engineAdmissionReasonNumbers = map[int64]EngineAdmissionReason{
	0: EngineAdmissionReasonNone, 1: EngineAdmissionRateNotConfigured, 2: EngineAdmissionWalletInsufficient,
}

func (r *EngineAdmissionReason) UnmarshalJSON(b []byte) error {
	var name string
	if err := json.Unmarshal(b, &name); err == nil {
		if v, ok := engineAdmissionReasonNames[name]; ok {
			*r = v
		} else {
			*r = EngineAdmissionReasonUnknown
		}
		return nil
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return fmt.Errorf("engine admission reason %s: %w", b, err)
	}
	if v, ok := engineAdmissionReasonNumbers[n]; ok {
		*r = v
	} else {
		*r = EngineAdmissionReasonUnknown
	}
	return nil
}

// EngineAdmission is control-plane's answer to "may this org start an Engine
// run": a check, not a hold. Balance and rate are in USD nanos.
type EngineAdmission struct {
	Admitted                  bool
	Reason                    EngineAdmissionReason
	BalanceUSDNanos           int64
	NodeExecutionRateUSDNanos int64
}

// AdmitEngineRun is Service.AdmitEngineRun.
func (c *client) AdmitEngineRun(ctx context.Context, orgID string) (EngineAdmission, error) {
	if orgID == "" {
		return EngineAdmission{}, errors.New("controlplane: AdmitEngineRun needs an org")
	}
	var out struct {
		Admitted bool                  `json:"admitted"`
		Reason   EngineAdmissionReason `json:"reason"`
		Balance  json64                `json:"balanceUsdNanos"`
		Rate     json64                `json:"nodeExecutionRateUsdNanos"`
	}
	if err := c.engineCall(ctx, admitEngineRunPath, map[string]any{"orgId": orgID}, &out, 1<<20); err != nil {
		return EngineAdmission{}, err
	}
	a := EngineAdmission{Admitted: out.Admitted, Reason: out.Reason, BalanceUSDNanos: int64(out.Balance), NodeExecutionRateUSDNanos: int64(out.Rate)}
	if a.Admitted {
		a.Reason = EngineAdmissionReasonNone
	}
	return a, nil
}

// EngineUsageGroupBy is one dimension a GetEngineUsage row is keyed by.
type EngineUsageGroupBy int

const (
	EngineUsageByEndUser EngineUsageGroupBy = iota + 1
	EngineUsageByRun
	EngineUsageByModel
	EngineUsageByDay
	EngineUsageByEngineApp
)

// engineUsageGroupByNames is each dimension's proto3 JSON enum name.
var engineUsageGroupByNames = map[EngineUsageGroupBy]string{
	EngineUsageByEndUser:   "ENGINE_USAGE_GROUP_BY_END_USER",
	EngineUsageByRun:       "ENGINE_USAGE_GROUP_BY_RUN",
	EngineUsageByModel:     "ENGINE_USAGE_GROUP_BY_MODEL",
	EngineUsageByDay:       "ENGINE_USAGE_GROUP_BY_DAY",
	EngineUsageByEngineApp: "ENGINE_USAGE_GROUP_BY_ENGINE_APP",
}

// EngineUsageQuery is one GetEngineUsage page. OrgID is the only org read:
// the caller must have decided it is the org the reader may see. Start is
// inclusive, End exclusive (control-plane allows at most 400 days). GroupBy
// is 1..3 distinct dimensions. PageSize 0 is control-plane's default (1000).
type EngineUsageQuery struct {
	OrgID      string
	Start, End time.Time
	GroupBy    []EngineUsageGroupBy
	PageSize   int
	PageToken  string
}

// EngineUsageRow is the run-attributed usage of one group. Only the
// requested dimensions are set; the others are "". Costs are USD nanos.
type EngineUsageRow struct {
	EndUserID, RunID, Model, Day, EngineAppID string

	LLMCostUSDNanos, LLMCalls, InputTokens, OutputTokens         int64
	NodeExecutions, NodeExecutionCostUSDNanos, TotalCostUSDNanos int64
}

// EngineUsagePage is one page of rows, ordered by the grouping keys, and
// the token of the next ("" on the last).
type EngineUsagePage struct {
	Rows          []EngineUsageRow
	NextPageToken string
}

// GetEngineUsage is Service.GetEngineUsage.
func (c *client) GetEngineUsage(ctx context.Context, q EngineUsageQuery) (EngineUsagePage, error) {
	if q.OrgID == "" {
		return EngineUsagePage{}, errors.New("controlplane: GetEngineUsage needs an org")
	}
	if len(q.GroupBy) == 0 {
		return EngineUsagePage{}, errors.New("controlplane: GetEngineUsage needs a dimension to group by")
	}
	groupBy := make([]string, len(q.GroupBy))
	for i, g := range q.GroupBy {
		name, ok := engineUsageGroupByNames[g]
		if !ok {
			return EngineUsagePage{}, fmt.Errorf("controlplane: GetEngineUsage cannot group by %d", g)
		}
		groupBy[i] = name
	}
	in := map[string]any{
		"orgId":     q.OrgID,
		"startTime": q.Start.UTC().Format(time.RFC3339Nano),
		"endTime":   q.End.UTC().Format(time.RFC3339Nano),
		"groupBy":   groupBy,
	}
	if q.PageSize > 0 {
		in["pageSize"] = min(q.PageSize, MaxEngineUsagePageSize)
	}
	if q.PageToken != "" {
		in["pageToken"] = q.PageToken
	}
	var out struct {
		Rows []struct {
			EndUserID         string `json:"endUserId"`
			RunID             string `json:"runId"`
			Model             string `json:"model"`
			Day               string `json:"day"`
			EngineAppID       string `json:"engineAppId"`
			LLMCost           json64 `json:"llmCostUsdNanos"`
			LLMCalls          json64 `json:"llmCalls"`
			InputTokens       json64 `json:"inputTokens"`
			OutputTokens      json64 `json:"outputTokens"`
			NodeExecutions    json64 `json:"nodeExecutions"`
			NodeExecutionCost json64 `json:"nodeExecutionCostUsdNanos"`
			TotalCost         json64 `json:"totalCostUsdNanos"`
		} `json:"rows"`
		NextPageToken string `json:"nextPageToken"`
	}
	if err := c.engineCall(ctx, getEngineUsagePath, in, &out, engineUsageMaxBody); err != nil {
		return EngineUsagePage{}, err
	}
	page := EngineUsagePage{Rows: make([]EngineUsageRow, len(out.Rows)), NextPageToken: out.NextPageToken}
	for i, r := range out.Rows {
		page.Rows[i] = EngineUsageRow{
			EndUserID: r.EndUserID, RunID: r.RunID, Model: r.Model, Day: r.Day, EngineAppID: r.EngineAppID,
			LLMCostUSDNanos: int64(r.LLMCost), LLMCalls: int64(r.LLMCalls),
			InputTokens: int64(r.InputTokens), OutputTokens: int64(r.OutputTokens),
			NodeExecutions: int64(r.NodeExecutions), NodeExecutionCostUSDNanos: int64(r.NodeExecutionCost),
			TotalCostUSDNanos: int64(r.TotalCost),
		}
	}
	return page, nil
}

// engineCall is internalCall answering ErrEngineUsageUnsupported where the
// control plane has no EngineMeteringInternalService or this adapter cannot
// sign. Other refusals are a *ProjectOrgMoveError carrying control-plane's
// code and reason; a transport failure is returned wrapped.
func (c *client) engineCall(ctx context.Context, path string, in, out any, maxBody int64) error {
	err := c.internalCall(ctx, path, in, out, maxBody)
	if errors.Is(err, ErrProjectOrgMoveUnsupported) {
		return ErrEngineUsageUnsupported
	}
	return err
}
