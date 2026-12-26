package cli

// `forge obs statuspage maintenance schedule|update|cancel|list`: an env's
// planned downtime on its status page, over control-plane StatusService
// (forge docs/proposals/status-page.md §3, §4 "Maintenance" and §8). As with
// incidents, forge DRAFTS: a window scheduled here is a draft with a draft
// first update, and nothing is public until a person publishes that update in
// the console. While a window is unpublished, its title, times and
// components are changed or it is cancelled from here; once published, only a
// person in a browser session of the console may (the control plane refuses
// any CLI credential, reason "console_session_required"). Updates of a
// published window are still drafted from here.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
)

const (
	schemaObsStatusMaintenance  = "forge.obs.statuspage.maintenance/v1"
	schemaObsStatusMaintenances = "forge.obs.statuspage.maintenances/v1"

	// statusTimeLayout is how a human view prints a window's times.
	statusTimeLayout = "2006-01-02 15:04Z"
)

// statusMaintenanceFields are the selectable paths of one maintenance
// window, under its parent ("maintenance").
var statusMaintenanceFields = []string{
	"id", "title", "status", "public", "components", "starts_at", "ends_at", "cancelled_at", "published_at",
	"drafts_pending", "revision", "created_by_kind", "silence_alerts", "silenced", "silence_error",
	"updates", "updates.id", "updates.status", "updates.state", "updates.body", "updates.author_kind",
	"updates.created_at", "updates.published_at", "updates.hidden_at",
}

var obsStatusMaintenanceSchema = obsout.Schema{
	Name: schemaObsStatusMaintenance,
	Fields: statusSchemaFieldsOf("maintenance", statusMaintenanceFields,
		"action", "changed", "update_id", "publish", "publish.where", "publish.url", "suggested"),
}

var obsStatusMaintenancesSchema = obsout.Schema{
	Name:   schemaObsStatusMaintenances,
	Fields: statusSchemaFieldsOf("maintenance", statusMaintenanceFields, "include_past", "suggested"),
}

// obsStatusMaintenanceDoc is one maintenance window.
type obsStatusMaintenanceDoc struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Status is scheduled, in_progress or completed, read from the clock, or
	// cancelled; a draft window has one too (Public says whether it shows).
	Status string `json:"status"`
	// Public reports whether the public page shows it.
	Public      bool      `json:"public"`
	Components  []string  `json:"components"`
	StartsAt    time.Time `json:"starts_at,omitzero"`
	EndsAt      time.Time `json:"ends_at,omitzero"`
	CancelledAt time.Time `json:"cancelled_at,omitzero"`
	// PublishedAt is when a person published it; absent while a draft.
	PublishedAt   time.Time `json:"published_at,omitzero"`
	DraftsPending int       `json:"drafts_pending"`
	// Revision is what a write names as the revision it read.
	Revision      int64  `json:"revision"`
	CreatedByKind string `json:"created_by_kind,omitempty"`
	// SilenceAlerts reports whether publishing it silences its components'
	// uptime alerts for the window; Silenced whether a silence is in force,
	// and SilenceError why the last attempt to silence failed.
	SilenceAlerts bool   `json:"silence_alerts"`
	Silenced      bool   `json:"silenced"`
	SilenceError  string `json:"silence_error,omitempty"`
	// Updates are every update, oldest first, drafts included; an update's
	// status is the step it announces.
	Updates []obsStatusUpdateDoc `json:"updates"`
}

// obsStatusMaintenanceWriteDoc is the document of schedule, update and
// cancel.
type obsStatusMaintenanceWriteDoc struct {
	obsout.Head
	Scope     obsout.Scope `json:"scope"`
	QueryMode string       `json:"query_mode"`
	// Action is schedule, update or cancel.
	Action      string                  `json:"action"`
	Maintenance obsStatusMaintenanceDoc `json:"maintenance"`
	// Changed names the window's fields update changed (title, starts_at,
	// ends_at, components, silence_alerts).
	Changed []string `json:"changed,omitempty"`
	// UpdateID is the update this run drafted; absent when it drafted none.
	UpdateID  string              `json:"update_id,omitempty"`
	Publish   obsStatusPublishDoc `json:"publish"`
	Suggested []string            `json:"suggested,omitempty"`
}

// obsStatusMaintenancesDoc is the document of list.
type obsStatusMaintenancesDoc struct {
	obsout.Head
	Scope       obsout.Scope              `json:"scope"`
	QueryMode   string                    `json:"query_mode"`
	IncludePast bool                      `json:"include_past"`
	Maintenance []obsStatusMaintenanceDoc `json:"maintenance"`
	// Truncated is set when --limit cut the list.
	Truncated bool     `json:"truncated,omitempty"`
	Suggested []string `json:"suggested,omitempty"`
}

func statusMaintenanceDoc(m obsbackend.StatusMaintenance) obsStatusMaintenanceDoc {
	d := obsStatusMaintenanceDoc{
		ID: m.ID, Title: m.Title, Status: m.Status, Public: m.Public, Components: append([]string{}, m.Components...),
		StartsAt: m.StartsAt, EndsAt: m.EndsAt, CancelledAt: m.CancelledAt, PublishedAt: m.PublishedAt,
		DraftsPending: m.PendingDrafts(), Revision: m.Revision, CreatedByKind: m.CreatedByKind,
		SilenceAlerts: m.SilenceAlerts, Silenced: m.SilenceID != "", SilenceError: m.SilenceError,
		Updates: []obsStatusUpdateDoc{},
	}
	for _, u := range m.Updates {
		d.Updates = append(d.Updates, obsStatusUpdateDoc{
			ID: u.ID, Status: u.Status, State: u.State, Body: u.Body, AuthorKind: u.AuthorKind,
			CreatedAt: u.CreatedAt, PublishedAt: u.PublishedAt, HiddenAt: u.HiddenAt,
		})
	}
	return d
}

func newObsStatusMaintenanceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "maintenance",
		Short: "Schedule, update, cancel and list an env's maintenance windows (drafts)",
		Long: `Schedule, update, cancel and list an env's maintenance windows: planned
downtime of some components, from a start to an end.

schedule writes a DRAFT window and its draft first update (status:write; a
person's ` + "`forge login`" + ` is elevated for it, a CI or agent token must carry
it). Nothing is public until a person publishes that update in
` + statusPublishWhere + `. A window's status is read from the
clock: scheduled before its start, in_progress until its end, completed after.

update changes an unpublished window's title, times, components or alert
silencing, and with --body drafts its next update; cancel cancels a window
that has not started. Once a person has published a window, only a person in
the console may change or cancel it; its updates are still drafted here. A
started window is ended, never cancelled: update --end now. list reads
(obs:read).

Every write names the window's revision it read; when the window changed in
between, it is read again and the write retried once.

Exit codes: 1 the request is wrong (a flag, an unknown window or component, a
published or started window, an env that declares no forge.StatusPage, a
second revision conflict); 2 forge could not look (no credential, an
unreachable control plane, or one that does not serve maintenance windows
yet).`,
	}
	cmd.AddCommand(newObsStatusMaintenanceScheduleCmd(), newObsStatusMaintenanceUpdateCmd(),
		newObsStatusMaintenanceCancelCmd(), newObsStatusMaintenanceListCmd())
	return cmdutil.StrictGroup(cmd)
}

// ── schedule ────────────────────────────────────────────────────────────

type obsStatusScheduleOpts struct {
	obsStatusOutOpts
	title, body, start, end string
	duration                time.Duration
	components              []string
	silenceAlerts           bool
}

func newObsStatusMaintenanceScheduleCmd() *cobra.Command {
	var o obsStatusScheduleOpts
	cmd := &cobra.Command{
		Use:   "schedule <env>",
		Short: "Draft a maintenance window and its first update",
		Long: `Draft a maintenance window and its first update (step scheduled). Nothing is
public: a person publishes the draft in ` + statusPublishWhere + `.

--start and --end are RFC 3339 times or now; --duration instead of --end
makes the window that long. A window is at most 7 days long, starts at most a
year ahead, and ends in the future. --component names a covered component by
id: the declared component's name slugged ("Hosted deploys" is
hosted-deploys; ` + Name() + ` env render <env> shows status_page). Repeat it for
each. --silence-alerts silences the components' uptime alerts for the window
once a person publishes it.

  ` + Name() + ` obs statuspage maintenance schedule prod --title "Database upgrade" \
      --component api --start 2026-12-20T02:00:00Z --duration 2h \
      --body "The API is read-only while we upgrade its database." --silence-alerts

` + obsStatusMaintenanceSchema.Help(),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsStatusMaintenanceSchedule(cmd.Context(), defaultObsDeps(cmd), args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.title, "title", "", "the window's title, as the page shows it (required)")
	f.StringArrayVar(&o.components, "component", nil, "a covered component's id (required; repeatable)")
	f.StringVar(&o.start, "start", "", "when it starts: RFC 3339, or now (required)")
	f.StringVar(&o.end, "end", "", "when it ends: RFC 3339 (or --duration)")
	f.DurationVar(&o.duration, "duration", 0, "how long it lasts, from --start (or --end)")
	f.StringVar(&o.body, "body", "", "the first update's text, plain text (required)")
	f.BoolVar(&o.silenceAlerts, "silence-alerts", false, "silence the components' uptime alerts for the window once it is published")
	o.register(cmd)
	return cmd
}

func (o obsStatusScheduleOpts) request(now time.Time) (obsbackend.ScheduleMaintenanceRequest, error) {
	req := obsbackend.ScheduleMaintenanceRequest{Title: strings.TrimSpace(o.title), Body: strings.TrimSpace(o.body), SilenceAlerts: o.silenceAlerts}
	if err := statusText("--title", req.Title, maxStatusTitle); err != nil {
		return req, err
	}
	if len(o.components) == 0 {
		return req, obsbackend.Wrong("--component names at least one covered component (the declared component's name slugged)")
	}
	comps, err := statusComponentIDs(o.components)
	if err != nil {
		return req, err
	}
	req.Components = comps
	if strings.TrimSpace(o.start) == "" {
		return req, obsbackend.Wrong("--start is required (an RFC 3339 time, or now)")
	}
	if req.StartsAt, err = maintenanceTime("--start", o.start, now); err != nil {
		return req, err
	}
	end, err := maintenanceEnd(o.end, o.duration, now)
	if err != nil {
		return req, err
	}
	switch {
	case end.IsZero() && o.duration == 0:
		return req, obsbackend.Wrong("--end or --duration is required")
	case end.IsZero():
		end = req.StartsAt.Add(o.duration)
	}
	req.EndsAt = end
	if err := checkMaintenanceWindow(req.StartsAt, req.EndsAt); err != nil {
		return req, err
	}
	if req.StartsAt.After(now.AddDate(1, 0, 0)) {
		return req, obsbackend.Wrong("--start %s is more than a year ahead", req.StartsAt.Format(time.RFC3339))
	}
	if !req.EndsAt.After(now) {
		return req, obsbackend.Wrong("the window ends at %s, which has passed", req.EndsAt.Format(time.RFC3339))
	}
	if err := statusText("--body", req.Body, maxStatusBody); err != nil {
		return req, err
	}
	return req, nil
}

func runObsStatusMaintenanceSchedule(ctx context.Context, d obsDeps, env string, o obsStatusScheduleOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsStatusMaintenance, err) }
	fields, err := o.out.Parsed(obsStatusMaintenanceSchema)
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
	res, err := cb.ScheduleMaintenance(ctx, req)
	if err != nil {
		return fail(err)
	}
	return emitStatusMaintenance(d, cb, env, "schedule", res, nil, o.out, fields)
}

// ── update ──────────────────────────────────────────────────────────────

type obsStatusMaintUpdateOpts struct {
	obsStatusOutOpts
	title, start, end, body, status string
	duration                        time.Duration
	components                      []string
	silenceAlerts                   bool
	// titleSet, silenceSet and bodySet record which of those flags were
	// given: an unset one leaves the window as it is.
	titleSet, silenceSet, bodySet bool
}

func newObsStatusMaintenanceUpdateCmd() *cobra.Command {
	var o obsStatusMaintUpdateOpts
	cmd := &cobra.Command{
		Use:   "update <env> <maintenance-id>",
		Short: "Change a draft maintenance window, or draft its next update",
		Long: `Change a maintenance window's title, times, components or alert silencing,
and with --body draft its next update. Only flags given change anything.

A window a person has published is changed only by a person, in
` + statusPublishWhere + `: forge is refused, and says so. Its
next update is still drafted here (--body), and a person publishes it there.

--end now ends a window early; a later --end extends it. --duration sets the
end from the window's start (or --start). --start moves a window that has not
started. --component replaces the covered components. --status is the step
the drafted update announces (scheduled, in_progress, completed); without it,
the window's status after the change.

  ` + Name() + ` obs statuspage maintenance update prod sm_123 --end now \
      --body "The upgrade is done; the API accepts writes again." --status completed
  ` + Name() + ` obs statuspage maintenance update prod sm_123 --start 2026-12-21T02:00:00Z --duration 3h

` + obsStatusMaintenanceSchema.Help(),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			f := cmd.Flags()
			o.titleSet, o.silenceSet, o.bodySet = f.Changed("title"), f.Changed("silence-alerts"), f.Changed("body")
			return runObsStatusMaintenanceUpdate(cmd.Context(), defaultObsDeps(cmd), args[0], args[1], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.title, "title", "", "a new title")
	f.StringVar(&o.start, "start", "", "a new start: RFC 3339, or now; only before the window starts")
	f.StringVar(&o.end, "end", "", "a new end: RFC 3339, or now to end it early")
	f.DurationVar(&o.duration, "duration", 0, "a new length, from the window's start (or --start); instead of --end")
	f.StringArrayVar(&o.components, "component", nil, "the covered components' ids, replacing them (repeatable)")
	f.BoolVar(&o.silenceAlerts, "silence-alerts", false, "whether publishing silences the components' uptime alerts (--silence-alerts=false stops)")
	f.StringVar(&o.body, "body", "", "draft the window's next update with this text, plain text")
	f.StringVar(&o.status, "status", "", "with --body: scheduled | in_progress | completed (default: the window's status)")
	o.register(cmd)
	return cmd
}

// maintenanceUpdatePlan is an update's flags, checked before any call.
type maintenanceUpdatePlan struct {
	title         *string
	start, end    time.Time
	duration      time.Duration
	components    []string
	silenceAlerts *bool
	body, status  string
	draft         bool
}

// changes reports whether the plan changes the window itself.
func (p maintenanceUpdatePlan) changes() bool {
	return p.title != nil || !p.start.IsZero() || !p.end.IsZero() || p.duration != 0 || len(p.components) > 0 || p.silenceAlerts != nil
}

func (o obsStatusMaintUpdateOpts) plan(now time.Time) (maintenanceUpdatePlan, error) {
	var p maintenanceUpdatePlan
	if o.titleSet {
		t := strings.TrimSpace(o.title)
		if err := statusText("--title", t, maxStatusTitle); err != nil {
			return p, err
		}
		p.title = &t
	}
	var err error
	if strings.TrimSpace(o.start) != "" {
		if p.start, err = maintenanceTime("--start", o.start, now); err != nil {
			return p, err
		}
		if p.start.After(now.AddDate(1, 0, 0)) {
			return p, obsbackend.Wrong("--start %s is more than a year ahead", p.start.Format(time.RFC3339))
		}
	}
	if p.end, err = maintenanceEnd(o.end, o.duration, now); err != nil {
		return p, err
	}
	p.duration = o.duration
	if !p.end.IsZero() && p.end.Before(now) {
		return p, obsbackend.Wrong("--end %s has passed; --end now ends the window now", p.end.Format(time.RFC3339))
	}
	if !p.start.IsZero() && !p.end.IsZero() {
		if err := checkMaintenanceWindow(p.start, p.end); err != nil {
			return p, err
		}
	}
	if len(o.components) > 0 {
		if p.components, err = statusComponentIDs(o.components); err != nil {
			return p, err
		}
	}
	if o.silenceSet {
		s := o.silenceAlerts
		p.silenceAlerts = &s
	}
	p.status = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(o.status)), "-", "_")
	if p.status != "" && !slices.Contains(obsbackend.MaintenanceSteps, p.status) {
		return p, obsbackend.Wrong("--status is one of %s", strings.Join(obsbackend.MaintenanceSteps, ", "))
	}
	if o.bodySet {
		p.body = strings.TrimSpace(o.body)
		if err := statusText("--body", p.body, maxStatusBody); err != nil {
			return p, err
		}
		p.draft = true
	} else if p.status != "" {
		return p, obsbackend.Wrong("--status is the step of the update --body drafts; give --body too")
	}
	if !p.changes() && !p.draft {
		return p, obsbackend.Wrong("nothing to change: give --title, --start, --end or --duration, --component, --silence-alerts, or --body")
	}
	return p, nil
}

// request is the plan's change of window cur, as of the revision read.
func (p maintenanceUpdatePlan) request(cur obsbackend.StatusMaintenance) (obsbackend.UpdateMaintenanceRequest, []string, error) {
	req := obsbackend.UpdateMaintenanceRequest{
		MaintenanceID: cur.ID, ExpectedRevision: cur.Revision, Title: p.title,
		StartsAt: p.start, EndsAt: p.end, Components: p.components, SilenceAlerts: p.silenceAlerts,
	}
	start := cur.StartsAt
	if !p.start.IsZero() {
		start = p.start
	}
	if p.duration != 0 {
		req.EndsAt = start.Add(p.duration)
	}
	if !req.StartsAt.IsZero() || !req.EndsAt.IsZero() {
		end := cur.EndsAt
		if !req.EndsAt.IsZero() {
			end = req.EndsAt
		}
		if err := checkMaintenanceWindow(start, end); err != nil {
			return req, nil, err
		}
	}
	var changed []string
	for _, c := range []struct {
		name string
		set  bool
	}{
		{"title", req.Title != nil}, {"starts_at", !req.StartsAt.IsZero()}, {"ends_at", !req.EndsAt.IsZero()},
		{"components", len(req.Components) > 0}, {"silence_alerts", req.SilenceAlerts != nil},
	} {
		if c.set {
			changed = append(changed, c.name)
		}
	}
	return req, changed, nil
}

func runObsStatusMaintenanceUpdate(ctx context.Context, d obsDeps, env, id string, o obsStatusMaintUpdateOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsStatusMaintenance, err) }
	fields, err := o.out.Parsed(obsStatusMaintenanceSchema)
	if err != nil {
		return fail(err)
	}
	if id = strings.TrimSpace(id); id == "" {
		return fail(obsbackend.Wrong("the maintenance id is empty; %s obs statuspage maintenance list %s lists them", Name(), env))
	}
	p, err := o.plan(d.Now())
	if err != nil {
		return fail(err)
	}
	cb, err := d.Cloud(ctx, env)
	if err != nil {
		return fail(err)
	}
	var (
		res     obsbackend.StatusMaintenanceResult
		changed []string
		read    *obsbackend.StatusMaintenance
	)
	if p.changes() {
		err := withMaintenanceRevision(ctx, cb, id, nil, func(cur obsbackend.StatusMaintenance) error {
			req, ch, err := p.request(cur)
			if err != nil {
				return err
			}
			r, err := cb.UpdateMaintenance(ctx, req)
			if err == nil {
				res, changed = r, ch
			}
			return err
		})
		if err != nil {
			return fail(maintenanceRefusal(err, env, id, "change"))
		}
		read = &res.Maintenance
	}
	if p.draft {
		err := withMaintenanceRevision(ctx, cb, id, read, func(cur obsbackend.StatusMaintenance) error {
			step := p.status
			if step == "" {
				step = cur.Status
			}
			if !slices.Contains(obsbackend.MaintenanceSteps, step) {
				return obsbackend.Wrong("maintenance window %s is %s: it takes no more updates", id, statusOr(cur.Status, "cancelled"))
			}
			r, err := cb.DraftMaintenanceUpdate(ctx, obsbackend.DraftMaintenanceUpdateRequest{
				MaintenanceID: cur.ID, ExpectedRevision: cur.Revision, Status: step, Body: p.body,
			})
			if err == nil {
				res.Maintenance, res.UpdateID = r.Maintenance, r.UpdateID
			}
			return err
		})
		if err != nil {
			return fail(maintenanceRefusal(err, env, id, "change"))
		}
	}
	return emitStatusMaintenance(d, cb, env, "update", res, changed, o.out, fields)
}

// ── cancel ──────────────────────────────────────────────────────────────

func newObsStatusMaintenanceCancelCmd() *cobra.Command {
	var o obsStatusOutOpts
	cmd := &cobra.Command{
		Use:   "cancel <env> <maintenance-id>",
		Short: "Cancel a draft maintenance window that has not started",
		Long: `Cancel a maintenance window that has not started; the page stops showing it.
A started window is ended instead (update --end now). A window a person has
published is cancelled only by a person, in ` + statusPublishWhere + `.

  ` + Name() + ` obs statuspage maintenance cancel prod sm_123

` + obsStatusMaintenanceSchema.Help(),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsStatusMaintenanceCancel(cmd.Context(), defaultObsDeps(cmd), args[0], args[1], o)
		},
	}
	o.register(cmd)
	return cmd
}

func runObsStatusMaintenanceCancel(ctx context.Context, d obsDeps, env, id string, o obsStatusOutOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsStatusMaintenance, err) }
	fields, err := o.out.Parsed(obsStatusMaintenanceSchema)
	if err != nil {
		return fail(err)
	}
	if id = strings.TrimSpace(id); id == "" {
		return fail(obsbackend.Wrong("the maintenance id is empty; %s obs statuspage maintenance list %s lists them", Name(), env))
	}
	cb, err := d.Cloud(ctx, env)
	if err != nil {
		return fail(err)
	}
	var res obsbackend.StatusMaintenanceResult
	err = withMaintenanceRevision(ctx, cb, id, nil, func(cur obsbackend.StatusMaintenance) error {
		r, err := cb.CancelMaintenance(ctx, obsbackend.CancelMaintenanceRequest{MaintenanceID: cur.ID, ExpectedRevision: cur.Revision})
		if err == nil {
			res = r
		}
		return err
	})
	if err != nil {
		return fail(maintenanceRefusal(err, env, id, "cancel"))
	}
	return emitStatusMaintenance(d, cb, env, "cancel", res, nil, o.out, fields)
}

// ── list ────────────────────────────────────────────────────────────────

func newObsStatusMaintenanceListCmd() *cobra.Command {
	var o obsStatusListOpts
	cmd := &cobra.Command{
		Use:   "list <env>",
		Short: "List an env's maintenance windows, drafts included",
		Long: `List an env's maintenance windows, newest start first: the ones not completed
and not cancelled (drafts included), and with --all every other too. STATUS
is read from the clock (scheduled, in_progress, completed) or cancelled;
PUBLIC says whether the page shows it; DRAFTS counts updates waiting for a
person to publish them in ` + statusPublishWhere + `.

  ` + Name() + ` obs statuspage maintenance list prod
  ` + Name() + ` obs statuspage maintenance list prod --all --json

` + obsStatusMaintenancesSchema.Help(),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsStatusMaintenanceList(cmd.Context(), defaultObsDeps(cmd), args[0], o)
		},
	}
	cmd.Flags().BoolVar(&o.all, "all", false, "also list completed and cancelled windows")
	o.register(cmd)
	cmd.Flags().IntVar(&o.out.Limit, "limit", defaultStatusLimit, "most windows to list")
	return cmd
}

func runObsStatusMaintenanceList(ctx context.Context, d obsDeps, env string, o obsStatusListOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsStatusMaintenances, err) }
	fields, err := o.out.Parsed(obsStatusMaintenancesSchema)
	if err != nil {
		return fail(err)
	}
	if o.out.Limit < 1 {
		return fail(obsbackend.Wrong("--limit must be at least 1"))
	}
	cb, err := d.Cloud(ctx, env)
	if err != nil {
		return fail(err)
	}
	doc := obsStatusMaintenancesDoc{Scope: statusScope(d, cb), QueryMode: QueryModeStructured, IncludePast: o.all, Maintenance: []obsStatusMaintenanceDoc{}}
	token := ""
	for {
		res, err := cb.ListStatusMaintenance(ctx, obsbackend.ListStatusMaintenanceRequest{
			IncludePast: o.all, PageSize: min(o.out.Limit-len(doc.Maintenance), obsbackend.MaxStatusPageSize), PageToken: token,
		})
		if err != nil {
			return fail(err)
		}
		for _, m := range res.Maintenance {
			if len(doc.Maintenance) == o.out.Limit {
				doc.Truncated = true
				break
			}
			doc.Maintenance = append(doc.Maintenance, statusMaintenanceDoc(m))
		}
		token = res.NextPageToken
		if token == "" || doc.Truncated {
			break
		}
		if len(doc.Maintenance) >= o.out.Limit {
			doc.Truncated = true
			break
		}
	}
	if !o.all {
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "statuspage", "maintenance", "list", env, "--all"))
	}
	doc.Stamp(schemaObsStatusMaintenances, nil)
	if done, err := o.out.Emit(d.Stdout, obsStatusMaintenancesSchema, doc, fields); done || err != nil {
		return err
	}
	w := d.Stdout
	if len(doc.Maintenance) == 0 {
		if o.all {
			fmt.Fprintf(w, "env %s has no maintenance windows\n", env)
		} else {
			fmt.Fprintf(w, "env %s has no upcoming or active maintenance windows (--all lists past and cancelled ones too)\n", env)
		}
		return nil
	}
	rows := make([][]string, 0, len(doc.Maintenance))
	for _, m := range doc.Maintenance {
		public := "no"
		if m.Public {
			public = "yes"
		}
		rows = append(rows, []string{m.ID, m.Title, statusOr(m.Status, "-"), public, statusTime(m.StartsAt), statusTime(m.EndsAt),
			strings.Join(m.Components, ","), fmt.Sprint(m.DraftsPending)})
	}
	obsout.Table(w, []string{"ID", "TITLE", "STATUS", "PUBLIC", "STARTS", "ENDS", "COMPONENTS", "DRAFTS"}, rows, 60)
	if doc.Truncated {
		fmt.Fprintf(w, "(the first %d; --limit lists more)\n", o.out.Limit)
	}
	return nil
}

// ── shared ──────────────────────────────────────────────────────────────

// withMaintenanceRevision runs write against window id at the revision it
// reads (or first, when the caller already holds it). When the window changed
// between the read and the write (the control plane's
// status_revision_conflict), it reads it again and retries once: the write
// names only what the person asked for, so writing it over the newer
// revision applies exactly that.
func withMaintenanceRevision(ctx context.Context, cb obsbackend.Cloud, id string, first *obsbackend.StatusMaintenance,
	write func(cur obsbackend.StatusMaintenance) error,
) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		var cur obsbackend.StatusMaintenance
		if attempt == 0 && first != nil {
			cur = *first
		} else {
			var err error
			if cur, err = findStatusMaintenance(ctx, cb, id); err != nil {
				return err
			}
		}
		err := write(cur)
		if err == nil || !obsbackend.IsStatusRevisionConflict(err) {
			return err
		}
		lastErr = err
	}
	return obsbackend.Wrong("maintenance window %s changed twice while it was being written; read it again (forge obs statuspage maintenance list %s --all) and retry", id, cb.Env).Cause(lastErr)
}

// findStatusMaintenance reads one window of the env, past ones included,
// for its revision.
func findStatusMaintenance(ctx context.Context, cb obsbackend.Cloud, id string) (obsbackend.StatusMaintenance, error) {
	token := ""
	for page := 0; page < maxStatusFindPages; page++ {
		res, err := cb.ListStatusMaintenance(ctx, obsbackend.ListStatusMaintenanceRequest{
			IncludePast: true, PageSize: obsbackend.MaxStatusPageSize, PageToken: token,
		})
		if err != nil {
			return obsbackend.StatusMaintenance{}, err
		}
		for _, m := range res.Maintenance {
			if m.ID == id {
				return m, nil
			}
		}
		if token = res.NextPageToken; token == "" {
			break
		}
	}
	return obsbackend.StatusMaintenance{}, obsbackend.Wrong("env %s has no maintenance window %s", cb.Env, id).
		With(obsbackend.Cmd("forge", "obs", "statuspage", "maintenance", "list", cb.Env, "--all"))
}

// maintenanceRefusal words the control plane's refusals of a window's change
// (verb "change") or cancellation ("cancel") that forge cannot work around,
// as the request's fault (exit 1): a published window is a person's to
// change, a started one is ended rather than cancelled and its start does
// not move, an ended one keeps its times, and a cancelled one takes nothing.
func maintenanceRefusal(err error, env, id, verb string) error {
	switch {
	case obsbackend.IsStatusRefusal(err, obsbackend.ReasonConsoleSessionRequired):
		return obsbackend.Wrong("maintenance window %s is published, so only a person may %s it: in a browser session of %s, with status:publish (no CLI login or token can)",
			id, verb, statusPublishWhere).Cause(err)
	case obsbackend.IsStatusRefusal(err, obsbackend.ReasonMaintenanceStarted) && verb == "cancel":
		return obsbackend.Wrong("maintenance window %s has started, so it cannot be cancelled: end it now instead", id).
			Cause(err).With(obsbackend.Cmd("forge", "obs", "statuspage", "maintenance", "update", env, id, "--end", "now"))
	case obsbackend.IsStatusRefusal(err, obsbackend.ReasonMaintenanceStarted):
		return obsbackend.Wrong("maintenance window %s has started, so its start does not move; --end or --duration changes when it ends", id).Cause(err)
	case obsbackend.IsStatusRefusal(err, obsbackend.ReasonMaintenanceCompleted):
		return obsbackend.Wrong("maintenance window %s has ended, so its title, times and components no longer change; --body alone drafts an update about it", id).Cause(err)
	case obsbackend.IsStatusRefusal(err, obsbackend.ReasonMaintenanceCancelled):
		return obsbackend.Wrong("maintenance window %s is cancelled: it takes no change and no new update", id).Cause(err)
	}
	return err
}

// emitStatusMaintenance renders the window a write left, and where to
// publish it.
func emitStatusMaintenance(d obsDeps, cb obsbackend.Cloud, env, action string, res obsbackend.StatusMaintenanceResult, changed []string, out obsout.Flags, fields []string) error {
	m := statusMaintenanceDoc(res.Maintenance)
	publish := obsStatusPublishDoc{Where: statusPublishWhere, URL: obsConsole().Home(env)}
	doc := obsStatusMaintenanceWriteDoc{
		Scope: statusScope(d, cb), QueryMode: QueryModeStructured, Action: action, Maintenance: m,
		Changed: changed, UpdateID: res.UpdateID, Publish: publish,
		Suggested: obsout.Suggest(
			obsout.Command("forge", "obs", "statuspage", "maintenance", "update", env, m.ID, "--body", "<text>", "--status", "<step>"),
			obsout.Command("forge", "obs", "statuspage", "maintenance", "list", env),
		),
	}
	if action == "cancel" {
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "statuspage", "maintenance", "list", env, "--all"))
	}
	doc.Stamp(schemaObsStatusMaintenance, nil)
	if done, err := out.Emit(d.Stdout, obsStatusMaintenanceSchema, doc, fields); done || err != nil {
		return err
	}
	w := d.Stdout
	window := fmt.Sprintf("%s to %s; %s", statusTime(m.StartsAt), statusTime(m.EndsAt), strings.Join(m.Components, ", "))
	switch action {
	case "schedule":
		fmt.Fprintf(w, "Drafted maintenance window %s on %s: %q (%s)\n", m.ID, env, m.Title, window)
		if m.SilenceAlerts {
			fmt.Fprintln(w, "Its components' uptime alerts are silenced for the window once it is published.")
		}
	case "cancel":
		fmt.Fprintf(w, "Cancelled maintenance window %s on %s: %q (%s)\n", m.ID, env, m.Title, window)
		return nil
	default:
		if len(changed) > 0 {
			fmt.Fprintf(w, "Changed %s of maintenance window %s on %s: %q (%s)\n", strings.Join(changed, ", "), m.ID, env, m.Title, window)
		}
		if res.UpdateID != "" {
			fmt.Fprintf(w, "Drafted update %s (%s) of maintenance window %s on %s\n", res.UpdateID, maintenanceStepOf(res), m.ID, env)
		}
	}
	switch {
	case res.UpdateID != "":
		fmt.Fprintf(w, "It is a DRAFT: nothing is public until a person publishes it in %s.\n", statusPublishWhere)
	case m.PublishedAt.IsZero():
		fmt.Fprintf(w, "The window is a DRAFT: nothing is public until a person publishes its first update in %s.\n", statusPublishWhere)
	}
	if publish.URL != "" && (res.UpdateID != "" || m.PublishedAt.IsZero()) {
		fmt.Fprintf(w, "  %s\n", publish.URL)
	}
	fmt.Fprintf(w, "next: forge obs statuspage maintenance update %s %s --body <text> --status <step>\n", env, m.ID)
	return nil
}

// maintenanceStepOf is the step of the update a draft wrote.
func maintenanceStepOf(res obsbackend.StatusMaintenanceResult) string {
	for _, u := range res.Maintenance.Updates {
		if u.ID == res.UpdateID && u.Status != "" {
			return u.Status
		}
	}
	return "drafted"
}

// maintenanceTime parses a time flag: an RFC 3339 time, or now.
func maintenanceTime(flag, s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "now") {
		return now.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, obsbackend.Wrong("%s %q is not an RFC 3339 time (2026-12-20T02:00:00Z) or now", flag, s)
	}
	return t.UTC(), nil
}

// maintenanceEnd parses --end, which --duration excludes; zero when neither
// names an end time.
func maintenanceEnd(end string, duration time.Duration, now time.Time) (time.Time, error) {
	end = strings.TrimSpace(end)
	switch {
	case duration < 0:
		return time.Time{}, obsbackend.Wrong("--duration %s is negative", duration)
	case end != "" && duration != 0:
		return time.Time{}, obsbackend.Wrong("give --end or --duration, not both")
	case end == "":
		return time.Time{}, nil
	}
	return maintenanceTime("--end", end, now)
}

// checkMaintenanceWindow checks a window's times: it ends after it starts,
// and lasts at most MaxMaintenanceWindow.
func checkMaintenanceWindow(start, end time.Time) error {
	switch {
	case !end.After(start):
		return obsbackend.Wrong("the window would end (%s) before it starts (%s)", end.Format(time.RFC3339), start.Format(time.RFC3339))
	case end.Sub(start) > obsbackend.MaxMaintenanceWindow:
		return obsbackend.Wrong("the window would last %s; a maintenance window is at most 7 days", end.Sub(start))
	}
	return nil
}

// statusComponentIDs checks repeated --component ids: at most
// maxStatusComponents, none empty, too long or given twice.
func statusComponentIDs(given []string) ([]string, error) {
	if len(given) > maxStatusComponents {
		return nil, obsbackend.Wrong("--component is given %d times; at most %d", len(given), maxStatusComponents)
	}
	ids := make([]string, 0, len(given))
	for _, c := range given {
		c = strings.TrimSpace(c)
		switch {
		case c == "":
			return nil, obsbackend.Wrong("--component is empty")
		case len(c) > maxStatusComponent:
			return nil, obsbackend.Wrong("--component %q is longer than %d characters", c, maxStatusComponent)
		case slices.Contains(ids, c):
			return nil, obsbackend.Wrong("--component %s is given twice", c)
		}
		ids = append(ids, c)
	}
	return ids, nil
}

func statusTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(statusTimeLayout)
}

func statusOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
