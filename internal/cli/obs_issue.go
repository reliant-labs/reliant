package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/internal/suspect"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

const schemaObsIssue = "forge.obs.issue/v1"

var obsIssueSchema = obsout.Schema{
	Name: schemaObsIssue,
	Fields: []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.services", "scope.instance", "scope.instance.id", "scope.instance.label", "scope.instance.user",
		"query_mode",
		"issue", "issue.id", "issue.platform", "issue.service", "issue.title", "issue.culprit", "issue.exception_type",
		"issue.status", "issue.first_seen", "issue.last_seen", "issue.first_version", "issue.last_version",
		"issue.events", "issue.affected", "issue.affected_unit", "issue.latest_trace_id", "issue.resolved_at", "issue.resolved_version",
		"issue.regressed_at", "issue.ignored_until", "issue.incident_key", "issue.related_count",
		"issue.assignee", "issue.assignee.id", "issue.assignee.name",
		"incident_issue_ids",
		"timeline", "timeline.id", "timeline.time", "timeline.issue_id", "timeline.kind",
		"timeline.actor", "timeline.actor.kind", "timeline.actor.id", "timeline.actor.name",
		"timeline.status", "timeline.status.from", "timeline.status.to", "timeline.status.version", "timeline.status.ignored_until",
		"timeline.comment", "timeline.comment.id", "timeline.comment.issue_id", "timeline.comment.author", "timeline.comment.author.id",
		"timeline.comment.author.name", "timeline.comment.body", "timeline.comment.created_at", "timeline.comment.updated_at",
		"timeline.assignment", "timeline.assignment.from", "timeline.assignment.from.id", "timeline.assignment.from.name",
		"timeline.assignment.to", "timeline.assignment.to.id", "timeline.assignment.to.name",
		"timeline.chat", "timeline.chat.chat_id", "timeline.chat.title", "timeline.chat.linked_by", "timeline.chat.linked_by.id",
		"timeline.chat.linked_by.name", "timeline.chat.linked_at",
		"timeline_omitted", "timeline_issue_id", "timeline_note",
		"comment", "comment.id", "comment.issue_id", "comment.author", "comment.author.id", "comment.author.name",
		"comment.body", "comment.created_at", "comment.updated_at",
		"deleted_comment", "deleted_comment.id",
		"latest_event", "latest_event.time", "latest_event.trace_id", "latest_event.span_id", "latest_event.version",
		"latest_event.message", "latest_event.attributes.*", "latest_event.session_id", "latest_event.url_path",
		"events", "events.time", "events.trace_id", "events.span_id", "events.version", "events.message", "events.attributes.*",
		"bug_reports", "bug_reports.id", "bug_reports.time", "bug_reports.product", "bug_reports.severity", "bug_reports.title",
		"bug_reports.summary", "bug_reports.expected", "bug_reports.actual", "bug_reports.evidence",
		"frames", "frames.function", "frames.file", "frames.line", "frames.in_app", "frames.module", "frames.symbolicated", "frames.inlined",
		"symbolication", "symbolication.build", "symbolication.symbolicated", "symbolication.missing",
		"by_version", "by_version.version", "by_version.events", "by_version.affected", "by_version.affected_unit", "by_version.first_seen", "by_version.last_seen",
		"co_occurring_issue_ids", "incident_issue_ids",
		"release", "release.version", "release.promotion_id", "release.promoted_at", "release.unsettled",
		"first_release", "first_release.version", "first_release.git_commit", "first_release.commit_range", "first_release.promoted_at",
		"suspect_commits", "suspect_commits.sha", "suspect_commits.subject", "suspect_commits.author", "suspect_commits.time",
		"suspect_commits.files", "suspect_commits.pr", "suspect_note",
		"statements", "statements.purpose", "statements.sql", "statements.params.*",
		"runbooks", "runbooks.name", "runbooks.description", "runbooks.store", "runbooks.path", "runbooks.on",
		"suggested",
	},
}

type obsIssueEventDoc struct {
	Time       time.Time         `json:"time"`
	TraceID    string            `json:"trace_id,omitempty"`
	SpanID     string            `json:"span_id,omitempty"`
	Version    string            `json:"version,omitempty"`
	Message    string            `json:"message,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
	SessionID  string            `json:"session_id,omitempty"`
	URLPath    string            `json:"url_path,omitempty"`
}

func issueEventDoc(e obsbackend.IssueEvent) obsIssueEventDoc {
	return obsIssueEventDoc{Time: e.Time, TraceID: e.TraceID, SpanID: e.SpanID, Version: e.Version, Message: e.Message,
		Attributes: e.Attributes, SessionID: e.SessionID, URLPath: e.URLPath}
}

// obsBugReportDoc is one bug report (`forge report-bug`, an agent's
// report_bug) an issue of a bug-report source groups: its body, which rides
// on the event as bug_report.* attributes. The issue's title is normalized
// (<n>, <str>), so the body is the only place the report itself is readable.
type obsBugReportDoc struct {
	ID       string    `json:"id,omitempty"`
	Time     time.Time `json:"time"`
	Product  string    `json:"product,omitempty"`
	Severity string    `json:"severity,omitempty"`
	Title    string    `json:"title,omitempty"`
	Summary  string    `json:"summary,omitempty"`
	Expected string    `json:"expected,omitempty"`
	Actual   string    `json:"actual,omitempty"`
	Evidence string    `json:"evidence,omitempty"`
}

// bugReportAttr is the attribute prefix a bug report's fields ride under.
const bugReportAttr = "bug_report."

// bugReportsOf collects the bug reports the events carry, newest first, one
// per report id (the latest event is usually also the newest of the events).
func bugReportsOf(events ...obsIssueEventDoc) []obsBugReportDoc {
	var out []obsBugReportDoc
	seen := map[string]bool{}
	for _, e := range events {
		a := e.Attributes
		r := obsBugReportDoc{ID: a[bugReportAttr+"id"], Time: e.Time, Product: a[bugReportAttr+"product"],
			Severity: a[bugReportAttr+"severity"], Title: a[bugReportAttr+"title"], Summary: a[bugReportAttr+"summary"],
			Expected: a[bugReportAttr+"expected"], Actual: a[bugReportAttr+"actual"], Evidence: a[bugReportAttr+"evidence"]}
		if r.Title == "" && r.Summary == "" && r.Actual == "" && r.Evidence == "" {
			continue // not a bug report's event
		}
		key := r.ID
		if key == "" {
			key = e.Time.String() + "\x00" + r.Title
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}

type obsIssueFrameDoc struct {
	Function string `json:"function,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	InApp    bool   `json:"in_app,omitempty"`
	// Module, Symbolicated and Inlined are a mobile app's frame's: its binary
	// or bundle, whether a debug file of its build resolved it, and whether it
	// was inlined into the frame after it.
	Module       string `json:"module,omitempty"`
	Symbolicated bool   `json:"symbolicated,omitempty"`
	Inlined      bool   `json:"inlined,omitempty"`
}

// obsIssueSymbolicationDoc says how a mobile app's issue was read through
// its build's debug files.
type obsIssueSymbolicationDoc struct {
	Build        string   `json:"build"`
	Symbolicated bool     `json:"symbolicated"`
	Missing      []string `json:"missing,omitempty"`
}

type obsIssueVersionDoc struct {
	Version      string    `json:"version"`
	Events       int64     `json:"events"`
	Affected     int64     `json:"affected"`
	AffectedUnit string    `json:"affected_unit,omitempty"`
	FirstSeen    time.Time `json:"first_seen,omitzero"`
	LastSeen     time.Time `json:"last_seen,omitzero"`
}

type obsIssueReleaseDoc struct {
	Version     string    `json:"version"`
	GitCommit   string    `json:"git_commit,omitempty"`
	CommitRange string    `json:"commit_range,omitempty"`
	PromotedAt  time.Time `json:"promoted_at,omitzero"`
}

type obsSuspectDoc struct {
	SHA     string    `json:"sha"`
	Subject string    `json:"subject"`
	Author  string    `json:"author,omitempty"`
	Time    time.Time `json:"time"`
	Files   []string  `json:"files,omitempty"`
	PR      int       `json:"pr,omitempty"`
}

type obsIssueDoc struct {
	obsout.Head
	Scope       obsout.Scope       `json:"scope"`
	QueryMode   string             `json:"query_mode"`
	Issue       obsIssueRowDoc     `json:"issue"`
	LatestEvent *obsIssueEventDoc  `json:"latest_event,omitempty"`
	Events      []obsIssueEventDoc `json:"events,omitempty"`
	// BugReports are the bodies of the bug reports the shown events carry.
	BugReports []obsBugReportDoc  `json:"bug_reports,omitempty"`
	Frames     []obsIssueFrameDoc `json:"frames,omitempty"`
	// Symbolication is set for a mobile app's issue whose build has debug
	// files filed (forge obs client-symbols).
	Symbolication *obsIssueSymbolicationDoc `json:"symbolication,omitempty"`
	ByVersion     []obsIssueVersionDoc      `json:"by_version,omitempty"`
	CoOccurring   []string                  `json:"co_occurring_issue_ids,omitempty"`
	// Incident are the other issues of this issue's incident: the same cause,
	// first seen close in time, in any service.
	Incident []string `json:"incident_issue_ids,omitempty"`
	obsIssueTimeline
	// Release is the release live in the env when the issue was last seen.
	Release      *liveRelease           `json:"release,omitempty"`
	FirstRelease *obsIssueReleaseDoc    `json:"first_release,omitempty"`
	Suspects     []obsSuspectDoc        `json:"suspect_commits"`
	SuspectNote  string                 `json:"suspect_note,omitempty"`
	Statements   []obsbackend.Statement `json:"statements,omitempty"`
	// Runbooks are the runbook pages bound to the issue, its service or its
	// env (obs_runbooks.go).
	Runbooks  []obsRunbookDoc `json:"runbooks"`
	Suggested []string        `json:"suggested,omitempty"`
}

// obsIssueSuspects finds the suspect commits of an issue in the developer's
// checkout. A seam: tests point it at a temp repository.
var obsIssueSuspects = func(ctx context.Context, commitRange string, files []string) ([]suspect.Commit, error) {
	return suspect.Finder{Dir: projectDirForKCL()}.Find(ctx, commitRange, files)
}

type obsIssueOpts struct {
	obsCommon
	events        int
	timelineLimit int
}

func newObsIssueCmd() *cobra.Command { return newObsIssueCmdWith(defaultObsDeps) }

// newObsIssueCmdWith is newObsIssueCmd reading the world through deps: the
// CLI passes defaultObsDeps, the hosted MCP tools their own (mcp_hosted.go).
func newObsIssueCmdWith(deps obsDepsFunc) *cobra.Command {
	var o obsIssueOpts
	cmd := &cobra.Command{
		Use:   "issue <id> [env]",
		Short: "Everything needed to fix one issue; resolve, ignore and unresolve triage it",
		Long: `Show one error issue: the issue, its latest event and call site, its events per
version, the issues that fire in the same traces, the release it first appeared
in, and the suspect commits: the commits of that release's range (or, with no
range known, the last 20) that touched the files the error was raised from,
read from this checkout with git. A hosted env also shows who it is assigned to,
the incident it belongs to (the other issues with the same cause, first seen
close together: related_count and incident_key), and the newest
--timeline-limit timeline entries, oldest first. An issue that groups bug
reports (forge report-bug, an agent's report_bug) shows the body of each report
its latest event and --events carry: id, severity, title, summary, expected,
actual and evidence. [env] defaults to dev. On a hosted env <id> may be a unique
prefix of the issue's id, such as the 8 characters a table or a bug report
shows, here and in every verb below.

  ` + Name() + ` obs issue ISS-7f3a prod
  ` + Name() + ` obs issue sfp1-0123456789abcdef dev --events 10
  ` + Name() + ` obs issue resolve ISS-7f3a prod --in next
  ` + Name() + ` obs issue ignore ISS-7f3a prod --until 72h
  ` + Name() + ` obs issue unresolve ISS-7f3a prod
  ` + Name() + ` obs issue comment ISS-7f3a "checked the pool; it is the new retry loop" prod
  ` + Name() + ` obs issue assign ISS-7f3a <user-id|none> prod

Triage needs a hosted env: a local issue is a query over logs and has no state.

` + obsIssueSchema.Help(),
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsIssue(cmd.Context(), deps(cmd), args[0], obsEnvArg(args, 1), o)
		},
	}
	o.register(cmd, 72*time.Hour, 0)
	cmd.Flags().IntVar(&o.events, "events", 5, "newest events to include (0 = none)")
	cmd.Flags().IntVar(&o.timelineLimit, "timeline-limit", defaultTimelineLimit, fmt.Sprintf("newest timeline entries (comments, status changes, assignment, linked chats) to include, oldest first (0 = none; at most %d)", maxTimelineLimit))
	_ = cmd.Flags().MarkHidden("limit")
	cmd.AddCommand(newObsIssueTriageCmd("resolve"), newObsIssueTriageCmd("ignore"), newObsIssueTriageCmd("unresolve"),
		newObsIssueCommentCmd(), newObsIssueEditCommentCmd(), newObsIssueDeleteCommentCmd(), newObsIssueAssignCmd())
	return cmd
}

func runObsIssue(ctx context.Context, d obsDeps, id, env string, o obsIssueOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsIssueSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsIssue, err)
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsIssue, err) }
	if o.events < 0 || o.events > obsquery.MaxIssueEvents {
		return fail(obsbackend.Wrong("--events must be 0-%d", obsquery.MaxIssueEvents))
	}
	if o.timelineLimit < 0 || o.timelineLimit > maxTimelineLimit {
		return fail(obsbackend.Wrong("--timeline-limit must be 0-%d", maxTimelineLimit))
	}
	n, err := o.narrow(d.Now())
	if err != nil {
		return fail(err)
	}
	b, _, err := o.open(ctx, d, env, "issue")
	if err != nil {
		return fail(err)
	}
	r, err := issueReader(b)
	if err != nil {
		return fail(err)
	}
	res, err := r.GetIssue(ctx, obsbackend.GetIssueRequest{Narrow: n, ID: id})
	if err != nil {
		return fail(err)
	}
	// The backend may have resolved a short id to the full one: every read
	// below asks by the full id.
	if res.Issue.ID != "" {
		id = res.Issue.ID
	}
	labelClientIssue(&res.Issue, o.facts.ClientApps)
	res.Issue.Culprit = displayCulprit(res.Issue.Culprit, res.LatestEvent)
	doc := obsIssueDoc{Scope: obsScope(b.Info(), n), QueryMode: QueryModeStructured, Suspects: []obsSuspectDoc{}, Runbooks: []obsRunbookDoc{}, Statements: nil}
	doc.Issue = issueRowDoc(res.Issue)
	if n.Explain {
		doc.Statements = res.Statements
		doc.Stamp(schemaObsIssue, nil)
		if done, err := o.out.Emit(d.Stdout, obsIssueSchema, doc, fields); done || err != nil {
			return err
		}
		explainText(d.Stdout, res.Statements)
		return nil
	}
	if res.LatestEvent != nil {
		e := issueEventDoc(*res.LatestEvent)
		doc.LatestEvent = &e
	}
	for _, f := range res.Frames {
		doc.Frames = append(doc.Frames, obsIssueFrameDoc{Function: f.Function, File: f.File, Line: f.Line, InApp: f.InApp,
			Module: f.Module, Symbolicated: f.Symbolicated, Inlined: f.Inlined})
	}
	if s := res.Symbolication; s != nil {
		doc.Symbolication = &obsIssueSymbolicationDoc{Build: s.Build, Symbolicated: s.Symbolicated, Missing: s.Missing}
	}
	for _, v := range res.ByVersion {
		doc.ByVersion = append(doc.ByVersion, obsIssueVersionDoc{Version: v.Version, Events: v.Events, Affected: v.Affected, AffectedUnit: v.AffectedUnit, FirstSeen: v.FirstSeen, LastSeen: v.LastSeen})
	}
	doc.CoOccurring = res.CoOccurring
	doc.Incident = res.Incident
	doc.obsIssueTimeline = readTimeline(ctx, d.Stderr, r, id, o.timelineLimit)
	if fr := res.FirstRelease; fr != nil {
		doc.FirstRelease = &obsIssueReleaseDoc{Version: fr.Version, GitCommit: fr.GitCommit, CommitRange: fr.CommitRange, PromotedAt: fr.PromotedAt}
	}
	if o.events > 0 {
		evs, err := r.ListIssueEvents(ctx, obsbackend.ListIssueEventsRequest{Narrow: n, ID: id, Limit: o.events})
		if err != nil {
			return fail(err)
		}
		for _, e := range evs.Events {
			doc.Events = append(doc.Events, issueEventDoc(e))
		}
	}
	var shown []obsIssueEventDoc
	if doc.LatestEvent != nil {
		shown = append(shown, *doc.LatestEvent)
	}
	doc.BugReports = bugReportsOf(append(shown, doc.Events...)...)
	if !res.Issue.LastSeen.IsZero() {
		doc.Release = stampRelease(ctx, d.Release, d.Stderr, env, res.Issue.LastSeen)
	}
	commitRange := ""
	if fr := doc.FirstRelease; fr != nil {
		commitRange = fr.CommitRange
		if commitRange == "" && fr.GitCommit != "" {
			// The first release ever has no previous release to start a
			// range at, but it still ends one: the error shipped in that
			// commit, so a commit after it cannot have caused it.
			commitRange = ".." + fr.GitCommit
		}
	}
	doc.Suspects, doc.SuspectNote = d.suspects()(ctx, d.Stderr, res, commitRange)
	doc.Runbooks = issueRunbooks(ctx, d.runbooks(), d.Stderr, res.Issue, env)
	doc.Suggested = o.inst.carrySuggested(issueSuggestions(env, res))
	doc.Stamp(schemaObsIssue, nil)
	if done, err := o.out.Emit(d.Stdout, obsIssueSchema, doc, fields); done || err != nil {
		return err
	}
	renderIssue(d.Stdout, doc)
	return nil
}

// displayCulprit is the culprit `forge obs issue` shows. An issue grouped
// before forge#2235 may name forge's own interceptor as its culprit
// ("…/pkg/observe/interceptors.go in …(*loggingInterceptor).log"), which says
// nothing about what failed. When its newest event is a record forge logged
// for an rpc, the rpc's procedure is shown instead, as obsquery.ServerIssueCulprit
// now spells it. Display only: the issue and its grouping are unchanged.
func displayCulprit(culprit string, latest *obsbackend.IssueEvent) string {
	if latest == nil || !obsquery.ForgeLibraryCulprit(culprit) {
		return culprit
	}
	if r := (obsquery.ServerErrorRecord{Attributes: latest.Attributes}); r.Attributes[obsquery.LogKeyCodeFunction] != "" && r.LoggedByForge() {
		return obsquery.ServerIssueCulprit(r)
	}
	return culprit
}

// suspectCommits asks the checkout which commits touched the files the error
// was raised from. It never fails the verb: a missing checkout or shallow
// history is a note on stderr and in the document, and the list is empty.
func suspectCommits(ctx context.Context, errOut io.Writer, res obsbackend.GetIssueResult, commitRange string) ([]obsSuspectDoc, string) {
	var files []string
	seen := map[string]bool{}
	add := func(f string) {
		// The culprit is usually the top frame too: name each file once.
		if f != "" && !seen[f] && len(files) < 4 {
			seen[f] = true
			files = append(files, f)
		}
	}
	add(suspect.CulpritFile(res.Issue.Culprit))
	for _, fr := range res.Frames {
		if fr.InApp {
			add(fr.File)
		}
	}
	if len(files) == 0 {
		return []obsSuspectDoc{}, ""
	}
	commits, err := obsIssueSuspects(ctx, commitRange, files)
	if err != nil {
		note := "suspect commits unavailable: " + err.Error()
		switch {
		case errors.Is(err, suspect.ErrNotCheckout):
			note = "suspect commits unavailable: not inside a git checkout"
		case errors.Is(err, suspect.ErrNoFiles):
			note = "suspect commits unavailable: the culprit file (" + strings.Join(files, ", ") + ") is not tracked in this checkout"
		}
		fmt.Fprintln(errOut, "note:", note)
		return []obsSuspectDoc{}, note
	}
	out := make([]obsSuspectDoc, 0, len(commits))
	for _, c := range commits {
		out = append(out, obsSuspectDoc{SHA: c.SHA, Subject: c.Subject, Author: c.Author, Time: c.Time, Files: c.Files, PR: c.PR})
	}
	return out, ""
}

// renderIssueFrame prints one frame: a resolved one as function and source
// position, an unresolved one of a mobile app as it was reported.
func renderIssueFrame(w io.Writer, f obsIssueFrameDoc) {
	mark := ""
	if f.Inlined {
		mark = " (inlined)"
	}
	switch {
	case f.File != "" && f.Line > 0:
		fmt.Fprintf(w, "  %s  %s:%d%s\n", f.Function, f.File, f.Line, mark)
	case f.File != "":
		fmt.Fprintf(w, "  %s  %s%s\n", f.Function, f.File, mark)
	default:
		fmt.Fprintf(w, "  %s%s\n", f.Function, mark)
	}
}

func issueSuggestions(env string, res obsbackend.GetIssueResult) []string {
	var cmds []string
	if t := res.Issue.LatestTraceID; t != "" {
		cmds = append(cmds, obsout.Command("forge", "obs", "trace", t, env), obsout.Command("forge", "obs", "logs", env, "--trace", t))
	}
	if res.Issue.Status != obsbackend.IssueResolved && !obsquery.IsLocalIssueID(res.Issue.ID) {
		cmds = append(cmds, obsout.Command("forge", "obs", "issue", "resolve", res.Issue.ID, env, "--in", "next"))
	}
	return obsout.Suggest(cmds...)
}

func renderIssue(w io.Writer, doc obsIssueDoc) {
	i := doc.Issue
	fmt.Fprintf(w, "%s  %s  %s\n", i.ID, i.Status, i.Title)
	if i.Assignee != nil || doc.Scope.Backend != "local" {
		fmt.Fprintf(w, "  assignee %s\n", issueUserLabel(i.Assignee))
	}
	if i.Culprit != "" {
		fmt.Fprintf(w, "  at %s\n", i.Culprit)
	}
	fmt.Fprintf(w, "  %d events, %s affected; first %s (%s), last %s (%s)\n", i.Events, affectedText(i.Affected, i.AffectedUnit),
		i.FirstSeen.UTC().Format(time.RFC3339), orDash(i.FirstVersion), i.LastSeen.UTC().Format(time.RFC3339), orDash(i.LastVersion))
	if r := doc.Release; r != nil {
		fmt.Fprintf(w, "  live when last seen: %s (promoted %s)", r.Version, r.PromotedAt.UTC().Format(time.RFC3339))
		if r.Unsettled {
			fmt.Fprint(w, ", rollout not reported finished")
		}
		fmt.Fprintln(w)
	}
	if r := doc.FirstRelease; r != nil {
		fmt.Fprintf(w, "  first release %s", r.Version)
		if r.CommitRange != "" {
			fmt.Fprintf(w, " (%s)", r.CommitRange)
		}
		fmt.Fprintln(w)
	}
	if e := doc.LatestEvent; e != nil {
		fmt.Fprintf(w, "\nlatest event %s  trace %s\n  %s\n", e.Time.UTC().Format(time.RFC3339), orDash(e.TraceID), e.Message)
	}
	for _, r := range doc.BugReports {
		fmt.Fprintf(w, "\nbug report %s  %s", orDash(r.ID), r.Time.UTC().Format(time.RFC3339))
		if r.Severity != "" {
			fmt.Fprintf(w, "  %s", r.Severity)
		}
		if r.Product != "" {
			fmt.Fprintf(w, "  %s", r.Product)
		}
		fmt.Fprintln(w)
		for _, f := range [][2]string{{"title", r.Title}, {"summary", r.Summary}, {"expected", r.Expected}, {"actual", r.Actual}, {"evidence", r.Evidence}} {
			if f[1] != "" {
				fmt.Fprintf(w, "  %-9s %s\n", f[0]+":", strings.ReplaceAll(f[1], "\n", "\n            "))
			}
		}
	}
	if len(doc.Frames) > 0 {
		fmt.Fprintln(w, "\nframes:")
		if s := doc.Symbolication; s != nil {
			switch {
			case s.Symbolicated:
				fmt.Fprintf(w, "  (symbolicated with build %s's debug files)\n", s.Build)
			default:
				fmt.Fprintf(w, "  (unsymbolicated: build %s)\n", s.Build)
			}
		}
		for _, f := range doc.Frames {
			renderIssueFrame(w, f)
		}
		if s := doc.Symbolication; s != nil && len(s.Missing) > 0 {
			fmt.Fprintf(w, "  missing: %s (%s obs client-symbols upload <env> <app> --build %s <files>)\n", strings.Join(s.Missing, "; "), Name(), s.Build)
		}
	}
	if len(doc.ByVersion) > 0 {
		fmt.Fprintln(w, "\nby version:")
		rows := make([][]string, len(doc.ByVersion))
		for k, v := range doc.ByVersion {
			rows[k] = []string{orDash(v.Version), fmt.Sprint(v.Events), affectedText(v.Affected, v.AffectedUnit)}
		}
		obsout.Table(w, []string{"VERSION", "EVENTS", "AFFECTED"}, rows, 40)
	}
	if len(doc.Incident) > 0 {
		fmt.Fprintf(w, "\nincident %s: %d other issues share this cause: %s\n", doc.Issue.IncidentKey, len(doc.Incident), strings.Join(doc.Incident, ", "))
	}
	if len(doc.CoOccurring) > 0 {
		fmt.Fprintf(w, "\nalso fires with: %s\n", strings.Join(doc.CoOccurring, ", "))
	}
	if len(doc.Events) > 0 {
		fmt.Fprintln(w, "\nrecent events:")
		for _, e := range doc.Events {
			fmt.Fprintf(w, "  %s  %s  %s\n", e.Time.UTC().Format("01-02 15:04:05"), orDash(e.TraceID), e.Message)
		}
	}
	if len(doc.Suspects) > 0 {
		fmt.Fprintln(w, "\nsuspect commits:")
		for _, c := range doc.Suspects {
			pr := ""
			if c.PR != 0 {
				pr = fmt.Sprintf("  #%d", c.PR)
			}
			fmt.Fprintf(w, "  %s  %s  %s%s\n", c.SHA[:min(8, len(c.SHA))], c.Time.UTC().Format("2006-01-02"), c.Subject, pr)
		}
	} else if doc.SuspectNote != "" {
		fmt.Fprintf(w, "\n%s\n", doc.SuspectNote)
	}
	renderRunbooks(w, doc.Runbooks)
	renderTimeline(w, i.ID, doc)
}

// ── triage ──────────────────────────────────────────────────────────────

type obsIssueTriageOpts struct {
	backend string
	in      string
	until   string
	out     obsout.Flags
}

func newObsIssueTriageCmd(verb string) *cobra.Command {
	var o obsIssueTriageOpts
	short := map[string]string{
		"resolve":   "Mark an issue resolved, now or in a release",
		"ignore":    "Silence an issue, until a time or until unignored",
		"unresolve": "Reopen a resolved or ignored issue",
	}[verb]
	cmd := &cobra.Command{
		Use:   verb + " <id> [env]",
		Short: short,
		Long: short + `. A hosted env only: a local issue carries no state, so this exits 2.

The write sends the row version it read, so a change made since is refused
("re-read and retry", exit 1) instead of overwriting it.

` + obsIssueSchema.Help(),
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsIssueTriage(cmd.Context(), defaultObsDeps(cmd), verb, args[0], obsEnvArg(args, 1), o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.out.JSON, "json", false, "print one JSON document on stdout")
	f.StringVar(&o.out.Fields, "fields", "", "with --json: keep only these comma-separated dotted fields (the head is always kept)")
	f.StringVar(&o.backend, "backend", "", "local | cloud (default: from the env's declaration)")
	switch verb {
	case "resolve":
		f.StringVar(&o.in, "in", "", `when the resolve takes effect: "next" (the next release promoted to the env) or a version; default now`)
	case "ignore":
		f.StringVar(&o.until, "until", "", "un-ignore at this time: an RFC 3339 time or a duration from now such as 72h; default until unignored")
	}
	return cmd
}

// parseUntil reads --until as an RFC 3339 time or a duration from now.
func parseUntil(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.UTC().Add(d), nil
	}
	return time.Time{}, obsbackend.Wrong("--until %q is neither an RFC 3339 time (2026-10-22T10:00:00Z) nor a duration from now (72h)", s)
}

func runObsIssueTriage(ctx context.Context, d obsDeps, verb, id, env string, o obsIssueTriageOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsIssueSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsIssue, err)
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsIssue, err) }
	req := obsbackend.UpdateIssueStatusRequest{ID: id}
	switch verb {
	case "resolve":
		req.Status, req.ResolveIn = obsbackend.IssueResolved, obsbackend.ResolveNow
		switch o.in {
		case "", "now":
		case "next":
			req.ResolveIn = obsbackend.ResolveNextRelease
		default:
			req.ResolveIn, req.Version = obsbackend.ResolveVersion, o.in
		}
	case "ignore":
		req.Status = obsbackend.IssueIgnored
		if req.IgnoredUntil, err = parseUntil(o.until, d.Now()); err != nil {
			return fail(err)
		}
	default:
		req.Status = obsbackend.IssueUnresolved
	}
	c := obsCommon{backend: o.backend, out: o.out}
	b, _, err := c.open(ctx, d, env, verb)
	if err != nil {
		return fail(err)
	}
	r, err := issueReader(b)
	if err != nil {
		return fail(err)
	}
	res, err := r.UpdateIssueStatus(ctx, req)
	if err != nil {
		return fail(err)
	}
	now := d.Now().UTC()
	doc := obsIssueDoc{
		Scope: obsout.Scope{Env: b.Info().Env, Backend: b.Info().Backend, EnvID: b.Info().EnvID, From: now, To: now}, QueryMode: QueryModeStructured,
		Issue: issueRowDoc(res.Issue), Suspects: []obsSuspectDoc{},
		Suggested: obsout.Suggest(obsout.Command("forge", "obs", "issue", res.Issue.ID, env)),
	}
	doc.Stamp(schemaObsIssue, nil)
	if done, err := o.out.Emit(d.Stdout, obsIssueSchema, doc, fields); done || err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "%s is now %s\n", res.Issue.ID, res.Issue.Status)
	if why := resolveMeaning(req); why != "" {
		fmt.Fprintf(d.Stdout, "  %s\n", why)
	}
	return nil
}

// resolveMeaning says what a resolve does from here on, which the status
// alone does not: when it took effect, and what reopens it.
func resolveMeaning(req obsbackend.UpdateIssueStatusRequest) string {
	if req.Status != obsbackend.IssueResolved {
		return ""
	}
	// The control plane's rule (internal/issues): an event reopens a
	// resolved issue only when its version was first promoted after the
	// resolve took effect. Now and next both take effect now.
	if req.ResolveIn == obsbackend.ResolveVersion {
		return "resolved from " + req.Version + ": events from versions this env ran before it stay quiet, and an event from " + req.Version + " or a later release reopens it as a regression"
	}
	return "resolved as of now: events from the releases live now stay quiet, and an event from a release promoted after now reopens it as a regression"
}
