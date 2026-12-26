package cli

// `forge events list|tail|show`: the org's platform event log — a release cut
// or promoted, a health verdict, a gate, an alert firing, a new or regressed
// issue, a test run, a vulnerability scan — read from the control plane's
// PlatformEventsService (events_wire.go). These are the events Reliant
// automations trigger on (`integration: reliant_cloud, events: [...]`), so
// this is the agent's and the person's read path onto what an automation
// would see.
//
// The log is the org's, not an env's, so the verbs need no deploy tree: they
// ask the control plane this project is bound to (or --endpoint), with the
// credential every hosted verb resolves. They read the current project's
// events by default; --project names others, --all-projects reads the org.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsout"
)

const (
	// eventsDefaultSince is list's window when --since is not given.
	eventsDefaultSince = "24h"
	// eventsDefaultLimit is how many events list shows by default.
	eventsDefaultLimit = 100
	// eventsMaxLimit bounds --limit.
	eventsMaxLimit = 5000
	// eventsMaxScanPages bounds the pages one --since window reads (500
	// events each): the log is read forward from its oldest event, and an
	// org with more in its 30 days than this is told so, not read forever.
	eventsMaxScanPages = 200

	// The tail's poll backoff: from the minimum after an event lands,
	// doubling while the log is quiet, to the maximum.
	eventsTailMinBackoff = time.Second
	eventsTailMaxBackoff = 30 * time.Second

	eventsNotRecordedMsg = "this control plane does not record platform events yet"
)

// eventTypePattern is ListPlatformEventsRequest.types' item pattern: an exact
// type or a family.
var eventTypePattern = regexp.MustCompile(`^[a-z][a-z_]*\.([a-z][a-z_]*|\*)$`)

// eventsTarget is the control plane the verbs read, the project they default
// to and the org they read.
type eventsTarget struct {
	Client   cloudCaller
	Endpoint string
	// Project is forge.yaml's name, "" outside a project.
	Project string
	// OrgID is the project's org for a person's login, "" for the
	// credential's own (a machine credential has one org; a person's
	// default org answers otherwise).
	OrgID string
}

// resolveEventsTarget is a seam so tests drive the verbs against a fake
// control plane.
var resolveEventsTarget = resolveBoundEventsTarget

// resolveBoundEventsTarget picks the control plane the way `forge app` does:
// the one this project is bound to (.forge/hosted-projects.json), or the one
// --endpoint names, else Reliant cloud. A person's login acts in no org of
// its own, so the project's org is resolved once here; the reads then carry
// it as org_id and no per-call project target (a follower polls).
func resolveBoundEventsTarget(ctx context.Context, retry, flagToken, endpoint string) (eventsTarget, error) {
	url, err := undeclaredControlPlane(projectDirForKCL(), endpoint, "the org's platform events are read from the control plane this project is bound to", retry)
	if err != nil {
		return eventsTarget{}, err
	}
	ep, err := projectEndpoint("", &cloud.Declaration{Endpoint: url})
	if err != nil {
		return eventsTarget{}, err
	}
	cred, err := cloud.ResolveCredential(flagToken, ep)
	if err != nil {
		return eventsTarget{}, err
	}
	t := eventsTarget{Endpoint: ep.URL, Project: hostedProjectName()}
	if cred.Kind == "human" && ep.ProjectName != "" {
		if pid := boundProjectID(ep); pid != "" {
			ep.ProjectID = pid
		}
		// A project this control plane does not hold leaves the person's
		// default org, which is where its events would be anyway.
		if org, err := cloud.ResolveOrganization(ctx, cloud.NewClient(ep, cred)); err == nil {
			t.OrgID = org
		}
	}
	ep.ProjectName, ep.ProjectID = "", ""
	t.Client = cloud.NewClient(ep, cred)
	return t, nil
}

// eventsFilterFlags are the filters every verb shares.
type eventsFilterFlags struct {
	types        []string
	envs         []string
	workloads    []string
	projects     []string
	allProjects  bool
	eligibleOnly bool
	org          string
	token        string
	endpoint     string
	jsonOut      bool
}

func (f *eventsFilterFlags) register(cmd *cobra.Command, jsonHelp string) {
	fs := cmd.Flags()
	fs.StringSliceVar(&f.types, "type", nil, "event types, exact (release.promoted) or a family (release.*); repeatable or comma-separated")
	fs.StringSliceVar(&f.envs, "env", nil, "environments, by name or id; repeatable")
	fs.StringSliceVar(&f.workloads, "workload", nil, "workloads (a service, worker, frontend or database name); repeatable")
	fs.StringSliceVar(&f.projects, "project", nil, "forge projects (default: this checkout's forge.yaml name); repeatable")
	fs.BoolVar(&f.allProjects, "all-projects", false, "every project of the org")
	fs.BoolVar(&f.eligibleOnly, "eligible-only", false, "only the events automations may see (leave out what an env's forge.AgentEvents keeps from them)")
	fs.StringVar(&f.org, "org", "", "the organization id (default: the credential's)")
	fs.StringVar(&f.token, "token", "", "Credential to use, ahead of the env var and the credentials file")
	fs.StringVar(&f.endpoint, "endpoint", "", "Control plane to read: one this project is bound to (.forge/hosted-projects.json) or Reliant cloud (default: the one this project is bound to)")
	fs.BoolVar(&f.jsonOut, "json", false, jsonHelp)
}

// eventsQuery is the filters as a request.
type eventsQuery struct {
	Types             []string
	Projects          []string
	Environments      []string
	Workloads         []string
	IncludeIneligible bool
	OrgID             string
}

// query validates the flags and resolves the project filter against the
// checkout's project.
func (f *eventsFilterFlags) query(t eventsTarget) (eventsQuery, error) {
	for _, t := range f.types {
		if !eventTypePattern.MatchString(t) {
			return eventsQuery{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--type %q is not an event type: use <family>.<event> (release.promoted) or <family>.* (release.*)", t)}
		}
	}
	if f.allProjects && len(f.projects) > 0 {
		return eventsQuery{}, exitCodeError{code: exitWrong, msg: "--all-projects and --project contradict each other: give one"}
	}
	q := eventsQuery{
		Types: f.types, Environments: f.envs, Workloads: f.workloads,
		IncludeIneligible: !f.eligibleOnly, OrgID: firstNonEmpty(strings.TrimSpace(f.org), t.OrgID),
	}
	switch {
	case f.allProjects:
	case len(f.projects) > 0:
		q.Projects = f.projects
	case t.Project != "":
		q.Projects = []string{t.Project}
	}
	return q, nil
}

func (q eventsQuery) request(cursor string, pageSize int) wireListPlatformEventsRequest {
	return wireListPlatformEventsRequest{
		Cursor: cursor, PageSize: pageSize, Types: q.Types, Projects: q.Projects,
		Environments: q.Environments, Workloads: q.Workloads,
		IncludeIneligible: q.IncludeIneligible, OrgID: q.OrgID,
	}
}

// manyProjects reports whether a list can show more than one project, so
// each line names its own.
func (q eventsQuery) manyProjects() bool { return len(q.Projects) != 1 }

// eventsPage is one ListPlatformEvents answer, decoded.
type eventsPage struct {
	Events     []platformEvent
	NextCursor string
	HasMore    bool
	HeadCursor string
}

func listEventsPage(ctx context.Context, c cloudCaller, req wireListPlatformEventsRequest) (eventsPage, error) {
	var resp wireListPlatformEventsResponse
	if err := c.Call(ctx, procListPlatformEvents, req, &resp); err != nil {
		return eventsPage{}, err
	}
	page := eventsPage{NextCursor: resp.NextCursor, HasMore: resp.HasMore, HeadCursor: resp.HeadCursor}
	for _, raw := range resp.Events {
		ev, err := decodePlatformEvent(raw)
		if err != nil {
			return eventsPage{}, err
		}
		page.Events = append(page.Events, ev)
	}
	return page, nil
}

// eventsSince is --since: a time (a duration ago, RFC 3339 or a date) or a
// cursor an earlier read returned.
type eventsSince struct {
	Raw    string
	After  time.Time
	Cursor string
}

func parseEventsSince(s string, now time.Time) eventsSince {
	s = strings.TrimSpace(s)
	if s == "" {
		return eventsSince{}
	}
	if t, err := parseSince(s, now); err == nil {
		return eventsSince{Raw: s, After: t}
	}
	return eventsSince{Raw: s, Cursor: s}
}

// eventsErr explains a failed read. cursor is the --since cursor the request
// carried, "" for none.
func eventsErr(err error, endpoint string, types []string, cursor string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	var ce *cloud.Error
	switch {
	case hostedUnimplemented(err):
		return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s (%s serves no PlatformEventsService): it needs a newer control plane", eventsNotRecordedMsg, endpoint)}
	case errors.As(err, &ce) && ce.HasCode(cloud.CodePermissionDenied):
		return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s refused to list platform events: this credential may read no event family. "+
			"Each family needs its own read scope (%s); a person reads alert and issue events as a member of the organization. "+
			"Sign in as a member (%s), or use a token carrying the scope: %s", endpoint, eventScopeHint(types), cloud.SignInHint(), appCallMessage(err))}
	case errors.As(err, &ce) && ce.HasCode(cloud.CodeInvalidArgument) && cursor != "":
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("--since %q is neither a time (7d, 36h, 90m, RFC 3339, a date) nor a cursor this control plane returned: %s\n"+
			"fix: pass a time, or start again from the head with `forge events tail`", cursor, appCallMessage(err))}
	case errors.As(err, &ce) && ce.HasCode(cloud.CodeInvalidArgument):
		return exitCodeError{code: exitWrong, msg: "the control plane refused the request: " + appCallMessage(err)}
	}
	return exitCodeError{code: exitUndetermined, msg: err.Error()}
}

func newEventsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "events",
		Short: "List and follow the platform events your automations can trigger on",
		Long: `The org's platform event log: one typed event per state change — a release
cut, promoted or rolled back, a health verdict, a gate, a deploy that failed,
an alert firing or resolved, a new, regressed or spiking issue, a test run
(with its coverage delta), a flaky test, a vulnerability scan. Reliant
automations trigger on these (integration: reliant_cloud, events: [...]).

  forge events list                                  the last 24h of this project's events
  forge events list --type release.* --env prod --since 7d
  forge events tail --type release.health_verdict --env prod --count 1 --json
  forge events show <id>

Each family is read with its own scope (release, promotion, gate, deploy,
preview: deploy:read; alert, issue: obs:read; test_run, test: tests:read;
vulnerability: vuln:read). A family the credential cannot read is left out,
never refused. Events are kept 30 days.`,
	}
	cmd.AddCommand(newEventsListCmd(), newEventsTailCmd(), newEventsShowCmd())
	return cmdutil.StrictGroup(cmd)
}

func newEventsListCmd() *cobra.Command {
	var (
		f     eventsFilterFlags
		since string
		limit int
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List recent platform events: releases, verdicts, alerts, issues, tests, scans",
		Long: `List the org's platform events, oldest first.

--since a time (24h by default; 7d, 90m, RFC 3339, a date) shows the newest
--limit events recorded since then. --since a cursor (next_cursor or
head_cursor of an earlier --json read) shows the first --limit events after
it, and says how to read on.

Exit codes: 0 read (even when nothing matched), 1 a flag or cursor is wrong,
2 the events could not be read (no credential, refused, or a control plane
that does not record them yet).`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			run := func() error {
				if limit < 1 || limit > eventsMaxLimit {
					return exitCodeError{code: exitWrong, msg: fmt.Sprintf("--limit %d: give 1 to %d", limit, eventsMaxLimit)}
				}
				t, err := resolveEventsTarget(cmd.Context(), "forge events list", f.token, f.endpoint)
				if err != nil {
					return exitCodeError{code: exitUndetermined, msg: err.Error()}
				}
				q, err := f.query(t)
				if err != nil {
					return err
				}
				return runEventsList(cmd.Context(), t, q, parseEventsSince(since, time.Now()), limit, f.jsonOut, cmd.OutOrStdout())
			}
			err := run()
			if err != nil && f.jsonOut {
				doc := eventsListDocument{Events: []json.RawMessage{}}
				doc.stamp(err)
				_ = writeJSONDocument(cmd.OutOrStdout(), doc)
			}
			return err
		},
	}
	f.register(cmd, "print one document: the events as the control plane sends them, and the cursors to read on from")
	cmd.Flags().StringVar(&since, "since", eventsDefaultSince, "a time (24h, 7d, RFC 3339, a date) or a cursor an earlier read returned")
	cmd.Flags().IntVar(&limit, "limit", eventsDefaultLimit, "most events to show")
	return cmd
}

// eventsListDocument is `forge events list --json`. Each event is the
// control plane's PlatformEvent in proto3 JSON, as it was sent.
type eventsListDocument struct {
	jsonEnvelope
	Events []json.RawMessage `json:"events"`
	// NextCursor resumes after the last event read: `--since <it>`, or a
	// follower's starting point.
	NextCursor string `json:"next_cursor"`
	// HasMore: events after next_cursor were already there.
	HasMore bool `json:"has_more"`
	// HeadCursor is the newest position at the time of the read.
	HeadCursor string `json:"head_cursor"`
	// Omitted counts the events of a --since window older than the ones
	// shown (raise --limit to see them).
	Omitted int `json:"omitted"`
	// Truncated: the window was larger than one read scans, so events at
	// its start were not read.
	Truncated bool `json:"truncated,omitempty"`
}

// eventsResult is what a list read, before rendering.
type eventsResult struct {
	Events     []platformEvent
	NextCursor string
	HasMore    bool
	HeadCursor string
	Omitted    int
	Truncated  bool
}

// readEvents reads what list shows: after a cursor, the first limit events;
// for a time window, the newest limit events recorded since then. The log is
// read forward only, so a window is read from the oldest event kept.
func readEvents(ctx context.Context, c cloudCaller, q eventsQuery, since eventsSince, limit int) (eventsResult, error) {
	var res eventsResult
	if since.Cursor != "" {
		cursor := since.Cursor
		for len(res.Events) < limit {
			page, err := listEventsPage(ctx, c, q.request(cursor, min(maxEventsPageSize, limit-len(res.Events))))
			if err != nil {
				return res, err
			}
			res.Events = append(res.Events, page.Events...)
			res.NextCursor, res.HasMore, res.HeadCursor = page.NextCursor, page.HasMore, page.HeadCursor
			cursor = page.NextCursor
			if !page.HasMore {
				break
			}
		}
		if len(res.Events) > limit {
			res.Events = res.Events[:limit]
		}
		return res, nil
	}
	cursor := ""
	for pages := 0; ; pages++ {
		if pages == eventsMaxScanPages {
			res.Truncated = true
			break
		}
		page, err := listEventsPage(ctx, c, q.request(cursor, maxEventsPageSize))
		if err != nil {
			return res, err
		}
		for _, ev := range page.Events {
			if !since.After.IsZero() && ev.windowTime().Before(since.After) {
				continue
			}
			res.Events = append(res.Events, ev)
			if len(res.Events) > limit {
				res.Events = res.Events[1:]
				res.Omitted++
			}
		}
		res.NextCursor, res.HeadCursor = page.NextCursor, page.HeadCursor
		cursor = page.NextCursor
		if !page.HasMore {
			break
		}
	}
	return res, nil
}

func runEventsList(ctx context.Context, t eventsTarget, q eventsQuery, since eventsSince, limit int, jsonOut bool, stdout io.Writer) error {
	res, err := readEvents(ctx, t.Client, q, since, limit)
	if err != nil {
		return eventsErr(err, t.Endpoint, q.Types, since.Cursor)
	}
	if jsonOut {
		doc := eventsListDocument{
			Events: make([]json.RawMessage, 0, len(res.Events)), NextCursor: res.NextCursor,
			HasMore: res.HasMore, HeadCursor: res.HeadCursor, Omitted: res.Omitted, Truncated: res.Truncated,
		}
		for _, ev := range res.Events {
			doc.Events = append(doc.Events, ev.Raw)
		}
		doc.stamp(nil)
		return writeJSONDocument(stdout, doc)
	}
	out := obsout.NewSanitizingWriter(stdout)
	if len(res.Events) == 0 {
		what := "no events"
		if since.Cursor != "" {
			what += " after that cursor"
		} else if since.Raw != "" {
			what += " since " + since.Raw
		}
		fmt.Fprintf(out, "%s%s. A family your credential cannot read is left out: %s.\n", what, eventsFilterText(q), eventScopeHint(q.Types))
		return nil
	}
	for _, ev := range res.Events {
		writeEventLine(out, ev, q.manyProjects())
	}
	switch {
	case res.Truncated:
		fmt.Fprintf(out, "… the window holds more events than one read scans (%d); the oldest were not read: narrow it with --type, --env or a shorter --since\n", eventsMaxScanPages*maxEventsPageSize)
	case res.Omitted > 0:
		fmt.Fprintf(out, "… %d older event(s) since %s not shown: raise --limit\n", res.Omitted, since.Raw)
	case res.HasMore:
		fmt.Fprintf(out, "… more: forge events list --since %s\n", res.NextCursor)
	}
	return nil
}

// eventsFilterText says which filters narrowed an empty answer.
func eventsFilterText(q eventsQuery) string {
	var parts []string
	for _, f := range []struct {
		name string
		vals []string
	}{{"type", q.Types}, {"project", q.Projects}, {"env", q.Environments}, {"workload", q.Workloads}} {
		if len(f.vals) > 0 {
			parts = append(parts, f.name+" "+strings.Join(f.vals, ","))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}

// writeEventLine prints one event: time, type, where, summary.
func writeEventLine(w io.Writer, ev platformEvent, withProject bool) {
	line := fmt.Sprintf("%s  %-28s  %-20s  %s", ev.when().UTC().Format(time.RFC3339), ev.Type, ev.where(withProject), eventSummary(ev))
	if !ev.AgentEligible {
		line += "  [not for automations]"
	}
	fmt.Fprintln(w, strings.TrimRight(line, " "))
}

func newEventsTailCmd() *cobra.Command {
	var (
		f     eventsFilterFlags
		since string
		count int
	)
	cmd := &cobra.Command{
		Use:   "tail",
		Short: "Follow platform events as they are recorded",
		Long: `Follow the org's platform events: print each new event as it is recorded,
until interrupted or --count events have been printed.

It starts at the head (only events recorded from now on), or at --since: a
time (the events recorded since then are printed first) or a cursor an
earlier read returned. It polls, sooner while events are landing and backing
off to every 30 seconds while the log is quiet; a control plane that is
briefly unreachable is retried.

--json prints one event per line, each the control plane's PlatformEvent in
proto3 JSON.

  forge events tail --type release.health_verdict --env prod --count 1 --json

Exit codes: 0 interrupted or --count reached, 1 a flag or cursor is wrong,
2 the events could not be read.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if count < 0 {
				return exitCodeError{code: exitWrong, msg: "--count must be 0 (forever) or more"}
			}
			t, err := resolveEventsTarget(cmd.Context(), "forge events tail", f.token, f.endpoint)
			if err != nil {
				return exitCodeError{code: exitUndetermined, msg: err.Error()}
			}
			q, err := f.query(t)
			if err != nil {
				return err
			}
			return runEventsTail(cmd.Context(), t, q, eventsTailOptions{
				Since: parseEventsSince(since, time.Now()), Count: count, JSON: f.jsonOut,
				Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr(), Wait: eventsWait,
			})
		},
	}
	f.register(cmd, "print one event per line, each the control plane's PlatformEvent in JSON")
	cmd.Flags().StringVar(&since, "since", "", "start from a time (1h, RFC 3339, a date) or a cursor an earlier read returned (default: now)")
	cmd.Flags().IntVar(&count, "count", 0, "stop after this many events (0: follow until interrupted)")
	return cmd
}

// eventsWait sleeps d, or until ctx is done. A seam: tests step the tail's
// polls without a clock.
var eventsWait = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type eventsTailOptions struct {
	Since  eventsSince
	Count  int
	JSON   bool
	Stdout io.Writer
	Stderr io.Writer
	Wait   func(context.Context, time.Duration) error
}

// eventsTransient reports a failure a follower waits out: the control plane
// unreachable, overloaded or slow, not a refusal.
func eventsTransient(err error) bool {
	var ce *cloud.Error
	if !errors.As(err, &ce) {
		var ne net.Error
		return errors.As(err, &ne)
	}
	switch {
	case ce.HasCode(cloud.CodeUnavailable), ce.HasCode(cloud.CodeDeadlineExceeded), ce.HasCode(cloud.CodeResourceExhausted):
		return true
	case ce.Code == "" && ce.HTTPStatus >= 500:
		return true
	}
	return false
}

func runEventsTail(ctx context.Context, t eventsTarget, q eventsQuery, o eventsTailOptions) error {
	out := o.Stdout
	if !o.JSON {
		out = obsout.NewSanitizingWriter(o.Stdout)
	}
	printed := 0
	emit := func(ev platformEvent) (done bool, err error) {
		if o.JSON {
			var line bytes.Buffer
			if err := json.Compact(&line, ev.Raw); err != nil {
				return false, err
			}
			line.WriteByte('\n')
			if _, err := out.Write(line.Bytes()); err != nil {
				return false, err
			}
		} else {
			writeEventLine(out, ev, q.manyProjects())
		}
		printed++
		return o.Count > 0 && printed >= o.Count, nil
	}

	// Where to start: a cursor as given; a window read (and printed) up to
	// its head; else the head itself, which replays nothing.
	cursor := o.Since.Cursor
	switch {
	case cursor != "":
	case !o.Since.After.IsZero():
		res, err := readEvents(ctx, t.Client, q, o.Since, eventsMaxLimit)
		if err != nil {
			return quietCancel(eventsErr(err, t.Endpoint, q.Types, ""))
		}
		for _, ev := range res.Events {
			if done, err := emit(ev); done || err != nil {
				return err
			}
		}
		cursor = res.NextCursor
	default:
		page, err := listEventsPage(ctx, t.Client, q.request("", 1))
		if err != nil {
			return quietCancel(eventsErr(err, t.Endpoint, q.Types, ""))
		}
		cursor = page.HeadCursor
	}
	if !o.JSON {
		fmt.Fprintf(o.Stderr, "following platform events on %s%s (Ctrl-C to stop)\n", t.Endpoint, eventsFilterText(q))
	}

	backoff, failing := eventsTailMinBackoff, false
	for {
		page, err := listEventsPage(ctx, t.Client, q.request(cursor, maxEventsPageSize))
		switch {
		case err != nil && ctx.Err() != nil:
			return nil
		case err != nil && eventsTransient(err):
			if !failing {
				fmt.Fprintf(o.Stderr, "note: reading platform events failed, retrying: %v\n", err)
			}
			failing = true
			if werr := o.Wait(ctx, backoff); werr != nil {
				return nil
			}
			backoff = min(backoff*2, eventsTailMaxBackoff)
			continue
		case err != nil:
			return eventsErr(err, t.Endpoint, q.Types, o.Since.Cursor)
		}
		if failing {
			fmt.Fprintln(o.Stderr, "note: reading platform events again")
			failing = false
		}
		for _, ev := range page.Events {
			if done, err := emit(ev); done || err != nil {
				return err
			}
		}
		if page.NextCursor != "" {
			cursor = page.NextCursor
		}
		if page.HasMore {
			continue
		}
		if len(page.Events) > 0 {
			backoff = eventsTailMinBackoff
		}
		if werr := o.Wait(ctx, backoff); werr != nil {
			return nil
		}
		if len(page.Events) == 0 {
			backoff = min(backoff*2, eventsTailMaxBackoff)
		}
	}
}

// quietCancel is nil for an interrupt: stopping a follower is success.
func quietCancel(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func newEventsShowCmd() *cobra.Command {
	var (
		token, endpoint, org string
		jsonOut              bool
	)
	cmd := &cobra.Command{
		Use:   "show <event-id>",
		Short: "Show one platform event in full, its payload included",
		Long: `Show one platform event: its envelope (project, env, workload, release,
actor, subject) and its typed payload.

Exit codes: 0 shown, 1 no such event you may read (it does not exist, was
pruned after 30 days, or is of a family or env your credential cannot read),
2 it could not be read.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			run := func() error {
				t, err := resolveEventsTarget(cmd.Context(), "forge events show "+args[0], token, endpoint)
				if err != nil {
					return exitCodeError{code: exitUndetermined, msg: err.Error()}
				}
				return runEventsShow(cmd.Context(), t, args[0], firstNonEmpty(strings.TrimSpace(org), t.OrgID), jsonOut, cmd.OutOrStdout())
			}
			err := run()
			if err != nil && jsonOut {
				var doc eventsShowDocument
				doc.stamp(err)
				_ = writeJSONDocument(cmd.OutOrStdout(), doc)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&org, "org", "", "the organization id (default: the credential's)")
	cmd.Flags().StringVar(&token, "token", "", "Credential to use, ahead of the env var and the credentials file")
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "Control plane to read: one this project is bound to (.forge/hosted-projects.json) or Reliant cloud (default: the one this project is bound to)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print one document carrying the event as the control plane sends it")
	return cmd
}

// eventsShowDocument is `forge events show --json`.
type eventsShowDocument struct {
	jsonEnvelope
	Event json.RawMessage `json:"event,omitempty"`
}

func runEventsShow(ctx context.Context, t eventsTarget, id, org string, jsonOut bool, stdout io.Writer) error {
	req := map[string]any{"id": id}
	if org != "" {
		req["orgId"] = org
	}
	var resp struct {
		Event json.RawMessage `json:"event"`
	}
	if err := t.Client.Call(ctx, procGetPlatformEvent, req, &resp); err != nil {
		var ce *cloud.Error
		if errors.As(err, &ce) && (ce.HasCode(cloud.CodeNotFound) || (ce.HasCode(cloud.CodeInvalidArgument) && !hostedUnimplemented(err))) {
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf("no platform event %s on %s that this credential may read: it does not exist, "+
				"was pruned (events are kept 30 days), or is of a family or environment the credential cannot read", id, t.Endpoint)}
		}
		return eventsErr(err, t.Endpoint, nil, "")
	}
	ev, err := decodePlatformEvent(resp.Event)
	if err != nil {
		return exitCodeError{code: exitUndetermined, msg: err.Error()}
	}
	if jsonOut {
		doc := eventsShowDocument{Event: ev.Raw}
		doc.stamp(nil)
		return writeJSONDocument(stdout, doc)
	}
	writeEventDetail(obsout.NewSanitizingWriter(stdout), ev)
	return nil
}

// writeEventDetail prints one event's envelope, then its payload as JSON.
func writeEventDetail(w io.Writer, ev platformEvent) {
	fmt.Fprintf(w, "%s  %s\n", ev.Type, ev.when().UTC().Format(time.RFC3339))
	if s := eventSummary(ev); s != "" {
		fmt.Fprintf(w, "  %s\n", s)
	}
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(w, "  %-12s %s\n", k, v)
		}
	}
	fmt.Fprintln(w)
	row("id", ev.ID)
	row("project", ev.Project)
	if e := ev.Environment; e != nil {
		row("env", strings.TrimSpace(firstNonEmpty(e.Name, e.ID)+parenIf(e.Kind)))
	}
	row("workload", ev.Workload)
	if r := ev.Release; r != nil {
		row("release", strings.TrimSpace(r.Version+parenIf(shortCommit(r.Commit))))
	}
	if a := ev.Actor; a != nil {
		row("actor", strings.TrimSpace(a.Kind+" "+firstNonEmpty(a.Name, a.ID)+suffixIf(" via ", a.Via)))
	}
	if s := ev.Subject; s != nil {
		row("subject", strings.TrimSpace(s.Kind+" "+firstNonEmpty(s.Label, s.ID)))
		row("url", s.URL)
	}
	eligible := "eligible"
	if !ev.AgentEligible {
		eligible = "not eligible: the env's forge.AgentEvents keeps it from automations"
	}
	row("automations", eligible)
	if !ev.RecordedAt.IsZero() {
		row("recorded", ev.RecordedAt.UTC().Format(time.RFC3339))
	}
	row("cursor", ev.Cursor)
	if len(ev.Payload) > 0 {
		var pretty strings.Builder
		var v any
		if json.Unmarshal(ev.Payload, &v) == nil {
			enc := json.NewEncoder(&pretty)
			enc.SetIndent("  ", "  ")
			_ = enc.Encode(v)
		}
		fmt.Fprintf(w, "\n  payload (%s):\n  %s", ev.PayloadArm, pretty.String())
	}
}
