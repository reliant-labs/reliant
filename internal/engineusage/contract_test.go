package engineusage_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/engineusage"
	"github.com/reliant-labs/reliant/internal/orgs"
)

var (
	start = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end   = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
)

// charge is one ledger entry control-plane holds: an LLM call or a node
// execution charged to a run.
type charge struct {
	org, run, endUser, app, model, day string
	llmCost, calls, in, out            int64
	nodes, nodeCost                    int64
}

// ledger is control-plane's GetEngineUsage: it groups the charges of the
// org asked by the dimensions asked, orders them by those keys and pages
// them. It records every query, to prove which org was read.
type ledger struct {
	mu      sync.Mutex
	charges []charge
	asked   []controlplane.EngineUsageQuery
	err     error
}

func dimOf(c charge, d controlplane.EngineUsageGroupBy) string {
	switch d {
	case controlplane.EngineUsageByEndUser:
		return c.endUser
	case controlplane.EngineUsageByRun:
		return c.run
	case controlplane.EngineUsageByModel:
		return c.model
	case controlplane.EngineUsageByDay:
		return c.day
	case controlplane.EngineUsageByEngineApp:
		return c.app
	}
	panic(d)
}

func (l *ledger) GetEngineUsage(_ context.Context, q controlplane.EngineUsageQuery) (controlplane.EngineUsagePage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asked = append(l.asked, q)
	if l.err != nil {
		return controlplane.EngineUsagePage{}, l.err
	}
	groups := map[string]*controlplane.EngineUsageRow{}
	var keys []string
	for _, c := range l.charges {
		if c.org != q.OrgID {
			continue
		}
		parts := make([]string, len(q.GroupBy))
		for i, d := range q.GroupBy {
			parts[i] = dimOf(c, d)
		}
		k := strings.Join(parts, "\x00")
		r, ok := groups[k]
		if !ok {
			r = &controlplane.EngineUsageRow{}
			for _, d := range q.GroupBy {
				switch d {
				case controlplane.EngineUsageByEndUser:
					r.EndUserID = c.endUser
				case controlplane.EngineUsageByRun:
					r.RunID = c.run
				case controlplane.EngineUsageByModel:
					r.Model = c.model
				case controlplane.EngineUsageByDay:
					r.Day = c.day
				case controlplane.EngineUsageByEngineApp:
					r.EngineAppID = c.app
				}
			}
			groups[k] = r
			keys = append(keys, k)
		}
		r.LLMCostUSDNanos += c.llmCost
		r.LLMCalls += c.calls
		r.InputTokens += c.in
		r.OutputTokens += c.out
		r.NodeExecutions += c.nodes
		r.NodeExecutionCostUSDNanos += c.nodeCost
		r.TotalCostUSDNanos += c.llmCost + c.nodeCost
	}
	sort.Strings(keys)
	off := 0
	if q.PageToken != "" {
		off, _ = strconv.Atoi(q.PageToken)
	}
	size := q.PageSize
	if size == 0 {
		size = 1000
	}
	var page controlplane.EngineUsagePage
	for i := off; i < len(keys) && i < off+size; i++ {
		page.Rows = append(page.Rows, *groups[keys[i]])
	}
	if off+size < len(keys) {
		page.NextPageToken = strconv.Itoa(off + size)
	}
	return page, nil
}

func (l *ledger) orgsAsked() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, q := range l.asked {
		out = append(out, q.OrgID)
	}
	return out
}

// run is one workflows row.
type run struct {
	org, name string
	child     bool
}

// runs is the workflows table: RootWorkflowNamesInOrg as the store answers
// it, recording the org of every ask.
type runs struct {
	rows  map[string]run
	asked []string
}

func (r *runs) RootWorkflowNamesInOrg(_ context.Context, orgID string, ids []string) (map[string]string, error) {
	r.asked = append(r.asked, orgID)
	out := map[string]string{}
	for _, id := range ids {
		if w, ok := r.rows[id]; ok && w.org == orgID && !w.child {
			out[id] = w.name
		}
	}
	return out, nil
}

// directory is control-plane's membership answer, with each user's default
// org (the answer for org "").
type directory struct {
	mu       sync.Mutex
	grants   map[string]map[string][]string // org -> user -> scopes
	defaults map[string]string              // user -> org
	err      error
}

func (d *directory) ResolveOrgMembership(_ context.Context, userID, orgID string) (accesstokenclient.OrgMembership, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return accesstokenclient.OrgMembership{}, d.err
	}
	if orgID == "" {
		orgID = d.defaults[userID]
		if orgID == "" {
			return accesstokenclient.OrgMembership{}, nil
		}
	}
	scopes, ok := d.grants[orgID][userID]
	if !ok {
		return accesstokenclient.OrgMembership{OrgID: orgID}, nil
	}
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: true, Role: "member", OrgScopes: accesstokenclient.NewOrgScopeSet(scopes...)}, nil
}

type env struct {
	cp   *ledger
	runs *runs
	dir  *directory
	svc  engineusage.Service
}

// newEnv: ada is org-a's billing reader, bob a member of org-a without the
// grant, gus org-b's billing reader. Both orgs have spend; org-b's run
// "run-b1" also shows up in org-a's ledger (a mis-attributed charge), and
// "run-gone" is an org-a run whose workflows row was deleted.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		cp: &ledger{charges: []charge{
			{org: "org-a", run: "run-a1", endUser: "eu-1", app: "app-1", model: "sonnet", day: "2026-11-02", llmCost: 300, calls: 2, in: 1000, out: 50},
			{org: "org-a", run: "run-a1", endUser: "eu-1", app: "app-1", day: "2026-11-02", nodes: 3, nodeCost: 6000},
			{org: "org-a", run: "run-a2", endUser: "eu-2", app: "app-1", model: "haiku", day: "2026-11-03", llmCost: 40, calls: 1, in: 200, out: 10},
			{org: "org-a", run: "run-a2", endUser: "eu-2", app: "app-1", day: "2026-11-03", nodes: 1, nodeCost: 2000},
			{org: "org-a", run: "run-a3", endUser: "", app: "app-2", model: "sonnet", day: "2026-11-03", llmCost: 100, calls: 1, in: 400, out: 20},
			{org: "org-a", run: "run-b1", endUser: "eu-1", app: "app-1", model: "sonnet", day: "2026-11-04", llmCost: 7, calls: 1, in: 1, out: 1},
			{org: "org-a", run: "run-gone", endUser: "eu-2", app: "app-1", day: "2026-11-04", nodes: 2, nodeCost: 4000},
			{org: "org-b", run: "run-b1", endUser: "eu-9", app: "app-9", model: "opus", day: "2026-11-02", llmCost: 999, calls: 9, in: 9, out: 9},
		}},
		runs: &runs{rows: map[string]run{
			"run-a1": {org: "org-a", name: "triage"},
			"run-a2": {org: "org-a", name: "triage"},
			"run-a3": {org: "org-a", name: "summarize"},
			"run-b1": {org: "org-b", name: "org-b-secret-workflow"},
		}},
		dir: &directory{
			grants: map[string]map[string][]string{
				"org-a": {"ada": {string(fat.ScopeBillingRead)}, "bob": nil},
				"org-b": {"gus": {string(fat.ScopeBillingRead)}},
			},
			defaults: map[string]string{"ada": "org-a", "bob": "org-a", "gus": "org-b"},
		},
	}
	svc, err := engineusage.New(engineusage.Deps{Usage: e.cp, Runs: e.runs, Orgs: orgs.New(e.dir)})
	require.NoError(t, err)
	e.svc = svc
	return e
}

func (e *env) asPerson(userID string) context.Context {
	ctx := auth.WithUser(context.Background(), userID, "authenticated", "")
	ctx = auth.WithCredential(ctx, auth.CredentialSession)
	return authz.WithMembership(ctx, orgs.New(e.dir))
}

func (e *env) asMachine(t *testing.T, userID, orgID string, granted ...fat.Scope) context.Context {
	t.Helper()
	raw := make([]string, len(granted))
	for i, s := range granted {
		raw[i] = string(s)
	}
	set, err := fat.NewSet(raw)
	require.NoError(t, err)
	ctx := authz.WithMembership(auth.WithUser(context.Background(), userID, "authenticated", ""), orgs.New(e.dir))
	return auth.WithMachineToken(auth.WithCredential(ctx, auth.CredentialAccessToken),
		&fat.Principal{ActingUserID: userID, OrgID: orgID, Scopes: set})
}

func query(dims ...engineusage.GroupBy) engineusage.Query {
	return engineusage.Query{GroupBy: dims, Start: start, End: end}
}

// all reads every page of q.
func (e *env) all(t *testing.T, ctx context.Context, q engineusage.Query) []engineusage.Row {
	t.Helper()
	var out []engineusage.Row
	for i := 0; i < 100; i++ {
		page, err := e.svc.GetUsage(ctx, q)
		require.NoError(t, err)
		out = append(out, page.Rows...)
		if page.NextPageToken == "" {
			return out
		}
		q.PageToken = page.NextPageToken
	}
	t.Fatal("paging did not end")
	return nil
}

func reason(err error) string {
	var ce *connect.Error
	if errors.As(svcerr.Wrap(err), &ce) {
		return ce.Meta().Get(svcerr.ReasonHeader)
	}
	return ""
}

func totals(rows []engineusage.Row) int64 {
	var n int64
	for _, r := range rows {
		n += r.TotalCostUSDNanos
	}
	return n
}

// org-a's whole spend: 300+6000+40+2000+100+7+4000.
const orgATotal = 12447

// Each dimension groups org-a's charges, and only the requested dimension
// is set on a row.
func TestGetUsage_GroupsByEachDimension(t *testing.T) {
	e := newEnv(t)
	ctx := e.asPerson("ada")
	for _, tc := range []struct {
		dim  engineusage.GroupBy
		want []engineusage.Row
	}{
		{engineusage.GroupByEndUser, []engineusage.Row{
			{EndUserID: "", LLMCostUSDNanos: 100, LLMCalls: 1, InputTokens: 400, OutputTokens: 20, TotalCostUSDNanos: 100},
			{EndUserID: "eu-1", LLMCostUSDNanos: 307, LLMCalls: 3, InputTokens: 1001, OutputTokens: 51, NodeExecutions: 3, NodeExecutionCostUSDNanos: 6000, TotalCostUSDNanos: 6307},
			{EndUserID: "eu-2", LLMCostUSDNanos: 40, LLMCalls: 1, InputTokens: 200, OutputTokens: 10, NodeExecutions: 3, NodeExecutionCostUSDNanos: 6000, TotalCostUSDNanos: 6040},
		}},
		{engineusage.GroupByRun, []engineusage.Row{
			{RunID: "run-a1", LLMCostUSDNanos: 300, LLMCalls: 2, InputTokens: 1000, OutputTokens: 50, NodeExecutions: 3, NodeExecutionCostUSDNanos: 6000, TotalCostUSDNanos: 6300},
			{RunID: "run-a2", LLMCostUSDNanos: 40, LLMCalls: 1, InputTokens: 200, OutputTokens: 10, NodeExecutions: 1, NodeExecutionCostUSDNanos: 2000, TotalCostUSDNanos: 2040},
			{RunID: "run-a3", LLMCostUSDNanos: 100, LLMCalls: 1, InputTokens: 400, OutputTokens: 20, TotalCostUSDNanos: 100},
			{RunID: "run-b1", LLMCostUSDNanos: 7, LLMCalls: 1, InputTokens: 1, OutputTokens: 1, TotalCostUSDNanos: 7},
			{RunID: "run-gone", NodeExecutions: 2, NodeExecutionCostUSDNanos: 4000, TotalCostUSDNanos: 4000},
		}},
		{engineusage.GroupByModel, []engineusage.Row{
			{Model: "", NodeExecutions: 6, NodeExecutionCostUSDNanos: 12000, TotalCostUSDNanos: 12000},
			{Model: "haiku", LLMCostUSDNanos: 40, LLMCalls: 1, InputTokens: 200, OutputTokens: 10, TotalCostUSDNanos: 40},
			{Model: "sonnet", LLMCostUSDNanos: 407, LLMCalls: 4, InputTokens: 1401, OutputTokens: 71, TotalCostUSDNanos: 407},
		}},
		{engineusage.GroupByDay, []engineusage.Row{
			{Day: "2026-11-02", LLMCostUSDNanos: 300, LLMCalls: 2, InputTokens: 1000, OutputTokens: 50, NodeExecutions: 3, NodeExecutionCostUSDNanos: 6000, TotalCostUSDNanos: 6300},
			{Day: "2026-11-03", LLMCostUSDNanos: 140, LLMCalls: 2, InputTokens: 600, OutputTokens: 30, NodeExecutions: 1, NodeExecutionCostUSDNanos: 2000, TotalCostUSDNanos: 2140},
			{Day: "2026-11-04", LLMCostUSDNanos: 7, LLMCalls: 1, InputTokens: 1, OutputTokens: 1, NodeExecutions: 2, NodeExecutionCostUSDNanos: 4000, TotalCostUSDNanos: 4007},
		}},
		{engineusage.GroupByEngineApp, []engineusage.Row{
			{EngineAppID: "app-1", LLMCostUSDNanos: 347, LLMCalls: 4, InputTokens: 1201, OutputTokens: 61, NodeExecutions: 6, NodeExecutionCostUSDNanos: 12000, TotalCostUSDNanos: 12347},
			{EngineAppID: "app-2", LLMCostUSDNanos: 100, LLMCalls: 1, InputTokens: 400, OutputTokens: 20, TotalCostUSDNanos: 100},
		}},
		// WORKFLOW: runs named by their workflows row, summed across runs.
		// run-b1 (another org's run) and run-gone (deleted) are this org's
		// spend under workflow "", never under a name.
		{engineusage.GroupByWorkflow, []engineusage.Row{
			{Workflow: "", LLMCostUSDNanos: 7, LLMCalls: 1, InputTokens: 1, OutputTokens: 1, NodeExecutions: 2, NodeExecutionCostUSDNanos: 4000, TotalCostUSDNanos: 4007},
			{Workflow: "summarize", LLMCostUSDNanos: 100, LLMCalls: 1, InputTokens: 400, OutputTokens: 20, TotalCostUSDNanos: 100},
			{Workflow: "triage", LLMCostUSDNanos: 340, LLMCalls: 3, InputTokens: 1200, OutputTokens: 60, NodeExecutions: 4, NodeExecutionCostUSDNanos: 8000, TotalCostUSDNanos: 8340},
		}},
	} {
		t.Run(tc.dim.String(), func(t *testing.T) {
			got := e.all(t, ctx, query(tc.dim))
			assert.Equal(t, tc.want, got)
			assert.Equal(t, int64(orgATotal), totals(got), "every grouping accounts for all of the org's spend")
		})
	}
}

// WORKFLOW with other dimensions sums across control-plane's run rows, and
// a page of the re-keyed rows continues where the last stopped.
func TestGetUsage_WorkflowByDayPagesAcrossRuns(t *testing.T) {
	e := newEnv(t)
	q := query(engineusage.GroupByWorkflow, engineusage.GroupByDay)
	q.PageSize = 2
	page, err := e.svc.GetUsage(e.asPerson("ada"), q)
	require.NoError(t, err)
	assert.Equal(t, []engineusage.Row{
		{Workflow: "", Day: "2026-11-04", LLMCostUSDNanos: 7, LLMCalls: 1, InputTokens: 1, OutputTokens: 1, NodeExecutions: 2, NodeExecutionCostUSDNanos: 4000, TotalCostUSDNanos: 4007},
		{Workflow: "summarize", Day: "2026-11-03", LLMCostUSDNanos: 100, LLMCalls: 1, InputTokens: 400, OutputTokens: 20, TotalCostUSDNanos: 100},
	}, page.Rows)
	require.NotEmpty(t, page.NextPageToken)

	rows := e.all(t, e.asPerson("ada"), q)
	require.Len(t, rows, 4)
	assert.Equal(t, engineusage.Row{Workflow: "triage", Day: "2026-11-03", LLMCostUSDNanos: 40, LLMCalls: 1, InputTokens: 200, OutputTokens: 10,
		NodeExecutions: 1, NodeExecutionCostUSDNanos: 2000, TotalCostUSDNanos: 2040}, rows[3])
	assert.Equal(t, int64(orgATotal), totals(rows))
}

// WORKFLOW beside RUN names each run and pages through control-plane: the
// run id is the caller's own ledger's, so it is shown, but another org's
// workflow name never is.
func TestGetUsage_WorkflowAndRun(t *testing.T) {
	e := newEnv(t)
	q := query(engineusage.GroupByRun, engineusage.GroupByWorkflow)
	q.PageSize = 2
	rows := e.all(t, e.asPerson("ada"), q)
	names := map[string]string{}
	for _, r := range rows {
		names[r.RunID] = r.Workflow
	}
	assert.Equal(t, map[string]string{"run-a1": "triage", "run-a2": "triage", "run-a3": "summarize", "run-b1": "", "run-gone": ""}, names)
	assert.Equal(t, int64(orgATotal), totals(rows))
}

// Org isolation: whoever asks, the org read is the caller's, never another,
// and the workflow lookup is scoped to it too. Another org's workflow name
// never appears.
func TestGetUsage_OrgIsolation(t *testing.T) {
	e := newEnv(t)
	rows := e.all(t, e.asPerson("ada"), query(engineusage.GroupByWorkflow))
	for _, r := range rows {
		assert.NotEqual(t, "org-b-secret-workflow", r.Workflow)
		assert.Empty(t, r.RunID, "a WORKFLOW grouping shows no run")
	}
	assert.NotEmpty(t, e.cp.orgsAsked())
	for _, o := range e.cp.orgsAsked() {
		assert.Equal(t, "org-a", o)
	}
	for _, o := range e.runs.asked {
		assert.Equal(t, "org-a", o)
	}

	// gus reads org-b: org-b's figures, org-b's workflow names.
	e.cp.asked, e.runs.asked = nil, nil
	page, err := e.svc.GetUsage(e.asPerson("gus"), query(engineusage.GroupByWorkflow))
	require.NoError(t, err)
	assert.Equal(t, []engineusage.Row{{Workflow: "org-b-secret-workflow", LLMCostUSDNanos: 999, LLMCalls: 9, InputTokens: 9, OutputTokens: 9, TotalCostUSDNanos: 999}}, page.Rows)
	assert.Equal(t, "org-b", page.OrgID)
	assert.Equal(t, []string{"org-b"}, e.cp.orgsAsked())

	// A machine token bound to org-a reads org-a, whatever else its user
	// belongs to.
	e.dir.grants["org-b"]["ada"] = []string{string(fat.ScopeBillingRead)}
	e.cp.asked = nil
	page, err = e.svc.GetUsage(e.asMachine(t, "ada", "org-a", fat.ScopeReliantAPI, fat.ScopeBillingRead), query(engineusage.GroupByDay))
	require.NoError(t, err)
	assert.Equal(t, "org-a", page.OrgID)
	assert.Equal(t, []string{"org-a"}, e.cp.orgsAsked())
	assert.Equal(t, int64(orgATotal), totals(page.Rows))
}

// The read needs billing:read in the caller's org; an outage fails closed;
// a machine token needs billing:read itself; other software is refused.
// Nothing is read from control-plane on any refusal.
func TestGetUsage_Authorization(t *testing.T) {
	e := newEnv(t)
	q := query(engineusage.GroupByDay)

	_, err := e.svc.GetUsage(e.asPerson("bob"), q)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(svcerr.Wrap(err)))
	assert.Equal(t, engineusage.ReasonMissingScope, reason(err))

	_, err = e.svc.GetUsage(e.asPerson("nobody"), q)
	assert.Equal(t, engineusage.ReasonNoOrg, reason(err), "a person of no org")

	_, err = e.svc.GetUsage(e.asMachine(t, "ada", "org-a", fat.ScopeReliantAPI), q)
	assert.Equal(t, fat.ReasonScopeMissing, reason(err))

	_, err = e.svc.GetUsage(e.asMachine(t, "ada", "", fat.ScopeBillingRead), q)
	assert.Equal(t, engineusage.ReasonNoOrg, reason(err), "a machine token bound to no org")

	_, err = e.svc.GetUsage(e.asMachine(t, "carl", "org-a", fat.ScopeBillingRead), q)
	assert.Equal(t, orgs.ReasonNotOrgMember, reason(err), "a token whose user is not a member")

	oauth := authz.WithMembership(auth.WithCredential(auth.WithUser(context.Background(), "ada", "authenticated", ""), auth.CredentialOAuthClient), orgs.New(e.dir))
	_, err = e.svc.GetUsage(oauth, q)
	assert.Equal(t, auth.ReasonPersonRequired, reason(err))

	_, err = e.svc.GetUsage(context.Background(), q)
	assert.Equal(t, connect.CodeUnauthenticated, svcerr.Code(svcerr.Wrap(err)))

	e.dir.err = errors.New("control plane down")
	_, err = e.svc.GetUsage(e.asPerson("ada"), q)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(svcerr.Wrap(err)), "an outage fails closed")

	assert.Empty(t, e.cp.asked, "no refusal read anything")
}

// A bad query is InvalidArgument before control-plane is asked.
func TestGetUsage_RejectsBadQueries(t *testing.T) {
	e := newEnv(t)
	ctx := e.asPerson("ada")
	for name, q := range map[string]engineusage.Query{
		"no dimension":    query(),
		"four dimensions": query(engineusage.GroupByDay, engineusage.GroupByRun, engineusage.GroupByModel, engineusage.GroupByEndUser),
		"a repeat":        query(engineusage.GroupByDay, engineusage.GroupByDay),
		"unknown":         query(engineusage.GroupBy(99)),
		"backwards":       {GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: end, End: start},
		"no start":        {GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, End: end},
		"over 400 days":   {GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: end.AddDate(-2, 0, 0), End: end},
		"negative page":   {GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: start, End: end, PageSize: -1},
		"garbage token":   {GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: start, End: end, PageToken: "%%%"},
		"offset token":    {GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: start, End: end, PageToken: "eyJvIjoyfQ"},
		"cp token for wf": {GroupBy: []engineusage.GroupBy{engineusage.GroupByWorkflow}, Start: start, End: end, PageToken: "eyJjIjoiMiJ9"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.svc.GetUsage(ctx, q)
			assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(svcerr.Wrap(err)), "%v", err)
		})
	}
	assert.Empty(t, e.cp.asked)
}

// control-plane's failures: none there is Unimplemented, an outage is
// Unavailable with the cause kept server-side, a deployment with no
// control plane is Unimplemented.
func TestGetUsage_ControlPlaneFailures(t *testing.T) {
	e := newEnv(t)
	ctx := e.asPerson("ada")
	e.cp.err = controlplane.ErrEngineUsageUnsupported
	_, err := e.svc.GetUsage(ctx, query(engineusage.GroupByDay))
	assert.Equal(t, connect.CodeUnimplemented, svcerr.Code(svcerr.Wrap(err)))

	e.cp.err = errors.New("dial tcp 10.0.0.1: connection refused")
	_, err = e.svc.GetUsage(ctx, query(engineusage.GroupByDay))
	wrapped := svcerr.Wrap(err)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(wrapped))
	assert.NotContains(t, wrapped.Error(), "10.0.0.1")

	none, err := engineusage.New(engineusage.Deps{Runs: e.runs, Orgs: orgs.New(e.dir)})
	require.NoError(t, err)
	_, err = none.GetUsage(ctx, query(engineusage.GroupByDay))
	assert.Equal(t, connect.CodeUnimplemented, svcerr.Code(svcerr.Wrap(err)))

	_, err = engineusage.New(engineusage.Deps{Usage: e.cp})
	require.Error(t, err, "Runs and Orgs are required")
}

func TestExportUsage_CSV(t *testing.T) {
	e := newEnv(t)
	var buf bytes.Buffer
	err := e.svc.ExportUsage(e.asPerson("ada"), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByEndUser, engineusage.GroupByDay}, Start: start, End: end, Format: engineusage.FormatCSV,
	}, &buf)
	require.NoError(t, err)
	recs, err := csv.NewReader(&buf).ReadAll()
	require.NoError(t, err)
	assert.Equal(t, [][]string{
		{"end_user_id", "day", "llm_cost_usd_nanos", "llm_calls", "input_tokens", "output_tokens", "node_executions", "node_execution_cost_usd_nanos", "total_cost_usd_nanos"},
		{"", "2026-11-03", "100", "1", "400", "20", "0", "0", "100"},
		{"eu-1", "2026-11-02", "300", "2", "1000", "50", "3", "6000", "6300"},
		{"eu-1", "2026-11-04", "7", "1", "1", "1", "0", "0", "7"},
		{"eu-2", "2026-11-03", "40", "1", "200", "10", "1", "2000", "2040"},
		{"eu-2", "2026-11-04", "0", "0", "0", "0", "2", "4000", "4000"},
	}, recs)
}

// A WORKFLOW export re-keys every run; an end user id a spreadsheet would
// run as a formula is neutralized.
func TestExportUsage_CSVWorkflowAndFormulaCells(t *testing.T) {
	e := newEnv(t)
	e.cp.charges = append(e.cp.charges, charge{org: "org-a", run: "run-a1", endUser: "=HYPERLINK(\"x\")", day: "2026-11-05", nodes: 1, nodeCost: 1})
	var buf bytes.Buffer
	require.NoError(t, e.svc.ExportUsage(e.asPerson("ada"), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByWorkflow}, Start: start, End: end, Format: engineusage.FormatCSV,
	}, &buf))
	recs, err := csv.NewReader(bytes.NewReader(buf.Bytes())).ReadAll()
	require.NoError(t, err)
	require.Len(t, recs, 4)
	assert.Equal(t, []string{"triage", "340", "3", "1200", "60", "5", "8001", "8341"}, recs[3])

	buf.Reset()
	require.NoError(t, e.svc.ExportUsage(e.asPerson("ada"), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByEndUser}, Start: start, End: end, Format: engineusage.FormatCSV,
	}, &buf))
	recs, err = csv.NewReader(bytes.NewReader(buf.Bytes())).ReadAll()
	require.NoError(t, err)
	require.Len(t, recs, 5) // header, "", the formula, eu-1, eu-2
	assert.Equal(t, "'=HYPERLINK(\"x\")", recs[2][0])
}

func TestExportUsage_JSON(t *testing.T) {
	e := newEnv(t)
	var buf bytes.Buffer
	require.NoError(t, e.svc.ExportUsage(e.asPerson("ada"), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByModel}, Start: start, End: end, Format: engineusage.FormatJSON,
	}, &buf))
	var doc struct {
		OrgID     string           `json:"org_id"`
		StartTime string           `json:"start_time"`
		EndTime   string           `json:"end_time"`
		GroupBy   []string         `json:"group_by"`
		Rows      []map[string]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc), buf.String())
	assert.Equal(t, "org-a", doc.OrgID)
	assert.Equal(t, "2026-11-01T00:00:00Z", doc.StartTime)
	assert.Equal(t, "2026-12-01T00:00:00Z", doc.EndTime)
	assert.Equal(t, []string{"model"}, doc.GroupBy)
	require.Len(t, doc.Rows, 3)
	assert.Equal(t, map[string]any{
		"model": "sonnet", "llm_cost_usd_nanos": float64(407), "llm_calls": float64(4), "input_tokens": float64(1401),
		"output_tokens": float64(71), "node_executions": float64(0), "node_execution_cost_usd_nanos": float64(0),
		"total_cost_usd_nanos": float64(407),
	}, doc.Rows[2])

	// An org with no spend is an empty rows array, still one document.
	buf.Reset()
	e.cp.charges = nil
	require.NoError(t, e.svc.ExportUsage(e.asPerson("ada"), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: start, End: end, Format: engineusage.FormatJSON,
	}, &buf))
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	assert.Empty(t, doc.Rows)
}

// An export pages through control-plane: many groups, all written.
func TestExportUsage_PagesThroughControlPlane(t *testing.T) {
	e := newEnv(t)
	e.cp.charges = nil
	const n = controlplane.MaxEngineUsagePageSize + 5
	for i := 0; i < n; i++ {
		e.cp.charges = append(e.cp.charges, charge{org: "org-a", run: fmt.Sprintf("run-%05d", i), nodes: 1, nodeCost: 1})
	}
	var buf bytes.Buffer
	require.NoError(t, e.svc.ExportUsage(e.asPerson("ada"), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByRun}, Start: start, End: end, Format: engineusage.FormatCSV,
	}, &buf))
	recs, err := csv.NewReader(&buf).ReadAll()
	require.NoError(t, err)
	assert.Len(t, recs, n+1)
	assert.Len(t, e.cp.asked, 2)
}

// An export is refused before anything is written.
func TestExportUsage_RefusedWritesNothing(t *testing.T) {
	e := newEnv(t)
	var buf bytes.Buffer
	err := e.svc.ExportUsage(e.asPerson("bob"), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: start, End: end, Format: engineusage.FormatCSV,
	}, &buf)
	assert.Equal(t, engineusage.ReasonMissingScope, reason(err))
	assert.Zero(t, buf.Len())

	err = e.svc.ExportUsage(e.asPerson("ada"), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: start, End: end,
	}, &buf)
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(svcerr.Wrap(err)), "no format")
	assert.Zero(t, buf.Len())
}

// asServiceAccount is an Engine app's key, bound as the interceptor binds it:
// a service-account user with no org grants, whose key is bound to orgID.
func (e *env) asServiceAccount(t *testing.T, userID, orgID string, granted ...fat.Scope) context.Context {
	t.Helper()
	raw := make([]string, len(granted))
	for i, s := range granted {
		raw[i] = string(s)
	}
	set, err := fat.NewSet(raw)
	require.NoError(t, err)
	v := auth.VerifiedAccessToken(
		&auth.JWTClaims{Sub: userID, Role: "authenticated", Credential: auth.CredentialAccessToken, ServiceAccount: true},
		&fat.Principal{ActingUserID: userID, OrgID: orgID, Scopes: set}, authn.ChannelAuthorization)
	ctx := v.Bind(authz.WithMembership(context.Background(), orgs.New(e.dir)))
	require.True(t, auth.IsServiceAccount(ctx))
	return ctx
}

// An app's key reads its own org's usage on billing:read alone (it has no
// org grant), never another org's, and is refused without the scope or an
// org. Nothing is read from control-plane on a refusal.
func TestGetUsage_ServiceAccountKey(t *testing.T) {
	e := newEnv(t)
	q := query(engineusage.GroupByWorkflow)

	_, err := e.svc.GetUsage(e.asServiceAccount(t, "svc-a", "org-a", fat.ScopeRunsRead, fat.ScopeRunsStart), q)
	assert.Equal(t, fat.ReasonScopeMissing, reason(err), "a key without billing:read")
	_, err = e.svc.GetUsage(e.asServiceAccount(t, "svc-a", "", fat.ScopeBillingRead), q)
	assert.Equal(t, engineusage.ReasonNoOrg, reason(err), "a key bound to no org")
	assert.Empty(t, e.cp.asked, "no refusal read anything")

	page, err := e.svc.GetUsage(e.asServiceAccount(t, "svc-a", "org-a", fat.ScopeRunsStart, fat.ScopeBillingRead), q)
	require.NoError(t, err)
	assert.Equal(t, "org-a", page.OrgID)
	assert.Equal(t, int64(orgATotal), totals(page.Rows))
	for _, r := range page.Rows {
		assert.NotEqual(t, "org-b-secret-workflow", r.Workflow)
	}
	assert.Equal(t, []string{"org-a"}, e.cp.orgsAsked())
	for _, o := range e.runs.asked {
		assert.Equal(t, "org-a", o)
	}

	// org-b's app reads org-b and only org-b.
	e.cp.asked, e.runs.asked = nil, nil
	page, err = e.svc.GetUsage(e.asServiceAccount(t, "svc-b", "org-b", fat.ScopeBillingRead), q)
	require.NoError(t, err)
	assert.Equal(t, "org-b", page.OrgID)
	assert.Equal(t, []string{"org-b"}, e.cp.orgsAsked())
	assert.Equal(t, int64(999), totals(page.Rows))

	// The export reads the same org.
	var buf bytes.Buffer
	require.NoError(t, e.svc.ExportUsage(e.asServiceAccount(t, "svc-a", "org-a", fat.ScopeBillingRead), engineusage.ExportQuery{
		GroupBy: []engineusage.GroupBy{engineusage.GroupByDay}, Start: start, End: end, Format: engineusage.FormatJSON,
	}, &buf))
	assert.Contains(t, buf.String(), `"org_id":"org-a"`)
}
