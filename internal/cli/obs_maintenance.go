package cli

// `forge obs maintenance declare|list`: planned maintenance as the control
// plane's issues worker reads it, over IssuesService (forge #2337). Errors
// whose events all fall inside a declared window are attributed to it instead
// of opening or reopening an issue. `forge obs statuspage maintenance` is the
// other half: what an env's public status page says about planned downtime.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
)

const schemaObsMaintenance = "forge.obs.maintenance/v1"

// The statuses of a window, read from the clock.
const (
	maintenanceUpcoming = "upcoming"
	maintenanceActive   = "active"
	maintenanceEnded    = "ended"
)

var obsMaintenanceSchema = obsout.Schema{
	Name: schemaObsMaintenance,
	Fields: statusSchemaFieldsOf("windows", []string{
		"id", "env_id", "all_envs", "status", "starts_at", "ends_at", "reason", "created_by", "created_at",
	}, "action", "suggested"),
}

// obsMaintenanceWindowDoc is one declared window.
type obsMaintenanceWindowDoc struct {
	ID string `json:"id"`
	// EnvID is the environment it covers; absent when AllEnvs.
	EnvID   string `json:"env_id,omitempty"`
	AllEnvs bool   `json:"all_envs"`
	// Status is upcoming, active or ended, read from the clock.
	Status   string    `json:"status"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
	Reason   string    `json:"reason"`
	// CreatedBy is a user id, or a machine credential's id.
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at,omitzero"`
}

// obsMaintenanceDoc is the document of both verbs.
type obsMaintenanceDoc struct {
	obsout.Head
	Scope     obsout.Scope `json:"scope"`
	QueryMode string       `json:"query_mode"`
	// Action is declare or list.
	Action string `json:"action"`
	// Windows are the one declared, or those listed, earliest first.
	Windows   []obsMaintenanceWindowDoc `json:"windows"`
	Suggested []string                  `json:"suggested,omitempty"`
}

func maintenanceWindowDoc(w obsbackend.MaintenanceWindow, now time.Time) obsMaintenanceWindowDoc {
	status := maintenanceActive
	switch {
	case now.Before(w.StartsAt):
		status = maintenanceUpcoming
	case !now.Before(w.EndsAt):
		status = maintenanceEnded
	}
	return obsMaintenanceWindowDoc{
		ID: w.ID, EnvID: w.EnvID, AllEnvs: w.EnvID == "", Status: status, StartsAt: w.StartsAt, EndsAt: w.EndsAt,
		Reason: w.Reason, CreatedBy: w.CreatedBy, CreatedAt: w.CreatedAt,
	}
}

func newObsMaintenanceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "maintenance",
		Short: "Declare and list planned maintenance, so its errors open no issues",
		Long: `Declare and list planned maintenance: a database restart, a migration, a
failover drill. Server errors whose events all fall inside a declared window
are attributed to it: a new issue seen only inside it is ignored until the
window ends, and a resolved issue is not reopened. An error that goes on after
the window regresses as usual.

It silences no alert and publishes nothing. To tell the public about planned
downtime, draft it for the env's status page with
` + Name() + ` obs statuspage maintenance.

declare needs obs:triage and list obs:read (a person's ` + "`forge login`" + ` is elevated
as needed; a CI or agent token must carry the scope). A cloud env only: its
control plane groups the issues.

Exit codes: 1 the request is wrong; 2 forge could not look (no credential, an
unreachable control plane, or one that does not serve maintenance windows yet).`,
	}
	cmd.AddCommand(newObsMaintenanceDeclareCmd(), newObsMaintenanceListCmd())
	return cmdutil.StrictGroup(cmd)
}

// ── declare ─────────────────────────────────────────────────────────────

type obsMaintenanceDeclareOpts struct {
	obsStatusOutOpts
	from, to, reason string
	allEnvs          bool
}

func newObsMaintenanceDeclareCmd() *cobra.Command {
	return newObsMaintenanceDeclareCmdWith(defaultObsDeps)
}

func newObsMaintenanceDeclareCmdWith(deps obsDepsFunc) *cobra.Command {
	var o obsMaintenanceDeclareOpts
	cmd := &cobra.Command{
		Use:   "declare <env>",
		Short: "Declare planned maintenance on an env",
		Long: `Declare planned maintenance on an env, before it starts or while it runs.

--from and --to are RFC 3339 times or now. A window is at most 24 hours long
and ends in the future. It cannot be changed or withdrawn once declared, so
check its times; declaring it again adds a second window, which changes
nothing. --all-envs covers every environment of the env's organization, those
of its other projects included.

  ` + Name() + ` obs maintenance declare prod --from 2026-12-20T02:00:00Z --to 2026-12-20T03:00:00Z \
      --reason "Postgres minor version upgrade"

` + obsMaintenanceSchema.Help(),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsMaintenanceDeclare(cmd.Context(), deps(cmd), args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.from, "from", "", "when it starts: RFC 3339, or now (required)")
	f.StringVar(&o.to, "to", "", "when it ends: RFC 3339, at most 24 hours after --from (required)")
	f.StringVar(&o.reason, "reason", "", "what is planned, for whoever triages the issues (required)")
	f.BoolVar(&o.allEnvs, "all-envs", false, "cover every environment of the organization, not this one alone")
	o.register(cmd)
	return cmd
}

func (o obsMaintenanceDeclareOpts) request(now time.Time) (obsbackend.DeclareMaintenanceWindowRequest, error) {
	req := obsbackend.DeclareMaintenanceWindowRequest{AllEnvs: o.allEnvs, Reason: strings.TrimSpace(o.reason)}
	for _, f := range []struct {
		flag, given string
		at          *time.Time
	}{{"--from", o.from, &req.StartsAt}, {"--to", o.to, &req.EndsAt}} {
		if strings.TrimSpace(f.given) == "" {
			return req, obsbackend.Wrong("%s is required (an RFC 3339 time, or now)", f.flag)
		}
		t, err := maintenanceTime(f.flag, f.given, now)
		if err != nil {
			return req, err
		}
		*f.at = t
	}
	start, end := req.StartsAt.Format(time.RFC3339), req.EndsAt.Format(time.RFC3339)
	switch length := req.EndsAt.Sub(req.StartsAt); {
	case length <= 0:
		return req, obsbackend.Wrong("--to %s is not after --from %s", end, start)
	case length > obsbackend.MaxPlannedMaintenance:
		return req, obsbackend.Wrong("the window would last %s; planned maintenance is at most 24 hours", length)
	case !req.EndsAt.After(now):
		return req, obsbackend.Wrong("the window ended at %s: one that has ended changes nothing", end)
	}
	return req, statusText("--reason", req.Reason, obsbackend.MaxMaintenanceReason)
}

func runObsMaintenanceDeclare(ctx context.Context, d obsDeps, env string, o obsMaintenanceDeclareOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsMaintenance, err) }
	fields, err := o.out.Parsed(obsMaintenanceSchema)
	if err != nil {
		return fail(err)
	}
	req, err := o.request(d.Now())
	if err != nil {
		return fail(err)
	}
	cb, err := d.Cloud(ctx, env)
	if err != nil {
		return fail(err)
	}
	win, err := cb.DeclareMaintenanceWindow(ctx, req)
	if err != nil {
		return fail(err)
	}
	list := obsout.Command("forge", "obs", "maintenance", "list", env)
	doc := obsMaintenanceDoc{
		Scope: statusScope(d, cb), QueryMode: QueryModeStructured, Action: "declare",
		Windows: []obsMaintenanceWindowDoc{maintenanceWindowDoc(win, d.Now())}, Suggested: obsout.Suggest(list),
	}
	doc.Stamp(schemaObsMaintenance, nil)
	if done, err := o.out.Emit(d.Stdout, obsMaintenanceSchema, doc, fields); done || err != nil {
		return err
	}
	where := env
	if win.EnvID == "" {
		where = "every environment of the organization"
	}
	fmt.Fprintf(d.Stdout, "Declared maintenance %s on %s: %s to %s, %q\n", win.ID, where, statusTime(win.StartsAt), statusTime(win.EndsAt), win.Reason)
	fmt.Fprintln(d.Stdout, "Server errors seen only inside it open or reopen no issue. Alerts still fire, and nothing is public.")
	fmt.Fprintf(d.Stdout, "next: %s\n", list)
	return nil
}

// ── list ────────────────────────────────────────────────────────────────

type obsMaintenanceListOpts struct {
	obsStatusOutOpts
	since time.Duration
}

func newObsMaintenanceListCmd() *cobra.Command { return newObsMaintenanceListCmdWith(defaultObsDeps) }

func newObsMaintenanceListCmdWith(deps obsDepsFunc) *cobra.Command {
	var o obsMaintenanceListOpts
	cmd := &cobra.Command{
		Use:   "list <env>",
		Short: "List the planned maintenance that covers an env",
		Long: `List the planned maintenance that covers an env, earliest first: its own
windows and those declared for every environment of its organization. Without
--since, the ones that have not ended; --since 7d adds those that ended in the
last seven days.

  ` + Name() + ` obs maintenance list prod
  ` + Name() + ` obs maintenance list prod --since 7d --json

` + obsMaintenanceSchema.Help(),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsMaintenanceList(cmd.Context(), deps(cmd), args[0], o)
		},
	}
	obsDurationVar(cmd.Flags(), &o.since, "since", 0, "also list windows that ended this long ago or less: 24h, 7d (default: only those that have not ended)")
	o.register(cmd)
	return cmd
}

func runObsMaintenanceList(ctx context.Context, d obsDeps, env string, o obsMaintenanceListOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsMaintenance, err) }
	fields, err := o.out.Parsed(obsMaintenanceSchema)
	if err != nil {
		return fail(err)
	}
	if o.since < 0 {
		return fail(obsbackend.Wrong("--since %s is negative", o.since))
	}
	cb, err := d.Cloud(ctx, env)
	if err != nil {
		return fail(err)
	}
	now := d.Now().UTC()
	scope := statusScope(d, cb)
	var req obsbackend.ListMaintenanceWindowsRequest
	if o.since > 0 {
		req.Since = now.Add(-o.since)
		scope.From = req.Since
	}
	res, err := cb.ListMaintenanceWindows(ctx, req)
	if err != nil {
		return fail(err)
	}
	doc := obsMaintenanceDoc{Scope: scope, QueryMode: QueryModeStructured, Action: "list", Windows: []obsMaintenanceWindowDoc{}}
	for _, w := range res.Windows {
		doc.Windows = append(doc.Windows, maintenanceWindowDoc(w, now))
	}
	if o.since == 0 {
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "maintenance", "list", env, "--since", "7d"))
	}
	doc.Stamp(schemaObsMaintenance, nil)
	if done, err := o.out.Emit(d.Stdout, obsMaintenanceSchema, doc, fields); done || err != nil {
		return err
	}
	if len(doc.Windows) == 0 {
		if o.since == 0 {
			fmt.Fprintf(d.Stdout, "env %s has no upcoming or active maintenance (--since 7d adds what ended in the last seven days)\n", env)
		} else {
			fmt.Fprintf(d.Stdout, "env %s has no maintenance since %s\n", env, statusTime(req.Since))
		}
		return nil
	}
	rows := make([][]string, 0, len(doc.Windows))
	for _, w := range doc.Windows {
		covers := env
		if w.AllEnvs {
			covers = "every env"
		}
		rows = append(rows, []string{w.ID, w.Status, statusTime(w.StartsAt), statusTime(w.EndsAt), covers, w.Reason})
	}
	obsout.Table(d.Stdout, []string{"ID", "STATUS", "STARTS", "ENDS", "COVERS", "REASON"}, rows, 60)
	return nil
}
