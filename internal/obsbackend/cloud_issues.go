package obsbackend

// The cloud issues reader: the control plane's IssuesService, by procedure
// name, with locally declared protojson shapes (camelCase fields, enum names as
// strings, int64 as strings). Field names are those of the control plane's
// proto/services/issues/v1/issues.proto and proto/controlplane/v1/issues.proto.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

const (
	procListIssues        = "controlplane.v1.IssuesService/ListIssues"
	procGetIssue          = "controlplane.v1.IssuesService/GetIssue"
	procListIssueEvents   = "controlplane.v1.IssuesService/ListIssueEvents"
	procUpdateIssueStatus = "controlplane.v1.IssuesService/UpdateIssueStatus"
)

// wireIssueScope is IssueScope: a QueryScope without the telemetry-only
// filters (the control plane reserves that field and refuses it).
type wireIssueScope struct {
	OrgID     string        `json:"orgId"`
	EnvIDs    []string      `json:"envIds,omitempty"`
	Services  []string      `json:"services,omitempty"`
	TimeRange wireTimeRange `json:"timeRange"`
	// InstanceIDs and InstanceUsers are IssueScope's instance narrowing.
	InstanceIDs   []string `json:"instanceIds,omitempty"`
	InstanceUsers []string `json:"instanceUsers,omitempty"`
}

func (c Cloud) issueScope(n Narrow) (wireIssueScope, error) {
	if len(n.Filters) > 0 {
		return wireIssueScope{}, Wrong("--filter narrows telemetry attributes and does not apply to issues; use --service")
	}
	s := c.scope(n)
	return wireIssueScope{OrgID: s.OrgID, EnvIDs: s.EnvIDs, Services: s.Services, TimeRange: s.TimeRange,
		InstanceIDs: s.InstanceIDs, InstanceUsers: s.InstanceUsers}, nil
}

// callIssues is call with the one answer an issues read must not blur: a
// control plane that does not serve issues yet is "could not look", and says so.
func (c Cloud) callIssues(ctx context.Context, procedure string, req, out any) error {
	return c.issuesErr(procedure, c.call(ctx, procedure, req, out))
}

// callIssuesEnvWide is callIssues for an issue's discussion or a change to
// it: about the issue, not its telemetry (callEnvWide).
func (c Cloud) callIssuesEnvWide(ctx context.Context, procedure string, req, out any) error {
	return c.issuesErr(procedure, c.callEnvWide(ctx, procedure, req, out))
}

func (c Cloud) issuesErr(procedure string, err error) error {
	var ce *cloud.Error
	if errors.As(err, &ce) && ce.HasCode(cloud.CodeUnimplemented) {
		return Undetermined("the control plane does not serve issues yet (%s is unimplemented there)", procedure).Cause(err)
	}
	return err
}

// ── wire shapes ─────────────────────────────────────────────────────────

type wireTrendPoint struct {
	Hour   time.Time `json:"hour"`
	Events jsonInt   `json:"events"`
}

type wireIssue struct {
	ID              string           `json:"id"`
	Platform        string           `json:"platform"`
	Source          string           `json:"source"`
	EnvID           string           `json:"envId"`
	Service         string           `json:"service"`
	Fingerprint     string           `json:"fingerprint"`
	Title           string           `json:"title"`
	Culprit         string           `json:"culprit"`
	ExceptionType   string           `json:"exceptionType"`
	Status          string           `json:"status"`
	FirstSeenAt     time.Time        `json:"firstSeenAt"`
	FirstVersion    string           `json:"firstVersion"`
	LastSeenAt      time.Time        `json:"lastSeenAt"`
	LastVersion     string           `json:"lastVersion"`
	Events          jsonInt          `json:"events"`
	Affected        jsonInt          `json:"affected"`
	AffectedUnit    string           `json:"affectedUnit"`
	Trend           []wireTrendPoint `json:"trend"`
	ResolvedAt      time.Time        `json:"resolvedAt"`
	ResolvedVersion string           `json:"resolvedVersion"`
	RegressedAt     time.Time        `json:"regressedAt"`
	IgnoredUntil    time.Time        `json:"ignoredUntil"`
	Version         int32            `json:"version"`
	IncidentKey     string           `json:"incidentKey"`
	RelatedCount    jsonInt          `json:"relatedCount"`
	Assignee        *wireUser        `json:"assignee"`
}

// wireUser is IssueUser.
type wireUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (u *wireUser) user() *IssueUser {
	if u == nil || (u.ID == "" && u.Name == "") {
		return nil
	}
	return &IssueUser{ID: u.ID, Name: u.Name}
}

// wireStatus and wirePlatform name the control plane's enum values.
var (
	wireStatus = map[string]string{
		"ISSUE_STATUS_NEW": IssueNew, "ISSUE_STATUS_UNRESOLVED": IssueUnresolved, "ISSUE_STATUS_RESOLVED": IssueResolved,
		"ISSUE_STATUS_REGRESSED": IssueRegressed, "ISSUE_STATUS_IGNORED": IssueIgnored,
	}
	wirePlatform = map[string]string{"ISSUE_PLATFORM_SERVER": PlatformServer, "ISSUE_PLATFORM_BROWSER": PlatformBrowser}
)

func statusEnum(s string) string { return "ISSUE_STATUS_" + upper(s) }

func upper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}

// affectedUnit is the unit the control plane counted Affected over. A control
// plane that predates the field leaves it empty, and says only what its proto
// documents: traces for a server issue, sessions for a browser one.
func (w wireIssue) affectedUnit() string {
	return unitOrDefault(w.AffectedUnit, wirePlatform[w.Platform])
}

func unitOrDefault(unit, platform string) string {
	switch {
	case unit != "":
		return unit
	case platform == PlatformBrowser:
		return "sessions"
	case platform == PlatformServer:
		return "traces"
	}
	return ""
}

func (w wireIssue) issue() Issue {
	return Issue{
		ID: w.ID, Platform: wirePlatform[w.Platform], Source: w.Source, Service: w.Service, Fingerprint: w.Fingerprint,
		Title: w.Title, Culprit: w.Culprit, ExceptionType: w.ExceptionType, Status: wireStatus[w.Status],
		FirstSeen: w.FirstSeenAt.UTC(), LastSeen: w.LastSeenAt.UTC(), FirstVersion: w.FirstVersion, LastVersion: w.LastVersion,
		Events: int64(w.Events), Affected: int64(w.Affected), AffectedUnit: w.affectedUnit(),
		ResolvedAt: w.ResolvedAt.UTC(), ResolvedVersion: w.ResolvedVersion, RegressedAt: w.RegressedAt.UTC(),
		IgnoredUntil: w.IgnoredUntil.UTC(), Version: w.Version,
		Assignee: w.Assignee.user(), IncidentKey: w.IncidentKey, RelatedCount: int(w.RelatedCount),
	}
}

type wireIssueEvent struct {
	Timestamp      time.Time         `json:"timestamp"`
	TraceID        string            `json:"traceId"`
	SpanID         string            `json:"spanId"`
	ServiceVersion string            `json:"serviceVersion"`
	Message        string            `json:"message"`
	Attributes     map[string]string `json:"attributes"`
	SessionID      string            `json:"sessionId"`
	URLPath        string            `json:"urlPath"`
}

func (w wireIssueEvent) event() IssueEvent {
	return IssueEvent{
		Time: w.Timestamp.UTC(), TraceID: w.TraceID, SpanID: w.SpanID, Version: w.ServiceVersion, Message: w.Message,
		Attributes: w.Attributes, SessionID: w.SessionID, URLPath: w.URLPath,
	}
}

// ── ListIssues ──────────────────────────────────────────────────────────

var sortEnum = map[string]string{
	"": "ISSUE_SORT_LAST_SEEN_DESC", "last": "ISSUE_SORT_LAST_SEEN_DESC",
	"first": "ISSUE_SORT_FIRST_SEEN_DESC", "events": "ISSUE_SORT_EVENTS_DESC",
}

// ListIssues implements IssueReader over IssuesService.ListIssues.
func (c Cloud) ListIssues(ctx context.Context, req ListIssuesRequest) (ListIssuesResult, error) {
	if req.Explain {
		return ListIssuesResult{}, Undetermined("--explain compiles the local backend's SQL; hosted issues are grouped by the control plane's ingest view and have no statement to show")
	}
	if req.Assignee != "" && req.Unassigned {
		return ListIssuesResult{}, Wrong("assignee and unassigned filters are exclusive")
	}
	scope, err := c.issueScope(req.Narrow)
	if err != nil {
		return ListIssuesResult{}, err
	}
	sort, ok := sortEnum[req.Sort]
	if !ok {
		return ListIssuesResult{}, Wrong("unknown --sort %q (use last, first or events)", req.Sort)
	}
	in := struct {
		Scope            wireIssueScope `json:"scope"`
		Statuses         []string       `json:"statuses,omitempty"`
		Platform         string         `json:"platform,omitempty"`
		Source           string         `json:"source,omitempty"`
		FirstSeenRelease string         `json:"firstSeenRelease,omitempty"`
		SincePromotionID string         `json:"sincePromotionId,omitempty"`
		Sort             string         `json:"sort"`
		PageSize         int            `json:"pageSize,omitempty"`
		PageToken        string         `json:"pageToken,omitempty"`
		Assignee         string         `json:"assignee,omitempty"`
		Unassigned       bool           `json:"unassigned,omitempty"`
	}{Scope: scope, Source: req.Source, FirstSeenRelease: req.SinceRelease, SincePromotionID: req.SincePromotion, Sort: sort, PageSize: req.Limit, PageToken: req.PageToken,
		Assignee: req.Assignee, Unassigned: req.Unassigned}
	for _, s := range req.Statuses {
		in.Statuses = append(in.Statuses, statusEnum(s))
	}
	if req.Platform != "" {
		in.Platform = "ISSUE_PLATFORM_" + upper(req.Platform)
	}
	var out struct {
		Issues        []wireIssue `json:"issues"`
		NextPageToken string      `json:"nextPageToken"`
	}
	if err := c.callIssues(ctx, procListIssues, in, &out); err != nil {
		return ListIssuesResult{}, err
	}
	res := ListIssuesResult{NextPageToken: out.NextPageToken}
	for _, w := range out.Issues {
		// A control plane that predates issue sources ignores the filter
		// and answers errors: say so rather than list them as the source's.
		if w.Source != req.Source {
			return ListIssuesResult{}, Undetermined("the control plane answered issues of source %q for --source %q: it does not filter by issue source yet", w.Source, req.Source)
		}
		if slices.Contains(req.ExcludeServices, w.Service) {
			continue
		}
		res.Issues = append(res.Issues, w.issue())
	}
	return res, nil
}

// ── GetIssue ────────────────────────────────────────────────────────────

// getIssue is the shared read: GetIssue plus the raw wire issue.
func (c Cloud) getIssue(ctx context.Context, id string, n Narrow) (GetIssueResult, error) {
	in := struct {
		IssueID   string        `json:"issueId"`
		TimeRange wireTimeRange `json:"timeRange"`
		wireInstanceNarrowing
	}{id, wireTimeRange{Start: n.Range.From.UTC(), End: n.Range.To.UTC()}, c.instanceNarrowing()}
	var out struct {
		Issue       wireIssue       `json:"issue"`
		LatestEvent *wireIssueEvent `json:"latestEvent"`
		Frames      []struct {
			Function string `json:"function"`
			File     string `json:"file"`
			Line     int    `json:"line"`
			InApp    bool   `json:"inApp"`
		} `json:"frames"`
		ByVersion []struct {
			Version      string    `json:"version"`
			Events       jsonInt   `json:"events"`
			Affected     jsonInt   `json:"affected"`
			AffectedUnit string    `json:"affectedUnit"`
			FirstSeenAt  time.Time `json:"firstSeenAt"`
			LastSeenAt   time.Time `json:"lastSeenAt"`
		} `json:"byVersion"`
		CoOccurring []string `json:"coOccurringIssueIds"`
		Incident    []string `json:"incidentIssueIds"`
		// SymbolicatedExceptionType is a mobile app's exception type as its
		// build's debug files name it (an R8 mapping renames classes).
		SymbolicatedExceptionType string `json:"symbolicatedExceptionType"`
		FirstRelease              *struct {
			Version     string    `json:"version"`
			GitCommit   string    `json:"gitCommit"`
			CommitRange string    `json:"commitRange"`
			PromotedAt  time.Time `json:"promotedAt"`
		} `json:"firstRelease"`
	}
	if err := c.callIssues(ctx, procGetIssue, in, &out); err != nil {
		return GetIssueResult{}, err
	}
	res := GetIssueResult{Issue: out.Issue.issue(), CoOccurring: out.CoOccurring, Incident: out.Incident}
	res.Issue.EnvID = out.Issue.EnvID
	if t := out.SymbolicatedExceptionType; t != "" && t != res.Issue.ExceptionType {
		if res.Issue.ExceptionType != "" {
			res.Issue.Title = strings.Replace(res.Issue.Title, res.Issue.ExceptionType, t, 1)
		}
		res.Issue.ExceptionType = t
	}
	if out.LatestEvent != nil {
		ev := out.LatestEvent.event()
		res.LatestEvent = &ev
		res.Issue.LatestTraceID = ev.TraceID
	}
	for _, f := range out.Frames {
		res.Frames = append(res.Frames, IssueFrame{Function: f.Function, File: f.File, Line: f.Line, InApp: f.InApp})
	}
	for _, v := range out.ByVersion {
		res.ByVersion = append(res.ByVersion, IssueVersion{
			Version: v.Version, Events: int64(v.Events), Affected: int64(v.Affected), AffectedUnit: unitOrDefault(v.AffectedUnit, res.Issue.Platform),
			FirstSeen: v.FirstSeenAt.UTC(), LastSeen: v.LastSeenAt.UTC(),
		})
	}
	if r := out.FirstRelease; r != nil && r.Version != "" {
		res.FirstRelease = &IssueRelease{Version: r.Version, GitCommit: r.GitCommit, CommitRange: r.CommitRange, PromotedAt: r.PromotedAt.UTC()}
	}
	return res, nil
}

// GetIssue implements IssueReader over IssuesService.GetIssue. An issue of
// another environment than the one named is not served: the id is the
// control plane's, but the document says which env it is about.
func (c Cloud) GetIssue(ctx context.Context, req GetIssueRequest) (GetIssueResult, error) {
	if req.Explain {
		return GetIssueResult{}, Undetermined("--explain compiles the local backend's SQL; hosted issues have no statement to show")
	}
	var res GetIssueResult
	if _, err := c.withIssueID(ctx, req.ID, req.Narrow, func(id string) (err error) {
		res, err = c.getIssue(ctx, id, req.Narrow)
		return err
	}); err != nil {
		return GetIssueResult{}, err
	}
	return res, c.checkEnv(res.Issue)
}

// withIssueID runs call, a non-mutating request about the issue id names, and
// returns the id it succeeded with. When the control plane does not know id
// and id can only be a SHORT ID (issueIDPrefix), the prefix is resolved
// (resolveIssueID) and call runs again with the full id. Mutations must resolve
// through a read first and then write once: NotFound does not prove a write
// changed nothing. Every Cloud method that takes an issue id goes through here, so
// `obs issue` and each of its triage and discussion verbs accept the same ids
// and refuse the same unknown or ambiguous ones. An id the control plane
// knows costs no lookup.
func (c Cloud) withIssueID(ctx context.Context, id string, n Narrow, call func(id string) error) (string, error) {
	err := call(id)
	if err == nil || !issueIDPrefix(id) || !isCloudNotFound(err) {
		return id, err
	}
	full, err := c.resolveIssueID(ctx, id, n)
	if err != nil {
		return id, err
	}
	return full, call(full)
}

// issueIDLookback is the time range a short id is resolved in when the verb
// names none: the triage and discussion verbs take no --since.
const issueIDLookback = 30 * 24 * time.Hour

// resolveIssueID is the full id of the issue id names. A SHORT ID, like the 8
// characters a table, a log line or a bug report shows, is resolved to the one
// issue of this env it prefixes (obs d42c4b4c): the control plane answers only
// full ids. Any other id is returned as it is, without a lookup. n's range
// bounds the issues searched; a zero range is the issueIDLookback before n.Now.
func (c Cloud) resolveIssueID(ctx context.Context, id string, n Narrow) (string, error) {
	if !issueIDPrefix(id) {
		return id, nil
	}
	within, widen := "in this time range", " (or widen --since)"
	if n.Range.From.IsZero() && n.Range.To.IsZero() {
		to := n.Now
		if to.IsZero() {
			to = time.Now()
		}
		n.Range = Range{From: to.Add(-issueIDLookback), To: to}
		within, widen = "in the last 30 days", ""
	}
	return c.resolveIssuePrefix(ctx, id, n, within, widen)
}

// issueIDPrefix reports an id that can only be a prefix of a control-plane
// issue id (a UUID): shorter than one, and only hex digits and dashes.
func issueIDPrefix(id string) bool {
	if len(id) < 4 || len(id) >= 36 {
		return false
	}
	for _, r := range id {
		if !strings.ContainsRune("0123456789abcdefABCDEF-", r) {
			return false
		}
	}
	return true
}

func isCloudNotFound(err error) bool {
	var ce *cloud.Error
	return errors.As(err, &ce) && ce.HasCode(cloud.CodeNotFound)
}

// issuePrefixPages bounds the issues a prefix is resolved against.
const issuePrefixPages, issuePrefixPageSize = 10, 100

// prefixIssueSources are the issue sources a short id is resolved against:
// errors ("") and the two bug-report sources forge and Reliant file
// (`forge report-bug`, an agent's report_bug). A list of one source never
// shows another's issues, so resolving against errors alone refused the
// short id of every bug report (`forge obs issue c40fad01 prod`).
var prefixIssueSources = []string{"", "llm_bug_report", "forge_cli_report"}

// resolveIssuePrefix is the one issue of this env (any status, in the
// narrow's time range, of any prefixIssueSources source) whose id starts with
// prefix. None, or more than one, is refused naming the fix; within names the
// range searched and widen how to search more of it.
func (c Cloud) resolveIssuePrefix(ctx context.Context, prefix string, n Narrow, within, widen string) (string, error) {
	want := strings.ToLower(prefix)
	var matches []string
	seen := map[string]bool{}
	capped := false
	for _, source := range prefixIssueSources {
		token := ""
		for page := 0; page < issuePrefixPages; page++ {
			res, err := c.ListIssues(ctx, ListIssuesRequest{Narrow: n, Statuses: IssueStatuses, Source: source, Sort: "last", Limit: issuePrefixPageSize, PageToken: token})
			if err != nil {
				var e *Error
				if source != "" && errors.As(err, &e) && e.Code == ExitUndetermined {
					// A control plane that predates issue sources: it has
					// only errors, which the first pass read.
					token = ""
					break
				}
				return "", err
			}
			for _, i := range res.Issues {
				// Deduplicated: a list that shifts between pages may repeat one.
				if strings.HasPrefix(strings.ToLower(i.ID), want) && !seen[i.ID] {
					seen[i.ID] = true
					matches = append(matches, i.ID)
				}
			}
			if token = res.NextPageToken; token == "" {
				break
			}
		}
		capped = capped || token != ""
	}
	// The scan stopped at its cap with issues left unread: one match so far
	// is not proof of a unique one, so nothing is resolved.
	if capped && len(matches) <= 1 {
		narrow := ""
		if widen != "" {
			narrow = " (or narrow --since)"
		}
		return "", Wrong("%s has more than %d issues %s, so %q could not be resolved to exactly one: use the full id from `forge obs issues %s`%s",
			c.Env, issuePrefixPages*issuePrefixPageSize, within, prefix, c.Env, narrow)
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", Wrong("no issue of %s seen %s has an id starting with %q: use the full id from `forge obs issues %s`%s", c.Env, within, prefix, c.Env, widen)
	default:
		return "", Wrong("%d issues of %s have an id starting with %q (%s): give more of the id", len(matches), c.Env, prefix, strings.Join(matches, ", "))
	}
}

func (c Cloud) checkEnv(i Issue) error {
	if c.EnvID != "" && i.EnvID != "" && i.EnvID != c.EnvID {
		return Wrong("issue %s belongs to another environment than %s", i.ID, c.Env)
	}
	return nil
}

// ── ListIssueEvents ─────────────────────────────────────────────────────

// ListIssueEvents implements IssueReader. The time range is left to the
// control plane's default (the issue's first to its last event): an issue's
// newest events are wanted whatever the verb's --since says.
func (c Cloud) ListIssueEvents(ctx context.Context, req ListIssueEventsRequest) (ListIssueEventsResult, error) {
	if req.Explain {
		return ListIssueEventsResult{}, Undetermined("--explain compiles the local backend's SQL; hosted issues have no statement to show")
	}
	var out struct {
		Events        []wireIssueEvent `json:"events"`
		NextPageToken string           `json:"nextPageToken"`
	}
	if _, err := c.withIssueID(ctx, req.ID, req.Narrow, func(id string) error {
		in := struct {
			IssueID  string `json:"issueId"`
			PageSize int    `json:"pageSize,omitempty"`
			wireInstanceNarrowing
		}{id, req.Limit, c.instanceNarrowing()}
		return c.callIssues(ctx, procListIssueEvents, in, &out)
	}); err != nil {
		return ListIssueEventsResult{}, err
	}
	res := ListIssueEventsResult{NextPageToken: out.NextPageToken, Truncated: out.NextPageToken != ""}
	for _, w := range out.Events {
		res.Events = append(res.Events, w.event())
	}
	return res, nil
}

// ── UpdateIssueStatus ───────────────────────────────────────────────────

// issueState is the read that precedes a triage write: GetIssue with
// state_only, which the control plane serves from its database alone, so it
// spends none of the org's hourly observability query quota. A full GetIssue
// also reads the issue's events from ClickHouse, and bulk triage spent the
// quota on those reads and then failed with 429 obs_query_quota
// (control-plane#2767). Only the issue's row version and environment are used.
// A control plane that predates state_only ignores it and answers the full
// read, which carries the same version.
func (c Cloud) issueState(ctx context.Context, id string) (Issue, error) {
	in := struct {
		IssueID   string `json:"issueId"`
		StateOnly bool   `json:"stateOnly"`
	}{id, true}
	var out struct {
		Issue wireIssue `json:"issue"`
	}
	if err := c.callIssuesEnvWide(ctx, procGetIssue, in, &out); err != nil {
		return Issue{}, err
	}
	i := out.Issue.issue()
	i.EnvID = out.Issue.EnvID
	return i, c.checkEnv(i)
}

// UpdateIssueStatus implements IssueReader. It reads the issue's state first
// (issueState: no telemetry, no query quota), to learn its environment and row
// version, and sends the version back as expected_version: a write over a
// state the caller never saw is refused (Aborted), and the caller is told to
// re-read.
func (c Cloud) UpdateIssueStatus(ctx context.Context, req UpdateIssueStatusRequest) (UpdateIssueStatusResult, error) {
	switch req.Status {
	case IssueResolved, IssueIgnored, IssueUnresolved:
	default:
		return UpdateIssueStatusResult{}, Wrong("cannot set an issue to %q; use %s, %s or %s", req.Status, IssueResolved, IssueIgnored, IssueUnresolved)
	}
	type resolveIn struct {
		Kind    string `json:"kind"`
		Version string `json:"version,omitempty"`
	}
	var rin *resolveIn
	if req.Status == IssueResolved {
		switch req.ResolveIn {
		case "", ResolveNow:
			rin = &resolveIn{Kind: "ISSUE_RESOLVE_KIND_NOW"}
		case ResolveNextRelease:
			rin = &resolveIn{Kind: "ISSUE_RESOLVE_KIND_NEXT_RELEASE"}
		case ResolveVersion:
			if req.Version == "" {
				return UpdateIssueStatusResult{}, Wrong("resolving in a version needs the version")
			}
			rin = &resolveIn{Kind: "ISSUE_RESOLVE_KIND_VERSION", Version: req.Version}
		default:
			return UpdateIssueStatusResult{}, Wrong("unknown resolve-in %q", req.ResolveIn)
		}
	}
	// The current status is the issue's, not an instance's: issueState sends
	// no instance narrowing.
	var cur Issue
	id, err := c.withIssueID(ctx, req.ID, Narrow{}, func(id string) (err error) {
		cur, err = c.issueState(ctx, id)
		return err
	})
	if err != nil {
		return UpdateIssueStatusResult{}, err
	}
	envID := cur.EnvID
	if envID == "" {
		envID = c.EnvID
	}
	in := struct {
		IssueID         string     `json:"issueId"`
		EnvID           string     `json:"envId"`
		Status          string     `json:"status"`
		ResolveIn       *resolveIn `json:"resolveIn,omitempty"`
		IgnoredUntil    *time.Time `json:"ignoredUntil,omitempty"`
		ExpectedVersion int32      `json:"expectedVersion,omitempty"`
	}{IssueID: id, EnvID: envID, ResolveIn: rin, ExpectedVersion: cur.Version,
		Status: "ISSUE_STATUS_CHANGE_" + upper(req.Status)}
	if req.Status == IssueIgnored && !req.IgnoredUntil.IsZero() {
		t := req.IgnoredUntil.UTC()
		in.IgnoredUntil = &t
	}
	var out struct {
		Issue wireIssue `json:"issue"`
	}
	if err := c.callIssuesEnvWide(ctx, procUpdateIssueStatus, in, &out); err != nil {
		var ce *cloud.Error
		if errors.As(err, &ce) && ce.HasCode("aborted") {
			return UpdateIssueStatusResult{}, Wrong("issue %s changed since it was read; re-read and retry", id).Cause(err)
		}
		return UpdateIssueStatusResult{}, err
	}
	i := out.Issue.issue()
	i.EnvID = out.Issue.EnvID
	return UpdateIssueStatusResult{Issue: i}, nil
}
