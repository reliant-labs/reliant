package cli

// `forge obs statuspage incident open|update|resolve|list`: the written half
// of an env's status page, over control-plane StatusService (forge
// docs/proposals/status-page.md §4 and §8). Forge DRAFTS: an incident opened
// or updated here is a draft, and nothing is public until a person publishes
// it in a browser session of the Reliant console (owner decision 4: public
// words are published only by a person; the control plane refuses a CLI
// credential). Every verb needs a hosted env whose current release declares a
// forge.StatusPage.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
)

const (
	schemaObsStatusIncident  = "forge.obs.statuspage.incident/v1"
	schemaObsStatusIncidents = "forge.obs.statuspage.incidents/v1"

	// statusDraftLabel is an incident's status while nothing of it is
	// published.
	statusDraftLabel = "draft"
	// statusPublishWhere is where a person publishes a draft.
	statusPublishWhere = "the Reliant console: Observability › Uptime & Status page"
	// defaultResolveBody is the resolving update's text when --body is not
	// given.
	defaultResolveBody = "This incident has been resolved."

	maxStatusTitle      = 200
	maxStatusBody       = 5000
	maxStatusComponents = 50
	maxStatusComponent  = 128
	defaultStatusLimit  = 50
	// maxStatusFindPages bounds the walk that finds one incident's revision:
	// MaxStatusPageSize incidents a page.
	maxStatusFindPages = 25
)

// statusIncidentFields are the selectable paths of one incident row, under
// its parent ("incident" or "incidents").
var statusIncidentFields = []string{
	"id", "title", "impact", "status", "public", "components", "components.id", "components.override",
	"started_at", "resolved_at", "published_at", "drafts_pending", "revision", "created_by_kind",
	"updates", "updates.id", "updates.status", "updates.state", "updates.body", "updates.author_kind",
	"updates.created_at", "updates.published_at", "updates.hidden_at",
}

var obsStatusCommonFields = []string{"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "query_mode"}

func statusSchemaFields(parent string, extra ...string) []string {
	return statusSchemaFieldsOf(parent, statusIncidentFields, extra...)
}

// statusSchemaFieldsOf is a status document's selectable paths: the common
// ones, parent and each of rows under it, and extra.
func statusSchemaFieldsOf(parent string, rows []string, extra ...string) []string {
	fs := append(append([]string(nil), obsStatusCommonFields...), parent)
	for _, f := range rows {
		fs = append(fs, parent+"."+f)
	}
	return append(fs, extra...)
}

var obsStatusIncidentSchema = obsout.Schema{
	Name:   schemaObsStatusIncident,
	Fields: statusSchemaFields("incident", "action", "update_id", "publish", "publish.where", "publish.url", "suggested"),
}

var obsStatusIncidentsSchema = obsout.Schema{
	Name:   schemaObsStatusIncidents,
	Fields: statusSchemaFields("incidents", "include_resolved", "suggested"),
}

type obsStatusComponentDoc struct {
	ID string `json:"id"`
	// Override is a person's override of the component's state on this
	// incident (operational, degraded, outage); absent when none.
	Override string `json:"override,omitempty"`
}

type obsStatusUpdateDoc struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// State is draft, published or discarded.
	State      string    `json:"state"`
	Body       string    `json:"body"`
	AuthorKind string    `json:"author_kind,omitempty"`
	CreatedAt  time.Time `json:"created_at,omitzero"`
	// PublishedAt and HiddenAt are set once a person published or hid it.
	PublishedAt time.Time `json:"published_at,omitzero"`
	HiddenAt    time.Time `json:"hidden_at,omitzero"`
}

// obsStatusIncidentDoc is one status incident.
type obsStatusIncidentDoc struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Impact string `json:"impact"`
	// Status is the newest published update's step, or "draft" while
	// nothing of the incident is published.
	Status string `json:"status"`
	// Public reports whether the public page shows it.
	Public        bool                    `json:"public"`
	Components    []obsStatusComponentDoc `json:"components"`
	StartedAt     time.Time               `json:"started_at,omitzero"`
	ResolvedAt    time.Time               `json:"resolved_at,omitzero"`
	PublishedAt   time.Time               `json:"published_at,omitzero"`
	DraftsPending int                     `json:"drafts_pending"`
	// Revision is what a write names as the revision it read.
	Revision      int64  `json:"revision"`
	CreatedByKind string `json:"created_by_kind,omitempty"`
	// Updates are every update, oldest first, drafts included.
	Updates []obsStatusUpdateDoc `json:"updates"`
}

// obsStatusPublishDoc says where a person publishes the draft.
type obsStatusPublishDoc struct {
	Where string `json:"where"`
	// URL is the project's console page for the env; absent when forge
	// knows no project to link to.
	URL string `json:"url,omitempty"`
}

// obsStatusIncidentWriteDoc is the document of open, update and resolve.
type obsStatusIncidentWriteDoc struct {
	obsout.Head
	Scope     obsout.Scope `json:"scope"`
	QueryMode string       `json:"query_mode"`
	// Action is open, update or resolve.
	Action   string               `json:"action"`
	Incident obsStatusIncidentDoc `json:"incident"`
	// UpdateID is the update this run drafted.
	UpdateID  string              `json:"update_id"`
	Publish   obsStatusPublishDoc `json:"publish"`
	Suggested []string            `json:"suggested,omitempty"`
}

// obsStatusIncidentsDoc is the document of list.
type obsStatusIncidentsDoc struct {
	obsout.Head
	Scope           obsout.Scope           `json:"scope"`
	QueryMode       string                 `json:"query_mode"`
	IncludeResolved bool                   `json:"include_resolved"`
	Incidents       []obsStatusIncidentDoc `json:"incidents"`
	// Truncated is set when --limit cut the list.
	Truncated bool     `json:"truncated,omitempty"`
	Suggested []string `json:"suggested,omitempty"`
}

func statusIncidentDoc(i obsbackend.StatusIncident) obsStatusIncidentDoc {
	d := obsStatusIncidentDoc{
		ID: i.ID, Title: i.Title, Impact: i.Impact, Status: statusLabel(i.Status), Public: i.Public,
		Components: []obsStatusComponentDoc{}, StartedAt: i.StartedAt, ResolvedAt: i.ResolvedAt, PublishedAt: i.PublishedAt,
		DraftsPending: i.PendingDrafts(), Revision: i.Revision, CreatedByKind: i.CreatedByKind, Updates: []obsStatusUpdateDoc{},
	}
	for _, c := range i.Components {
		d.Components = append(d.Components, obsStatusComponentDoc{ID: c.ID, Override: c.Override})
	}
	for _, u := range i.Updates {
		d.Updates = append(d.Updates, obsStatusUpdateDoc{
			ID: u.ID, Status: u.Status, State: u.State, Body: u.Body, AuthorKind: u.AuthorKind,
			CreatedAt: u.CreatedAt, PublishedAt: u.PublishedAt, HiddenAt: u.HiddenAt,
		})
	}
	return d
}

func statusLabel(status string) string {
	if status == "" {
		return statusDraftLabel
	}
	return status
}

func newObsStatusPageCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "statuspage",
		Short: "Draft the incidents and maintenance windows an env's status page shows",
		Long: `The written half of an env's status page: the incidents people post about it,
and its maintenance windows (planned downtime). The page itself is declared by
the env's release (forge.StatusPage, opt-in; ` + Name() + ` skill load
observability/status-page) and its component states are measured by the
uptime checks.

Forge drafts and never publishes. An incident written here is a DRAFT:
nothing is public until a person publishes it in ` + statusPublishWhere + `.
` + maintenancePublicationUnavailable + `
A cloud env only (its control plane
holds them).

  ` + Name() + ` obs statuspage incident open prod --title "Deploys are queued" --impact major \
      --component hosted-deploys --body "Deploys are waiting longer than usual; we are looking into it."
  ` + Name() + ` obs statuspage incident list prod
  ` + Name() + ` obs statuspage incident update prod si_123 --status identified --body "A stuck worker; restarting it."
  ` + Name() + ` obs statuspage incident resolve prod si_123
  ` + Name() + ` obs statuspage maintenance schedule prod --title "Database upgrade" --component api \
      --start 2026-12-20T02:00:00Z --duration 2h --body "The API is read-only during the upgrade."
  ` + Name() + ` obs statuspage maintenance list prod`,
	}
	cmd.AddCommand(newObsStatusIncidentCmd(), newObsStatusMaintenanceCmd())
	return cmdutil.StrictGroup(cmd)
}

func newObsStatusIncidentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "incident",
		Short: "Open, update, resolve and list an env's status incidents (drafts)",
		Long: `Open, update, resolve and list an env's status incidents.

open, update and resolve write DRAFTS (status:write; a person's ` + "`forge login`" + ` is
elevated for it, a CI or agent token must carry it). Publishing a draft needs a
person in ` + statusPublishWhere + `. list reads (obs:read).

Every write names the incident's revision it read; update and resolve read it
first, and when the incident changed in between they read it again and retry
once.

Exit codes: 1 the request is wrong (a flag, an unknown incident or component,
an env that declares no forge.StatusPage, a second revision conflict); 2 forge
could not look (no credential, an unreachable control plane, or one that does
not serve status incidents yet).`,
	}
	cmd.AddCommand(newObsStatusIncidentOpenCmd(), newObsStatusIncidentUpdateCmd(), newObsStatusIncidentResolveCmd(), newObsStatusIncidentListCmd())
	return cmdutil.StrictGroup(cmd)
}

// obsStatusOutOpts are the output flags of a statuspage verb.
type obsStatusOutOpts struct{ out obsout.Flags }

func (o *obsStatusOutOpts) register(cmd *cobra.Command) {
	f := cmd.Flags()
	f.BoolVar(&o.out.JSON, "json", false, "print one JSON document on stdout")
	f.StringVar(&o.out.Fields, "fields", "", "with --json: keep only these comma-separated dotted fields (the head is always kept)")
}

// ── open ────────────────────────────────────────────────────────────────

type obsStatusOpenOpts struct {
	obsStatusOutOpts
	title, impact, body, status, startedAt string
	components                             []string
}

func newObsStatusIncidentOpenCmd() *cobra.Command {
	var o obsStatusOpenOpts
	cmd := &cobra.Command{
		Use:   "open <env>",
		Short: "Draft a status incident and its first update",
		Long: `Draft a status incident and its first update. Nothing is public: a person
publishes the draft in ` + statusPublishWhere + `.

--component names an affected component by id: the declared component's name
slugged ("Hosted deploys" is hosted-deploys; ` + Name() + ` env render <env> shows
status_page). Repeat it for each.

  ` + Name() + ` obs statuspage incident open prod --title "Deploys are queued" --impact major \
      --component hosted-deploys --body "Deploys are waiting longer than usual."

` + obsStatusIncidentSchema.Help(),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsStatusIncidentOpen(cmd.Context(), defaultObsDeps(cmd), args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.title, "title", "", "the incident's title, as the page shows it (required)")
	f.StringVar(&o.impact, "impact", "", "minor | major | critical (required)")
	f.StringArrayVar(&o.components, "component", nil, "an affected component's id (required; repeatable)")
	f.StringVar(&o.body, "body", "", "the first update's text, plain text (required)")
	f.StringVar(&o.status, "status", "", "the first update's step: investigating | identified | monitoring (default investigating)")
	f.StringVar(&o.startedAt, "started-at", "", "when the problem began, RFC 3339 (default now)")
	o.register(cmd)
	return cmd
}

func (o obsStatusOpenOpts) request(now time.Time) (obsbackend.CreateStatusIncidentRequest, error) {
	req := obsbackend.CreateStatusIncidentRequest{Title: strings.TrimSpace(o.title), Body: strings.TrimSpace(o.body)}
	if err := statusText("--title", req.Title, maxStatusTitle); err != nil {
		return req, err
	}
	impact := strings.ToLower(strings.TrimSpace(o.impact))
	if !slices.Contains(obsbackend.StatusImpacts, impact) {
		return req, obsbackend.Wrong("--impact is one of %s", strings.Join(obsbackend.StatusImpacts, ", "))
	}
	req.Impact = impact
	if len(o.components) == 0 {
		return req, obsbackend.Wrong("--component names at least one affected component (the declared component's name slugged)")
	}
	comps, err := statusComponentIDs(o.components)
	if err != nil {
		return req, err
	}
	req.Components = comps
	if err := statusText("--body", req.Body, maxStatusBody); err != nil {
		return req, err
	}
	if s := strings.ToLower(strings.TrimSpace(o.status)); s != "" {
		if s == "resolved" || !slices.Contains(obsbackend.StatusSteps, s) {
			return req, obsbackend.Wrong("--status of a new incident is one of investigating, identified, monitoring")
		}
		req.Status = s
	}
	if s := strings.TrimSpace(o.startedAt); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return req, obsbackend.Wrong("--started-at %q is not an RFC 3339 time (2026-10-22T10:00:00Z)", s)
		}
		if t.After(now) {
			return req, obsbackend.Wrong("--started-at %s is in the future", t.UTC().Format(time.RFC3339))
		}
		req.StartedAt = t.UTC()
	}
	return req, nil
}

func runObsStatusIncidentOpen(ctx context.Context, d obsDeps, env string, o obsStatusOpenOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsStatusIncident, err) }
	fields, err := o.out.Parsed(obsStatusIncidentSchema)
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
	res, err := cb.CreateStatusIncident(ctx, req)
	if err != nil {
		return fail(err)
	}
	return emitStatusDraft(d, cb, env, "open", res, o.out, fields)
}

// ── update and resolve ──────────────────────────────────────────────────

type obsStatusUpdateOpts struct {
	obsStatusOutOpts
	status, body string
}

func newObsStatusIncidentUpdateCmd() *cobra.Command {
	var o obsStatusUpdateOpts
	cmd := &cobra.Command{
		Use:   "update <env> <incident-id>",
		Short: "Draft the next update of a status incident",
		Long: `Draft the next update of a status incident: its step and what to say. Nothing
is public until a person publishes it in ` + statusPublishWhere + `.

  ` + Name() + ` obs statuspage incident update prod si_123 --status identified \
      --body "A stuck worker held the queue; we are restarting it."

` + obsStatusIncidentSchema.Help(),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsStatusIncidentDraft(cmd.Context(), defaultObsDeps(cmd), args[0], args[1], "update", o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.status, "status", "", "investigating | identified | monitoring | resolved (required)")
	f.StringVar(&o.body, "body", "", "the update's text, plain text (required)")
	o.register(cmd)
	return cmd
}

func newObsStatusIncidentResolveCmd() *cobra.Command {
	var o obsStatusUpdateOpts
	cmd := &cobra.Command{
		Use:   "resolve <env> <incident-id>",
		Short: "Draft the update that resolves a status incident",
		Long: `Draft the update that resolves a status incident. The incident is resolved
when a person publishes it in ` + statusPublishWhere + `.

  ` + Name() + ` obs statuspage incident resolve prod si_123
  ` + Name() + ` obs statuspage incident resolve prod si_123 --body "Deploys are back to normal."

` + obsStatusIncidentSchema.Help(),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.status = "resolved"
			return runObsStatusIncidentDraft(cmd.Context(), defaultObsDeps(cmd), args[0], args[1], "resolve", o)
		},
	}
	cmd.Flags().StringVar(&o.body, "body", defaultResolveBody, "the resolving update's text, plain text")
	o.register(cmd)
	return cmd
}

func runObsStatusIncidentDraft(ctx context.Context, d obsDeps, env, id, action string, o obsStatusUpdateOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsStatusIncident, err) }
	fields, err := o.out.Parsed(obsStatusIncidentSchema)
	if err != nil {
		return fail(err)
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fail(obsbackend.Wrong("the incident id is empty; %s obs statuspage incident list %s lists them", Name(), env))
	}
	status := strings.ToLower(strings.TrimSpace(o.status))
	if !slices.Contains(obsbackend.StatusSteps, status) {
		return fail(obsbackend.Wrong("--status is one of %s", strings.Join(obsbackend.StatusSteps, ", ")))
	}
	body := strings.TrimSpace(o.body)
	if err := statusText("--body", body, maxStatusBody); err != nil {
		return fail(err)
	}
	cb, err := d.Cloud(ctx, env)
	if err != nil {
		return fail(err)
	}
	res, err := draftStatusUpdate(ctx, cb, id, status, body)
	if err != nil {
		return fail(err)
	}
	return emitStatusDraft(d, cb, env, action, res, o.out, fields)
}

// draftStatusUpdate drafts an update of incident id at the revision it reads
// first. When the incident changed between the read and the write (the
// control plane's status_revision_conflict), it reads it again and retries
// once: a draft adds to the incident and overwrites nothing, so writing it
// over the newer revision loses nobody's work.
func draftStatusUpdate(ctx context.Context, cb obsbackend.Cloud, id, status, body string) (obsbackend.StatusDraftResult, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		cur, err := findStatusIncident(ctx, cb, id)
		if err != nil {
			return obsbackend.StatusDraftResult{}, err
		}
		res, err := cb.DraftStatusUpdate(ctx, obsbackend.DraftStatusUpdateRequest{
			IncidentID: cur.ID, ExpectedRevision: cur.Revision, Status: status, Body: body,
		})
		if err == nil || !obsbackend.IsStatusRevisionConflict(err) {
			return res, err
		}
		lastErr = err
	}
	return obsbackend.StatusDraftResult{}, obsbackend.Wrong("incident %s changed twice while the update was being drafted; read it again (forge obs statuspage incident list %s --all) and retry", id, cb.Env).Cause(lastErr)
}

// findStatusIncident reads one incident of the env, resolved ones included,
// for its revision.
func findStatusIncident(ctx context.Context, cb obsbackend.Cloud, id string) (obsbackend.StatusIncident, error) {
	token := ""
	for page := 0; page < maxStatusFindPages; page++ {
		res, err := cb.ListStatusIncidents(ctx, obsbackend.ListStatusIncidentsRequest{
			IncludeResolved: true, PageSize: obsbackend.MaxStatusPageSize, PageToken: token,
		})
		if err != nil {
			return obsbackend.StatusIncident{}, err
		}
		for _, i := range res.Incidents {
			if i.ID == id {
				return i, nil
			}
		}
		if token = res.NextPageToken; token == "" {
			break
		}
	}
	return obsbackend.StatusIncident{}, obsbackend.Wrong("env %s has no status incident %s", cb.Env, id).
		With(obsbackend.Cmd("forge", "obs", "statuspage", "incident", "list", cb.Env, "--all"))
}

// emitStatusDraft renders the incident a write left, and where to publish it.
func emitStatusDraft(d obsDeps, cb obsbackend.Cloud, env, action string, res obsbackend.StatusDraftResult, out obsout.Flags, fields []string) error {
	inc := statusIncidentDoc(res.Incident)
	publish := obsStatusPublishDoc{Where: statusPublishWhere, URL: obsConsole().Home(env)}
	doc := obsStatusIncidentWriteDoc{
		Scope: statusScope(d, cb), QueryMode: QueryModeStructured, Action: action, Incident: inc, UpdateID: res.UpdateID, Publish: publish,
		Suggested: obsout.Suggest(
			obsout.Command("forge", "obs", "statuspage", "incident", "update", env, inc.ID, "--status", "<status>", "--body", "<text>"),
			obsout.Command("forge", "obs", "statuspage", "incident", "list", env),
		),
	}
	if action == "resolve" {
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "statuspage", "incident", "list", env, "--all"))
	}
	doc.Stamp(schemaObsStatusIncident, nil)
	if done, err := out.Emit(d.Stdout, obsStatusIncidentSchema, doc, fields); done || err != nil {
		return err
	}
	w := d.Stdout
	switch action {
	case "open":
		fmt.Fprintf(w, "Drafted status incident %s on %s: %q (%s; %s)\n", inc.ID, env, inc.Title, inc.Impact, statusComponentList(inc.Components))
	case "resolve":
		fmt.Fprintf(w, "Drafted the resolving update %s of status incident %s on %s\n", res.UpdateID, inc.ID, env)
	default:
		fmt.Fprintf(w, "Drafted update %s (%s) of status incident %s on %s\n", res.UpdateID, statusOfUpdate(res), inc.ID, env)
	}
	fmt.Fprintf(w, "It is a DRAFT: nothing is public until a person publishes it in %s.\n", statusPublishWhere)
	if publish.URL != "" {
		fmt.Fprintf(w, "  %s\n", publish.URL)
	}
	if action != "resolve" {
		fmt.Fprintf(w, "next: forge obs statuspage incident update %s %s --status <status> --body <text>\n", env, inc.ID)
	}
	return nil
}

// statusOfUpdate is the step of the update a draft wrote.
func statusOfUpdate(res obsbackend.StatusDraftResult) string {
	for _, u := range res.Incident.Updates {
		if u.ID == res.UpdateID && u.Status != "" {
			return u.Status
		}
	}
	return "drafted"
}

func statusComponentList(cs []obsStatusComponentDoc) string {
	ids := make([]string, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	if len(ids) == 0 {
		return "no components"
	}
	return strings.Join(ids, ", ")
}

// ── list ────────────────────────────────────────────────────────────────

type obsStatusListOpts struct {
	obsStatusOutOpts
	all bool
}

func newObsStatusIncidentListCmd() *cobra.Command {
	var o obsStatusListOpts
	cmd := &cobra.Command{
		Use:   "list <env>",
		Short: "List an env's status incidents, drafts included",
		Long: `List an env's status incidents, newest started first: the open ones (drafts
included), and with --all the resolved ones too. STATUS is the newest
published update's step, or "draft" while nothing of the incident is
published; DRAFTS counts updates waiting for a person to publish them.

  ` + Name() + ` obs statuspage incident list prod
  ` + Name() + ` obs statuspage incident list prod --all --json

` + obsStatusIncidentsSchema.Help(),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsStatusIncidentList(cmd.Context(), defaultObsDeps(cmd), args[0], o)
		},
	}
	cmd.Flags().BoolVar(&o.all, "all", false, "also list resolved incidents")
	o.register(cmd)
	cmd.Flags().IntVar(&o.out.Limit, "limit", defaultStatusLimit, "most incidents to list")
	return cmd
}

func runObsStatusIncidentList(ctx context.Context, d obsDeps, env string, o obsStatusListOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsStatusIncidents, err) }
	fields, err := o.out.Parsed(obsStatusIncidentsSchema)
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
	doc := obsStatusIncidentsDoc{Scope: statusScope(d, cb), QueryMode: QueryModeStructured, IncludeResolved: o.all, Incidents: []obsStatusIncidentDoc{}}
	token := ""
	for {
		res, err := cb.ListStatusIncidents(ctx, obsbackend.ListStatusIncidentsRequest{
			IncludeResolved: o.all, PageSize: min(o.out.Limit-len(doc.Incidents), obsbackend.MaxStatusPageSize), PageToken: token,
		})
		if err != nil {
			return fail(err)
		}
		for _, i := range res.Incidents {
			if len(doc.Incidents) == o.out.Limit {
				doc.Truncated = true
				break
			}
			doc.Incidents = append(doc.Incidents, statusIncidentDoc(i))
		}
		token = res.NextPageToken
		if token == "" || doc.Truncated {
			break
		}
		if len(doc.Incidents) >= o.out.Limit {
			doc.Truncated = true
			break
		}
	}
	if !o.all {
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "statuspage", "incident", "list", env, "--all"))
	}
	doc.Stamp(schemaObsStatusIncidents, nil)
	if done, err := o.out.Emit(d.Stdout, obsStatusIncidentsSchema, doc, fields); done || err != nil {
		return err
	}
	w := d.Stdout
	if len(doc.Incidents) == 0 {
		if o.all {
			fmt.Fprintf(w, "env %s has no status incidents\n", env)
		} else {
			fmt.Fprintf(w, "env %s has no open status incidents (--all lists resolved ones too)\n", env)
		}
		return nil
	}
	rows := make([][]string, 0, len(doc.Incidents))
	for _, i := range doc.Incidents {
		public := "no"
		if i.Public {
			public = "yes"
		}
		started := "-"
		if !i.StartedAt.IsZero() {
			started = i.StartedAt.UTC().Format("2006-01-02 15:04Z")
		}
		rows = append(rows, []string{i.ID, i.Title, i.Impact, i.Status, public, started, fmt.Sprint(i.DraftsPending)})
	}
	obsout.Table(w, []string{"ID", "TITLE", "IMPACT", "STATUS", "PUBLIC", "STARTED", "DRAFTS"}, rows, 60)
	if doc.Truncated {
		fmt.Fprintf(w, "(the first %d; --limit lists more)\n", o.out.Limit)
	}
	return nil
}

// ── shared ──────────────────────────────────────────────────────────────

func statusScope(d obsDeps, cb obsbackend.Cloud) obsout.Scope {
	now := d.Now().UTC()
	return obsout.Scope{Env: cb.Env, Backend: obsbackend.BackendCloud, EnvID: cb.EnvID, From: now, To: now}
}

// statusText checks a required text flag: present, at most limit characters.
func statusText(flag, s string, limit int) error {
	switch n := utf8.RuneCountInString(s); {
	case n == 0:
		return obsbackend.Wrong("%s is required", flag)
	case n > limit:
		return obsbackend.Wrong("%s is %d characters; at most %d", flag, n, limit)
	}
	return nil
}
