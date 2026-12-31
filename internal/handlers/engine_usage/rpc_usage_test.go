package engine_usage_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/engineusage"
	engine_usage "github.com/reliant-labs/reliant/internal/handlers/engine_usage"
	"github.com/reliant-labs/reliant/internal/orgs"
)

var (
	start = timestamppb.New(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	end   = timestamppb.New(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
)

// ledger is control-plane's GetEngineUsage over fixed per-org rows (every
// dimension set; engineusage clears the ones not asked), paged by index. It
// records the org of every read.
type ledger struct {
	mu    sync.Mutex
	rows  map[string][]controlplane.EngineUsageRow
	asked []string
}

func (l *ledger) GetEngineUsage(_ context.Context, q controlplane.EngineUsageQuery) (controlplane.EngineUsagePage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asked = append(l.asked, q.OrgID)
	rows := l.rows[q.OrgID]
	off := 0
	if q.PageToken != "" {
		off, _ = strconv.Atoi(q.PageToken)
	}
	// It answers at most 1000 rows a page, whatever was asked, as a real
	// control plane may.
	stop := min(off+min(q.PageSize, 1000), len(rows))
	page := controlplane.EngineUsagePage{Rows: append([]controlplane.EngineUsageRow(nil), rows[off:stop]...)}
	if stop < len(rows) {
		page.NextPageToken = strconv.Itoa(stop)
	}
	return page, nil
}

func (l *ledger) orgsAsked() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.asked...)
}

// noRuns names no run (no test here groups by WORKFLOW).
type noRuns struct{}

func (noRuns) RootWorkflowNamesInOrg(context.Context, string, []string) (map[string]string, error) {
	return map[string]string{}, nil
}

// directory is control-plane's membership answer: org -> user -> grants,
// and each user's default org.
type directory struct {
	grants   map[string]map[string][]string
	defaults map[string]string
}

func (d *directory) ResolveOrgMembership(_ context.Context, userID, orgID string) (accesstokenclient.OrgMembership, error) {
	if orgID == "" {
		if orgID = d.defaults[userID]; orgID == "" {
			return accesstokenclient.OrgMembership{}, nil
		}
	}
	scopes, ok := d.grants[orgID][userID]
	if !ok {
		return accesstokenclient.OrgMembership{OrgID: orgID}, nil
	}
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: true, Role: "member", OrgScopes: accesstokenclient.NewOrgScopeSet(scopes...)}, nil
}

// callerHeader names the caller a test call is made as (see harness.callers).
const callerHeader = "X-Test-Caller"

// harness serves the real handler over the real engineusage service, against
// a fake control plane. Each call names its caller in callerHeader; an
// interceptor binds that caller's context as the API's auth interceptor
// would.
type harness struct {
	cp     *ledger
	client enginev1connect.EngineUsageServiceClient
}

func newHarness(t *testing.T, rows map[string][]controlplane.EngineUsageRow) *harness {
	t.Helper()
	cp := &ledger{rows: rows}
	dir := &directory{
		grants: map[string]map[string][]string{
			"org-a": {"ada": {string(fat.ScopeBillingRead)}, "bob": nil},
			"org-b": {"gus": {string(fat.ScopeBillingRead)}},
		},
		defaults: map[string]string{"ada": "org-a", "bob": "org-a", "gus": "org-b"},
	}
	resolver := orgs.New(dir)
	usage, err := engineusage.New(engineusage.Deps{Usage: cp, Runs: noRuns{}, Orgs: resolver})
	require.NoError(t, err)
	svc := engine_usage.NewTestEngineUsage(t, engine_usage.WithEngineUsageDeps(engine_usage.Deps{Logger: slog.Default(), Config: &config.Config{}, Usage: usage}))

	person := func(ctx context.Context, user string) context.Context {
		ctx = auth.WithCredential(auth.WithUser(ctx, user, "authenticated", ""), auth.CredentialSession)
		return authz.WithMembership(ctx, resolver)
	}
	appKey := func(ctx context.Context, user, org string, scopes ...string) context.Context {
		set, err := fat.NewSet(scopes)
		require.NoError(t, err)
		v := auth.VerifiedAccessToken(
			&auth.JWTClaims{Sub: user, Role: "authenticated", Credential: auth.CredentialAccessToken, ServiceAccount: true},
			&fat.Principal{ActingUserID: user, OrgID: org, Scopes: set}, authn.ChannelAuthorization)
		return v.Bind(authz.WithMembership(ctx, resolver))
	}
	callers := map[string]func(context.Context) context.Context{
		"ada": func(ctx context.Context) context.Context { return person(ctx, "ada") },
		"bob": func(ctx context.Context) context.Context { return person(ctx, "bob") },
		"gus": func(ctx context.Context) context.Context { return person(ctx, "gus") },
		"app-a": func(ctx context.Context) context.Context {
			return appKey(ctx, "svc-a", "org-a", "runs:start", "billing:read")
		},
		"app-a-no-billing": func(ctx context.Context) context.Context {
			return appKey(ctx, "svc-a", "org-a", "runs:start", "runs:read")
		},
		"app-b":           func(ctx context.Context) context.Context { return appKey(ctx, "svc-b", "org-b", "billing:read") },
		"unauthenticated": func(ctx context.Context) context.Context { return ctx },
	}
	bind := func(ctx context.Context, h http.Header) context.Context {
		f, ok := callers[h.Get(callerHeader)]
		require.True(t, ok, "unknown caller %q", h.Get(callerHeader))
		return f(ctx)
	}

	mux := http.NewServeMux()
	path, handler := enginev1connect.NewEngineUsageServiceHandler(svc, connect.WithInterceptors(callerInterceptor{bind}))
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &harness{cp: cp, client: enginev1connect.NewEngineUsageServiceClient(srv.Client(), srv.URL)}
}

type callerInterceptor struct {
	bind func(context.Context, http.Header) context.Context
}

func (c callerInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		return next(c.bind(ctx, req.Header()), req)
	}
}

func (c callerInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (c callerInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		return next(c.bind(ctx, conn.RequestHeader()), conn)
	}
}

func as[T any](caller string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set(callerHeader, caller)
	return req
}

func reasonOf(err error) string {
	var ce *connect.Error
	if err != nil && errors.As(err, &ce) {
		return ce.Meta().Get(svcerr.ReasonHeader)
	}
	return ""
}

// orgRows: org-a and org-b each spent on two days; org-b's figures are
// distinct, so any of them in org-a's answer is a leak.
func orgRows() map[string][]controlplane.EngineUsageRow {
	return map[string][]controlplane.EngineUsageRow{
		"org-a": {
			{EndUserID: "eu-1", RunID: "run-a1", Model: "sonnet", Day: "2026-11-02", EngineAppID: "app-1",
				LLMCostUSDNanos: 300, LLMCalls: 2, InputTokens: 1000, OutputTokens: 50, NodeExecutions: 3, NodeExecutionCostUSDNanos: 6000, TotalCostUSDNanos: 6300},
			{EndUserID: "eu-2", RunID: "run-a2", Model: "haiku", Day: "2026-11-03", EngineAppID: "app-1",
				LLMCostUSDNanos: 40, LLMCalls: 1, InputTokens: 200, OutputTokens: 10, TotalCostUSDNanos: 40},
		},
		"org-b": {
			{EndUserID: "eu-9", RunID: "run-b1", Model: "opus", Day: "2026-11-02", EngineAppID: "app-9",
				LLMCostUSDNanos: 999, LLMCalls: 9, InputTokens: 9, OutputTokens: 9, TotalCostUSDNanos: 999},
		},
	}
}

func getUsage(groupBy ...pb.UsageGroupBy) *pb.GetUsageRequest {
	return &pb.GetUsageRequest{GroupBy: groupBy, StartTime: start, EndTime: end}
}

// A person and an app key each read their own org's rows, every figure
// mapped, and never another org's; the org passed to control-plane is the
// caller's, whatever the request says.
func TestGetUsage_ReadsTheCallersOrgOnly(t *testing.T) {
	h := newHarness(t, orgRows())

	resp, err := h.client.GetUsage(context.Background(), as("ada", getUsage(pb.UsageGroupBy_USAGE_GROUP_BY_END_USER, pb.UsageGroupBy_USAGE_GROUP_BY_DAY)))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetRows(), 2)
	first := resp.Msg.GetRows()[0]
	assert.Equal(t, "eu-1", first.GetEndUser())
	assert.Equal(t, "2026-11-02", first.GetDay())
	assert.Empty(t, first.GetRunId(), "a dimension not asked for is not set")
	assert.Equal(t, int64(300), first.GetLlmCostUsdNanos())
	assert.Equal(t, int64(2), first.GetLlmCalls())
	assert.Equal(t, int64(1000), first.GetInputTokens())
	assert.Equal(t, int64(50), first.GetOutputTokens())
	assert.Equal(t, int64(3), first.GetNodeExecutions())
	assert.Equal(t, int64(6000), first.GetNodeExecutionCostUsdNanos())
	assert.Equal(t, int64(6300), first.GetTotalCostUsdNanos())
	assert.Empty(t, resp.Msg.GetNextPageToken())
	assert.Equal(t, []string{"org-a"}, h.cp.orgsAsked())

	for caller, org := range map[string]string{"gus": "org-b", "app-b": "org-b", "app-a": "org-a"} {
		h.cp.asked = nil
		resp, err := h.client.GetUsage(context.Background(), as(caller, getUsage(pb.UsageGroupBy_USAGE_GROUP_BY_RUN)))
		require.NoError(t, err, caller)
		assert.Equal(t, []string{org}, h.cp.orgsAsked(), caller)
		for _, r := range resp.Msg.GetRows() {
			if org == "org-a" {
				assert.NotEqual(t, "run-b1", r.GetRunId(), "%s saw org-b's run", caller)
			} else {
				assert.Equal(t, "run-b1", r.GetRunId(), caller)
				assert.Equal(t, int64(999), r.GetTotalCostUsdNanos(), caller)
			}
		}
	}
}

// Paging passes through: page_size and the next_page_token reach every row
// exactly once.
func TestGetUsage_Pages(t *testing.T) {
	h := newHarness(t, orgRows())
	req := getUsage(pb.UsageGroupBy_USAGE_GROUP_BY_RUN)
	req.PageSize = 1
	var runs []string
	for i := 0; i < 5; i++ {
		resp, err := h.client.GetUsage(context.Background(), as("ada", req))
		require.NoError(t, err)
		for _, r := range resp.Msg.GetRows() {
			runs = append(runs, r.GetRunId())
		}
		if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
			break
		}
	}
	assert.Equal(t, []string{"run-a1", "run-a2"}, runs)
}

// A caller without billing:read is refused before control-plane is read: a
// member without the grant, an app key without the scope, and no caller.
func TestGetUsage_RefusesWithoutBillingRead(t *testing.T) {
	h := newHarness(t, orgRows())
	q := getUsage(pb.UsageGroupBy_USAGE_GROUP_BY_DAY)

	_, err := h.client.GetUsage(context.Background(), as("bob", q))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Equal(t, engineusage.ReasonMissingScope, reasonOf(err))

	_, err = h.client.GetUsage(context.Background(), as("app-a-no-billing", q))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Equal(t, fat.ReasonScopeMissing, reasonOf(err))

	_, err = h.client.GetUsage(context.Background(), as("unauthenticated", q))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	assert.Empty(t, h.cp.orgsAsked(), "no refusal read anything")
}

// group_by must be 1 to 3 known, distinct dimensions, and the range is
// required; each is InvalidArgument before control-plane is read.
func TestGetUsage_ValidatesTheQuery(t *testing.T) {
	h := newHarness(t, orgRows())
	day, run := pb.UsageGroupBy_USAGE_GROUP_BY_DAY, pb.UsageGroupBy_USAGE_GROUP_BY_RUN
	for name, req := range map[string]*pb.GetUsageRequest{
		"no group_by":          getUsage(),
		"unspecified":          getUsage(pb.UsageGroupBy_USAGE_GROUP_BY_UNSPECIFIED),
		"unknown":              getUsage(pb.UsageGroupBy(99)),
		"duplicate":            getUsage(day, day),
		"four dimensions":      getUsage(day, run, pb.UsageGroupBy_USAGE_GROUP_BY_MODEL, pb.UsageGroupBy_USAGE_GROUP_BY_END_USER),
		"no start":             {GroupBy: []pb.UsageGroupBy{day}, EndTime: end},
		"end before start":     {GroupBy: []pb.UsageGroupBy{day}, StartTime: end, EndTime: start},
		"negative page size":   {GroupBy: []pb.UsageGroupBy{day}, StartTime: start, EndTime: end, PageSize: -1},
		"malformed page token": {GroupBy: []pb.UsageGroupBy{day}, StartTime: start, EndTime: end, PageToken: "%%%"},
	} {
		_, err := h.client.GetUsage(context.Background(), as("ada", req))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), name)
	}
	assert.Empty(t, h.cp.orgsAsked())
}

// export reads a whole ExportUsage stream: each chunk, and the file.
func export(t *testing.T, h *harness, caller string, req *pb.ExportUsageRequest) ([]*pb.ExportUsageResponse, []byte, error) {
	t.Helper()
	stream, err := h.client.ExportUsage(context.Background(), as(caller, req))
	require.NoError(t, err)
	defer stream.Close()
	var chunks []*pb.ExportUsageResponse
	var file bytes.Buffer
	for stream.Receive() {
		chunks = append(chunks, stream.Msg())
		file.Write(stream.Msg().GetData())
	}
	return chunks, file.Bytes(), stream.Err()
}

func exportReq(format pb.UsageFormat, groupBy ...pb.UsageGroupBy) *pb.ExportUsageRequest {
	return &pb.ExportUsageRequest{GroupBy: groupBy, StartTime: start, EndTime: end, Format: format}
}

// A CSV export is text/csv, named on the first chunk only, with a header of
// the dimensions then the figures and one row per group of the caller's org.
func TestExportUsage_CSV(t *testing.T) {
	h := newHarness(t, orgRows())
	chunks, file, err := export(t, h, "ada", exportReq(pb.UsageFormat_USAGE_FORMAT_CSV, pb.UsageGroupBy_USAGE_GROUP_BY_DAY))
	require.NoError(t, err)
	require.NotEmpty(t, chunks)
	assert.Equal(t, engine_usage.ContentTypeCSV, chunks[0].GetContentType())
	for _, c := range chunks[1:] {
		assert.Empty(t, c.GetContentType())
	}
	recs, err := csv.NewReader(bytes.NewReader(file)).ReadAll()
	require.NoError(t, err)
	assert.Equal(t, []string{"day", "llm_cost_usd_nanos", "llm_calls", "input_tokens", "output_tokens",
		"node_executions", "node_execution_cost_usd_nanos", "total_cost_usd_nanos"}, recs[0])
	assert.Equal(t, [][]string{
		{"2026-11-02", "300", "2", "1000", "50", "3", "6000", "6300"},
		{"2026-11-03", "40", "1", "200", "10", "0", "0", "40"},
	}, recs[1:])
	assert.Equal(t, []string{"org-a"}, h.cp.orgsAsked())
}

// A JSON export is application/json: one document of the caller's org.
func TestExportUsage_JSON(t *testing.T) {
	h := newHarness(t, orgRows())
	chunks, file, err := export(t, h, "app-b", exportReq(pb.UsageFormat_USAGE_FORMAT_JSON, pb.UsageGroupBy_USAGE_GROUP_BY_RUN))
	require.NoError(t, err)
	assert.Equal(t, engine_usage.ContentTypeJSON, chunks[0].GetContentType())
	var doc struct {
		OrgID string           `json:"org_id"`
		Rows  []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(file, &doc), string(file))
	assert.Equal(t, "org-b", doc.OrgID)
	require.Len(t, doc.Rows, 1)
	assert.Equal(t, "run-b1", doc.Rows[0]["run_id"])
	assert.Equal(t, []string{"org-b"}, h.cp.orgsAsked())
}

// A refused export sends no data at all: the stream ends with the refusal.
func TestExportUsage_RefusedSendsNothing(t *testing.T) {
	h := newHarness(t, orgRows())
	for caller, want := range map[string]connect.Code{"bob": connect.CodePermissionDenied, "app-a-no-billing": connect.CodePermissionDenied} {
		chunks, _, err := export(t, h, caller, exportReq(pb.UsageFormat_USAGE_FORMAT_CSV, pb.UsageGroupBy_USAGE_GROUP_BY_DAY))
		assert.Equal(t, want, connect.CodeOf(err), caller)
		assert.Empty(t, chunks, caller)
	}
	chunks, _, err := export(t, h, "ada", exportReq(pb.UsageFormat_USAGE_FORMAT_UNSPECIFIED, pb.UsageGroupBy_USAGE_GROUP_BY_DAY))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "no format")
	assert.Empty(t, chunks)
	chunks, _, err = export(t, h, "ada", exportReq(pb.UsageFormat_USAGE_FORMAT_CSV))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "no group_by")
	assert.Empty(t, chunks)
	assert.Empty(t, h.cp.orgsAsked())
}

// A file larger than one chunk arrives in chunks of at most ExportChunkSize,
// across control-plane pages, and reassembles whole.
func TestExportUsage_Chunks(t *testing.T) {
	const runs = 3000
	rows := make([]controlplane.EngineUsageRow, runs)
	for i := range rows {
		rows[i] = controlplane.EngineUsageRow{RunID: fmt.Sprintf("run-%05d-with-a-longer-id", i), LLMCostUSDNanos: int64(i), TotalCostUSDNanos: int64(i)}
	}
	h := newHarness(t, map[string][]controlplane.EngineUsageRow{"org-a": rows})
	chunks, file, err := export(t, h, "ada", exportReq(pb.UsageFormat_USAGE_FORMAT_CSV, pb.UsageGroupBy_USAGE_GROUP_BY_RUN))
	require.NoError(t, err)
	require.Greater(t, len(file), engine_usage.ExportChunkSize, "the fixture spans several chunks")
	require.Greater(t, len(chunks), 1)
	for i, c := range chunks {
		assert.LessOrEqual(t, len(c.GetData()), engine_usage.ExportChunkSize, i)
		if i < len(chunks)-1 {
			assert.Equal(t, engine_usage.ExportChunkSize, len(c.GetData()), "only the last chunk is short")
		}
	}
	recs, err := csv.NewReader(bytes.NewReader(file)).ReadAll()
	require.NoError(t, err)
	assert.Len(t, recs, runs+1)
	assert.Equal(t, fmt.Sprintf("run-%05d-with-a-longer-id", runs-1), recs[runs][0])
	assert.Greater(t, len(h.cp.orgsAsked()), 1, "the export paged through control-plane")
}
