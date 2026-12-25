package engineusage

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// Format is an export's file format.
type Format int

const (
	// FormatCSV is a header row (the requested dimensions, then the
	// figures) and one row per group.
	FormatCSV Format = iota + 1
	// FormatJSON is one JSON document: the query and a rows array, each row
	// an object of the requested dimensions and the figures.
	FormatJSON
)

// ExportQuery is a whole usage read written as a file: Query's bounds
// without paging.
type ExportQuery struct {
	GroupBy    []GroupBy
	Start, End time.Time
	Format     Format
}

// metricColumns are an export's figure columns, after the dimensions.
var metricColumns = []string{
	"llm_cost_usd_nanos", "llm_calls", "input_tokens", "output_tokens",
	"node_executions", "node_execution_cost_usd_nanos", "total_cost_usd_nanos",
}

func (r Row) metrics() []int64 {
	return []int64{
		r.LLMCostUSDNanos, r.LLMCalls, r.InputTokens, r.OutputTokens,
		r.NodeExecutions, r.NodeExecutionCostUSDNanos, r.TotalCostUSDNanos,
	}
}

// ExportUsage writes every row of the caller's org's Engine usage over the
// query's range to w, as CSV or JSON, page by page: a read that pages
// through control-plane never holds more than one page. The caller is
// authorized and the query validated before anything is written, so an
// error with nothing written is the refusal (errors as GetUsage); an error
// after the first write means w holds a partial file.
func (s *service) ExportUsage(ctx context.Context, q ExportQuery, w io.Writer) error {
	orgID, err := Authorize(ctx, s.deps.Orgs)
	if err != nil {
		return err
	}
	p, err := newPlan(q.GroupBy, q.Start, q.End)
	if err != nil {
		return err
	}
	var enc rowEncoder
	switch q.Format {
	case FormatCSV:
		enc = newCSVEncoder(w, p.dims)
	case FormatJSON:
		enc = newJSONEncoder(w, orgID, p)
	default:
		return svcerr.InvalidArgument("format must be CSV or JSON")
	}
	if p.rekey {
		rows, err := s.readRekeyed(ctx, orgID, p)
		if err != nil {
			return err
		}
		if err := enc.rows(rows); err != nil {
			return err
		}
		return enc.close()
	}
	if err := s.eachPage(ctx, orgID, p, enc.rows); err != nil {
		return err
	}
	return enc.close()
}

type rowEncoder interface {
	rows([]Row) error
	close() error
}

type csvEncoder struct {
	w      *csv.Writer
	dims   []GroupBy
	header bool
}

func newCSVEncoder(w io.Writer, dims []GroupBy) *csvEncoder {
	return &csvEncoder{w: csv.NewWriter(w), dims: dims}
}

func (e *csvEncoder) writeHeader() error {
	if e.header {
		return nil
	}
	e.header = true
	head := make([]string, 0, len(e.dims)+len(metricColumns))
	for _, d := range e.dims {
		head = append(head, d.String())
	}
	return e.w.Write(append(head, metricColumns...))
}

func (e *csvEncoder) rows(rows []Row) error {
	if err := e.writeHeader(); err != nil {
		return err
	}
	rec := make([]string, 0, len(e.dims)+len(metricColumns))
	for _, r := range rows {
		rec = rec[:0]
		for _, d := range e.dims {
			rec = append(rec, csvCell(r.dim(d)))
		}
		for _, m := range r.metrics() {
			rec = append(rec, strconv.FormatInt(m, 10))
		}
		if err := e.w.Write(rec); err != nil {
			return err
		}
	}
	e.w.Flush()
	return e.w.Error()
}

func (e *csvEncoder) close() error {
	if err := e.writeHeader(); err != nil {
		return err
	}
	e.w.Flush()
	return e.w.Error()
}

// csvCell neutralizes a value a spreadsheet would run as a formula: end user
// ids and workflow names are the customer's own strings.
func csvCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

type jsonEncoder struct {
	w     *bufio.Writer
	orgID string
	p     plan
	open  bool
	n     int
}

func newJSONEncoder(w io.Writer, orgID string, p plan) *jsonEncoder {
	return &jsonEncoder{w: bufio.NewWriter(w), orgID: orgID, p: p}
}

func (e *jsonEncoder) writeHead() error {
	if e.open {
		return nil
	}
	e.open = true
	groupBy := make([]string, len(e.p.dims))
	for i, d := range e.p.dims {
		groupBy[i] = d.String()
	}
	head, err := json.Marshal(map[string]any{
		"org_id":     e.orgID,
		"start_time": e.p.start.UTC().Format(time.RFC3339Nano),
		"end_time":   e.p.end.UTC().Format(time.RFC3339Nano),
		"group_by":   groupBy,
	})
	if err != nil {
		return err
	}
	// The query's fields, then the rows array: {"end_time":...,"rows":[...]}.
	if _, err := e.w.Write(head[:len(head)-1]); err != nil {
		return err
	}
	_, err = e.w.WriteString(`,"rows":[`)
	return err
}

func (e *jsonEncoder) rows(rows []Row) error {
	if err := e.writeHead(); err != nil {
		return err
	}
	for _, r := range rows {
		obj := make(map[string]any, len(e.p.dims)+len(metricColumns))
		for _, d := range e.p.dims {
			obj[d.String()] = r.dim(d)
		}
		for i, m := range r.metrics() {
			obj[metricColumns[i]] = m
		}
		b, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		if e.n > 0 {
			if err := e.w.WriteByte(','); err != nil {
				return err
			}
		}
		e.n++
		if _, err := e.w.Write(b); err != nil {
			return err
		}
	}
	return e.w.Flush()
}

func (e *jsonEncoder) close() error {
	if err := e.writeHead(); err != nil {
		return err
	}
	if _, err := e.w.WriteString("]}\n"); err != nil {
		return err
	}
	return e.w.Flush()
}
