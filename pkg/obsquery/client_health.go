package obsquery

// Release health of a mobile app (forge.ClientApp), per build.
//
// An app is not judged by requests (it serves none) but by how many of its
// sessions, and of its users, ended in a crash: the crash-free rates a store
// console reports, here per build of the app. Two sources answer it, and both
// statements are sql panels over the exporter's tables with only the scope
// parameters ({from}, {to}, {env_ids}, {envs}, {services}), so the local
// ClickStack and the control plane's QueryPanel run them unchanged:
//
//   - ClientBuildsSQL counts SESSIONS from the app's own telemetry: every log
//     record and span carrying session.id (the OpenTelemetry Android agent
//     stamps it on everything; opentelemetry-swift's Sessions instrumentation
//     does too, and its KSCrash crash event carries the session it crashed
//     in), and a session is crashed when one of its log records is a crash
//     (ClientCrashSQL). Users are app.installation.id, else user.id.
//   - ClientExitsSQL counts EXITS: MetricKit's daily payloads (iOS, the
//     MXMetricPayload span opentelemetry-swift's MetricKitInstrumentation
//     writes), pre-aggregated per device and day, and Android's
//     ApplicationExitInfo records (app.exit), one per process exit. Neither
//     needs a session or user identity, and together they report a build's
//     crash-free exits.
//
// A build is app.build (the resource attribute: CFBundleVersion, versionCode),
// else service.version. Symbolication is not part of this: a crash counts
// whatever its stack.
//
// Builds are ordered newest first (CompareClientBuilds). A build's key is its
// marketing version (the version's part before '+': session telemetry names
// it 1.4.0+412, MetricKit 1.4.0) and its build (app.build or MetricKit's
// app_build_version, else the service.version's part after '+'). Each has a
// number: its leading dotted-number prefix, digit runs joined by '.' or '+' up
// to a '.', a '+' or the end (CFBundleShortVersionString and CFBundleVersion,
// versionName and versionCode), and the rest is its suffix (an over-the-air
// update's id: 412.<update id>). When both builds' marketing version and build
// have numbers, they decide: marketing version, then build (412 after 411, 10
// after 9, 1.4.10 after 1.4.9), however each build's telemetry came and went.
// Of equal numbers, a bare binary is older than its updates. Only then, or for
// identifiers with no number, does when each was first seen decide (an update
// id carries no order): its first record in the ClientChronologyDays before the
// range's end, not in the range, so an old build still in use does not read as
// newer because its first record in the range came later. First sightings
// cannot order builds older than the retained data, which is why the numbers
// come first. A numbered build is newer than an unnumbered one.

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Resource and record attributes the client statements read.
const (
	// ResourceKeyAppBuild is the build an app's telemetry comes from: iOS's
	// CFBundleVersion, Android's versionCode. Unset, the build is the
	// service.version.
	ResourceKeyAppBuild = "app.build"
	// AttrKeySessionID is the OpenTelemetry session id (semantic conventions
	// session.id), on a record or span, or on the resource.
	AttrKeySessionID = "session.id"
	// AttrKeyInstallationID is the semantic conventions' per-install id
	// (app.installation.id): a user, for an app that signs nobody in.
	AttrKeyInstallationID = "app.installation.id"
)

// ClientBuildSQL is the build a record of otel_logs or otel_traces belongs to.
const ClientBuildSQL = `if(ResourceAttributes['` + ResourceKeyAppBuild + `'] != '', ResourceAttributes['` + ResourceKeyAppBuild + `'], ResourceAttributes['service.version'])`

// ClientCrashSQL selects a crash among an app's log records: a FATAL record, a
// record of unspecified severity carrying exception.type (sqlCrash: how the
// OpenTelemetry Android agent and Swift's MetricKit and KSCrash
// instrumentations emit one), or the crash events by name (Android's app.crash,
// Swift's device.crash), whatever severity they were given.
const ClientCrashSQL = `(SeverityNumber >= 21 OR ` + sqlCrash + ` OR EventName IN ('app.crash', 'device.crash') OR LogAttributes['event.name'] IN ('app.crash', 'device.crash'))`

// clientEnvScope keeps the env's records: by reliant.env.id on Reliant Cloud
// (the gateway stamps it), by deployment.environment.name on a local stack,
// whose rows carry no id ({env_ids} holds the empty one, {envs} the name).
const clientEnvScope = `(empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id']))
    AND (ResourceAttributes['reliant.env.id'] != '' OR empty({envs:Array(String)}) OR has({envs:Array(String)}, ResourceAttributes['deployment.environment.name']))`

// clientWhere is the range, env and service scope of a client statement over
// a table whose time column is ts.
func clientWhere(ts string) string {
	return ts + ` >= {from:DateTime64(9)} AND ` + ts + ` < {to:DateTime64(9)}
    AND ` + clientEnvScope + `
    AND (empty({services:Array(String)}) OR has({services:Array(String)}, ServiceName))`
}

// ClientChronologyDays is how far before the range's end the client
// statements look for a build's first sighting (first_seen), whatever the
// range: telemetry is kept 30 days, so this reaches the start of the retained
// data.
const ClientChronologyDays = 90

// clientChronologyWhere is clientWhere from ClientChronologyDays before the
// range's end (or the range's start, if earlier) to its end.
func clientChronologyWhere(ts string) string {
	return ts + fmt.Sprintf(` >= least({from:DateTime64(9)}, {to:DateTime64(9)} - INTERVAL %d DAY) AND `, ClientChronologyDays) + ts + ` < {to:DateTime64(9)}
    AND ` + clientEnvScope + `
    AND (empty({services:Array(String)}) OR has({services:Array(String)}, ServiceName))`
}

// clientNumberRE captures an identifier's number: its leading digit runs
// joined by '.' or '+' (with an optional leading 'v'), ending at a '.', a '+'
// or the end, so 412.<update id> is 412 even when the id begins with digits
// (412.12345678-9abc-...). RE2, so ClickHouse's extract() captures the same
// prefix as Go.
const clientNumberRE = `^(v?[0-9]+(?:[.+][0-9]+)*)(?:$|[.+])`

var clientNumberPrefix = regexp.MustCompile(clientNumberRE)

// clientNumber is s's number (clientNumberRE), "" when it has none.
func clientNumber(s string) string {
	if m := clientNumberPrefix.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

// clientNumbersSQL is the numbers of a dotted-number expression, as
// clientNumbers reads them.
func clientNumbersSQL(expr string) string {
	return "arrayMap(x -> toUInt64OrZero(x), extractAll(" + expr + ", '[0-9]+'))"
}

// clientChronologyOrder is CompareClientBuilds as an ORDER BY, newest first,
// over the build, version and first_seen columns.
var clientChronologyOrder = func() string {
	// clientKey's parts: the marketing version before the version's '+',
	// the build after the build's '+' (all of it when it has none).
	plus := func(col string) string { return "position(" + col + ", '+')" }
	marketing := "if(" + plus("version") + " > 0, substring(version, 1, " + plus("version") + " - 1), version)"
	build := "if(" + plus("build") + " > 0, substring(build, " + plus("build") + " + 1), build)"
	number := func(expr string) string { return "extract(" + expr + ", '" + clientNumberRE + "')" }
	numbered := "(" + number(marketing) + " != '' AND " + number(build) + " != '')"
	nums := func(expr string) string {
		return "if(" + numbered + ", " + clientNumbersSQL(number(expr)) + ", emptyArrayUInt64())"
	}
	suffixed := "(" + numbered + " AND (" + number(marketing) + " != " + marketing + " OR " + number(build) + " != " + build + "))"
	return numbered + " DESC, " + nums(marketing) + " DESC, " + nums(build) + " DESC, " + suffixed + " DESC, first_seen DESC, build DESC"
}()

// ClientBuildsColumns names ClientBuildsSQL's select list, in order.
var ClientBuildsColumns = []string{"build", "version", "sessions", "crashed_sessions", "users", "crashed_users", "crashes", "errors", "first_seen", "last_seen"}

// ClientBuildsSQL is one row per build of the services in scope (the app)
// with telemetry in the range, newest first (CompareClientBuilds): its
// sessions and the crashed ones, its users and the crashed ones, its crash and
// error records in the range, when it was first seen (in the
// ClientChronologyDays before the range's end, not only in the range) and
// when it was last seen. A crash with no session id is a crash, not a session.
func ClientBuildsSQL() string {
	// The session and the user, from the record's attributes (attrs) or its
	// resource.
	session := func(attrs string) string {
		return fmt.Sprintf("if(%[1]s['%[2]s'] != '', %[1]s['%[2]s'], ResourceAttributes['%[2]s'])", attrs, AttrKeySessionID)
	}
	user := func(attrs string) string {
		return fmt.Sprintf("multiIf(%[1]s['%[2]s'] != '', %[1]s['%[2]s'], ResourceAttributes['%[2]s'] != '', ResourceAttributes['%[2]s'], %[1]s['user.id'] != '', %[1]s['user.id'], ResourceAttributes['user.id'])", attrs, AttrKeyInstallationID)
	}
	return `WITH recs AS (
  SELECT ` + ClientBuildSQL + ` AS build, ResourceAttributes['service.version'] AS version,
         ` + session("LogAttributes") + ` AS session, ` + user("LogAttributes") + ` AS user,
         ` + ClientCrashSQL + ` AS crash, SeverityNumber >= 17 AND NOT ` + ClientCrashSQL + ` AND NOT ` + sqlAppExit + ` AS error, Timestamp AS ts
  FROM otel_logs
  WHERE ` + clientWhere("Timestamp") + `
  UNION ALL
  SELECT ` + ClientBuildSQL + ` AS build, ResourceAttributes['service.version'] AS version,
         ` + session("SpanAttributes") + ` AS session, ` + user("SpanAttributes") + ` AS user,
         false AS crash, false AS error, Timestamp AS ts
  FROM otel_traces
  WHERE ` + clientWhere("Timestamp") + ` AND SpanName != 'MXMetricPayload'
),
seen AS (
  SELECT build, argMax(version, ts) AS version,
         uniqExactIf(session, session != '') AS sessions,
         uniqExactIf(session, session != '' AND crash) AS crashed_sessions,
         uniqExactIf(user, user != '') AS users,
         uniqExactIf(user, user != '' AND crash) AS crashed_users,
         countIf(crash) AS crashes,
         countIf(error) AS errors,
         max(ts) AS last_seen
  FROM recs
  WHERE build != ''
  GROUP BY build
),
born AS (
  SELECT build, min(ts) AS first_seen
  FROM (
    SELECT ` + ClientBuildSQL + ` AS build, Timestamp AS ts
    FROM otel_logs
    WHERE ` + clientChronologyWhere("Timestamp") + `
    UNION ALL
    SELECT ` + ClientBuildSQL + ` AS build, Timestamp AS ts
    FROM otel_traces
    WHERE ` + clientChronologyWhere("Timestamp") + ` AND SpanName != 'MXMetricPayload'
  )
  WHERE build != ''
  GROUP BY build
)
SELECT build, version, sessions, crashed_sessions, users, crashed_users, crashes, errors, first_seen, last_seen
FROM seen INNER JOIN born USING (build)
ORDER BY ` + clientChronologyOrder
}

// MetricKit's exit counts (MXAppExitMetric) as MetricKitInstrumentation names
// them, foreground and background. Two keys carry a '-' where the rest carry a
// '_' (opentelemetry-swift 2.x and 3.0): they are read as written.
var (
	// metricKitCrashExits are the exits that are the app's own failure: a
	// crash (bad access, illegal instruction, any other abnormal exit) or a
	// watchdog kill (a hang at launch or in a transition).
	metricKitCrashExits = []string{
		"foreground.abnormal_exit_count", "foreground.app_watchdog_exit_count", "foreground.bad_access_exit_count", "foreground.illegal_instruction_exit_count",
		"background.abnormal_exit_count", "background.app_watchdog_exit_count", "background.bad_access-exit_count", "background.illegal_instruction_exit_count",
	}
	// metricKitOtherExits are every other exit: normal ones, and the
	// system's own terminations (memory pressure, resource limits, a locked
	// file, a background task timeout), which are not crashes.
	metricKitOtherExits = []string{
		"foreground.normal_app_exit_count", "foreground.memory_resource_limit_exit-count",
		"background.normal_app_exit_count", "background.memory_pressure_exit_count", "background.cpu_resource_limit_exit_count",
		"background.memory_resource_limit_exit_count", "background.suspended_with_locked_file_exit_count", "background.background_task_assertion_timeout_exit_count",
	}
)

func metricKitSum(keys []string) string {
	s := ""
	for i, k := range keys {
		if i > 0 {
			s += " + "
		}
		s += "toFloat64OrZero(SpanAttributes['metrickit.app_exit." + k + "'])"
	}
	return "(" + s + ")"
}

// ClientExitsColumns names ClientExitsSQL's select list, in order.
var ClientExitsColumns = []string{"build", "version", "exits", "crash_exits", "payloads", "first_seen"}

// Android's ApplicationExitInfo, as the app logs it (the
// instrument/android/exits skill): one record per exit of the app's process,
// read at the next launch, with event name app.exit and the reason in
// app.exit.reason, by name (the REASON_ constant's suffix, lower case) or by
// number. The process that exited may have run an older build than the one
// that reports it, so the record names it in app.exit.build (from
// setProcessStateSummary), and the reporting build stands in when it does not.
const (
	// EventAppExit is the event name of an ApplicationExitInfo record.
	EventAppExit = "app.exit"
	// AttrKeyAppExitReason is its reason.
	AttrKeyAppExitReason = "app.exit.reason"
	// AttrKeyAppExitBuild is the build of the process that exited.
	AttrKeyAppExitBuild = "app.exit.build"
)

// androidCrashExitReasons are the ApplicationExitInfo reasons that are the
// app's own failure: a Java crash (REASON_CRASH, 4), a native crash
// (REASON_CRASH_NATIVE, 5), an ANR (REASON_ANR, 6) and a failed start
// (REASON_INITIALIZATION_FAILURE, 7). Every other reason (the user, the
// system reclaiming memory, an update, a permission change) is an exit, not
// a crash.
var androidCrashExitReasons = []string{"crash", "crash_native", "anr", "initialization_failure", "4", "5", "6", "7"}

// sqlAppExit selects an ApplicationExitInfo record: an exit of an earlier
// process, counted among the exits and never as an error of the build that
// reports it.
const sqlAppExit = `(EventName = '` + EventAppExit + `' OR LogAttributes['event.name'] = '` + EventAppExit + `')`

func sqlStringList(vals []string) string {
	q := make([]string, len(vals))
	for i, v := range vals {
		q[i] = "'" + v + "'"
	}
	return strings.Join(q, ", ")
}

// ClientExitsSQL is one row per build of the app's process exits in the
// range, newest first (CompareClientBuilds), from both platforms' own exit
// accounting:
//
//   - iOS: MetricKit's daily payloads, pre-aggregated per device and day (the
//     MXMetricPayload span); payloads counts them. The build is the payload's
//     own metadata (app_build_version, else latest_application_version), not
//     the resource's: a payload describes the previous day and may arrive
//     after an update.
//   - Android: one ApplicationExitInfo record per exit (EventAppExit), by
//     app.exit.build, else the reporting build.
//
// exits and crash_exits sum both; an app is one platform, and a React Native
// app reporting from both counts the exits of both. first_seen is the build's
// first exit record in the ClientChronologyDays before the range's end, and a
// build with no exit record in the range is no row.
func ClientExitsSQL() string {
	reason := "lower(LogAttributes['" + AttrKeyAppExitReason + "'])"
	return `SELECT build, anyIf(ver, in_range) AS version,
       sumIf(ex, in_range) AS exits,
       sumIf(crash, in_range) AS crash_exits,
       sumIf(pl, in_range) AS payloads,
       min(Timestamp) AS first_seen
FROM (
  SELECT if(SpanAttributes['metrickit.metadata.app_build_version'] != '', SpanAttributes['metrickit.metadata.app_build_version'], SpanAttributes['metrickit.latest_application_version']) AS build,
         SpanAttributes['metrickit.latest_application_version'] AS ver,
         ` + metricKitSum(metricKitCrashExits) + ` + ` + metricKitSum(metricKitOtherExits) + ` AS ex,
         ` + metricKitSum(metricKitCrashExits) + ` AS crash,
         toUInt64(1) AS pl,
         Timestamp >= {from:DateTime64(9)} AS in_range, Timestamp
  FROM otel_traces
  WHERE ` + clientChronologyWhere("Timestamp") + ` AND SpanName = 'MXMetricPayload'
  UNION ALL
  SELECT if(LogAttributes['` + AttrKeyAppExitBuild + `'] != '', LogAttributes['` + AttrKeyAppExitBuild + `'], ` + ClientBuildSQL + `) AS build,
         ResourceAttributes['service.version'] AS ver,
         toFloat64(1) AS ex,
         toFloat64(` + reason + ` IN (` + sqlStringList(androidCrashExitReasons) + `)) AS crash,
         toUInt64(0) AS pl,
         Timestamp >= {from:DateTime64(9)} AS in_range, Timestamp
  FROM otel_logs
  WHERE ` + clientChronologyWhere("Timestamp") + ` AND ` + sqlAppExit + `
)
GROUP BY build
HAVING build != '' AND countIf(in_range) > 0
ORDER BY ` + clientChronologyOrder
}

// ClientBuild is one build's row of ClientBuildsSQL, with ClientExitsSQL's
// figures for it when MetricKit reported any.
type ClientBuild struct {
	Build           string    `json:"build"`
	Version         string    `json:"version"`
	Sessions        uint64    `json:"sessions"`
	CrashedSessions uint64    `json:"crashed_sessions"`
	Users           uint64    `json:"users"`
	CrashedUsers    uint64    `json:"crashed_users"`
	Crashes         uint64    `json:"crashes"`
	Errors          uint64    `json:"errors"`
	FirstSeen       time.Time `json:"first_seen"`
	LastSeen        time.Time `json:"last_seen"`
	// Exits and CrashExits are the build's process exits and the crashes
	// among them: MetricKit's (iOS), summed over Payloads device-days, and
	// ApplicationExitInfo's (Android); zero when neither reported any.
	Exits      float64 `json:"exits,omitempty"`
	CrashExits float64 `json:"crash_exits,omitempty"`
	Payloads   uint64  `json:"payloads,omitempty"`
}

// CrashFreeSessions is the share of the build's sessions with no crash; ok is
// false when it has no sessions to judge.
func (b ClientBuild) CrashFreeSessions() (rate float64, ok bool) {
	return crashFree(float64(b.Sessions), float64(b.CrashedSessions))
}

// CrashFreeUsers is the share of the build's users with no crash; ok is false
// when no record named a user or an installation.
func (b ClientBuild) CrashFreeUsers() (rate float64, ok bool) {
	return crashFree(float64(b.Users), float64(b.CrashedUsers))
}

// CrashFreeExits is the share of the build's process exits (MetricKit,
// ApplicationExitInfo) that were no crash; ok is false when none was
// reported for the build.
func (b ClientBuild) CrashFreeExits() (rate float64, ok bool) {
	return crashFree(b.Exits, b.CrashExits)
}

func crashFree(total, crashed float64) (float64, bool) {
	if total <= 0 {
		return 0, false
	}
	if crashed > total {
		crashed = total
	}
	return 1 - crashed/total, true
}

// ParseClientBuilds reads ClientBuildsSQL's rows.
func ParseClientBuilds(rows Rows) ([]ClientBuild, error) {
	defer rows.Close()
	var out []ClientBuild
	for rows.Next() {
		var b ClientBuild
		if err := rows.Scan(&b.Build, &b.Version, &b.Sessions, &b.CrashedSessions, &b.Users, &b.CrashedUsers, &b.Crashes, &b.Errors, &b.FirstSeen, &b.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ClientExits is one build's row of ClientExitsSQL.
type ClientExits struct {
	Build, Version    string
	Exits, CrashExits float64
	Payloads          uint64
	// FirstSeen is when the build's first payload was seen, in the
	// ClientChronologyDays before the range's end.
	FirstSeen time.Time
}

// ParseClientExits reads ClientExitsSQL's rows.
func ParseClientExits(rows Rows) ([]ClientExits, error) {
	defer rows.Close()
	var out []ClientExits
	for rows.Next() {
		var e ClientExits
		if err := rows.Scan(&e.Build, &e.Version, &e.Exits, &e.CrashExits, &e.Payloads, &e.FirstSeen); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MergeClientExits adds MetricKit's figures to the builds they name, and adds
// a build only MetricKit reported (an app with MetricKit and no sessions) as
// its own row. A build both report was first seen at the earlier of the two
// sightings. The result is newest first (CompareClientBuilds).
func MergeClientExits(builds []ClientBuild, exits []ClientExits) []ClientBuild {
	at := map[string]int{}
	for i, b := range builds {
		at[b.Build] = i
	}
	for _, e := range exits {
		i, ok := at[e.Build]
		if !ok {
			builds = append(builds, ClientBuild{Build: e.Build, Version: e.Version, FirstSeen: e.FirstSeen})
			i = len(builds) - 1
			at[e.Build] = i
		}
		b := &builds[i]
		b.Exits, b.CrashExits, b.Payloads = e.Exits, e.CrashExits, e.Payloads
		if !e.FirstSeen.IsZero() && (b.FirstSeen.IsZero() || e.FirstSeen.Before(b.FirstSeen)) {
			b.FirstSeen = e.FirstSeen
		}
	}
	slices.SortStableFunc(builds, func(a, b ClientBuild) int { return CompareClientBuilds(b, a) })
	return builds
}

// CompareClientBuilds orders two builds of an app, negative when a is older
// than b, by clientKey: a build whose marketing version and build both have
// a number (clientNumberRE) is newer than one whose do not; between two
// numbered builds, the marketing version's numbers, then the build's (10
// after 9, 1.4.10 after 1.4.9), then a bare binary before its over-the-air
// updates (a suffix after the number); then when each was first seen; then
// the build's text. ClientBuildsSQL and ClientExitsSQL order their rows the
// same way, so a limit keeps the newest.
func CompareClientBuilds(a, b ClientBuild) int {
	ak, bk := clientKeyOf(a), clientKeyOf(b)
	byNumbers := 0
	if ak.numbered() && bk.numbered() {
		byNumbers = cmp.Or(
			slices.Compare(clientNumbers(ak.marketingNumber), clientNumbers(bk.marketingNumber)),
			slices.Compare(clientNumbers(ak.buildNumber), clientNumbers(bk.buildNumber)),
			compareBool(ak.suffixed(), bk.suffixed()),
		)
	}
	return cmp.Or(
		compareBool(ak.numbered(), bk.numbered()),
		byNumbers,
		a.FirstSeen.Compare(b.FirstSeen),
		cmp.Compare(a.Build, b.Build),
	)
}

// clientKey is what a build is ordered by. Session telemetry names the
// version 1.4.0+412 (the recipes' service.version) where MetricKit names it
// 1.4.0, so the marketing version is the version's part before '+'; the
// build is app.build (MetricKit's app_build_version), or, when that is
// unset and the build is the service.version, its part after '+'.
type clientKey struct {
	marketing, marketingNumber string
	build, buildNumber         string
}

func clientKeyOf(b ClientBuild) clientKey {
	marketing, _, _ := strings.Cut(b.Version, "+")
	build := b.Build
	if _, after, ok := strings.Cut(build, "+"); ok {
		build = after
	}
	return clientKey{marketing: marketing, marketingNumber: clientNumber(marketing), build: build, buildNumber: clientNumber(build)}
}

func (k clientKey) numbered() bool { return k.marketingNumber != "" && k.buildNumber != "" }

// suffixed: something follows a number, an over-the-air update's id.
func (k clientKey) suffixed() bool {
	return k.marketingNumber != k.marketing || k.buildNumber != k.build
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

var clientDigitRuns = regexp.MustCompile(`[0-9]+`)

// clientNumbers is a number's (clientNumber's) digit runs, as clientNumbersSQL
// reads them (a run too long for a uint64 is 0, as ClickHouse's
// toUInt64OrZero makes it).
func clientNumbers(s string) []uint64 {
	runs := clientDigitRuns.FindAllString(s, -1)
	out := make([]uint64, len(runs))
	for i, r := range runs {
		if n, err := strconv.ParseUint(r, 10, 64); err == nil {
			out[i] = n
		}
	}
	return out
}

// ClientCrashIssuesColumns names ClientCrashIssuesSQL's select list, in order.
var ClientCrashIssuesColumns = []string{"fingerprint", "build", "events", "first_seen", "title"}

// ClientCrashIssuesSQL is one row per (crash issue, build) of the app's crash
// records (ClientCrashSQL): how many of the issue's crashes each build had,
// and when first. fingerprint is the issue's grouping key: ServerFingerprintSQL,
// or IssueFingerprintSQL with the app's symbolicated stacks re-keyed (its
// parameters are then bound beside the scope's).
func ClientCrashIssuesSQL(fingerprint string) string {
	return `SELECT ` + fingerprint + ` AS fingerprint, ` + ClientBuildSQL + ` AS build, count() AS events,
       min(Timestamp) AS first_seen, argMax(` + ServerTitleSQL + `, Timestamp) AS title
FROM otel_logs
WHERE ` + clientWhere("Timestamp") + ` AND ` + ClientCrashSQL + ` AND NOT ` + sqlAppExit + `
GROUP BY fingerprint, build
HAVING build != ''
ORDER BY events DESC, fingerprint, build`
}

// ClientCrashIssueBuild is one row of ClientCrashIssuesSQL.
type ClientCrashIssueBuild struct {
	Fingerprint, Build string
	Events             uint64
	FirstSeen          time.Time
	Title              string
}

// ParseClientCrashIssues reads ClientCrashIssuesSQL's rows.
func ParseClientCrashIssues(rows Rows) ([]ClientCrashIssueBuild, error) {
	defer rows.Close()
	var out []ClientCrashIssueBuild
	for rows.Next() {
		var c ClientCrashIssueBuild
		if err := rows.Scan(&c.Fingerprint, &c.Build, &c.Events, &c.FirstSeen, &c.Title); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// NewCrashIssues are the crash issues build introduced: issues with crashes
// in build and in no build older than it, in the order every client read
// uses (CompareClientBuilds: marketing version and build numbers, then first
// sighting). builds is the app's builds over the same history (their Version
// and FirstSeen key the order); a build it does not list is taken as older,
// so an issue is called new only on evidence. The result is the build's rows,
// most events first; nil when builds does not list build.
func NewCrashIssues(rows []ClientCrashIssueBuild, builds []ClientBuild, build string) []ClientCrashIssueBuild {
	known := make(map[string]ClientBuild, len(builds))
	for _, b := range builds {
		known[b.Build] = b
	}
	judged, ok := known[build]
	if !ok {
		return nil
	}
	older := map[string]bool{}
	mine := map[string]ClientCrashIssueBuild{}
	for _, r := range rows {
		if r.Build == build {
			mine[r.Fingerprint] = r
			continue
		}
		if other, listed := known[r.Build]; !listed || CompareClientBuilds(other, judged) < 0 {
			older[r.Fingerprint] = true
		}
	}
	var out []ClientCrashIssueBuild
	for fp, r := range mine {
		if !older[fp] {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b ClientCrashIssueBuild) int {
		return cmp.Or(cmp.Compare(b.Events, a.Events), cmp.Compare(a.Fingerprint, b.Fingerprint))
	})
	return out
}
