package cli

// `forge obs vitals [env]` — real-user Core Web Vitals: the p75 of LCP, INP,
// CLS, FCP and TTFB per frontend and per route or release, from the browser
// SDK's webvitals spans (pkg/obsquery/vitals.go).

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

const schemaObsVitals = "forge.obs.vitals/v1"

// obsVitalsSchema is the document `forge obs vitals --json` writes, a public
// surface: fields are added, never renamed or removed, within v1.
var obsVitalsSchema = obsout.Schema{
	Name: schemaObsVitals,
	Fields: append([]string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.services", "scope.instance", "scope.instance.id", "scope.instance.label", "scope.instance.user",
		"query_mode", "by",
		"thresholds", "thresholds.metric", "thresholds.unit", "thresholds.good", "thresholds.poor",
		"totals", "totals.service",
		"rows", "rows.service", "rows.key",
		"statements", "statements.purpose", "statements.sql", "statements.params.*",
		"suggested",
	}, vitalsReadingFields()...),
}

// vitalsReadingFields are each metric's fields under totals and rows.
func vitalsReadingFields() []string {
	var out []string
	for _, section := range []string{"totals", "rows"} {
		for _, v := range obsquery.Vitals {
			p := section + "." + v.Name
			out = append(out, p, p+".p75", p+".samples", p+".grade")
		}
	}
	return out
}

// obsVitalsDoc is forge.obs.vitals/v1. totals is one row per frontend over
// the range; rows one per frontend and route (the page's path) or release
// (its service.version), as by says. Both are [] when nothing was measured.
// thresholds are the p75 bounds each grade is judged by.
type obsVitalsDoc struct {
	obsout.Head
	Scope      obsout.Scope           `json:"scope"`
	QueryMode  string                 `json:"query_mode"`
	By         string                 `json:"by"`
	Thresholds []obsquery.Vital       `json:"thresholds"`
	Totals     []obsquery.VitalsRow   `json:"totals"`
	Rows       []obsquery.VitalsRow   `json:"rows"`
	Statements []obsbackend.Statement `json:"statements,omitempty"`
	obsout.Page
	Suggested []string `json:"suggested,omitempty"`
}

type obsVitalsOpts struct {
	obsCommon
	by string
}

func newObsVitalsCmd() *cobra.Command {
	var o obsVitalsOpts
	cmd := &cobra.Command{
		Use:   "vitals [env]",
		Short: "Real-user Core Web Vitals: p75 LCP, INP, CLS, FCP and TTFB per route or release, graded",
		Long: `Read how fast the env's web frontends are for the people using them: the p75
of each Core Web Vital, measured on every real page view by the browser SDK
forge scaffolds (its webvitals spans), per frontend and per route or release.
This is field data, the number the Core Web Vitals program grades, not a lab
run: no Lighthouse or PageSpeed needed. [env] defaults to dev; --since
defaults to 7d (at most 30d).

  ` + Name() + ` obs vitals prod
  ` + Name() + ` obs vitals prod --by release --since 30d
  ` + Name() + ` obs vitals prod --service shop-web --json

Each p75 is graded as the web-vitals library rates a value: good at or below
the first bound, poor above the second, needs-improvement between them.

  LCP   largest contentful paint      2500 / 4000 ms
  INP   interaction to next paint      200 /  500 ms
  CLS   cumulative layout shift        0.1 / 0.25
  FCP   first contentful paint        1800 / 3000 ms
  TTFB  time to first byte             800 / 1800 ms

The totals are per frontend (service.name, otel_gen.ts's SERVICE_NAME). --by
route (the default) lists each frontend's pages, the most measured first, by
path with no query string; --by release lists its builds (service.version),
ordered by their most recent measurement in the range, not deployment time.
An older build still open in a browser can appear first; --limit can exclude a
newer deployment. Use env releases for deployment chronology when comparing builds.
--service narrows to one frontend. A metric with no measurement has no p75 and
no grade ("-"): INP needs an interaction, and LCP and CLS report when the page
is hidden. Say how many samples a p75 rests on; a handful is not a verdict.

On a hosted env the read runs as a sql panel on the control plane, which a
credential bound to one environment may not run.

` + obsVitalsSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsVitals(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), o)
		},
	}
	o.register(cmd, 7*24*time.Hour, obsquery.DefaultVitalsLimit)
	cmd.Flags().StringVar(&o.by, "by", string(obsquery.VitalsByRoute), "group the table by route or release")
	return cmd
}

func (o obsVitalsOpts) validate() error {
	if o.out.Limit < 1 || o.out.Limit > obsquery.MaxVitalsLimit {
		return obsbackend.Wrong("--limit must be 1-%d", obsquery.MaxVitalsLimit)
	}
	if len(o.filters) > 0 {
		return obsbackend.Wrong("--filter does not apply to web vitals; narrow with --service")
	}
	switch obsquery.VitalsBy(o.by) {
	case obsquery.VitalsByRoute, obsquery.VitalsByRelease:
	default:
		return obsbackend.Wrong("--by %q: use route or release", o.by)
	}
	return nil
}

func runObsVitals(ctx context.Context, d obsDeps, env string, o obsVitalsOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsVitalsSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsVitals, err)
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsVitals, err) }
	if err := o.validate(); err != nil {
		return fail(err)
	}
	n, err := o.narrow(d.Now())
	if err != nil {
		return fail(err)
	}
	if n.Range.To.Sub(n.Range.From) > obsquery.MaxRangeVitals {
		return fail(obsbackend.Wrong("the range is longer than the %s telemetry is kept", obsquery.MaxRangeVitals))
	}
	b, _, err := o.open(ctx, d, env, "vitals")
	if err != nil {
		return fail(err)
	}
	by := obsquery.VitalsBy(o.by)
	res, err := obsbackend.Vitals(ctx, b, obsbackend.VitalsRequest{Narrow: n, By: by, Limit: o.out.Limit})
	if err != nil {
		return fail(err)
	}
	doc := vitalsDoc(obsScope(b.Info(), n), by, res)
	if n.Explain {
		doc.Statements = res.Statements
	}
	doc.Page = obsout.Page{Truncated: res.Truncated}
	doc.Suggested = o.inst.carrySuggested(vitalsSuggestions(env, by, res))
	doc.Stamp(schemaObsVitals, nil)
	if done, err := o.out.Emit(d.Stdout, obsVitalsSchema, doc, fields); done || err != nil {
		return err
	}
	if n.Explain {
		explainText(d.Stdout, res.Statements)
		return nil
	}
	renderVitals(d.Stdout, doc)
	return nil
}

// vitalsDoc builds the document; totals and rows are [] when empty.
func vitalsDoc(scope obsout.Scope, by obsquery.VitalsBy, res obsbackend.VitalsResult) obsVitalsDoc {
	return obsVitalsDoc{
		Scope: scope, QueryMode: QueryModeStructured, By: string(by),
		Thresholds: append([]obsquery.Vital{}, obsquery.Vitals...),
		Totals:     append([]obsquery.VitalsRow{}, res.Totals...),
		Rows:       append([]obsquery.VitalsRow{}, res.Rows...),
	}
}

func vitalsSuggestions(env string, by obsquery.VitalsBy, res obsbackend.VitalsResult) []string {
	if len(res.Totals) == 0 {
		return []string{Name() + " skill load frontend-runtime/telemetry"}
	}
	if by == obsquery.VitalsByRelease {
		return []string{Name() + " obs vitals " + env + " --by route"}
	}
	return []string{Name() + " obs vitals " + env + " --by release"}
}

func renderVitals(w io.Writer, doc obsVitalsDoc) {
	if len(doc.Totals) == 0 {
		fmt.Fprintln(w, "no web vitals in the range: no real user loaded a page of this env's frontends, or they send no browser telemetry (skill load frontend-runtime/telemetry)")
		return
	}
	header := func(first ...string) []string {
		h := append([]string{}, first...)
		for _, v := range obsquery.Vitals {
			h = append(h, strings.ToUpper(v.Name)+" p75")
		}
		return append(h, "SAMPLES")
	}
	cells := func(r obsquery.VitalsRow, first ...string) []string {
		row := append([]string{}, first...)
		for i, rd := range r.Readings() {
			row = append(row, vitalCell(obsquery.Vitals[i], *rd))
		}
		return append(row, thousands(int(r.LCP.Samples)))
	}
	totals := make([][]string, len(doc.Totals))
	for i, r := range doc.Totals {
		totals[i] = cells(r, r.Service)
	}
	obsout.Table(w, header("FRONTEND"), totals, 40)
	fmt.Fprintln(w)
	key := "ROUTE"
	if doc.By == string(obsquery.VitalsByRelease) {
		key = "RELEASE"
	}
	if len(doc.Rows) == 0 {
		fmt.Fprintf(w, "no %s with a measurement in the range\n", strings.ToLower(key))
	} else {
		rows := make([][]string, len(doc.Rows))
		for i, r := range doc.Rows {
			rows[i] = cells(r, r.Service, r.Key)
		}
		obsout.Table(w, header("FRONTEND", key), rows, 60)
	}
	fmt.Fprintln(w, "\n(p75 per metric, graded good / improve (needs improvement) / poor by the Core Web Vitals thresholds; SAMPLES: LCP measurements)")
	if doc.Truncated {
		fmt.Fprintln(w, "\n(more rows: raise --limit)")
	}
}

// vitalCell is one p75 and its grade: "2100ms good", "0.12 improve", "-".
func vitalCell(v obsquery.Vital, r obsquery.VitalReading) string {
	if r.P75 == nil {
		return "-"
	}
	val := strconv.FormatFloat(*r.P75, 'f', -1, 64) + v.Unit
	grade := r.Grade
	if grade == obsquery.VitalNeedsImprovement {
		grade = "improve"
	}
	return val + " " + grade
}
