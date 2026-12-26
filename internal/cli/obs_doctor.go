package cli

// `forge obs doctor [env]`: how far each service's instrumentation has got,
// judged from the attributes its telemetry actually carries, and what is left
// to wire. It answers "I sent telemetry; why is there no issue / no release
// verdict?" without the reader knowing Reliant's attribute contract.
//
// The four tiers are cumulative views over one window of otel_traces and
// otel_logs (two read-only statements through the backend's Query, so the same
// code reads a local ClickStack and a hosted env):
//
//	traces    spans with a service.name arrive
//	issues    ERROR logs arrive carrying something to group on (exception.type,
//	          code.function.name or error.group) and a trace id
//	releases  every span and log carries service.version and a
//	          deployment.environment.name equal to the env
//	events    logs carry event.name
//
// A service is only as far along as the evidence in the window. An env with no
// ERROR log in it proves nothing about exception capture, so the issues tier is
// reported as unproven, never as passed.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/internal/obssnippet"
)

const schemaObsDoctor = "forge.obs.doctor/v1"

var obsDoctorSchema = obsout.Schema{
	Name: schemaObsDoctor,
	Fields: []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.services", "scope.instance", "scope.instance.id", "scope.instance.label", "scope.instance.user",
		"note",
		"summary", "summary.services", "summary.tiers", "summary.tiers.*",
		"services", "services.service", "services.tier", "services.tier_name", "services.sdk_language",
		"services.tiers", "services.tiers.traces", "services.tiers.issues", "services.tiers.releases", "services.tiers.events",
		"services.evidence", "services.evidence.spans", "services.evidence.logs", "services.evidence.error_logs", "services.evidence.error_logs_groupable",
		"services.evidence.error_logs_traced", "services.evidence.event_logs", "services.evidence.records_with_version", "services.evidence.records_in_env",
		"services.evidence.records", "services.evidence.other_env",
		"services.missing", "services.missing.tier", "services.missing.code", "services.missing.message", "services.missing.fix",
		"services.suggested",
		"statements", "statements.purpose", "statements.sql", "statements.params.*",
		"suggested",
	},
}

// The tier names, in order. Tier -1 is a service no span of which arrived.
var obsDoctorTierNames = []string{"traces", "issues", "releases", "events"}

// Codes of obsDoctorMissing.Code, stable for callers that branch on them.
const (
	doctorNoTraces          = "no_traces"
	doctorUnnamedService    = "unnamed_service"
	doctorNoLogs            = "no_logs_exported"
	doctorNoErrorLogs       = "no_error_logs"
	doctorUngroupableErrors = "error_logs_ungroupable"
	doctorUntracedErrors    = "error_logs_untraced"
	doctorNoVersion         = "no_service_version"
	doctorWrongEnv          = "wrong_environment"
	doctorNoEvents          = "no_events"
)

type obsDoctorDoc struct {
	obsout.Head
	Scope obsout.Scope `json:"scope"`
	// Note says why a document with no services has none.
	Note       string                 `json:"note,omitempty"`
	Summary    obsDoctorSummary       `json:"summary"`
	Services   []obsDoctorService     `json:"services"`
	Statements []obsbackend.Statement `json:"statements,omitempty"`
	Suggested  []string               `json:"suggested,omitempty"`
}

type obsDoctorSummary struct {
	Services int `json:"services"`
	// Tiers counts the services that reached each tier (cumulatively).
	Tiers map[string]int `json:"tiers"`
}

type obsDoctorService struct {
	Service string `json:"service"`
	// Tier is the highest tier reached with every lower one: -1 when no span
	// arrived, 0 traces, 1 issues, 2 releases, 3 events. Tiers says each
	// individually, since a service can have its release attributes right and
	// its logger unbridged.
	Tier        int              `json:"tier"`
	TierName    string           `json:"tier_name"`
	SDKLanguage string           `json:"sdk_language,omitempty"`
	Tiers       obsDoctorReached `json:"tiers"`
	Evidence    obsDoctorEvid    `json:"evidence"`
	Missing     []obsDoctorGap   `json:"missing"`
	Suggested   []string         `json:"suggested,omitempty"`
}

type obsDoctorReached struct {
	Traces   bool `json:"traces"`
	Issues   bool `json:"issues"`
	Releases bool `json:"releases"`
	Events   bool `json:"events"`
}

// obsDoctorEvid is what the window held: record counts, never samples of the
// telemetry's content.
type obsDoctorEvid struct {
	Spans             int64 `json:"spans"`
	Logs              int64 `json:"logs"`
	ErrorLogs         int64 `json:"error_logs"`
	ErrorLogsGroup    int64 `json:"error_logs_groupable"`
	ErrorLogsTraced   int64 `json:"error_logs_traced"`
	EventLogs         int64 `json:"event_logs"`
	Records           int64 `json:"records"`
	RecordsWithVer    int64 `json:"records_with_version"`
	RecordsInEnv      int64 `json:"records_in_env"`
	OtherEnvironments int   `json:"other_env,omitempty"`
}

// obsDoctorGap is one thing a service lacks, with its fix.
type obsDoctorGap struct {
	// Tier is the tier the gap blocks.
	Tier    int    `json:"tier"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Fix     string `json:"fix"`
}

func newObsDoctorCmd() *cobra.Command {
	var o obsCommon
	cmd := &cobra.Command{
		Use:   "doctor [env]",
		Short: "How far each service's instrumentation has got (traces, issues, releases, events) and what is missing",
		Long: `Judge each service in [env] (default dev) by the attributes its telemetry actually
carries over --since (default 1h), and say what is missing and how to fix it.
Run it after pointing an app at Reliant: it names the gap between "telemetry
arrives" and "issues and release verdicts work".

Four tiers, each judged from what arrived, not from what is configured:

  traces    spans arrive with a service.name
  issues    ERROR log records arrive with exception.type, code.function.name or
            error.group, and a trace id: this is what the issue inbox groups
            (a span's exception event alone does not make an issue)
  releases  every span and log carries service.version, and a
            deployment.environment.name equal to the env: this is what release
            health and "first seen in" key on
  events    log records carry event.name

A service's "tier" is the highest one reached with every lower tier; "tiers"
says each on its own. An env with no ERROR log in the window proves nothing
about exception capture, so the issues tier reads as missing (no_error_logs),
never as passed: provoke a handled error, or widen --since.

For each gap, "missing" names the code, the tier it blocks and the fix, and
"suggested" lists runnable commands, typically
` + "`forge obs init --lang <language> --write`" + ` (it writes the language's
bootstrap file, offline: no env registered, no token minted; the language comes from the SDK the service reports). Browser
sessions (RUM) are not services and are not judged here.

  ` + Name() + ` obs doctor prod
  ` + Name() + ` obs doctor prod --service api --since 15m --json

Reads only; exit 0 when the telemetry could be read (whatever the tiers), 1
when the request is wrong, 2 when the env's telemetry could not be read.

` + obsDoctorSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsDoctor(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), o)
		},
	}
	o.register(cmd, time.Hour, 0)
	return cmd
}

// doctorScope is the range, env and service scoping every statement shares.
// service.name is ServiceName; the RUM pseudo-services are left out.
const doctorScope = `Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND (empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id']))
  AND (empty({services:Array(String)}) OR has({services:Array(String)}, ServiceName))
  AND ResourceAttributes['rum.sessionId'] = ''`

// doctorShared are the columns both statements select: how many records carry
// the release attributes, and the one other env name seen, if any.
const doctorShared = `countIf(ResourceAttributes['service.version'] != '') AS versioned,
       countIf(has({envs:Array(String)}, ResourceAttributes['deployment.environment.name'])) AS in_env,
       uniqIf(ResourceAttributes['deployment.environment.name'], ResourceAttributes['deployment.environment.name'] != '' AND NOT has({envs:Array(String)}, ResourceAttributes['deployment.environment.name'])) AS other_envs,
       anyIf(ResourceAttributes['deployment.environment.name'], ResourceAttributes['deployment.environment.name'] != '' AND NOT has({envs:Array(String)}, ResourceAttributes['deployment.environment.name'])) AS other_env,
       anyIf(ResourceAttributes['telemetry.sdk.language'], ResourceAttributes['telemetry.sdk.language'] != '') AS sdk_language,
       anyIf(ResourceAttributes['os.name'], ResourceAttributes['os.name'] != '') AS os_name`

const doctorSpansSQL = `SELECT ServiceName AS service,
       count() AS spans,
       ` + doctorShared + `
FROM otel_traces
WHERE ` + doctorScope + `
GROUP BY service
ORDER BY service`

const doctorLogsSQL = `SELECT ServiceName AS service,
       count() AS logs,
       countIf(SeverityNumber >= 17) AS errors,
       countIf(SeverityNumber >= 17 AND (LogAttributes['exception.type'] != '' OR LogAttributes['code.function.name'] != '' OR LogAttributes['error.group'] != '')) AS errors_groupable,
       countIf(SeverityNumber >= 17 AND TraceId != '') AS errors_traced,
       countIf(SeverityNumber >= 17 AND (LogAttributes['exception.type'] != '' OR LogAttributes['code.function.name'] != '' OR LogAttributes['error.group'] != '') AND TraceId != '') AS errors_groupable_traced,
       countIf(EventName != '' OR LogAttributes['event.name'] != '') AS events,
       ` + doctorShared + `
FROM otel_logs
WHERE ` + doctorScope + `
GROUP BY service
ORDER BY service`

// doctorRead is what one service's rows say, before it is judged.
type doctorRead struct {
	spans, logs, errors, groupable, traced, groupableTraced, events int64
	versioned, inEnv                                                int64 // across spans and logs
	otherEnvs                                                       int
	otherEnv, sdkLanguage, osName                                   string
}

func runObsDoctor(ctx context.Context, d obsDeps, env string, o obsCommon) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsDoctorSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsDoctor, err)
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsDoctor, err) }
	if len(o.filters) > 0 {
		return fail(obsbackend.Wrong("--filter does not apply to obs doctor: a service is named by --service"))
	}
	n, err := o.narrow(d.Now())
	if err != nil {
		return fail(err)
	}
	b, _, err := o.open(ctx, d, env, "doctor")
	if err != nil {
		return fail(err)
	}
	doc := obsDoctorDoc{Scope: obsScope(b.Info(), n), Services: []obsDoctorService{},
		Summary: obsDoctorSummary{Tiers: map[string]int{}}}
	for _, name := range obsDoctorTierNames {
		doc.Summary.Tiers[name] = 0
	}

	reads := map[string]*doctorRead{}
	for _, st := range []struct {
		purpose, sql string
		fold         func(r *doctorRead, row func(string) any)
	}{
		{"doctor spans", doctorSpansSQL, foldDoctorSpans},
		{"doctor logs", doctorLogsSQL, foldDoctorLogs},
	} {
		res, err := b.Query(ctx, obsbackend.QueryRequest{Narrow: n, SQL: st.sql, Limit: obsquerySQLRows})
		if err != nil {
			return fail(err)
		}
		if n.Explain {
			for _, s := range res.Statements {
				s.Purpose = st.purpose
				doc.Statements = append(doc.Statements, s)
			}
			continue
		}
		if res.Truncated {
			return fail(obsbackend.Undetermined("the env has more than %d services in the window, so the read is partial; narrow it with --service", obsquerySQLRows))
		}
		idx := map[string]int{}
		for i, c := range res.Columns {
			idx[c.Name] = i
		}
		for _, row := range res.Rows {
			get := func(name string) any {
				if i, ok := idx[name]; ok && i < len(row) {
					return row[i]
				}
				return nil
			}
			svc, _ := get("service").(string)
			if svc == "" {
				continue
			}
			r := reads[svc]
			if r == nil {
				r = &doctorRead{}
				reads[svc] = r
			}
			st.fold(r, get)
		}
	}

	if !n.Explain {
		for _, svc := range sortedKeys(reads) {
			doc.Services = append(doc.Services, judgeDoctorService(svc, *reads[svc], env))
		}
		doc.Summary.Services = len(doc.Services)
		for _, s := range doc.Services {
			for tier := 0; tier <= s.Tier; tier++ {
				doc.Summary.Tiers[obsDoctorTierNames[tier]]++
			}
		}
		if len(doc.Services) == 0 {
			doc.Note = fmt.Sprintf("no spans or logs arrived from env %s between %s and %s", env,
				n.Range.From.UTC().Format(time.RFC3339), n.Range.To.UTC().Format(time.RFC3339))
			doc.Suggested = obsout.Suggest(
				obsout.Command("forge", "obs", "init", env),
				obsout.Command("forge", "obs", "doctor", env, "--since", "24h"))
		} else {
			doc.Suggested = doctorSuggestions(doc.Services, env)
		}
	}
	doc.Suggested = o.inst.carrySuggested(doc.Suggested)
	doc.Stamp(schemaObsDoctor, nil)
	if done, err := o.out.Emit(d.Stdout, obsDoctorSchema, doc, fields); done || err != nil {
		return err
	}
	if n.Explain {
		explainText(d.Stdout, doc.Statements)
		return nil
	}
	renderObsDoctor(d.Stdout, doc)
	return nil
}

// obsquerySQLRows bounds a doctor read: one row per service per statement.
const obsquerySQLRows = 1000

func foldDoctorSpans(r *doctorRead, get func(string) any) {
	r.spans += cellInt(get("spans"))
	foldDoctorShared(r, get)
}

func foldDoctorLogs(r *doctorRead, get func(string) any) {
	r.logs += cellInt(get("logs"))
	r.errors += cellInt(get("errors"))
	r.groupable += cellInt(get("errors_groupable"))
	r.traced += cellInt(get("errors_traced"))
	r.groupableTraced += cellInt(get("errors_groupable_traced"))
	r.events += cellInt(get("events"))
	foldDoctorShared(r, get)
}

func foldDoctorShared(r *doctorRead, get func(string) any) {
	r.versioned += cellInt(get("versioned"))
	r.inEnv += cellInt(get("in_env"))
	if c := int(cellInt(get("other_envs"))); c > r.otherEnvs {
		r.otherEnvs = c
	}
	if s, _ := get("other_env").(string); s != "" && r.otherEnv == "" {
		r.otherEnv = s
	}
	if s, _ := get("sdk_language").(string); s != "" && r.sdkLanguage == "" {
		r.sdkLanguage = s
	}
	if s, _ := get("os_name").(string); s != "" && r.osName == "" {
		r.osName = s
	}
}

// cellInt reads a count out of a result cell: ClickHouse's JSON numbers
// (json.Number, quoted 64-bit integers) or the control plane's float64.
func cellInt(v any) int64 {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, _ := t.Float64()
		return int64(f)
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	case string:
		if i, err := strconv.ParseInt(t, 10, 64); err == nil {
			return i
		}
		f, _ := strconv.ParseFloat(t, 64)
		return int64(f)
	}
	return 0
}

// judgeDoctorService turns what one service sent into its tiers, gaps and fixes.
func judgeDoctorService(service string, r doctorRead, env string) obsDoctorService {
	records := r.spans + r.logs
	s := obsDoctorService{
		Service: service, SDKLanguage: r.sdkLanguage, Missing: []obsDoctorGap{},
		Evidence: obsDoctorEvid{
			Spans: r.spans, Logs: r.logs, ErrorLogs: r.errors, ErrorLogsGroup: r.groupable, ErrorLogsTraced: r.traced,
			EventLogs: r.events, Records: records, RecordsWithVer: r.versioned, RecordsInEnv: r.inEnv, OtherEnvironments: r.otherEnvs,
		},
	}
	gap := func(tier int, code, message, fix string) {
		s.Missing = append(s.Missing, obsDoctorGap{Tier: tier, Code: code, Message: message, Fix: fix})
	}
	lang := obsDoctorLang(r.sdkLanguage, r.osName)

	s.Tiers.Traces = r.spans > 0
	switch {
	case r.spans == 0:
		gap(0, doctorNoTraces, fmt.Sprintf("%s sent %d log records but no spans", service, r.logs),
			"install the OpenTelemetry SDK's tracing and its OTLP trace exporter (the bootstrap file does both), and set OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	if strings.HasPrefix(service, "unknown_service") {
		gap(0, doctorUnnamedService, fmt.Sprintf("service.name is the SDK default %q, so every service of this app lands under one name", service),
			"set OTEL_SERVICE_NAME to one name per deployable (api, worker, web)")
	}

	s.Tiers.Issues = r.groupableTraced > 0
	switch {
	case r.logs == 0:
		gap(1, doctorNoLogs, fmt.Sprintf("%s sent %d spans but no log records: the logger is not bridged to OTLP logs", service, r.spans),
			"bridge the language's logger to OTLP (the bootstrap file does), so an exception logged by the app becomes an ERROR record")
	case r.errors == 0:
		gap(1, doctorNoErrorLogs, fmt.Sprintf("%d log records arrived but none at ERROR or above, so exception capture is unproven", r.logs),
			"log a handled exception with the logger's exception call (logger.exception, logger.error({ err }), Observability.record_exception) and read this again, or widen --since")
	default:
		if r.groupable == 0 {
			gap(1, doctorUngroupableErrors, fmt.Sprintf("%d ERROR records arrived, none with exception.type, code.function.name or error.group: issues can only group on the message text", r.errors),
				"log the exception object, not a formatted string, so the SDK records exception.type, exception.message and exception.stacktrace")
		}
		if r.traced == 0 {
			gap(1, doctorUntracedErrors, fmt.Sprintf("%d ERROR records arrived, none with a trace id: an issue cannot link to its trace", r.errors),
				"log inside the request's span (with its context), so the bridge stamps the active trace_id")
		} else if r.groupable > 0 && r.groupableTraced == 0 {
			gap(1, doctorUntracedErrors, "ERROR records with grouping attributes arrived, but none carries a trace id: an issue cannot link to its trace",
				"log the exception object inside the request's span (with its context), so the same ERROR record carries grouping attributes and the active trace_id")
		}
	}

	s.Tiers.Releases = records > 0 && r.versioned == records && r.inEnv == records
	if r.versioned < records {
		gap(2, doctorNoVersion, fmt.Sprintf("service.version is missing on %d of %d records", records-r.versioned, records),
			"set service.version to what you deploy (a git SHA or release tag from CI): SERVICE_VERSION, or service.version in OTEL_RESOURCE_ATTRIBUTES")
	}
	if r.inEnv < records {
		message := fmt.Sprintf("deployment.environment.name is not %q on %d of %d records", env, records-r.inEnv, records)
		if r.otherEnv != "" {
			message += fmt.Sprintf(" (%q arrives)", r.otherEnv)
		}
		gap(2, doctorWrongEnv, message,
			fmt.Sprintf("set deployment.environment.name=%s in this env's deploy (DEPLOYMENT_ENVIRONMENT, or OTEL_RESOURCE_ATTRIBUTES as `forge obs init %s` prints it)", env, env))
	}

	s.Tiers.Events = r.events > 0
	if r.events == 0 {
		gap(3, doctorNoEvents, "no log record carries event.name",
			"emit named events through the OpenTelemetry Logs API (an event is a log record with event.name); optional, for product and business events")
	}

	s.Tier = -1
	for tier, reached := range []bool{s.Tiers.Traces, s.Tiers.Issues, s.Tiers.Releases, s.Tiers.Events} {
		if !reached {
			break
		}
		s.Tier = tier
	}
	s.TierName = "no traces"
	if s.Tier >= 0 {
		s.TierName = obsDoctorTierNames[s.Tier]
	}
	s.Suggested = doctorServiceSuggestions(s, env, lang)
	return s
}

// obsDoctorLang is the `--lang` value for the SDK language a service reports
// in telemetry.sdk.language, "" when there is none for it. An Android app
// reports the Java SDK's "java"; its os.name says it is an app.
func obsDoctorLang(sdkLanguage, osName string) string {
	l := obssnippet.Canonical(sdkLanguage)
	if l == "java" && strings.EqualFold(osName, "android") {
		l = "android"
	}
	if _, ok := obssnippet.Get(l); ok {
		return l
	}
	return ""
}

// doctorServiceSuggestions are the commands that close s's gaps. The bootstrap
// is suggested in its offline form (no env): `forge obs init <env> --lang`
// would register the env and mint another ingest token on every run.
func doctorServiceSuggestions(s obsDoctorService, env, lang string) []string {
	codeGaps, attrGaps := false, false
	for _, g := range s.Missing {
		switch g.Code {
		case doctorNoTraces, doctorNoLogs, doctorNoErrorLogs, doctorUngroupableErrors, doctorUntracedErrors:
			codeGaps = true
		case doctorNoVersion, doctorWrongEnv, doctorUnnamedService:
			attrGaps = true
		}
	}
	var cmds []string
	switch {
	case lang != "" && codeGaps:
		init := []string{"forge", "obs", "init", "--lang", lang, "--write"}
		if obssnippet.ValidService(s.Service) {
			init = append(init, "--service", s.Service)
		}
		cmds = append(cmds, obsout.Command(init...))
	case codeGaps || attrGaps:
		cmds = append(cmds, obsout.Command(Name(), "skill", "load", "observability/monitoring-only"))
	}
	if codeGaps || attrGaps {
		cmds = append(cmds, obsout.Command("forge", "obs", "doctor", env, "--service", s.Service, "--since", "15m"))
	}
	return obsout.Suggest(cmds...)
}

// doctorSuggestions ranks the services' first fixes (the least advanced
// service first: its gap hides the most) and ends with the re-run that proves
// them.
func doctorSuggestions(services []obsDoctorService, env string) []string {
	ranked := append([]obsDoctorService(nil), services...)
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].Tier < ranked[j].Tier })
	var cmds []string
	gaps := false
	for _, s := range ranked {
		if len(s.Missing) > 0 {
			gaps = true
		}
		if len(s.Suggested) > 0 {
			cmds = append(cmds, s.Suggested[0])
		}
	}
	if len(cmds) > obsout.MaxSuggested-1 {
		cmds = cmds[:obsout.MaxSuggested-1]
	}
	if gaps {
		cmds = append(cmds, obsout.Command("forge", "obs", "doctor", env, "--since", "15m"))
	} else {
		cmds = append(cmds, obsout.Command("forge", "obs", "status", env))
	}
	return obsout.Suggest(cmds...)
}

func renderObsDoctor(w io.Writer, doc obsDoctorDoc) {
	if len(doc.Services) == 0 {
		fmt.Fprintln(w, doc.Note)
		for _, c := range doc.Suggested {
			fmt.Fprintf(w, "  %s\n", c)
		}
		return
	}
	mark := func(b bool) string {
		if b {
			return "yes"
		}
		return "-"
	}
	rows := make([][]string, 0, len(doc.Services))
	for _, s := range doc.Services {
		rows = append(rows, []string{s.Service, s.TierName, mark(s.Tiers.Traces), mark(s.Tiers.Issues), mark(s.Tiers.Releases), mark(s.Tiers.Events)})
	}
	obsout.Table(w, []string{"SERVICE", "TIER", "TRACES", "ISSUES", "RELEASES", "EVENTS"}, rows, 60)
	for _, s := range doc.Services {
		if len(s.Missing) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s:\n", s.Service)
		for _, g := range s.Missing {
			fmt.Fprintf(w, "  [%s] %s\n      fix: %s\n", obsDoctorTierLabel(g.Tier), g.Message, g.Fix)
		}
	}
	if len(doc.Suggested) > 0 {
		fmt.Fprintln(w, "\nnext:")
		for _, c := range doc.Suggested {
			fmt.Fprintf(w, "  %s\n", c)
		}
	}
}

func obsDoctorTierLabel(tier int) string { return obsDoctorTierNames[tier] }
