package cli

// `forge obs builds [env] --client <app>` — a mobile app's release health per
// build: crash-free sessions and users from its own telemetry, crash-free
// exits from MetricKit (pkg/obsquery/client_health.go).

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

const schemaObsBuilds = "forge.obs.builds/v1"

// obsBuildsSchema is the document `forge obs builds --json` writes, a public
// surface: fields are added, never renamed or removed, within v1.
var obsBuildsSchema = obsout.Schema{
	Name: schemaObsBuilds,
	Fields: []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.services", "scope.instance", "scope.instance.id", "scope.instance.label", "scope.instance.user",
		"query_mode", "app", "app.name", "app.platform", "app.app_id",
		"builds", "builds.build", "builds.version", "builds.sessions", "builds.crashed_sessions", "builds.crash_free_sessions",
		"builds.users", "builds.crashed_users", "builds.crash_free_users", "builds.crashes", "builds.errors",
		"builds.exits", "builds.crash_exits", "builds.crash_free_exits", "builds.payloads", "builds.first_seen", "builds.last_seen",
		"statements", "statements.purpose", "statements.sql", "statements.params.*",
		"suggested",
	},
}

// obsBuildDoc is one build. A crash-free rate is absent when there is nothing
// to divide by (no sessions, no user identity, no MetricKit exit): unknown is
// not 100%.
type obsBuildDoc struct {
	obsquery.ClientBuild
	CrashFreeSessions *float64 `json:"crash_free_sessions,omitempty"`
	CrashFreeUsers    *float64 `json:"crash_free_users,omitempty"`
	CrashFreeExits    *float64 `json:"crash_free_exits,omitempty"`
}

func buildDoc(b obsquery.ClientBuild) obsBuildDoc {
	d := obsBuildDoc{ClientBuild: b}
	if r, ok := b.CrashFreeSessions(); ok {
		d.CrashFreeSessions = &r
	}
	if r, ok := b.CrashFreeUsers(); ok {
		d.CrashFreeUsers = &r
	}
	if r, ok := b.CrashFreeExits(); ok {
		d.CrashFreeExits = &r
	}
	return d
}

// obsBuildsDoc is forge.obs.builds/v1.
type obsBuildsDoc struct {
	obsout.Head
	Scope      obsout.Scope           `json:"scope"`
	QueryMode  string                 `json:"query_mode"`
	App        obsbackend.ClientApp   `json:"app"`
	Builds     []obsBuildDoc          `json:"builds"`
	Statements []obsbackend.Statement `json:"statements,omitempty"`
	obsout.Page
	Suggested []string `json:"suggested,omitempty"`
}

type obsBuildsOpts struct {
	obsCommon
	client string
}

func newObsBuildsCmd() *cobra.Command {
	var o obsBuildsOpts
	cmd := &cobra.Command{
		Use:   "builds [env] --client <app>",
		Short: "A mobile app's crash-free sessions, users and exits per build",
		Long: `Read a mobile app's (forge.ClientApp's) release health per build, newest first:
its sessions and how many were crash-free, its users and how many were
crash-free, its crash and error records, and its process exits and how many
were no crash: MetricKit's on iOS, ApplicationExitInfo's on Android. [env] defaults to dev; --since defaults to 7d.

  ` + Name() + ` obs builds prod --client corewake-ios
  ` + Name() + ` obs builds prod --client corewake-android --since 30d --json

A build is the telemetry's app.build resource attribute (CFBundleVersion,
versionCode), else its service.version. A session is a session.id on the app's
records or spans (OpenTelemetry Android stamps one; opentelemetry-swift's
Sessions instrumentation does); a user is app.installation.id, else user.id.
A session is crashed when one of its log records is a crash: FATAL, or no
severity with exception.type, or the app.crash / device.crash event. MetricKit's
daily payloads count exits per build with no identity at all: crash exits are
abnormal, bad-access, illegal-instruction and watchdog exits; memory-pressure
and resource-limit kills are the system's and are not crashes. On Android,
each ApplicationExitInfo the app logs as an app.exit event is an exit of the
build in its app.exit.build: crash, crash_native, anr and
initialization_failure exits are crashes, the user's and the system's are not.

Newest first is by marketing version, then build, compared as numbers (10
after 9, 1.4.10 after 1.4.9). The marketing version is the version's part
before '+' (1.4.0+412 and MetricKit's 1.4.0 are both 1.4.0); the build is
app.build (MetricKit's app_build_version), else the service.version's part
after '+'. Each one's number is its leading digits joined by '.'; what follows
a '.' after it is an over-the-air update (412.<update id>), newer than the
bare build with the same numbers. So an old build still in use never reads as newer than its
successor. Updates of one build, and builds with no number, are ordered by
when each was first seen: its first record in the 90 days before the range's
end, which is first_seen (--json); a numbered build is newer than an
unnumbered one. The counts are the range's.

A rate is shown only when there is something to divide (CRASH-FREE "-" means
no sessions, no user identity or no process exit for that build). Crashes
are counted whatever their stack; obs client-symbols upload makes their
issues group by symbolicated frames.

` + obsBuildsSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsBuilds(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), o)
		},
	}
	o.register(cmd, 7*24*time.Hour, obsbackend.DefaultClientBuildsLimit)
	cmd.Flags().StringVar(&o.client, "client", "", "the app: its forge.ClientApp name (its service.name)")
	return cmd
}

func (o obsBuildsOpts) validate() error {
	if o.client == "" {
		return obsbackend.Wrong("--client names the app (its forge.ClientApp name, the service.name it reports under)")
	}
	if !checkinNameRE.MatchString(o.client) {
		return obsbackend.Wrong("--client %q must be lowercase letters, digits, '_', '.' and '-' (as forge.ClientApp.name)", o.client)
	}
	if len(o.services) > 0 {
		return obsbackend.Wrong("--service does not apply: --client names the app's service")
	}
	if o.out.Limit < 1 || o.out.Limit > obsbackend.MaxClientBuildsLimit {
		return obsbackend.Wrong("--limit must be 1-%d", obsbackend.MaxClientBuildsLimit)
	}
	return nil
}

func runObsBuilds(ctx context.Context, d obsDeps, env string, o obsBuildsOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsBuildsSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsBuilds, err)
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsBuilds, err) }
	if err := o.validate(); err != nil {
		return fail(err)
	}
	n, err := o.narrow(d.Now())
	if err != nil {
		return fail(err)
	}
	b, _, err := o.open(ctx, d, env, "builds")
	if err != nil {
		return fail(err)
	}
	app, ok := clientAppOf(o.facts.ClientApps, o.client)
	if !ok {
		app = obsbackend.ClientApp{Name: o.client}
	}
	res, err := obsbackend.ClientBuilds(ctx, b, obsbackend.ClientBuildsRequest{Narrow: n, App: o.client, Limit: o.out.Limit})
	if err != nil {
		return fail(err)
	}
	n.Services = []string{o.client}
	doc := obsBuildsDoc{Scope: obsScope(b.Info(), n), QueryMode: QueryModeStructured, App: app, Builds: []obsBuildDoc{}}
	for _, x := range res.Builds {
		doc.Builds = append(doc.Builds, buildDoc(x))
	}
	if n.Explain {
		doc.Statements = res.Statements
	}
	doc.Page = obsout.Page{Truncated: res.Truncated}
	doc.Suggested = o.inst.carrySuggested(buildsSuggestions(env, o.client, res.Builds))
	doc.Stamp(schemaObsBuilds, nil)
	if done, err := o.out.Emit(d.Stdout, obsBuildsSchema, doc, fields); done || err != nil {
		return err
	}
	if n.Explain {
		explainText(d.Stdout, res.Statements)
		return nil
	}
	renderBuilds(d.Stdout, doc)
	return nil
}

func buildsSuggestions(env, app string, builds []obsquery.ClientBuild) []string {
	out := []string{Name() + " obs issues " + env + " --service " + app}
	if len(builds) == 0 {
		out = append(out, Name()+" skill load observability/instrument")
	}
	return out
}

func renderBuilds(w io.Writer, doc obsBuildsDoc) {
	if len(doc.Builds) == 0 {
		fmt.Fprintf(w, "no telemetry from %s in the range: is the app sending to this env under service.name %s?\n", doc.App.Name, doc.App.Name)
		return
	}
	rate := func(r *float64) string {
		if r == nil {
			return "-"
		}
		return strconv.FormatFloat(*r*100, 'f', 2, 64) + "%"
	}
	n := func(v uint64) string { return strconv.FormatUint(v, 10) }
	rows := make([][]string, 0, len(doc.Builds))
	for _, b := range doc.Builds {
		exits := "-"
		if b.Exits > 0 {
			exits = strconv.FormatFloat(b.Exits, 'f', 0, 64)
		}
		rows = append(rows, []string{b.Build, b.Version, n(b.Sessions), rate(b.CrashFreeSessions), n(b.Users), rate(b.CrashFreeUsers),
			n(b.Crashes), n(b.Errors), exits, rate(b.CrashFreeExits)})
	}
	obsout.Table(w, []string{"BUILD", "VERSION", "SESSIONS", "CRASH-FREE", "USERS", "CRASH-FREE", "CRASHES", "ERRORS", "EXITS", "CRASH-FREE"}, rows, 40)
	if doc.Truncated {
		fmt.Fprintln(w, "(more builds: raise --limit)")
	}
}
