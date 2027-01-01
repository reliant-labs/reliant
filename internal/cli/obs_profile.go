package cli

// `forge obs profile` — export an aggregated continuous profile from the
// local ClickStack's ClickHouse as pprof, speedscope JSON or collapsed stacks.
// `forge obs profile <env>` reads the env named, hosted included
// (obs_profile_env.go).
//
// HyperDX cannot draw flamegraphs, so for local development the profile is
// exported and opened in a tool that can: `go tool pprof -http=: profile.pb.gz`
// or speedscope. The query and the writers live in pkg/profilequery so a future
// console view reuses them; this file is only the CLI around them.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/clickstack"
	"github.com/reliant-labs/forge/pkg/profilequery"
)

func newObsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "obs",
		Short: "Ask what happened: logs, traces, endpoints, metrics, SQL, profiles and alerts",
		Long: `Ask what happened: logs, traces, endpoints, metrics, SQL, profiles and alerts.

Every verb reads, except these, which change state:
  obs init                                    registers envs and mints ingest tokens
  obs tokens create|rotate|revoke             an env's telemetry ingest tokens
  obs receivers create|delete|test            where the org's alerts are sent
  obs issue resolve|ignore|unresolve|assign|comment   an issue's triage state
  obs maintenance declare                     declares planned maintenance, whose errors open no issues
  obs dashboards add-panel                    writes a dashboard file in this checkout
  obs checkin                                 sends a heartbeat's check-in on the env's telemetry
  obs statuspage incident open|update|resolve drafts status page incidents (a person publishes)
  obs statuspage maintenance schedule|update|cancel  drafts status page maintenance windows

What a control-plane credential needs (a person's ` + "`forge login`" + ` is elevated as
needed; a CI or agent token must carry the scope):
  reads                    obs:read
  issue triage, and        obs:triage (obs:read does not imply it)
  maintenance declare
  status page drafts       status:write (a published maintenance window is a
                           person's to change, in the console)
  init, tokens, receivers  a person who is a member of the org holding the
                           obs:write permission; never a machine credential
                           for init and tokens`,
	}
	cmd.AddCommand(newObsProfileCmd())
	cmd.AddCommand(newObsAlertsCmd())
	cmd.AddCommand(newObsLogsCmd(), newObsTracesCmd(), newObsTraceCmd(), newObsEndpointsCmd(), newObsOpsCmd(), newObsBlastRadiusCmd(), newObsRemovedRPCsCmd(), newObsQueryCmd())
	cmd.AddCommand(newObsIssuesCmd(), newObsIssueCmd(), newObsMaintenanceCmd())
	cmd.AddCommand(newObsSessionsCmd(), newObsSessionCmd(), newObsUsersCmd(), newObsTrafficCmd(), newObsVitalsCmd(), newObsExperimentsCmd())
	cmd.AddCommand(newObsDoraCmd(), newObsSkewCmd())
	cmd.AddCommand(newObsCheckCmd(), newObsChangesCmd(), newObsSloCmd())
	cmd.AddCommand(newObsStatusCmd(), newObsDigestCmd(), newObsWorkloadsCmd(), newObsTelemetryCmd(), newObsDoctorCmd())
	cmd.AddCommand(newObsUptimeCmd())
	cmd.AddCommand(newObsMetricsGroupCmd())
	cmd.AddCommand(newObsDashboardsCmd())
	cmd.AddCommand(newObsInitCmd(), newObsTokensCmd(), newObsReceiversCmd())
	cmd.AddCommand(newObsCheckinCmd())
	cmd.AddCommand(newObsStatusPageCmd())
	cmd.AddCommand(newObsClientKeyCmd(), newObsBuildsCmd(), newObsClientSymbolsCmd())
	cmd.PersistentFlags().StringVar(&obsProjectFlag, "project", "",
		"the forge project name, for a repo with no forge.yaml (default: forge.yaml `name`)")
	cmd.PersistentFlags().StringVar(&obsControlPlaneFlag, "control-plane", "",
		"the control plane of a monitoring-only env (default: forge.yaml monitoring.control_plane, else Reliant's)")
	return cmdutil.StrictGroup(cmd)
}

type obsProfileOpts struct {
	service, sampleType, env string
	since                    time.Duration
	from, to                 string
	trace, span              string
	format, output           string
	printSQL, listServices   bool

	// pod reads one instance's samples (service.instance.id); before reads
	// the profile as it was at that time (RFC 3339); snapshots lists a
	// gauge's snapshots instead of reading a profile. typeSet is whether
	// --type was given (--snapshots defaults it to inuse_space).
	pod, before        string
	snapshots, typeSet bool

	// queryEnv is the [env] the command was given ("" with none): it reads
	// that env, and --sql prints the statement for `forge obs query <env>`.
	queryEnv string
}

func newObsProfileCmd() *cobra.Command {
	var o obsProfileOpts
	cmd := &cobra.Command{
		Use:   "profile [env]",
		Short: "Export an aggregated continuous profile as pprof, speedscope or collapsed stacks",
		Long: `Export the continuous profile an env collected, for a service over a time
range or for one trace.

Apps push a 5s CPU profile every 5 minutes, a live-heap and goroutine
snapshot every 2 hours, and both again when the process nears its memory
limit (a memory-pressure snapshot; pkg/observe, on by default whenever an
OTLP endpoint is set). A workload's forge.Profiling {goroutine_interval =
"5m"} captures goroutines more often; goroutine = False turns them off. They
land in ClickHouse;
HyperDX cannot draw flamegraphs, so this exports them:

  forge obs profile --service api --since 30m -o api.pb.gz
  go tool pprof -http=: api.pb.gz                  # flamegraph, top, source

  forge obs profile --service api --format speedscope -o api.speedscope.json
  #   open api.speedscope.json at https://www.speedscope.app

  forge obs profile --trace 0af7651916cd43dd8448eb211c80319c   # CPU burned inside one trace
  forge obs profile --service api --format folded | flamegraph.pl > api.svg

Which env. With no [env] it reads the local ClickStack, and --env filters its
samples by deployment.environment.name. With an [env] it reads that env where
its telemetry goes, as every other obs verb does: a local env's ClickStack
(only the env's samples), or a hosted env's control plane:

  forge obs profile prod --service api --since 6h -o api.pb.gz
  forge obs profile prod --service api --type inuse_space --format speedscope -o heap.json

A hosted profile is the control plane's flamegraph (the console's): the
heaviest 5000 stacks (a note says when there were more), no --span, and a
credential that is not bound to one environment. With --pod, --snapshots, or
--before on a gauge it is read through ` + "`forge obs query`" + `'s path instead
(the flamegraph has no instance), up to 10000 stacks or snapshots.

Sample types: cpu (nanoseconds), inuse_space / inuse_objects (live heap) and
goroutine by default, the goroutines at the heap cadence (an app on an older
pkg/observe sends goroutine only when its profiling block turns it on); alloc_space / alloc_objects only from
a workload whose profiling block turns them on (see forge skill load
observability/profiles).
CPU and the other accumulated types are summed over the range. The live heap
and the goroutines are gauges: each instance's newest snapshot in the range,
or, when the range holds none, the newest before it, so a range shorter than
the heap interval still shows the heap as last measured. Raw samples (so
--trace, --pod and the heap) are kept 24h; the per-minute aggregate behind
--since is kept 30 days.

One pod, one moment. --pod NAME reads one instance's samples alone (its
service.instance.id: the pod name on Kubernetes). --before T reads the profile
as it was at T, to the second: for a gauge (the live heap, the goroutines)
each instance's newest snapshot at or before T in the --since range ending at
T (the newest before it when the range holds none), so with --pod exactly
one, the nearest before T; for an accumulated type (cpu, ...) the --since range ending
at T. A gauge read with --pod or --before names on stderr the snapshots it
read: time, pod, how long before T, profile id. --snapshots lists a gauge's
snapshots in the range instead of reading a profile, one JSON object per line,
oldest first:

  {"time":"...","pod":"...","env":"...","type":"inuse_space","total":305522094,
   "unit":"bytes","stacks":136,"profile_id":"...","trigger":"interval"}

trigger is "memory_pressure" for a snapshot taken because the process neared
its memory limit, "interval" for a periodic one; --snapshots lists inuse_space
unless --type names another gauge. After an OOM kill, find the last heap the
killed pod sent, then read it:

  forge obs profile prod --service worker --type inuse_space --snapshots --since 6h
  forge obs profile prod --service worker --type inuse_space --pod worker-6bd9f45bb4-cvfw5 \
    --before 2026-12-17T03:32:51Z --format folded | head

--sql prints the query instead of running it. With no [env], with its
parameters, for clickhouse-client against the ClickStack. With an [env], in
` + "`forge obs query`" + `'s parameters over the unqualified profile tables
(otel_profiles, profile_samples_1m, profile_stacks), so it runs against that
env, hosted or local, and the command to run it is printed on stderr:

  forge obs profile prod --service api --sql > profile.sql
  forge obs query prod --sql-file profile.sql --service api --since 1h

--trace finds samples only when a CPU capture (5s of every 5 minutes) overlapped
the trace, so most traces have none. To find the traces that do:

  forge obs query dev --sql "SELECT TraceId, ServiceName, count() AS n FROM otel_profiles
    WHERE TraceId != '' AND Timestamp > now() - INTERVAL 1 HOUR GROUP BY TraceId, ServiceName ORDER BY n DESC LIMIT 20"

With no [env], needs the local ClickStack running (` + "`forge env up`" + `).`,
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.typeSet = cmd.Flags().Changed("type")
			if len(args) == 0 {
				return runObsProfile(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), o, defaultProfileRunner)
			}
			// The profile is written to the command's own writers: a pprof is
			// binary, and the obs deps' writers sanitize text for a terminal.
			return runObsProfileEnv(cmd.Context(), defaultObsDeps(cmd), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], o, pgoLocalRunner)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.service, "service", "", "service.name to export (default: the only service that sent profiles)")
	f.StringVar(&o.sampleType, "type", "cpu", "sample type: cpu, alloc_space, inuse_space, alloc_objects, inuse_objects, goroutine")
	f.StringVar(&o.env, "env", "", "only samples from this deployment.environment.name of the local ClickStack read with no [env]. A FILTER, not the backend: to read a hosted env, name it as [env]")
	obsDurationVar(f, &o.since, "since", time.Hour, "how far back to read (ignored with --from)")
	f.StringVar(&o.from, "from", "", "range start, RFC 3339")
	f.StringVar(&o.to, "to", "", "range end, RFC 3339 (default now)")
	f.StringVar(&o.trace, "trace", "", "export only samples linked to this trace id (raw tier, last 24h)")
	f.StringVar(&o.span, "span", "", "narrow --trace to one span id (not on a hosted env)")
	f.StringVar(&o.format, "format", "pprof", "pprof | speedscope | folded")
	f.StringVarP(&o.output, "output", "o", "", "write to this file instead of stdout")
	f.BoolVar(&o.printSQL, "sql", false, "print the query and its parameters instead of running it (with [env]: for forge obs query <env> --sql-file)")
	f.BoolVar(&o.listServices, "list", false, "list the services that sent profiles in the range")
	f.StringVar(&o.pod, "pod", "", "only this instance's samples: its service.instance.id, the pod name on Kubernetes (raw tier, last 24h)")
	f.StringVar(&o.before, "before", "", "the profile as it was at this time, RFC 3339: a gauge's newest snapshot at or before it, else the range ending at it (not with --to)")
	f.BoolVar(&o.snapshots, "snapshots", false, "list a gauge type's snapshots in the range (default type inuse_space), one JSON object per line, oldest first")
	return cmd
}

// profileRunner runs one ClickHouse statement with bound parameters and returns
// its JSONEachRow output. A seam so the command is testable without docker.
type profileRunner func(ctx context.Context, sql string, params map[string]string) ([]byte, error)

// defaultProfileRunner runs the statement inside the clickstack container with
// the credentials it already holds. The SQL and every parameter travel as
// positional arguments of `sh -c`, never interpolated into the script.
func defaultProfileRunner(ctx context.Context, sql string, params map[string]string) ([]byte, error) {
	dir, err := requireProjectDir("obs profile")
	if err != nil {
		return nil, err
	}
	// The local stack is the dev env's unless only another env's is running
	// from this checkout (localClickstackComposeArgs picks that one).
	args := append(localClickstackComposeArgs(ctx, dir, "dev"), "exec", "-T", clickstack.Service, "sh", "-c",
		`q="$1"; shift; exec clickhouse-client -u "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --query "$q" "$@"`,
		"sh", sql)
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--param_"+k+"="+params[k])
	}
	out, err := doctorCompose(ctx, dir, args...)
	if err != nil {
		if strings.Contains(err.Error(), "is not running") || strings.Contains(err.Error(), "no such service") {
			return nil, fmt.Errorf("the local ClickStack is not running — start it with `forge env up`: %w", err)
		}
		return nil, err
	}
	return out, nil
}

func runObsProfile(ctx context.Context, stdout, stderr io.Writer, o obsProfileOpts, run profileRunner) error {
	o = profileOptsDefaults(o)
	if err := checkProfileOpts(o); err != nil {
		return err
	}
	from, to, err := profileRange(o, time.Now())
	if err != nil {
		return err
	}
	q := profilequery.Query{Service: o.service, SampleType: o.sampleType, Env: o.env, From: from, To: to, TraceID: o.trace, SpanID: o.span, Instance: o.pod}

	if o.listServices {
		out, err := run(ctx, profilequery.ServicesSQL, map[string]string{"from": fmt.Sprint(from.Unix()), "to": fmt.Sprint(to.Unix())})
		if err != nil {
			return err
		}
		fmt.Fprint(stdout, string(out))
		return nil
	}

	if q.Service == "" && q.TraceID == "" {
		svc, err := soleProfiledService(ctx, run, from, to)
		if err != nil {
			return err
		}
		q.Service = svc
	}
	if o.printSQL && o.queryEnv != "" {
		return printObsQueryProfileSQL(stdout, stderr, o, q)
	}
	sql, params := profileStatement(o, q)
	if o.printSQL {
		fmt.Fprintln(stdout, sql)
		keys := make([]string, 0, len(params))
		for k := range params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(stdout, "-- {%s} = %q\n", k, params[k])
		}
		return nil
	}
	return readProfile(ctx, stdout, stderr, o, q, func(ctx context.Context, _ profilequery.Query, sql string, params map[string]string) ([]byte, error) {
		return run(ctx, sql, params)
	})
}

// profileOptsDefaults fills what depends on other flags: --snapshots lists
// inuse_space unless --type was given.
func profileOptsDefaults(o obsProfileOpts) obsProfileOpts {
	if o.snapshots && (!o.typeSet || o.sampleType == "") {
		o.sampleType = "inuse_space"
	}
	return o
}

// checkProfileOpts refuses flag combinations that cannot be read.
func checkProfileOpts(o obsProfileOpts) error {
	if o.span != "" && o.trace == "" {
		return fmt.Errorf("--span needs --trace")
	}
	if o.pod != "" {
		if !profileInstanceRe.MatchString(o.pod) {
			return fmt.Errorf("--pod %q is not an instance id (a pod name: letters, digits, '.', '_', ':', '-')", o.pod)
		}
		if o.trace != "" {
			return fmt.Errorf("--pod and --trace: a trace's samples are read wherever it ran; drop --pod")
		}
	}
	if o.before != "" {
		if _, err := time.Parse(time.RFC3339, o.before); err != nil {
			return fmt.Errorf("--before: %w", err)
		}
		if o.to != "" {
			return fmt.Errorf("--before and --to both end the range; give one (--before T reads a gauge's snapshot at or before T, and the range ending at T otherwise)")
		}
		if o.trace != "" {
			return fmt.Errorf("--before and --trace: a trace's samples are read whenever they were taken; drop --before")
		}
	}
	if o.snapshots {
		if o.trace != "" || o.listServices {
			return fmt.Errorf("--snapshots lists one service's snapshots; it does not take --trace or --list")
		}
		if !profilequery.IsSnapshot(o.sampleType) {
			return fmt.Errorf("--snapshots lists the snapshots of a gauge type (inuse_space, inuse_objects, goroutine); --type %s is accumulated over time, so it has none", o.sampleType)
		}
	}
	switch o.format {
	case "pprof", "speedscope", "folded":
	default:
		return fmt.Errorf("--format %q: want pprof, speedscope or folded", o.format)
	}
	return nil
}

// noProfileSamples is the error of a read that found no stacks.
func noProfileSamples(o obsProfileOpts, q profilequery.Query) error {
	what := fmt.Sprintf("service %q, type %s, since %s", q.Service, q.SampleType, q.From.Format(time.RFC3339))
	if q.TraceID != "" {
		what = "trace " + q.TraceID
	}
	list := "forge obs profile --list"
	if o.queryEnv != "" {
		list = "forge obs profile " + o.queryEnv + " --list"
	}
	return fmt.Errorf("no profile samples for %s. Apps push a CPU profile about every five minutes by default (the first between ~1 and 5 minutes after start; FORGE_PROFILES_CPU_INTERVAL changes it), and a trace only collects CPU samples when its spans ran for tens of milliseconds; check `%s`", what, list)
}

// writeProfile writes prof in o's format to -o, or to stdout.
func writeProfile(stdout, stderr io.Writer, o obsProfileOpts, prof profilequery.Profile) (retErr error) {
	var w io.Writer = stdout
	if o.output != "" {
		f, err := os.Create(o.output)
		if err != nil {
			return err
		}
		defer func() {
			if cerr := f.Close(); cerr != nil && retErr == nil {
				retErr = cerr
			}
		}()
		w = f
	} else if o.format == "pprof" {
		if f, ok := stdout.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			return fmt.Errorf("refusing to write a binary pprof profile to a terminal; use -o FILE or pipe it")
		}
	}
	var err error
	switch o.format {
	case "pprof":
		err = prof.Pprof(w)
	case "speedscope":
		err = prof.Speedscope(w)
	default:
		err = prof.Folded(w)
	}
	if err != nil {
		return err
	}
	if o.output != "" {
		fmt.Fprintf(stderr, "wrote %s: %d stacks, total %d %s (%s)\n", o.output, len(prof.Stacks), prof.Total(), prof.Unit, o.format)
		if o.format == "pprof" {
			fmt.Fprintf(stderr, "open it:  go tool pprof -http=: %s\n", o.output)
		}
	}
	return nil
}

func profileRange(o obsProfileOpts, now time.Time) (time.Time, time.Time, error) {
	to := now
	if o.before != "" {
		t, err := time.Parse(time.RFC3339, o.before)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("--before: %w", err)
		}
		// To the second; a gauge's snapshot AT T (within its second) is
		// read, so the range ends one second later.
		to = t.Truncate(time.Second)
		if profilequery.IsSnapshot(o.sampleType) {
			to = to.Add(time.Second)
		}
	}
	if o.to != "" {
		t, err := time.Parse(time.RFC3339, o.to)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("--to: %w", err)
		}
		to = t
	}
	from := to.Add(-o.since)
	if o.from != "" {
		t, err := time.Parse(time.RFC3339, o.from)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("--from: %w", err)
		}
		from = t
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, fmt.Errorf("the range is empty: from %s is not before to %s", from.Format(time.RFC3339), to.Format(time.RFC3339))
	}
	return from, to, nil
}

func soleProfiledService(ctx context.Context, run profileRunner, from, to time.Time) (string, error) {
	out, err := run(ctx, profilequery.ServicesSQL, map[string]string{"from": fmt.Sprint(from.Unix()), "to": fmt.Sprint(to.Unix())})
	if err != nil {
		return "", err
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if i := strings.Index(line, `"service":"`); i >= 0 {
			rest := line[i+len(`"service":"`):]
			if j := strings.Index(rest, `"`); j >= 0 {
				names = append(names, rest[:j])
			}
		}
	}
	return soleService(names, from)
}

// soleService is the one service that sent profiles since from, or an error
// that says why there is not one.
func soleService(names []string, from time.Time) (string, error) {
	switch len(names) {
	case 0:
		return "", fmt.Errorf("no service has sent profiles since %s; apps push about every five minutes by default once an OTLP endpoint is set (OTEL_PROFILES_EXPORTER=none turns it off)", from.Format(time.RFC3339))
	case 1:
		return names[0], nil
	}
	return "", fmt.Errorf("several services sent profiles; pick one with --service: %s", strings.Join(names, ", "))
}

// profileReader runs one of pkg/profilequery's statements, built for q, and
// returns its rows as JSONEachRow: the local ClickStack binds params; a
// hosted env runs it through `forge obs query`'s path (obsQueryProfileReader).
type profileReader func(ctx context.Context, q profilequery.Query, sql string, params map[string]string) ([]byte, error)

// profileStatement is the statement o reads for q: the snapshots listing
// with --snapshots, the profile otherwise.
func profileStatement(o obsProfileOpts, q profilequery.Query) (string, map[string]string) {
	if o.snapshots {
		return q.SnapshotsSQL()
	}
	return q.SQL()
}

// readsSnapshots reports whether o reads a gauge snapshot by snapshot: with
// --pod or --before, the snapshots read are picked first and named on stderr.
func readsSnapshots(o obsProfileOpts) bool {
	return profilequery.IsSnapshot(o.sampleType) && o.trace == "" && (o.pod != "" || o.before != "")
}

// readProfile reads q's profile (or, with --snapshots, its snapshots) and
// writes it.
func readProfile(ctx context.Context, stdout, stderr io.Writer, o obsProfileOpts, q profilequery.Query, read profileReader) error {
	if o.snapshots {
		return listProfileSnapshots(ctx, stdout, stderr, o, q, read)
	}
	if readsSnapshots(o) {
		return readProfileSnapshots(ctx, stdout, stderr, o, q, read)
	}
	sql, params := q.SQL()
	raw, err := read(ctx, q, sql, params)
	if err != nil {
		return err
	}
	prof, err := profilequery.Parse(bytes.NewReader(raw), q)
	if err != nil {
		return err
	}
	if len(prof.Stacks) == 0 {
		return noProfileSamples(o, q)
	}
	return writeProfile(stdout, stderr, o, prof)
}

// readProfileSnapshots reads a gauge as the snapshots q's range shows (each
// instance's newest, profilequery.NewestSnapshots), names them on stderr, and
// writes their stacks: the snapshots are listed over the lookback first, so
// what is named is exactly what is read.
func readProfileSnapshots(ctx context.Context, stdout, stderr io.Writer, o obsProfileOpts, q profilequery.Query, read profileReader) error {
	list := q
	list.From = q.To.Add(-profilequery.SnapshotLookback)
	sql, params := list.SnapshotsSQL()
	raw, err := read(ctx, list, sql, params)
	if err != nil {
		return err
	}
	all, err := profilequery.ParseSnapshots(bytes.NewReader(raw), q.SampleType)
	if err != nil {
		return err
	}
	picked := profilequery.NewestSnapshots(all, q.From, q.To)
	if len(picked) == 0 {
		return noProfileSnapshots(o, q)
	}
	ref, refName := time.Now(), "ago"
	if o.before != "" {
		ref, _ = time.Parse(time.RFC3339, o.before)
		refName = "before " + ref.UTC().Format(time.RFC3339)
	}
	stacks := q
	stacks.From = picked[0].Time.Truncate(time.Second)
	stacks.To = picked[len(picked)-1].Time.Truncate(time.Second).Add(time.Second)
	for _, s := range picked {
		stacks.ProfileIDs = append(stacks.ProfileIDs, s.ProfileID)
		fmt.Fprintf(stderr, "snapshot %s  pod %s  %s %s  profile %s  (%d %s, %s)\n",
			s.Time.Format(time.RFC3339Nano), s.Instance, ref.Sub(s.Time).Round(time.Second), refName, s.ProfileID, s.Total, s.Unit, s.Trigger)
	}
	sql, params = stacks.SQL()
	if raw, err = read(ctx, stacks, sql, params); err != nil {
		return err
	}
	prof, err := profilequery.Parse(bytes.NewReader(raw), stacks)
	if err != nil {
		return err
	}
	if len(prof.Stacks) == 0 {
		return noProfileSamples(o, q)
	}
	return writeProfile(stdout, stderr, o, prof)
}

// profileSnapshotLine is one line of --snapshots: a public --json shape.
type profileSnapshotLine struct {
	Time      string `json:"time"`
	Pod       string `json:"pod"`
	Env       string `json:"env"`
	Type      string `json:"type"`
	Total     int64  `json:"total"`
	Unit      string `json:"unit"`
	Stacks    int64  `json:"stacks"`
	ProfileID string `json:"profile_id"`
	Trigger   string `json:"trigger"`
}

// listProfileSnapshots writes --snapshots: q's snapshots in the range, one
// JSON object per line, oldest first.
func listProfileSnapshots(ctx context.Context, stdout, stderr io.Writer, o obsProfileOpts, q profilequery.Query, read profileReader) (retErr error) {
	sql, params := q.SnapshotsSQL()
	raw, err := read(ctx, q, sql, params)
	if err != nil {
		return err
	}
	snaps, err := profilequery.ParseSnapshots(bytes.NewReader(raw), q.SampleType)
	if err != nil {
		return err
	}
	w := stdout
	if o.output != "" {
		f, err := os.Create(o.output)
		if err != nil {
			return err
		}
		defer func() {
			if cerr := f.Close(); cerr != nil && retErr == nil {
				retErr = cerr
			}
		}()
		w = f
	}
	enc := json.NewEncoder(w)
	for _, s := range snaps {
		if err := enc.Encode(profileSnapshotLine{
			Time: s.Time.Format(time.RFC3339Nano), Pod: s.Instance, Env: s.Env, Type: s.SampleType,
			Total: s.Total, Unit: s.Unit, Stacks: s.Stacks, ProfileID: s.ProfileID, Trigger: s.Trigger,
		}); err != nil {
			return err
		}
	}
	if len(snaps) == 0 {
		fmt.Fprintf(stderr, "no %s snapshots of service %q%s from %s to %s\n", q.SampleType, q.Service, podClause(q), q.From.Format(time.RFC3339), q.To.Format(time.RFC3339))
	}
	return nil
}

// noProfileSnapshots is the error of a snapshot read that found none.
func noProfileSnapshots(o obsProfileOpts, q profilequery.Query) error {
	env := ""
	if o.queryEnv != "" {
		env = " " + o.queryEnv
	}
	at := q.To.Format(time.RFC3339)
	if o.before != "" {
		at = "or at " + o.before
	}
	return fmt.Errorf("no %s snapshot of service %q%s before %s within %s (the raw tier's retention); list them: forge obs profile%s --service %s --type %s --snapshots --since 24h",
		q.SampleType, q.Service, podClause(q), at, strings.TrimSuffix(profilequery.SnapshotLookback.String(), "0m0s"), env, q.Service, q.SampleType)
}

func podClause(q profilequery.Query) string {
	if q.Instance == "" {
		return ""
	}
	return fmt.Sprintf(", pod %q,", q.Instance)
}
