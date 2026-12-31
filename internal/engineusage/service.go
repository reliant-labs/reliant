// Package engineusage is the read behind Reliant Engine's usage API
// (engine.v1 EngineUsageService: GetUsage and ExportUsage;
// dev-docs/design/reliant-engine.md §6.4): an organization's run-attributed
// spend, its LLM calls and node executions, grouped by end user, workflow,
// run, model, day or Engine app, so a customer can bill their own users.
//
// The figures are control-plane's: it charges each LLM call and node
// execution to the org's wallet and stamps the charge with the run
// (EngineMeteringInternalService.GetEngineUsage reads them back). Reliant
// adds the one dimension control-plane cannot see, WORKFLOW: it asks for RUN
// grouping and names each run by its workflows row, read only within the
// caller's org.
//
// The org read is ALWAYS the caller's (Authorize): a request never names it.
// A handler wraps a method and maps its errors with svcerr.Wrap:
//
//	page, err := s.deps.Usage.GetUsage(ctx, engineusage.Query{GroupBy: ..., Start: ..., End: ...})
//	if err != nil {
//		return nil, svcerr.Wrap(err)
//	}
package engineusage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplane"
)

// Query bounds.
const (
	// MaxWindow is the longest End - Start one read may cover.
	MaxWindow = 400 * 24 * time.Hour
	// DefaultPageSize is the page of a query that names none; MaxPageSize
	// the largest one may ask for.
	DefaultPageSize = 1000
	MaxPageSize     = controlplane.MaxEngineUsagePageSize
	// MaxGroupBy is the most dimensions one query may group by.
	MaxGroupBy = 3
	// MaxWorkflowRuns bounds the run rows a WORKFLOW grouping (without RUN)
	// reads to re-key by workflow: such a read must see every run of the
	// window before it can answer one page.
	MaxWorkflowRuns = 200_000
)

// GroupBy is one dimension usage rows are keyed by.
type GroupBy int

const (
	GroupByEndUser GroupBy = iota + 1
	GroupByWorkflow
	GroupByRun
	GroupByModel
	GroupByDay
	GroupByEngineApp
)

// String is the dimension's column name in an export.
func (g GroupBy) String() string {
	switch g {
	case GroupByEndUser:
		return "end_user_id"
	case GroupByWorkflow:
		return "workflow"
	case GroupByRun:
		return "run_id"
	case GroupByModel:
		return "model"
	case GroupByDay:
		return "day"
	case GroupByEngineApp:
		return "engine_app_id"
	default:
		return fmt.Sprintf("group_by(%d)", int(g))
	}
}

// Query is one page of a usage read. Start is inclusive, End exclusive, at
// most MaxWindow apart. GroupBy is 1..MaxGroupBy distinct dimensions; rows
// are keyed by them in that order. PageSize 0 is DefaultPageSize; PageToken
// is the NextPageToken of the previous page of the same query.
type Query struct {
	GroupBy    []GroupBy
	Start, End time.Time
	PageSize   int
	PageToken  string
}

// Row is the usage of one group. Only the requested dimensions are set; the
// others are "". An empty requested dimension is spend with no value for it:
// END_USER "" is run spend with no end user, WORKFLOW "" is spend of runs
// this org has no workflow row for (deleted runs), MODEL "" is node
// executions. Costs are USD nanos (1e-9 USD).
type Row struct {
	EndUserID, Workflow, RunID, Model, Day, EngineAppID string

	LLMCostUSDNanos, LLMCalls, InputTokens, OutputTokens         int64
	NodeExecutions, NodeExecutionCostUSDNanos, TotalCostUSDNanos int64
}

// Page is one page of rows, ordered by the grouping keys, for OrgID: the
// org the caller was resolved to. NextPageToken is "" on the last page.
type Page struct {
	OrgID         string
	Rows          []Row
	NextPageToken string
}

// Deps holds dependencies for the engineusage package.
//
// Runs and Orgs are required, but New refuses a nil one with an error, so a
// construction that leaves one out fails there: hence forge:optional-dep,
// which lets the generated test factory build the package with none. Usage
// nil is a deployment with no control plane (or no internal-service
// identity): every read is Unimplemented.
type Deps struct {
	// forge:optional-dep
	Logger *slog.Logger
	// forge:optional-dep
	Config *config.Config
	// forge:optional-dep
	Usage UsageReader
	// forge:optional-dep
	Runs RunNames
	// forge:optional-dep
	Orgs CallerOrgs
}

//forge:contract
type service struct {
	deps Deps
}

// New creates the Engine usage read over deps.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Runs == nil || deps.Orgs == nil {
		return nil, errors.New("engineusage: Deps.Runs and Deps.Orgs are required")
	}
	return &service{deps: deps}, nil
}

// GetUsage reads one page of the caller's org's Engine usage (Authorize
// decides the org and admits the caller). Errors are svcerr values:
// InvalidArgument for a bad query or page token, Unimplemented where there
// is no control plane, ResourceExhausted for a WORKFLOW grouping over more
// than MaxWorkflowRuns runs, Unavailable when control-plane cannot answer.
func (s *service) GetUsage(ctx context.Context, q Query) (Page, error) {
	orgID, err := Authorize(ctx, s.deps.Orgs)
	if err != nil {
		return Page{}, err
	}
	p, err := newPlan(q.GroupBy, q.Start, q.End)
	if err != nil {
		return Page{}, err
	}
	size, err := pageSize(q.PageSize)
	if err != nil {
		return Page{}, err
	}
	tok, err := decodeToken(q.PageToken)
	if err != nil {
		return Page{}, err
	}
	if !p.rekey {
		if tok.Offset != 0 {
			return Page{}, errBadToken
		}
		rows, next, err := s.readPage(ctx, orgID, p, size, tok.CP)
		if err != nil {
			return Page{}, err
		}
		page := Page{OrgID: orgID, Rows: rows}
		if next != "" {
			page.NextPageToken = encodeToken(pageToken{CP: next})
		}
		return page, nil
	}
	if tok.CP != "" || tok.Offset < 0 {
		return Page{}, errBadToken
	}
	all, err := s.readRekeyed(ctx, orgID, p)
	if err != nil {
		return Page{}, err
	}
	page := Page{OrgID: orgID}
	if tok.Offset >= len(all) {
		return page, nil
	}
	end := min(tok.Offset+size, len(all))
	page.Rows = all[tok.Offset:end]
	if end < len(all) {
		page.NextPageToken = encodeToken(pageToken{Offset: end})
	}
	return page, nil
}

// plan is how a query is asked of control-plane.
type plan struct {
	dims       []GroupBy
	start, end time.Time
	cp         []controlplane.EngineUsageGroupBy
	// workflow: WORKFLOW is requested, so each row's run is named.
	workflow bool
	// rekey: WORKFLOW without RUN. control-plane groups by run, so rows of
	// one workflow arrive on many pages and must be summed across all of
	// them; the run id itself is never shown.
	rekey bool
}

var cpDims = map[GroupBy]controlplane.EngineUsageGroupBy{
	GroupByEndUser:   controlplane.EngineUsageByEndUser,
	GroupByWorkflow:  controlplane.EngineUsageByRun,
	GroupByRun:       controlplane.EngineUsageByRun,
	GroupByModel:     controlplane.EngineUsageByModel,
	GroupByDay:       controlplane.EngineUsageByDay,
	GroupByEngineApp: controlplane.EngineUsageByEngineApp,
}

func newPlan(dims []GroupBy, start, end time.Time) (plan, error) {
	if len(dims) == 0 || len(dims) > MaxGroupBy {
		return plan{}, svcerr.InvalidArgument(fmt.Sprintf("group by 1 to %d dimensions", MaxGroupBy))
	}
	if start.IsZero() || end.IsZero() {
		return plan{}, svcerr.InvalidArgument("start_time and end_time are required")
	}
	if !start.Before(end) {
		return plan{}, svcerr.InvalidArgument("start_time must be before end_time")
	}
	if end.Sub(start) > MaxWindow {
		return plan{}, svcerr.InvalidArgument(fmt.Sprintf("the time range may span at most %d days", int(MaxWindow/(24*time.Hour))))
	}
	p := plan{dims: dims, start: start, end: end}
	seen := map[GroupBy]bool{}
	run := false
	for _, d := range dims {
		cp, ok := cpDims[d]
		if !ok {
			return plan{}, svcerr.InvalidArgument("unknown group_by dimension")
		}
		if seen[d] {
			return plan{}, svcerr.InvalidArgument("group_by names " + d.String() + " twice")
		}
		seen[d] = true
		switch d {
		case GroupByWorkflow:
			p.workflow = true
		case GroupByRun:
			run = true
		}
		if cp == controlplane.EngineUsageByRun && containsCP(p.cp, cp) {
			continue // WORKFLOW and RUN are both asked as RUN
		}
		p.cp = append(p.cp, cp)
	}
	p.rekey = p.workflow && !run
	return p, nil
}

func containsCP(dims []controlplane.EngineUsageGroupBy, d controlplane.EngineUsageGroupBy) bool {
	for _, x := range dims {
		if x == d {
			return true
		}
	}
	return false
}

func pageSize(n int) (int, error) {
	switch {
	case n < 0:
		return 0, svcerr.InvalidArgument("page_size must not be negative")
	case n == 0:
		return DefaultPageSize, nil
	default:
		return min(n, MaxPageSize), nil
	}
}

// readPage is one control-plane page as rows of p: dimensions p did not
// request cleared, runs named when WORKFLOW is requested.
func (s *service) readPage(ctx context.Context, orgID string, p plan, size int, token string) ([]Row, string, error) {
	if s.deps.Usage == nil {
		return nil, "", errUnsupported
	}
	got, err := s.deps.Usage.GetEngineUsage(ctx, controlplane.EngineUsageQuery{
		OrgID: orgID, Start: p.start, End: p.end, GroupBy: p.cp, PageSize: size, PageToken: token,
	})
	if err != nil {
		return nil, "", controlPlaneError(err)
	}
	var names map[string]string
	if p.workflow {
		if s.deps.Runs == nil {
			return nil, "", svcerr.Internal("engineusage: no run lookup to group by workflow")
		}
		ids := make([]string, 0, len(got.Rows))
		for _, r := range got.Rows {
			if r.RunID != "" {
				ids = append(ids, r.RunID)
			}
		}
		if len(ids) > 0 {
			if names, err = s.deps.Runs.RootWorkflowNamesInOrg(ctx, orgID, ids); err != nil {
				return nil, "", svcerr.WithCause(svcerr.Unavailable("could not read the runs' workflows; try again"), err)
			}
		}
	}
	rows := make([]Row, len(got.Rows))
	for i, r := range got.Rows {
		rows[i] = p.row(r, names)
	}
	return rows, got.NextPageToken, nil
}

// row is a control-plane row keyed by p's dimensions only. A run that is not
// a root run of the caller's org (names has no entry) has workflow "": its
// spend is the org's own, but nothing of the run is told.
func (p plan) row(r controlplane.EngineUsageRow, names map[string]string) Row {
	out := Row{
		LLMCostUSDNanos: r.LLMCostUSDNanos, LLMCalls: r.LLMCalls, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens,
		NodeExecutions: r.NodeExecutions, NodeExecutionCostUSDNanos: r.NodeExecutionCostUSDNanos, TotalCostUSDNanos: r.TotalCostUSDNanos,
	}
	for _, d := range p.dims {
		switch d {
		case GroupByEndUser:
			out.EndUserID = r.EndUserID
		case GroupByWorkflow:
			out.Workflow = names[r.RunID]
		case GroupByRun:
			out.RunID = r.RunID
		case GroupByModel:
			out.Model = r.Model
		case GroupByDay:
			out.Day = r.Day
		case GroupByEngineApp:
			out.EngineAppID = r.EngineAppID
		}
	}
	return out
}

// readRekeyed reads every control-plane page of p and sums the rows by p's
// dimensions, ordered by them.
func (s *service) readRekeyed(ctx context.Context, orgID string, p plan) ([]Row, error) {
	sums := map[Row]*Row{}
	read := 0
	err := s.eachPage(ctx, orgID, p, func(rows []Row) error {
		read += len(rows)
		if read > MaxWorkflowRuns {
			return svcerr.ResourceExhausted(fmt.Sprintf(
				"more than %d runs in the time range to group by workflow; narrow the time range", MaxWorkflowRuns))
		}
		for _, r := range rows {
			k := keyOf(r)
			acc, ok := sums[k]
			if !ok {
				acc = &k
				sums[k] = acc
			}
			acc.add(r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]Row, 0, len(sums))
	for _, r := range sums {
		out = append(out, *r)
	}
	sortRows(out, p.dims)
	return out, nil
}

// eachPage hands every control-plane page of p to fn, in order.
func (s *service) eachPage(ctx context.Context, orgID string, p plan, fn func([]Row) error) error {
	token := ""
	seen := map[string]bool{}
	for {
		rows, next, err := s.readPage(ctx, orgID, p, MaxPageSize, token)
		if err != nil {
			return err
		}
		if err := fn(rows); err != nil {
			return err
		}
		if next == "" {
			return nil
		}
		if seen[next] {
			return svcerr.Internal("control plane repeated a usage page token")
		}
		seen[next] = true
		token = next
	}
}

// keyOf is r's dimensions with its figures zeroed: the map key of its group.
func keyOf(r Row) Row {
	return Row{EndUserID: r.EndUserID, Workflow: r.Workflow, RunID: r.RunID, Model: r.Model, Day: r.Day, EngineAppID: r.EngineAppID}
}

func (r *Row) add(o Row) {
	r.LLMCostUSDNanos += o.LLMCostUSDNanos
	r.LLMCalls += o.LLMCalls
	r.InputTokens += o.InputTokens
	r.OutputTokens += o.OutputTokens
	r.NodeExecutions += o.NodeExecutions
	r.NodeExecutionCostUSDNanos += o.NodeExecutionCostUSDNanos
	r.TotalCostUSDNanos += o.TotalCostUSDNanos
}

// dim is r's value of one dimension.
func (r Row) dim(d GroupBy) string {
	switch d {
	case GroupByEndUser:
		return r.EndUserID
	case GroupByWorkflow:
		return r.Workflow
	case GroupByRun:
		return r.RunID
	case GroupByModel:
		return r.Model
	case GroupByDay:
		return r.Day
	case GroupByEngineApp:
		return r.EngineAppID
	default:
		return ""
	}
}

func sortRows(rows []Row, dims []GroupBy) {
	sort.SliceStable(rows, func(i, j int) bool {
		for _, d := range dims {
			if a, b := rows[i].dim(d), rows[j].dim(d); a != b {
				return a < b
			}
		}
		return false
	})
}

// pageToken is a GetUsage page token: control-plane's own token for a read
// that pages through control-plane, or an offset into the re-keyed rows of a
// WORKFLOW grouping.
type pageToken struct {
	CP     string `json:"c,omitempty"`
	Offset int    `json:"o,omitempty"`
}

var errBadToken = svcerr.InvalidArgument("page_token is not a token of this query")

func encodeToken(t pageToken) string {
	b, _ := json.Marshal(t)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeToken(s string) (pageToken, error) {
	var t pageToken
	if s == "" {
		return t, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &t) != nil {
		return pageToken{}, errBadToken
	}
	return t, nil
}

var errUnsupported = svcerr.Unimplemented("Engine usage is not available on this deployment")

// controlPlaneError maps a GetEngineUsage failure: no such service is
// Unimplemented, a refusal keeps its kind, anything else is Unavailable with
// the cause kept server-side.
func controlPlaneError(err error) error {
	if errors.Is(err, controlplane.ErrEngineUsageUnsupported) {
		return errUnsupported
	}
	var refused *controlplane.ProjectOrgMoveError
	if errors.As(err, &refused) {
		switch refused.Code {
		case "invalid_argument":
			return svcerr.WithCause(svcerr.InvalidArgument("the usage query was refused: "+refused.Message), err)
		case "resource_exhausted":
			return svcerr.WithCause(svcerr.ResourceExhausted("Engine usage reads are rate limited; try again shortly"), err)
		}
	}
	return svcerr.WithCause(svcerr.Unavailable("could not read Engine usage; try again"), err)
}
