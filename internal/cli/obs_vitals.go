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
		"query_mode", "by", "class",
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
			out = append(out, p, p+".p75", p+".samples", p+".grade", p+".bot_samples")
		}
	}
	return out
}

// obsVitalsDoc is forge.obs.vitals/v1. totals is one row per frontend over
// the range; rows one per frontend and route (the page's path) or release
// (its service.version), as by says. Both are [] when nothing was measured.
// thresholds are the p75 bounds each grade is judged by. class is whose
// measurements the samples and p75s count: all (the default, what the document
// has always counted), human (bots left out) or bot. Each reading's bot_samples
// counts the bots' measurements whatever the class, so a consumer can tell how
// many are in a number, or were left out of it.
type obsVitalsDoc struct {
	obsout.Head
	Scope      obsout.Scope           `json:"scope"`
	QueryMode  string                 `json:"query_mode"`
	By         string                 `json:"by"`
	Class      string                 `json:"class"`
	Thresholds []obsquery.Vital       `json:"thresholds"`
	Totals     []obsquery.VitalsRow   `json:"totals"`
	Rows       []obsquery.VitalsRow   `json:"rows"`
	Statements []obsbackend.Statement `json:"statements,omitempty"`
	obsout.Page
	Suggested []string `json:"suggested,omitempty"`
}

type obsVitalsOpts struct {
	obsCommon
	by    string
	class string
}

func newObsVitalsCmd() *cobra.Command {
	var o obsVitalsOpts
	cmd := &cobra.Command{
		Use:   "vitals [env]",
		Short: "Real-user Core Web Vitals: p75 LCP, INP, CLS, FCP and TTFB per route or release, graded",
		Long: `Read how fast the env's web frontends load in the browsers that open them: the
p75 of each Core Web Vital, measured on every page view by the browser SDK
forge scaffolds (its webvitals spans), per frontend and per route or release.
This is field data, the number the Core Web Vitals program grades, not a lab
run: no Lighthouse or PageSpeed needed. [env] defaults to dev; --since
defaults to 7d (at most 30d).

  ` + Name() + ` obs vitals prod
  ` + Name() + ` obs vitals prod --by release --since 30d
  ` + Name() + ` obs vitals prod --service shop-web --json
  ` + Name() + ` obs vitals prod --class human

To judge how fast a site is for its visitors, pass --class human. By default
every measurement counts, bots' included: a crawler that renders a page runs
the browser SDK like a visitor, and a slow one can own a frontend's p75. The
output says how many of each frontend's measurements are bots' ("bots counted
in", and bot_samples on every reading in --json), and when most are.
--class human leaves them out, as the FrontendLCPPoor alert does; a frontend
only bots measured then keeps its row with no p75. --class bot reads only the
bots.

A measurement is a bot's when Reliant Cloud's ingest typed its User-Agent a
bot (reliant.device.type) or the User-Agent names a bot, crawler, spider or
headless browser. Nothing is inferred from the platform, and one with no
device type and no User-Agent (the local ClickStack, another backend) counts
as a person.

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
	cmd.Flags().StringVar(&o.class, "class", string(obsquery.VitalsAll), "whose measurements count: all, human (bots left out) or bot")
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
	switch obsquery.VitalsClass(o.class) {
	case obsquery.VitalsAll, obsquery.VitalsHuman, obsquery.VitalsBot:
	default:
		return obsbackend.Wrong("--class %q: use all, human or bot", o.class)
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
	by, class := obsquery.VitalsBy(o.by), obsquery.VitalsClass(o.class)
	res, err := obsbackend.Vitals(ctx, b, obsbackend.VitalsRequest{Narrow: n, By: by, Limit: o.out.Limit, Class: class})
	if err != nil {
		return fail(err)
	}
	doc := vitalsDoc(obsScope(b.Info(), n), by, class, res)
	if n.Explain {
		doc.Statements = res.Statements
	}
	doc.Page = obsout.Page{Truncated: res.Truncated}
	doc.Suggested = o.inst.carrySuggested(vitalsSuggestions(env, by, class, res))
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
func vitalsDoc(scope obsout.Scope, by obsquery.VitalsBy, class obsquery.VitalsClass, res obsbackend.VitalsResult) obsVitalsDoc {
	return obsVitalsDoc{
		Scope: scope, QueryMode: QueryModeStructured, By: string(by), Class: string(class),
		Thresholds: append([]obsquery.Vital{}, obsquery.Vitals...),
		Totals:     append([]obsquery.VitalsRow{}, res.Totals...),
		Rows:       append([]obsquery.VitalsRow{}, res.Rows...),
	}
}

// vitalsSuggestions is the other grouping of the same read, for the same class.
func vitalsSuggestions(env string, by obsquery.VitalsBy, class obsquery.VitalsClass, res obsbackend.VitalsResult) []string {
	if len(res.Totals) == 0 {
		return []string{Name() + " skill load frontend-runtime/telemetry"}
	}
	other := obsquery.VitalsByRelease
	if by == obsquery.VitalsByRelease {
		other = obsquery.VitalsByRoute
	}
	cmd := Name() + " obs vitals " + env + " --by " + string(other)
	if class != obsquery.VitalsAll {
		cmd += " --class " + string(class)
	}
	return []string{cmd}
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
	if line := vitalsBotsLine(doc); line != "" {
		fmt.Fprintln(w, line)
	}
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

// vitalsBotsLine says how many of each frontend's measurements are bots':
// counted in the tables under --class all (the default), "bots counted in
// (--class human leaves them out): demo-web 162 of 211 LCP measurements", or
// left out of them under --class human. When bots made most of a metric's
// measurements a second line says so, since that p75 is theirs. "" when no bot
// measured anything, or under --class bot, where every measurement is a bot's.
func vitalsBotsLine(doc obsVitalsDoc) string {
	all := obsquery.VitalsClass(doc.Class) == obsquery.VitalsAll
	if !all && obsquery.VitalsClass(doc.Class) != obsquery.VitalsHuman {
		return ""
	}
	var per, mostly []string
	for _, r := range doc.Totals {
		var counts, most []string
		for i, rd := range r.Readings() {
			if rd.BotSamples == 0 {
				continue
			}
			name, n := strings.ToUpper(obsquery.Vitals[i].Name), thousands(int(rd.BotSamples))
			if all {
				n += " of " + thousands(int(rd.Samples))
				if 2*rd.BotSamples > rd.Samples {
					most = append(most, name)
				}
			}
			counts = append(counts, n+" "+name)
		}
		if len(counts) > 0 {
			per = append(per, r.Service+" "+strings.Join(counts, ", "))
		}
		if len(most) > 0 {
			mostly = append(mostly, r.Service+" "+strings.Join(most, ", "))
		}
	}
	switch {
	case len(per) == 0:
		return ""
	case !all:
		return "bots left out (--class all counts them): " + strings.Join(per, "; ") + " measurements"
	}
	line := "bots counted in (--class human leaves them out): " + strings.Join(per, "; ") + " measurements"
	if len(mostly) > 0 {
		line += "\nMOSTLY BOTS: " + strings.Join(mostly, "; ") + ". These p75s describe bots more than visitors; for visitors, pass --class human"
	}
	return line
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
