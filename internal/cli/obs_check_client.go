package cli

// `forge obs check <env> --client <app> [--build <build>]` — is this build of a
// mobile app (forge.ClientApp) healthy?
//
// A server release is judged by the window before and after its promotion; an
// app build has no promotion, and a store rollout reaches users over days
// with the old build running beside it. So the build is judged by its own
// adoption cohort in the range (--window, default 7d): its crash-free
// sessions (or MetricKit's crash-free exits) and users against the app's
// release_health, and its crash-free rate against the build before it
// (pkg/releasehealth client.go). The figures are `forge obs builds`'.
//
// The exit contract is obs check's: 0 PASS, 1 FAIL, 2 INCONCLUSIVE or could not
// look, 8 --wait ran out. Unlike a server's low_traffic, low_adoption is not
// final — adoption grows — so --wait polls through it.

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

const (
	// clientCheckWindow is --client's default range, ending now.
	clientCheckWindow = 7 * 24 * time.Hour
	// clientCheckMaxWindow is the most it reads: telemetry is kept 30 days.
	clientCheckMaxWindow = 30 * 24 * time.Hour
	// obsCheckClientPollEvery is how often --client --wait asks again:
	// adoption moves in hours, not seconds.
	obsCheckClientPollEvery = 5 * time.Minute
)

// obsCheckClientDoc is the document's client section: what was judged.
type obsCheckClientDoc struct {
	App obsbackend.ClientApp `json:"app"`
	// Build is the judged build; Previous the one it was compared with.
	Build    *obsBuildDoc               `json:"build,omitempty"`
	Previous *obsBuildDoc               `json:"previous,omitempty"`
	Policy   releasehealth.ClientPolicy `json:"policy"`
	// Range is the range the builds were read over.
	Range obsCheckRange `json:"range"`
	// NewCrashIssues are the crash issues the judged build introduced: its
	// crashes no older build had (obsquery.CompareClientBuilds, the order the
	// judged and previous builds are picked by), over the telemetry's whole
	// retention (clientCheckMaxWindow).
	NewCrashIssues []obsNewCrashDoc `json:"new_crash_issues,omitempty"`
}

// obsNewCrashDoc is a crash issue a build introduced.
type obsNewCrashDoc struct {
	// IssueID is the issue's id where the backend gives one (a local issue's).
	IssueID     string    `json:"issue_id,omitempty"`
	Fingerprint string    `json:"fingerprint"`
	Title       string    `json:"title"`
	Events      uint64    `json:"events"`
	FirstSeen   time.Time `json:"first_seen"`
}

// judgeNewCrashes finds the crash issues build introduced and adds a
// new_crash_issue finding for each (releasehealth.JudgeClientNewCrashes).
// "Introduced" needs history the check's window may not hold, so it reads the
// app's builds and crash issues over the telemetry's retention.
func judgeNewCrashes(ctx context.Context, b obsbackend.Backend, now time.Time, app string, p releasehealth.ClientPolicy, build string, r *releasehealth.ClientReport) ([]obsNewCrashDoc, error) {
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-clientCheckMaxWindow), To: now}, Services: []string{app}}
	history, err := obsbackend.ClientBuilds(ctx, b, obsbackend.ClientBuildsRequest{Narrow: n, App: app, Limit: obsbackend.MaxClientBuildsLimit})
	if err != nil {
		return nil, err
	}
	crashes, err := obsbackend.ClientCrashIssues(ctx, b, obsbackend.ClientBuildsRequest{Narrow: n, App: app})
	if err != nil {
		return nil, err
	}
	var docs []obsNewCrashDoc
	var found []releasehealth.ClientNewCrash
	for _, c := range obsquery.NewCrashIssues(crashes.Rows, history.Builds, build) {
		id := crashes.IssueID(c.Fingerprint)
		docs = append(docs, obsNewCrashDoc{IssueID: id, Fingerprint: c.Fingerprint, Title: c.Title, Events: c.Events, FirstSeen: c.FirstSeen})
		found = append(found, releasehealth.ClientNewCrash{ID: id, Fingerprint: c.Fingerprint, Title: c.Title, Events: int64(c.Events)})
	}
	releasehealth.JudgeClientNewCrashes(p, build, found, r)
	return docs, nil
}

// validateClientCheck refuses the flags that judge a promotion.
func validateClientCheck(o obsCheckOpts) error {
	if !checkinNameRE.MatchString(o.client) {
		return obsbackend.Wrong("--client %q must be lowercase letters, digits, '_', '.' and '-' (as forge.ClientApp.name)", o.client)
	}
	for flag, set := range map[string]bool{
		"--release": o.release != "", "--promotion": o.promotion != "", "--since": o.since != "", "--early-pass": o.earlyPass > 0,
		"--fail-on": o.failOn != "", "--gate-json": o.gateJSON != "", "--explain": o.explain,
	} {
		if set {
			return obsbackend.Wrong("%s judges a promotion and does not combine with --client, which judges an app build by its adoption (--build, --window, --threshold)", flag)
		}
	}
	if o.window < 0 || o.window > clientCheckMaxWindow {
		return obsbackend.Wrong("--window with --client is the range read, ending now: at most %s", clientCheckMaxWindow)
	}
	return nil
}

// clientPolicy is the app's declared release_health (or the default) with
// this call's --threshold overrides.
func clientPolicy(app obsbackend.ClientApp, thresholds []string) (releasehealth.ClientPolicy, error) {
	p := releasehealth.DefaultClientPolicy()
	if app.ReleaseHealth != nil {
		p = *app.ReleaseHealth
	}
	for _, kv := range thresholds {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			return p, obsbackend.Wrong("--threshold %q is not name=value", kv)
		}
		var err error
		switch name {
		case "crash_free_sessions_min":
			p.CrashFreeSessionsMin, err = strconv.ParseFloat(value, 64)
		case "crash_free_users_min":
			p.CrashFreeUsersMin, err = strconv.ParseFloat(value, 64)
		case "max_drop":
			p.MaxDrop, err = strconv.ParseFloat(value, 64)
		case "min_sessions":
			p.MinSessions, err = strconv.Atoi(value)
		case "new_crash_issue_min_events":
			p.NewCrashIssueMinEvents, err = strconv.Atoi(value)
		default:
			return p, obsbackend.Wrong("--threshold %s: with --client the thresholds are crash_free_sessions_min, crash_free_users_min, min_sessions, max_drop and new_crash_issue_min_events", name)
		}
		if err != nil {
			return p, obsbackend.Wrong("--threshold %s=%s: %v", name, value, err)
		}
	}
	if err := p.Validate(); err != nil {
		return p, obsbackend.Wrong("release_health of client app %s: %v", app.Name, err)
	}
	return p, nil
}

func clientFigures(b obsquery.ClientBuild) releasehealth.ClientFigures {
	return releasehealth.ClientFigures{Build: b.Build, Version: b.Version, Sessions: b.Sessions, CrashedSessions: b.CrashedSessions,
		Users: b.Users, CrashedUsers: b.CrashedUsers, Exits: b.Exits, CrashExits: b.CrashExits}
}

// judgeClientBuilds picks the judged build (--build, else the newest) and the
// one before it, and judges it.
func judgeClientBuilds(p releasehealth.ClientPolicy, builds []obsquery.ClientBuild, want string) (releasehealth.ClientReport, *obsquery.ClientBuild, *obsquery.ClientBuild) {
	at := 0
	if want != "" {
		at = -1
		for i, b := range builds {
			if b.Build == want {
				at = i
			}
		}
		if at < 0 {
			return releasehealth.ClientReport{Verdict: releasehealth.Inconclusive, ReasonCode: releasehealth.ReasonBuildNotSeen, Findings: []releasehealth.Finding{},
				Reason: fmt.Sprintf("build %s sent no telemetry in the range: it may not have shipped yet, or it reports another app.build", want)}, nil, nil
		}
	}
	if len(builds) == 0 {
		return releasehealth.ClientReport{Verdict: releasehealth.Inconclusive, ReasonCode: releasehealth.ReasonNoClientTelemetry, Findings: []releasehealth.Finding{},
			Reason: "the app sent no telemetry in the range"}, nil, nil
	}
	judged := &builds[at]
	var previous *obsquery.ClientBuild
	var prevFigures *releasehealth.ClientFigures
	if at+1 < len(builds) {
		previous = &builds[at+1]
		f := clientFigures(*previous)
		prevFigures = &f
	}
	return releasehealth.JudgeClient(p, clientFigures(*judged), prevFigures), judged, previous
}

// clientReportPending is a verdict --wait keeps polling through: more
// adoption, or the build's first telemetry, may still come.
func clientReportPending(r releasehealth.ClientReport) bool {
	return r.Verdict == releasehealth.Inconclusive
}

func obsCheckClient(ctx context.Context, d obsDeps, env string, o obsCheckOpts) (obsCheckDoc, error) {
	doc := obsCheckDoc{QueryMode: QueryModeStructured, Findings: []releasehealth.Finding{}}
	bad := func(err error) (obsCheckDoc, error) {
		doc.Suggested = obsbackend.SuggestedOf(err)
		return doc, err
	}
	if err := validateClientCheck(o); err != nil {
		return bad(err)
	}
	common := &obsCommon{backend: o.backend}
	b, _, err := common.open(ctx, d, env, "check")
	if err != nil {
		return bad(err)
	}
	app, ok := clientAppOf(common.facts.ClientApps, o.client)
	if !ok {
		app = obsbackend.ClientApp{Name: o.client}
	}
	policy, err := clientPolicy(app, o.thresholds)
	if err != nil {
		return bad(err)
	}
	window := o.window
	if window == 0 {
		window = clientCheckWindow
	}
	started := d.Now()
	deadline := started.Add(o.timeout)
	for {
		now := d.Now()
		n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-window), To: now}, Services: []string{o.client}}
		res, err := obsbackend.ClientBuilds(ctx, b, obsbackend.ClientBuildsRequest{Narrow: n, App: o.client, Limit: obsbackend.MaxClientBuildsLimit})
		if err != nil {
			return bad(err)
		}
		report, judged, previous := judgeClientBuilds(policy, res.Builds, o.build)
		var newCrashes []obsNewCrashDoc
		if judged != nil {
			if newCrashes, err = judgeNewCrashes(ctx, b, now, o.client, policy, judged.Build, &report); err != nil {
				return bad(err)
			}
		}
		doc = clientCheckDoc(b.Info(), n, app, policy, report, judged, previous, env)
		doc.Client.NewCrashIssues = newCrashes
		if !o.wait || !clientReportPending(report) {
			break
		}
		// The last sleep ends at the deadline, and the read after it is the
		// last: a --timeout shorter than the poll still waits it out.
		remaining := deadline.Sub(d.Now())
		if remaining <= 0 {
			doc.Waited = o.timeout.String()
			return doc, exitCodeError{code: exitTimedOut, msg: fmt.Sprintf("client app %s: still INCONCLUSIVE after %s (%s); run again to keep waiting", o.client, o.timeout, report.Reason)}
		}
		fmt.Fprintf(d.Stderr, "waiting for %s's build to be judged: %s\n", o.client, report.Reason)
		if err := obsCheckSleep(ctx, min(obsCheckClientPollEvery, remaining)); err != nil {
			return bad(obsbackend.Undetermined("interrupted while waiting").Cause(err))
		}
	}
	if o.wait {
		doc.Waited = d.Now().Sub(started).Round(time.Second).String()
	}
	return doc, clientVerdictError(doc, o.allowInconclusive)
}

func clientCheckDoc(info obsbackend.Info, n obsbackend.Narrow, app obsbackend.ClientApp, p releasehealth.ClientPolicy, r releasehealth.ClientReport, judged, previous *obsquery.ClientBuild, env string) obsCheckDoc {
	doc := obsCheckDoc{QueryMode: QueryModeStructured, Scope: obsScope(info, n), Verdict: string(r.Verdict), Reason: r.Reason, ReasonCode: r.ReasonCode, Findings: r.Findings}
	c := &obsCheckClientDoc{App: app, Policy: p, Range: obsCheckRange{From: n.Range.From, To: n.Range.To}}
	if judged != nil {
		bd := buildDoc(*judged)
		c.Build = &bd
	}
	if previous != nil {
		bd := buildDoc(*previous)
		c.Previous = &bd
	}
	doc.Client = c
	doc.Suggested = []string{Name() + " obs builds " + env + " --client " + app.Name, Name() + " obs issues " + env + " --service " + app.Name}
	if r.ReasonCode == releasehealth.ReasonNoClientTelemetry {
		doc.Suggested = append(doc.Suggested, Name()+" skill load "+clientAppSkill(app.Platform))
	}
	return doc
}

func clientVerdictError(doc obsCheckDoc, allowInconclusive bool) error {
	subject := "client app " + doc.Client.App.Name
	if doc.Client.Build != nil {
		subject += " build " + doc.Client.Build.Build
	}
	switch releasehealth.Verdict(doc.Verdict) {
	case releasehealth.Pass:
		return nil
	case releasehealth.Fail:
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s failed its health check: %s", subject, failSummaryOf(doc))}
	}
	if allowInconclusive {
		return nil
	}
	return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: INCONCLUSIVE — %s", subject, doc.Reason)}
}

func writeClientCheckText(w io.Writer, doc obsCheckDoc) {
	c := doc.Client
	build := "-"
	if c.Build != nil {
		build = c.Build.Build + " (" + c.Build.Version + ")"
	}
	fmt.Fprintf(w, "%s  %s build %s on %s (%s backend)\n", doc.Verdict, c.App.Name, build, doc.Scope.Env, doc.Scope.Backend)
	fmt.Fprintf(w, "range %s .. %s\n", c.Range.From.Format(time.RFC3339), c.Range.To.Format(time.RFC3339))
	if doc.Reason != "" {
		fmt.Fprintf(w, "inconclusive: %s\n", doc.Reason)
	}
	var rows []obsBuildDoc
	if c.Build != nil {
		rows = append(rows, *c.Build)
	}
	if c.Previous != nil {
		rows = append(rows, *c.Previous)
	}
	if len(rows) > 0 {
		renderBuilds(w, obsBuildsDoc{App: c.App, Builds: rows})
	}
	for _, f := range doc.Findings {
		fmt.Fprintf(w, "%s  %s\n", strings.ToUpper(f.Policy), f.Message)
	}
	fmt.Fprintf(w, "policy: crash_free_sessions_min %v, crash_free_users_min %v, min_sessions %d, max_drop %v, new_crash_issue_min_events %d\n",
		c.Policy.CrashFreeSessionsMin, c.Policy.CrashFreeUsersMin, c.Policy.MinSessions, c.Policy.MaxDrop, c.Policy.NewCrashIssueMinEvents)
}
