package cli

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

// The control plane's QueryPanel replies, as it splits a sql panel's row into
// its non-numeric group and its numeric values (samples then p75 per metric:
// lcp, inp, cls, fcp, ttfb).
func vitalsReply(keyed bool) string {
	cols := `{"name":"service","type":"String"},`
	group := `{"service":"shop-web"}`
	if keyed {
		cols += `{"name":"key","type":"String"},`
		group = `{"service":"shop-web","key":"/pricing"}`
	}
	for _, m := range []string{"lcp", "inp", "cls", "fcp", "ttfb"} {
		cols += `{"name":"` + m + `_samples","numeric":true},{"name":"` + m + `_p75","numeric":true},`
	}
	for _, m := range []string{"lcp", "inp", "cls", "fcp", "ttfb"} {
		cols += `{"name":"` + m + `_bot_samples","numeric":true},`
	}
	cols = strings.TrimSuffix(cols, ",")
	return `{"sqlColumns":[` + cols + `],"rows":[{"group":` + group + `,"values":[412,2100.4,0,0,398,0.18,415,1500,415,1900,162,0,0,150,160]}]}`
}

func runVitalsCloud(t *testing.T, args ...string) (string, *trafficCaller, error) {
	t.Helper()
	tc := &trafficCaller{answers: map[string]string{"AS key": vitalsReply(true), "GROUP BY service ORDER": vitalsReply(false)}}
	out, err := runTrafficCloudWith(t, tc, args...)
	return out, tc, err
}

func TestObsVitalsHelpDescribesLastObservedReleaseOrder(t *testing.T) {
	help := newObsVitalsCmd().Long
	for _, want := range []string{"most recent measurement", "not deployment time", "older build", "--limit can exclude"} {
		if !strings.Contains(help, want) {
			t.Errorf("help missing %q:\n%s", want, help)
		}
	}
	if strings.Contains(help, "newest first") {
		t.Errorf("help promises deployment ordering:\n%s", help)
	}
}

func TestObsVitalsTextGradesEachMetric(t *testing.T) {
	out, tc, err := runVitalsCloud(t, "vitals", "prod")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"FRONTEND", "ROUTE", "LCP p75", "INP p75", "CLS p75", "TTFB p75", "SAMPLES", "shop-web", "/pricing",
		"2100ms good", "0.18 improve", "1500ms good", "1900ms poor", "412", "needs improvement"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	// INP had no sample: no p75, no grade.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "/pricing") && !strings.Contains(line, " - ") {
			t.Errorf("INP with no sample should print -: %q", line)
		}
	}
	if len(tc.sqls) != 2 || !strings.Contains(tc.sqls[0], "SpanName = 'webvitals'") || !strings.Contains(tc.sqls[1], "path(SpanAttributes['location.href'])") {
		t.Errorf("statements = %v", tc.sqls)
	}
}

func TestObsVitalsJSONDocument(t *testing.T) {
	out, tc, err := runVitalsCloud(t, "vitals", "prod", "--json", "--by", "release", "--service", "shop-web")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	for k, want := range map[string]any{"schema": "forge.obs.vitals/v1", "ok": true, "query_mode": "structured", "by": "release"} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	if th := doc["thresholds"].([]any); len(th) != 5 || th[0].(map[string]any)["metric"] != "lcp" || th[0].(map[string]any)["poor"] != float64(4000) {
		t.Errorf("thresholds = %v", th)
	}
	row := doc["rows"].([]any)[0].(map[string]any)
	if row["service"] != "shop-web" || row["key"] != "/pricing" {
		t.Errorf("row = %v", row)
	}
	lcp := row["lcp"].(map[string]any)
	if lcp["p75"] != float64(2100) || lcp["samples"] != float64(412) || lcp["grade"] != "good" {
		t.Errorf("lcp = %v", lcp)
	}
	inp := row["inp"].(map[string]any)
	if _, ok := inp["p75"]; ok || inp["samples"] != float64(0) {
		t.Errorf("inp with no sample = %v, want samples 0 and no p75 or grade", inp)
	}
	if _, ok := inp["grade"]; ok {
		t.Errorf("inp with no sample carries a grade: %v", inp)
	}
	if g := row["cls"].(map[string]any)["grade"]; g != "needs-improvement" {
		t.Errorf("cls grade = %v", g)
	}
	tot := doc["totals"].([]any)[0].(map[string]any)
	if _, ok := tot["key"]; ok || tot["service"] != "shop-web" {
		t.Errorf("a totals row is per frontend, with no key: %v", tot)
	}
	if !strings.Contains(tc.sqls[1], "ResourceAttributes['service.version']") {
		t.Errorf("--by release did not group by the release:\n%s", tc.sqls[1])
	}
}

// Every key the document can carry is a --fields path, so a consumer can
// select anything it reads.
func TestObsVitalsSchemaDeclaresEveryField(t *testing.T) {
	out, _, err := runVitalsCloud(t, "vitals", "prod", "--json", "--explain")
	if err != nil {
		t.Fatal(err)
	}
	m := decode(t, out)
	head := map[string]bool{"schema": true, "ok": true, "exit_code": true, "error": true, "truncated": true}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if prefix == "" && head[k] {
					continue
				}
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				if strings.HasPrefix(p, "statements.params.") {
					p = "statements.params.k"
				}
				if _, err := obsVitalsSchema.ParseFields(p); err != nil {
					t.Errorf("%s: %v", p, err)
				}
				walk(p, c)
			}
		case []any:
			for _, c := range x {
				walk(prefix, c)
			}
		}
	}
	walk("", m)
	// --explain reads no rows; the run without it carries them.
	out, _, err = runVitalsCloud(t, "vitals", "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	m = decode(t, out)
	walk("", m)
	for _, want := range []string{"thresholds", "totals", "rows", "scope"} {
		if _, ok := m[want]; !ok {
			t.Errorf("the document under test lacks %s, so the walk proves nothing about it:\n%s", want, out)
		}
	}
	if _, err := obsVitalsSchema.ParseFields("rows.lcp.grade,totals.ttfb.p75"); err != nil {
		t.Error(err)
	}
}

func TestObsVitalsFieldsSelectsOneMetric(t *testing.T) {
	out, _, err := runVitalsCloud(t, "vitals", "prod", "--json", "--fields", "rows.key,rows.lcp.p75")
	if err != nil {
		t.Fatal(err)
	}
	row := decode(t, out)["rows"].([]any)[0].(map[string]any)
	if len(row) != 2 || row["key"] != "/pricing" || row["lcp"].(map[string]any)["p75"] != float64(2100) {
		t.Errorf("row = %v, want key and lcp.p75 only", row)
	}
}

// The default document is what the command printed before there was a --class
// (testdata/obs/vitals_default_v1.golden.json, written by that code), for a
// caller that ignores the added fields: no field is gone, no value differs,
// no row is added or lost.
func TestObsVitalsDefaultDocumentIsUnchanged(t *testing.T) {
	golden, err := os.ReadFile("testdata/obs/vitals_default_v1.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	js, tc, err := runVitalsCloud(t, "vitals", "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	// Name is how this binary was run, known once the command has.
	want := decode(t, strings.ReplaceAll(string(golden), `"forge obs `, `"`+Name()+` obs `))
	var added []string
	var same func(path string, want, got any)
	same = func(path string, want, got any) {
		switch w := want.(type) {
		case map[string]any:
			g, _ := got.(map[string]any)
			for k, v := range w {
				same(path+"."+k, v, g[k])
			}
			for k := range g {
				if _, ok := w[k]; !ok {
					added = append(added, k)
				}
			}
		case []any:
			g, _ := got.([]any)
			if len(g) != len(w) {
				t.Errorf("%s has %d entries, want %d", path, len(g), len(w))
				return
			}
			for i := range w {
				same(path+"[]", w[i], g[i])
			}
		default:
			if got != want {
				t.Errorf("%s = %v, want %v", path, got, want)
			}
		}
	}
	same("", want, decode(t, js))
	slices.Sort(added)
	if added = slices.Compact(added); !slices.Equal(added, []string{"bot_samples", "class"}) {
		t.Errorf("added fields = %v, want bot_samples and class alone", added)
	}
	for _, sql := range tc.sqls {
		if strings.Contains(sql, "AND NOT (ResourceAttributes['reliant.device.type']") || strings.Contains(sql, "HAVING") {
			t.Errorf("the default read leaves measurements out:\n%s", sql)
		}
	}
}

// The default read counts bots in and says so: how many of each metric's
// measurements are bots', per frontend, in the text and on every --json
// reading, and the flag that leaves them out. --class human leaves them out
// and still says how many.
func TestObsVitalsSaysHowManyAreBots(t *testing.T) {
	out, _, err := runVitalsCloud(t, "vitals", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if want := "bots counted in (--class human leaves them out): shop-web 162 of 412 LCP, 150 of 415 FCP, 160 of 415 TTFB measurements\n"; !strings.Contains(out, want) {
		t.Errorf("missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "MOSTLY BOTS") {
		t.Errorf("162 of 412 is not most:\n%s", out)
	}
	human, tc, err := runVitalsCloud(t, "vitals", "prod", "--class", "human")
	if err != nil {
		t.Fatal(err)
	}
	if want := "bots left out (--class all counts them): shop-web 162 LCP, 150 FCP, 160 TTFB measurements"; !strings.Contains(human, want) {
		t.Errorf("missing %q:\n%s", want, human)
	}
	for _, sql := range tc.sqls {
		if !strings.Contains(sql, "AND NOT (ResourceAttributes['reliant.device.type'] = 'bot'") {
			t.Errorf("--class human counts bots:\n%s", sql)
		}
	}
	for class, args := range map[string][]string{"all": nil, "human": {"--class", "human"}} {
		js, _, err := runVitalsCloud(t, append([]string{"vitals", "prod", "--json"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		doc := decode(t, js)
		if doc["class"] != class {
			t.Errorf("%v: class = %v, want %s", args, doc["class"], class)
		}
		// The next command reads the same class.
		if s := doc["suggested"].([]any)[0].(string); strings.Contains(s, "--class human") != (class == "human") {
			t.Errorf("%v: suggested %q", args, s)
		}
		for _, section := range []string{"totals", "rows"} {
			r := doc[section].([]any)[0].(map[string]any)
			if b := r["lcp"].(map[string]any)["bot_samples"]; b != float64(162) {
				t.Errorf("%s lcp.bot_samples = %v, want 162", section, b)
			}
			if b := r["inp"].(map[string]any)["bot_samples"]; b != float64(0) {
				t.Errorf("%s inp.bot_samples = %v, want 0 (present, not omitted)", section, b)
			}
		}
	}
}

// A p75 most of whose measurements are bots' is called out by frontend and
// metric; exactly half is not most.
func TestVitalsBotsLineSaysWhenMostAreBots(t *testing.T) {
	doc := obsVitalsDoc{Class: string(obsquery.VitalsAll), Totals: []obsquery.VitalsRow{
		{Service: "demo-web", LCP: obsquery.VitalReading{Samples: 1211, BotSamples: 1162}, FCP: obsquery.VitalReading{Samples: 300, BotSamples: 150}},
		{Service: "shop-web", LCP: obsquery.VitalReading{Samples: 40}},
	}}
	want := "bots counted in (--class human leaves them out): demo-web 1,162 of 1,211 LCP, 150 of 300 FCP measurements\n" +
		"MOSTLY BOTS: demo-web LCP. These p75s describe bots more than visitors; for visitors, pass --class human"
	if got := vitalsBotsLine(doc); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	doc.Class = string(obsquery.VitalsBot)
	if got := vitalsBotsLine(doc); got != "" {
		t.Errorf("--class bot: %q, want nothing", got)
	}
	doc.Class, doc.Totals = string(obsquery.VitalsAll), doc.Totals[1:]
	if got := vitalsBotsLine(doc); got != "" {
		t.Errorf("no bots: %q, want nothing", got)
	}
}

func TestObsVitalsRefusesBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--class", "crawler"},
		{"--by", "page"},
		{"--filter", "a=b"},
		{"--limit", "0"},
		{"--limit", "201"},
		{"--since", "31d"},
	} {
		_, _, err := runVitalsCloud(t, append([]string{"vitals", "prod"}, args...)...)
		if exitCodeForError(err) != 1 {
			t.Errorf("%v: exit %d (%v), want 1", args, exitCodeForError(err), err)
		}
	}
}

// The local backend runs the same statements on the ClickStack.
func TestObsVitalsLocalRunsTheStatementsOnClickStack(t *testing.T) {
	cols := []obsbackend.Column{{Name: "service"}}
	vals := []any{"shop-web"}
	for _, m := range []string{"lcp", "inp", "cls", "fcp", "ttfb"} {
		cols = append(cols, obsbackend.Column{Name: m + "_samples"}, obsbackend.Column{Name: m + "_p75"})
		vals = append(vals, jn("0"), jn("0"))
	}
	for _, m := range []string{"lcp", "inp", "cls", "fcp", "ttfb"} {
		cols = append(cols, obsbackend.Column{Name: m + "_bot_samples"})
		vals = append(vals, jn("0"))
	}
	vals[1], vals[2] = jn("9"), jn("4500")
	runner := &scriptedRunner{answers: []scriptedAnswer{{contains: "GROUP BY service ORDER", res: obsbackend.Result{Columns: cols, Rows: [][]any{vals}}}}}
	out, _, err := obsRun(t, devFacts(), runner, "vitals", "dev")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"shop-web", "4500ms poor", "no route with a measurement"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if len(runner.ran) != 2 || !strings.Contains(runner.ran[0], "FROM otel_traces") {
		t.Errorf("ran = %v", runner.ran)
	}
}

func TestObsVitalsSaysWhenNothingWasMeasured(t *testing.T) {
	out, _, err := obsRun(t, devFacts(), &scriptedRunner{}, "vitals", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if len(doc["totals"].([]any)) != 0 || len(doc["rows"].([]any)) != 0 {
		t.Errorf("totals and rows are [] when empty: %v", doc)
	}
	if s := doc["suggested"].([]any); len(s) != 1 || !strings.Contains(s[0].(string), "frontend-runtime/telemetry") {
		t.Errorf("suggested = %v", s)
	}
	text, _, _ := obsRun(t, devFacts(), &scriptedRunner{}, "vitals", "dev")
	if !strings.Contains(text, "no web vitals in the range") {
		t.Errorf("text = %q", text)
	}
}
