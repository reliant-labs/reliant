package cli

// `forge obs check [env]` — did the deploy work? (DESIGN §6)
//
// The verb judges one promotion by comparing the window after it with the
// window before it, per service, and by what the release opened (issues,
// alerts, restarts). The rule is pkg/releasehealth's, shared with the
// control plane; this file is flags, polling, the exit matrix and rendering.
//
// EXIT CODES (exitcodes.go): 0 PASS, and INCONCLUSIVE with
// --allow-inconclusive; 1 FAIL; 2 INCONCLUSIVE, or could not look (control
// plane unreachable, auth refused, telemetry off, the control plane does not
// serve release health yet); 8 --wait ran out before the after window
// finished, or the read was refused by a spent query quota or a throttle
// (reason_code quota_exhausted / rate_limited; obs_check_retry.go), which
// --wait waits out first. Exit 2 deliberately covers "low traffic" and
// "unreachable": both mean "not proven good", and a gate must not read
// either as a pass. Low
// traffic is NOT exit 8: 8 says "check again later", and a closed after
// window with too few requests is final for that promotion — a later check
// reads the same window and reaches the same verdict.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

const schemaObsCheck = "forge.obs.check/v1"

var obsCheckSchema = obsout.Schema{
	Name: schemaObsCheck,
	Fields: []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.source", "scope.from", "scope.to",
		"query_mode", "verdict", "reason", "reason_code", "retry_at",
		"subject", "subject.promotion_id", "subject.release", "subject.git_commit", "subject.promoted_at", "subject.previous_release", "subject.live_at",
		"windows", "windows.before", "windows.before.from", "windows.before.to", "windows.after", "windows.after.from", "windows.after.to", "windows.after_complete",
		"services", "services.service", "services.before", "services.after", "services.version_share",
		"findings", "findings.code", "findings.service", "findings.ref", "findings.value", "findings.threshold", "findings.policy", "findings.message", "findings.unattributed", "findings.pre_existing", "findings.alert", "findings.op", "findings.commit", "findings.pr",
		"changed_ops", "changed_ops.op", "changed_ops.service", "changed_ops.kind",
		"changed_ops.before", "changed_ops.before.requests", "changed_ops.before.error_rate", "changed_ops.before.p50_ms", "changed_ops.before.p95_ms", "changed_ops.before.p99_ms",
		"changed_ops.after", "changed_ops.after.requests", "changed_ops.after.error_rate", "changed_ops.after.p50_ms", "changed_ops.after.p95_ms", "changed_ops.after.p99_ms", "changed_ops.after_version", "changed_ops.before_version",
		"changed_ops.commits", "changed_ops.commits.sha", "changed_ops.commits.subject", "changed_ops.commits.pr",
		"ai", "ai.service", "ai.after_version",
		"ai.before", "ai.before.model", "ai.before.model.calls", "ai.before.model.errors", "ai.before.tool", "ai.before.tool.calls", "ai.before.tool.errors", "ai.before.model_p95_ms",
		"ai.after", "ai.after.model", "ai.after.model.calls", "ai.after.model.errors", "ai.after.tool", "ai.after.tool.calls", "ai.after.tool.errors", "ai.after.model_p95_ms",
		"ai.tools", "ai.tools.tool", "ai.tools.before", "ai.tools.before.calls", "ai.tools.before.errors", "ai.tools.after", "ai.tools.after.calls", "ai.tools.after.errors",
		"version_share", "window_not_live", "rollout_incomplete", "unjudgeable",
		"serving", "serving.state", "serving.release", "serving.detail", "serving.targets", "serving.targets.name", "serving.targets.check",
		"serving.targets.state", "serving.targets.url", "serving.targets.served", "serving.targets.detail",
		"serving.queued", "serving.queued.waiting_on", "serving.queued.holds", "serving.queued.holds.action_url",
		"runs", "runs.workloads", "runs.succeeded", "runs.failed", "runs.running",
		"runs.runs", "runs.runs.name", "runs.runs.workload", "runs.runs.result", "runs.runs.reason", "runs.runs.release", "runs.runs.started_at", "runs.runs.finished_at",
		"new_issues", "regressed_issues", "firing_alerts", "standing_critical_alerts", "issue_alerts", "baseline_alerts", "pre_existing_alerts", "workload_findings",
		"thresholds", "thresholds.name", "thresholds.value", "thresholds.source",
		"not_evaluated", "waited", "early_pass", "statements", "statements.purpose", "statements.sql", "statements.params.*",
		"suggested",
		"client", "client.app", "client.app.name", "client.app.platform", "client.app.app_id", "client.app.release_health",
		"client.build", "client.previous", "client.policy", "client.policy.crash_free_sessions_min", "client.policy.crash_free_users_min",
		"client.policy.min_sessions", "client.policy.max_drop", "client.range", "client.range.from", "client.range.to",
	},
}

type obsCheckRange struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type obsCheckWindows struct {
	Before        obsCheckRange `json:"before"`
	After         obsCheckRange `json:"after"`
	AfterComplete bool          `json:"after_complete"`
}

type obsCheckDoc struct {
	obsout.Head
	Scope     obsout.Scope `json:"scope"`
	QueryMode string       `json:"query_mode"`
	Verdict   string       `json:"verdict,omitempty"`
	// Reason says why the verdict is INCONCLUSIVE; ReasonCode says it as
	// one of releasehealth's Reason* codes, for a gate to branch on. A check
	// whose read was refused judged nothing: it has no verdict, exits 8, and
	// says why as quota_exhausted or rate_limited (obs_check_retry.go).
	Reason     string `json:"reason,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
	// RetryAt is when a refused read's allowance refills: ask again after it.
	RetryAt  *time.Time                    `json:"retry_at,omitempty"`
	Subject  *releasehealth.Subject        `json:"subject,omitempty"`
	Windows  *obsCheckWindows              `json:"windows,omitempty"`
	Services []releasehealth.ServiceHealth `json:"services,omitempty"`
	Findings []releasehealth.Finding       `json:"findings"`
	// ChangedOps are the ops the judged release changed, with their before
	// and after figures: what the changed_op_* findings judged
	// (obs_check_changed_ops.go).
	ChangedOps []releasehealth.OpHealth `json:"changed_ops,omitempty"`
	// AI are each service's GenAI model and tool calls before and after:
	// what the ai_* findings judged (obs_check_ai.go).
	AI []releasehealth.AIHealth `json:"ai,omitempty"`
	// AIScores are the env's scores before and after: what ai_score and
	// ai_feedback judged (obs_check_ai.go).
	AIScores []releasehealth.AIScore `json:"ai_scores,omitempty"`
	// Inference are each inference server's figures before and after (its
	// scraped vLLM metrics): what the inference_* findings judged
	// (obs_check_inference.go).
	Inference []releasehealth.InferenceHealth `json:"inference,omitempty"`
	// Runs are the runs of the env's crons and jobs after the promotion, for
	// an env judged by them because it runs nothing else (obs_check_runs.go).
	Runs            *releasehealth.RunHealth `json:"runs,omitempty"`
	NewIssues       []checkIssue             `json:"new_issues,omitempty"`
	RegressedIssues []checkIssue             `json:"regressed_issues,omitempty"`
	FiringAlerts    []releasehealth.Alert    `json:"firing_alerts,omitempty"`
	// StandingCritical are critical alerts that opened before the promotion
	// and still fire: not findings, but they keep the verdict from PASS.
	StandingCritical []releasehealth.Alert `json:"standing_critical_alerts,omitempty"`
	// ExcludedAlerts fired, but their rule says they are not about the env's
	// workloads (label release_health=exclude), so they judged nothing.
	ExcludedAlerts []releasehealth.Alert `json:"excluded_alerts,omitempty"`
	// IssueAlerts fired for an issue release health judges itself (the
	// platform's NewIssue and IssueRegressed alerts), so they are not
	// counted again as alert_firing findings.
	IssueAlerts []releasehealth.Alert `json:"issue_alerts,omitempty"`
	// BaselineAlerts opened after the promotion, but the same alert also
	// fired in the baseline window before it: flapping before the release,
	// so each is a warn finding, not a failing one.
	BaselineAlerts []releasehealth.Alert `json:"baseline_alerts,omitempty"`
	// PreExistingAlerts opened after the promotion, but each names an issue
	// first seen before it that fires no faster under the release: the
	// issue's old condition, so each is a warn finding, not a failing one.
	PreExistingAlerts []releasehealth.Alert     `json:"pre_existing_alerts,omitempty"`
	WorkloadFindings  []releasehealth.Workload  `json:"workload_findings,omitempty"`
	Thresholds        []releasehealth.Threshold `json:"thresholds,omitempty"`
	NotEvaluated      []string                  `json:"not_evaluated,omitempty"`
	// Waited is how long --wait polled, when it did.
	Waited string `json:"waited,omitempty"`
	// EarlyPass says why --early-pass ended the wait before the after window
	// finished: the PASS is over the part of the window observed so far.
	EarlyPass  string                 `json:"early_pass,omitempty"`
	Statements []obsbackend.Statement `json:"statements,omitempty"`
	Suggested  []string               `json:"suggested,omitempty"`

	// VersionShare is the judged release's share of the after window's
	// measured traffic. WindowNotLive says why the after window is not the
	// live release's, RolloutIncomplete why the release served too little of
	// it: either is INCONCLUSIVE, and leaves its findings unattributed.
	VersionShare      *float64 `json:"version_share,omitempty"`
	WindowNotLive     string   `json:"window_not_live,omitempty"`
	RolloutIncomplete string   `json:"rollout_incomplete,omitempty"`
	// LiveByTraffic says why the window is judged as the release's although
	// the promotion's deploy gates say no attempt shipped it: its traffic
	// says the release served it.
	LiveByTraffic string `json:"live_by_traffic,omitempty"`

	// Client is what --client judged: a mobile app's build by its adoption
	// (obs_check_client.go); absent for a promotion.
	Client *obsCheckClientDoc `json:"client,omitempty"`

	// Unjudgeable is true when the after window was still open but no
	// after window could judge the release by its traffic: every service's
	// before window was below min_requests (releasehealth.Report.Unjudgeable).
	// The check did not wait for the window, and reason_code is the one the
	// closed window reaches (thin_baseline, no_request_telemetry).
	Unjudgeable bool `json:"unjudgeable,omitempty"`
	// Serving is whether the env serves the judged release, checked when the
	// release is INCONCLUSIVE only for being too quiet (obs_check_serving.go).
	Serving *obsCheckServing `json:"serving,omitempty"`
}

type obsCheckOpts struct {
	out     obsout.Flags
	backend string

	release, promotion string
	window             time.Duration
	since              string
	wait               bool
	timeout            time.Duration
	earlyPass          time.Duration
	failOn             string
	thresholds         []string
	allowInconclusive  bool
	gateJSON           string
	explain            bool
	// client and build judge a mobile app's build instead of a promotion
	// (obs_check_client.go).
	client, build string
}

// --wait reads the release's health again only when the answer can have
// changed. A read costs the control plane about 17 ClickHouse queries from
// the org's hourly quota, which its alert rules share (control-plane#6225),
// and reading sooner reports nothing sooner: the wait ends when the after
// window completes, on --early-pass, or when traffic can never judge the
// release, never on a finding in an open window.
const (
	// obsCheckPollEvery is the sleep when no instant below is nearer: a
	// release that finally shipped is noticed within it.
	obsCheckPollEvery = time.Minute
	// obsCheckEarlyPassPollEvery is the sleep once --early-pass could
	// apply: a pass a finding held back is noticed within it.
	obsCheckEarlyPassPollEvery = 30 * time.Second
	// obsCheckLateTelemetry is how long after the after window ends it is
	// read, so the telemetry of its last seconds can land.
	obsCheckLateTelemetry = 5 * time.Second
	// obsCheckPollFloor is the shortest sleep between two reads.
	obsCheckPollFloor = 5 * time.Second
)

// checkWait is what the sleep after a read of an open window depends on.
type checkWait struct {
	// unshipped: no attempt has shipped the release, so its window has no
	// end of its own yet, and only the ordinary interval applies.
	unshipped bool
	// earlyPass is --early-pass (0: off); earlyFrom is the start of the
	// after window earlyPassWhy judges, the live-attributed report's.
	earlyPass time.Duration
	earlyFrom time.Time
	// ends is when the after window finishes (Report.AfterEnds); zero when
	// the report places the window nowhere.
	ends     time.Time
	deadline time.Time
}

// next is how long to sleep after a read at now, or false when no read fits
// before the deadline any more. It wakes at the earliest of: the ordinary
// interval (30s once --early-pass could apply), the moment --early-pass
// first can apply, and the window's end plus obsCheckLateTelemetry; never
// sooner than obsCheckPollFloor, and never later than the final read,
// obsCheckFinalReadMargin before the deadline, so a window that ends in the
// last interval of --timeout is still judged. An instant already past (a
// window the control plane has not closed yet: late data, a skewed clock)
// is no reason to read again soon, so the ordinary interval stands.
func (w checkWait) next(now time.Time) (time.Duration, bool) {
	last := w.deadline.Add(-obsCheckFinalReadMargin)
	if !now.Before(last) {
		return 0, false
	}
	at := now.Add(obsCheckPollEvery)
	sooner := func(t time.Time) {
		if t.After(now) && t.Before(at) {
			at = t
		}
	}
	if !w.unshipped {
		if w.earlyPass > 0 {
			if opens := w.earlyFrom.Add(w.earlyPass); opens.After(now) {
				sooner(opens)
			} else {
				sooner(now.Add(obsCheckEarlyPassPollEvery))
			}
		}
		if !w.ends.IsZero() {
			sooner(w.ends.Add(obsCheckLateTelemetry))
		}
	}
	return min(max(at.Sub(now), obsCheckPollFloor), last.Sub(now)), true
}

// obsCheckSleep waits between polls. A seam: the test advances its own clock.
var obsCheckSleep = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// obsLocalSessionStart is when the last `forge env up` of env started, read
// from this machine's ledger. A seam: tests state it.
var obsLocalSessionStart = func(env string) (time.Time, bool, error) {
	store, err := openMachineLedger(projectDirForKCL())
	if err != nil {
		return time.Time{}, false, err
	}
	sessions, err := store.SessionsFor(env)
	if err != nil {
		return time.Time{}, false, err
	}
	var latest time.Time
	for _, s := range sessions {
		if s.StartedAt.After(latest) {
			latest = s.StartedAt
		}
	}
	return latest, !latest.IsZero(), nil
}

func newObsCheckCmd() *cobra.Command { return newObsCheckCmdWith(defaultObsDeps) }

// newObsCheckCmdWith is newObsCheckCmd reading the world through deps: the
// CLI passes defaultObsDeps, the hosted MCP tools their own (mcp_hosted.go).
func newObsCheckCmdWith(deps obsDepsFunc) *cobra.Command {
	var o obsCheckOpts
	cmd := &cobra.Command{
		Use:   "check [env]",
		Short: "Did the deploy work? Judge a release by the window after it against the window before",
		Long: `Judge one promotion of [env] (default dev): compare the [P, P+window) after it
with the [P-window, P) before it, per service, over weighted server spans, and
list what the release opened: new and regressed issues, alerts still firing,
workload restarts. The verdict is PASS, FAIL or INCONCLUSIVE. Each window
stops at the neighbouring promotion; the after window also stops at now.

  ` + Name() + ` obs check prod --wait --json
  ` + Name() + ` obs check prod --release v1.4.2 --window 30m
  ` + Name() + ` obs check prod --fail-on error_rate,new_issue --threshold min_requests=20
  ` + Name() + ` obs check prod --wait --gate-json check.json && ` + Name() + ` gate record prod --from check.json
  ` + Name() + ` obs check dev --since 20m          # local: no promotions, P is --since

Exit status:
  0  PASS (also INCONCLUSIVE with --allow-inconclusive)
  1  FAIL: we looked, and the release made things worse; or, for a
     release too quiet to judge, the env provably does not serve it
     (serving.state not_serving, finding release_not_served)
  2  INCONCLUSIVE, or we could not look (control plane unreachable, auth
     refused, telemetry off). Both mean "not proven good"; a gate must not
     read either as a pass. The document's reason_code says why it is
     INCONCLUSIVE. low_traffic / thin_baseline: the window closed with too
     few requests to judge — final for that promotion, since a later check
     reads the same window; for an env that is always quiet, lower
     min_requests in its release_health (or --threshold min_requests=N) or
     widen --window. A window that can never be judged is not waited
     for: when every service's before window is below min_requests (a new
     or quiet site), no after window can compare it, so the check returns
     at once with unjudgeable: true and the reason the closed window would
     give (thin_baseline, or no_request_telemetry), --wait or not. For a
     release too quiet to judge (those two and low_traffic) the check then
     verifies the env serves it (serving: each pinned workload serving its
     digest, each hosted static site's release marker and root answering
     through its CDN); serving.state serving means live and verified, but
     still exit 2 — traffic did not prove it good. window_open (no --wait):
     check again, or use --wait.
     window_not_live: the release went live (its deploy gates) after the
     after window ended; suggested[] names the --window that covers it. A
     current control plane starts the after window when the release went
     live (subject.live_at), so a retried promotion is judged on what it
     served; only an older one, which anchors it at promoted_at, gets here.
     permission_denied / unauthenticated: the credential may not read
     release health (a CI token needs obs:read) — nothing was judged, and
     no retry changes that.
  8  check again later; nothing final was learned. Either --wait ran out
     (--timeout) before the after window finished, or the control plane
     refused the read because the org's query quota is spent
     (reason_code quota_exhausted) or this caller is throttled
     (rate_limited); retry_at says when it refills. --wait waits a refusal
     out, asking again every few minutes, and exits 8 only when --timeout
     ends first. Low traffic is never 8.
     With --wait, an unavailable or timed-out control plane is asked again
     with a backoff; one that stays down for all of --timeout is exit 2.

A MOBILE APP's build (--client <app>, a forge.ClientApp) has no promotion: a
store rollout reaches users over days, beside the old build. It is judged by
its adoption over --window (default 7d, ending now, at most 30d): its
crash-free sessions, MetricKit's crash-free exits (iOS; each judged when it
has min_sessions) and users against the app's release_health, and its crash-free
rate against the build before it (findings crash_free_sessions,
crash_free_users, crash_free_exits, crash_free_drop; all fail). --build picks
the build (default: the newest seen); --threshold crash_free_sessions_min=,
crash_free_users_min=, min_sessions= and max_drop= override the policy. The
exit status is the same. INCONCLUSIVE low_adoption (fewer than min_sessions)
is NOT final: adoption grows, so check again or --wait (it polls every 5m up
to --timeout, then exits 8); no_client_telemetry and build_not_seen mean the
app sent nothing for it. Crashes count whatever their stack: forge does not
symbolicate.

  ` + Name() + ` obs check prod --client corewake-ios --build 412 --json

Thresholds come from the env's release_health declaration (KCL); --threshold
name=value overrides one for this call (` + strings.Join(releasehealth.OverrideNames, ", ") + `).
The document says where each effective threshold came from: release_shape,
default or request.

Error rate and latency compare against the before window, so a service needs
min_requests in BOTH windows to be compared; one with a thinner before window
is listed in not_evaluated (service:<name>). require_baseline sets how many
must be: any (default; INCONCLUSIVE when none can be compared), every (one
thin baseline holds the release) or none (compare however thin). New and
regressed issues, alerts and restarts fail a release whatever the baseline.

The ops the release changed (component methods and rpcs its commits touched,
read from this checkout: the promotion's commit range, or locally everything
since P, uncommitted changes included) are judged on their own figures:
changed_op_errors and changed_op_latency, warn unless --fail-on names them,
each naming the op and the commit that changed it (changed_ops). On a
promotion the after figures count only the judged release's service.version
(changed_ops.after_version) and the before figures only one baseline
version's (changed_ops.before_version: the previous release, else the version
that served most of the op's before window, never the judged release); an op
missing either is not judged. When
the commits are not in this checkout, or the backend cannot read per-op
figures, not_evaluated says so (changed_op: ...) and nothing else changes.

A hosted static frontend is audited for search and accessibility after each
promotion (Site insights), and the control plane compares the audit with the
same env's audit of the previous release: seo_regressed (the site's or a
route's SEO score dropped by more than seo_max_score_drop points, or a new
error-severity SEO finding appeared: noindex, robots.txt disallowing /, a
canonical to another host, an internal link answering 404) and
a11y_regressed (the same for accessibility, a11y_max_score_drop, and a new
critical axe violation). Both warn unless --fail-on (or the env's fail_on)
names them; a warning never changes the exit status. A release with no
previous audit has neither, and one whose audit has not finished lists
site_audit in not_evaluated, which changes nothing else.

` + obsCheckSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsCheck(cmd.Context(), deps(cmd), obsEnvArg(args, 0), o)
		},
	}
	f := cmd.Flags()
	o.out.Register(f, 0)
	_ = f.MarkHidden("limit")
	f.StringVar(&o.backend, "backend", "", "local | cloud | prometheus (default: from the env's declaration)")
	f.StringVar(&o.release, "release", "", "judge the promotion of this release version (default: the env's current one)")
	f.StringVar(&o.promotion, "promotion", "", "judge this promotion id")
	f.DurationVar(&o.window, "window", 0, "width of each window (default: the env's release_health.window, 15m; max 6h)")
	f.StringVar(&o.since, "since", "", "a local env, or one read from its own Prometheus (observability.read): when the release started, as a duration ago (20m) or an RFC 3339 time (default: the start of the last env up, or the env's promotion)")
	f.BoolVar(&o.wait, "wait", false, "poll until the after window has finished")
	f.DurationVar(&o.timeout, "timeout", 30*time.Minute, "with --wait: give up (exit 8) after this long")
	f.DurationVar(&o.earlyPass, "early-pass", 0, "with --wait: PASS before the after window finishes, once at least this much of it is observed with the new version serving all traffic, enough requests, and nothing found (no finding of any policy, issue, alert or restart); 0 waits for the whole window")
	f.StringVar(&o.failOn, "fail-on", "", "comma-separated finding codes that fail the release (default: the env's release_health.fail_on): "+strings.Join(release.HealthFindings, ", "))
	f.StringArrayVar(&o.thresholds, "threshold", nil, "override one threshold for this call, name=value (repeatable)")
	f.BoolVar(&o.allowInconclusive, "allow-inconclusive", false, "exit 0 on INCONCLUSIVE instead of 2")
	f.StringVar(&o.gateJSON, "gate-json", "", "also write the verdict to `FILE` as a gate document, for `"+Name()+" gate record --from FILE`")
	f.BoolVar(&o.explain, "explain", false, "local env only: print the compiled statements instead of running them")
	f.StringVar(&o.client, "client", "", "judge a build of this mobile app (its forge.ClientApp name) by its adoption, instead of a promotion")
	f.StringVar(&o.build, "build", "", "with --client: the build to judge (app.build, else service.version; default: the newest seen)")
	cmd.MarkFlagsMutuallyExclusive("release", "promotion")
	return cmd
}

func runObsCheck(ctx context.Context, d obsDeps, env string, o obsCheckOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	started := d.Now()
	fields, err := o.out.Parsed(obsCheckSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsCheck, err)
	}
	doc, err := obsCheck(ctx, d, env, o)
	// The gate is evidence about the attempt, whatever its outcome; a check
	// that could not look is recorded as an error gate, never as a pass.
	if o.gateJSON != "" {
		if gerr := writeCheckGate(o.gateJSON, env, doc, err, started, d.Now()); gerr != nil {
			err = errors.Join(err, gerr)
		}
	}
	doc.Stamp(schemaObsCheck, err)
	if o.out.JSON {
		if done, werr := o.out.Emit(d.Stdout, obsCheckSchema, doc, fields); werr != nil {
			return errors.Join(err, werr)
		} else if done {
			return err
		}
	}
	if doc.Client != nil && doc.Verdict != "" {
		writeClientCheckText(d.Stdout, doc)
		return err
	}
	if doc.Verdict != "" || o.explain {
		writeCheckText(d.Stdout, doc)
		if doc.Subject != nil && doc.Subject.Release != "" {
			printConsoleLink(d.Stdout, doc.Scope.Backend, obsConsole().Release(doc.Subject.Release, env))
		}
	}
	return err
}

// obsCheck runs the check and returns the document with the verdict error
// (nil on PASS) the process will exit with. The head is stamped by the caller.
func obsCheck(ctx context.Context, d obsDeps, env string, o obsCheckOpts) (obsCheckDoc, error) {
	if o.client != "" {
		return obsCheckClient(ctx, d, env, o)
	}
	if o.build != "" {
		return obsCheckDoc{QueryMode: QueryModeStructured, Findings: []releasehealth.Finding{}}, obsbackend.Wrong("--build names a build of a mobile app: give --client <app> too")
	}
	doc := obsCheckDoc{QueryMode: QueryModeStructured, Findings: []releasehealth.Finding{}}
	bad := func(err error) (obsCheckDoc, error) {
		doc.Suggested = obsbackend.SuggestedOf(err)
		return doc, err
	}

	opts, err := checkOptions(o)
	if err != nil {
		return bad(err)
	}
	common := &obsCommon{backend: o.backend}
	b, _, err := common.open(ctx, d, env, "check")
	if err != nil {
		return bad(err)
	}
	reader, ok := b.(obsbackend.HealthReader)
	if !ok {
		return bad(obsbackend.Undetermined("the %s backend cannot judge release health", b.Info().Backend))
	}
	if be := b.Info().Backend; be == obsbackend.BackendLocal || be == obsbackend.BackendPrometheus {
		// A local env, or one read from its own Prometheus, is judged here,
		// by the policy it declares (release_health), as a control plane
		// judges a promotion by the policy its release recorded. A control
		// plane reads its own.
		opts.Shape = common.facts.ReleaseHealth
	}
	req := obsbackend.HealthRequest{PromotionID: o.promotion, Release: o.release, Options: opts}
	if b.Info().Backend == obsbackend.BackendLocal {
		if o.explain {
			return explainLocalCheck(ctx, d, b, env, o, opts, &doc)
		}
		if req.PromotedAt, err = localPromotedAt(d.Now(), env, o); err != nil {
			return bad(err)
		}
	}
	if b.Info().Backend == obsbackend.BackendPrometheus && o.since != "" {
		// A machine that did not deploy (a CI job) may hold no ledger of the
		// env: --since names the instant, --release the version it judges.
		if o.promotion != "" {
			return bad(obsbackend.Wrong("--since names the instant to judge from; --promotion picks one from the ledger: use one"))
		}
		if req.PromotedAt, err = sinceInstant(d.Now(), o.since); err != nil {
			return bad(err)
		}
	}

	deadline := d.Now().Add(o.timeout)
	judges := checkJudges{changed: &checkChangedOps{d: d, b: b, env: env}, ai: &checkAI{b: b}, inference: &checkInference{b: b}}
	var res obsbackend.HealthResult
	var liveWin checkLive
	unjudgeable := false
	poll := checkPoll{d: d, reader: reader, info: b.Info(), env: env, o: o, deadline: deadline}
	for {
		if res, doc, err = poll.read(ctx, req, doc); err != nil {
			return doc, err
		}
		// When the release went liveWin, from the promotion's deploy gates. A
		// promotion none of whose attempts has shipped has no window of its
		// own yet, so --wait waits for one to ship — unless the window's
		// traffic says the release serves it anyway (WithLiveAt).
		liveWin = readCheckLive(ctx, b, res.Report)
		_, served := releasehealth.ServedByRelease(res.Report)
		unshipped := liveWin.read && liveWin.state == releasehealth.LiveNotShipped && !served
		// A window its traffic can never judge is not waited for: the
		// before window, complete at the promotion, holds too little to
		// compare any after window against. Waiting it out (15m by
		// default) reached the same INCONCLUSIVE; a late issue or alert is
		// still the control plane's to raise when the window closes.
		if !res.Report.AfterComplete && !unshipped && quietRelease(res.Report, common.facts) {
			unjudgeable = true
			break
		}
		if (res.Report.AfterComplete && !unshipped) || !o.wait {
			break
		}
		// An early pass is judged over the changed ops too, read only once
		// the rest would pass: a changed op that regressed keeps the wait
		// going rather than ending it INCONCLUSIVE.
		if o.earlyPass > 0 && earlyPassWhy(liveWin.attribute(res.Report), o.earlyPass) != "" &&
			earlyPassWhy(liveWin.attribute(judges.apply(ctx, res.Report, opts.Overrides)), o.earlyPass) != "" {
			break
		}
		wait := checkWait{unshipped: unshipped, earlyPass: o.earlyPass, deadline: deadline}
		if o.earlyPass > 0 {
			wait.earlyFrom = liveWin.attribute(res.Report).After.From
		}
		if r := res.Report; !r.After.From.IsZero() || !r.Subject.PromotedAt.IsZero() {
			// Without a start, AfterEnds is After.To, the moment of the read.
			wait.ends = r.AfterEnds()
		}
		sleep, ok := wait.next(d.Now())
		if !ok {
			res.Report = attributeCheck(ctx, d, b, res.Report, liveWin)
			fillCheckDoc(&doc, b.Info(), env, res, o, "")
			doc.Waited = o.timeout.String()
			return doc, checkWaitTimeout(res.Report, o.timeout, unshipped)
		}
		// AfterEnds, not After.To: an open window's After.To is the moment
		// it was read, so naming it made every poll report a later end.
		if unshipped {
			// Gates are recorded only when an attempt ends, so nothing
			// says one is in progress: say what ends this wait.
			fmt.Fprintf(d.Stderr, "waiting for an attempt of %s to ship its release: every attempt recorded so far failed, and only a new `%s env deploy %s` records another (giving up at %s)\n",
				subjectName(res.Report), cmdutil.Name(), env, deadline.UTC().Format(time.RFC3339))
		} else {
			fmt.Fprintf(d.Stderr, "waiting for the after window of %s (ends %s)\n", subjectName(res.Report), res.Report.AfterEnds().UTC().Format(time.RFC3339))
		}
		if err := obsCheckSleep(ctx, sleep); err != nil {
			return bad(obsbackend.Undetermined("interrupted while waiting").Cause(err))
		}
	}
	if o.wait {
		doc.Waited = d.Now().Sub(deadline.Add(-o.timeout)).Round(time.Second).String()
	}

	var early string
	res.Report, early = judgeCheckReport(ctx, d, b, res.Report, checkJudgement{
		o: o, opts: opts, facts: common.facts, judges: judges, live: liveWin,
	})
	fillCheckDoc(&doc, b.Info(), env, res, o, judges.changed.changes.Base)
	doc.EarlyPass = early
	verr := checkDocVerdict(&doc, env, res.Report, o.allowInconclusive, unjudgeable)
	// Too quiet to judge by traffic: what can still be proven is that the
	// release landed (obs_check_serving.go).
	if d.Serving != nil && servingApplies(doc, res.Report.Subject) {
		s := settleServing(ctx, d, d.Serving, env, res.Report.Subject, o.wait, deadline)
		verr = applyServing(&doc, env, s, verr)
	}
	return doc, verr
}

// checkJudges judge what the release changed by its own figures, beyond
// the services' request windows: the ops it changed, its services' GenAI
// calls and its inference servers' scraped metrics.
type checkJudges struct {
	changed   *checkChangedOps
	ai        *checkAI
	inference *checkInference
}

// apply judges r over the changed ops, then the GenAI calls
// (obs_check_ai.go), then the inference servers' metrics: warn-only unless
// fail_on names an inference finding (obs_check_inference.go).
func (j checkJudges) apply(ctx context.Context, r releasehealth.Report, overrides map[string]string) releasehealth.Report {
	r = j.changed.apply(ctx, r, overrides)
	r = j.ai.apply(ctx, r, overrides)
	return j.inference.apply(ctx, r, overrides)
}

// checkJudgement is what judgeCheckReport holds a read report to, beyond
// the backend it was read from.
type checkJudgement struct {
	o      obsCheckOpts
	opts   releasehealth.Options
	facts  obsbackend.Facts
	judges checkJudges
	live   checkLive
}

// judgeCheckReport holds the report a check read to every rule the CLI
// applies on top of the backend's answer, in order, and returns it with
// the --early-pass reason ("" when it did not pass early).
func judgeCheckReport(ctx context.Context, d obsDeps, b obsbackend.Backend, r releasehealth.Report, j checkJudgement) (releasehealth.Report, string) {
	// A control plane judges with the env's recorded policy; --fail-on is this
	// call's, so it is applied to the answer the same way Evaluate would.
	if b.Info().Backend == obsbackend.BackendCloud && j.opts.FailOn != nil {
		r = releasehealth.Rejudge(r, j.opts.FailOn)
	}
	r = withCurrentRules(r, j.opts.Overrides)
	// The ops the release changed, its GenAI calls and its inference
	// servers, each judged by their own figures. After Rejudge, so their
	// policy follows this call's --fail-on; before attribution and the
	// alert read, so both see their findings.
	r = j.judges.apply(ctx, r, j.opts.Overrides)
	// An env whose workloads are all crons and jobs serves no requests: it
	// is judged by their runs (obs_check_runs.go).
	r = applyCheckRuns(ctx, d, b, r, j.facts.RunWorkloads)
	// Attribution: a finding the after window cannot pin on the release (a
	// window that ended before it went live, a rollout the window barely saw,
	// an issue whose events are another version's) never fails it. Before the
	// alert read, which a FAIL skips (obs_check_attribution.go).
	r = attributeCheck(ctx, d, b, r, j.live)
	r = judgeCheckAlerts(ctx, d, b, r, j.opts.Overrides)
	// Attribution again, over the alerts that read added: idempotent.
	r = releasehealth.Attribute(r)
	// --early-pass: the open window is judged as far as it goes, after every
	// rule above had its say (a re-judged finding or a critical alert, standing
	// or unread, keeps it from passing early).
	early := applyCheckEarlyPass(&r, j.o)
	// No request data at all is explained by the services whose telemetry
	// is their own to export (an app adopted by its Dockerfile).
	if r.NoRequestTelemetry() {
		r = releasehealth.WithUninstrumented(r, j.facts.SelfInstrumented)
	}
	return r, early
}

func applyCheckEarlyPass(r *releasehealth.Report, o obsCheckOpts) string {
	early := ""
	if o.wait && o.earlyPass > 0 && !r.AfterComplete && r.Verdict == releasehealth.Inconclusive {
		if early = earlyPassWhy(*r, o.earlyPass); early != "" {
			r.Verdict = releasehealth.Pass
		}
	}
	return early
}

func checkWaitTimeout(r releasehealth.Report, timeout time.Duration, unshipped bool) error {
	if unshipped {
		return exitCodeError{code: exitTimedOut, msg: fmt.Sprintf(
			"no attempt of %s had shipped its release after %s; run again to keep waiting", subjectName(r), timeout)}
	}
	return exitCodeError{code: exitTimedOut, msg: fmt.Sprintf(
		"the after window of %s had not finished after %s (it ends %s); run again to keep waiting",
		subjectName(r), timeout, r.AfterEnds().UTC().Format(time.RFC3339))}
}

// checkDocVerdict explains an unjudgeable open window without suggesting a
// wait that cannot change the verdict.
func checkDocVerdict(doc *obsCheckDoc, env string, r releasehealth.Report, allowInconclusive, unjudgeable bool) error {
	verr := verdictError(r, allowInconclusive)
	if unjudgeable && doc.ReasonCode == releasehealth.ReasonWindowOpen {
		doc.Unjudgeable = true
		doc.ReasonCode = releasehealth.UnjudgeableCode(r)
		doc.Reason = fmt.Sprintf("%s; no after window can change that, so this check did not wait for this one to end (%s)",
			releasehealth.UnjudgeableWhy(r), r.AfterEnds().UTC().Format(time.RFC3339))
		doc.Suggested = inconclusiveSuggestionsFor(env, r, doc.ReasonCode)
		if !allowInconclusive {
			verr = exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: INCONCLUSIVE — %s", subjectName(r), doc.Reason)}
		}
	}
	return verr
}

// quietRelease reports whether a promotion's after window, still open, can
// never be judged by its traffic (releasehealth.Report.Unjudgeable), for an
// env that is not judged by its runs and whose window is the release's own.
func quietRelease(r releasehealth.Report, facts obsbackend.Facts) bool {
	return len(facts.RunWorkloads) == 0 && r.WindowNotLive == "" && r.Unjudgeable()
}

// withCurrentRules holds a judged report to the rules Evaluate applies
// itself, so a control plane's answer that predates one is judged by it too
// and the CLI never passes what the updated gate would hold. overrides are
// the request's --threshold pairs. Over Evaluate's own report each is a
// no-op.
func withCurrentRules(r releasehealth.Report, overrides map[string]string) releasehealth.Report {
	// A before window below min_requests is no baseline: a service compared
	// against it is not_evaluated, and carries no PASS.
	r = releasehealth.WithThinBaselines(r)
	// An issue below its min-events threshold is no finding, and a platform
	// issue alert (NewIssue, IssueRegressed) is judged as its issue, not on
	// its own (pkg/releasehealth issue_alerts.go).
	r = releasehealth.WithIssueThresholds(r, overrides)
	// error_rate needs error_rate_min_errors errors in the after window: a
	// rise of a few errors on a quiet service is no evidence (control-plane
	// v1.20.1-rc.1: 8 errors, one daemon's websockets; pkg/releasehealth
	// error_rate.go).
	r = releasehealth.WithErrorRateMinErrors(r, overrides)
	// A finding the env's policy does not judge for its service
	// (release_health.services) is no finding (pkg/releasehealth
	// service_skip.go).
	return releasehealth.WithServiceSkips(r)
}

// judgeCheckAlerts holds a judged report to the env's alert state. A release
// promoted into a firing critical alert is not proven good, and one that
// opened a critical alert fails. The alert state is read here rather than
// trusted to the control plane's answer, which lists only the alerts that
// opened after the promotion and judges them by the env's policy; a check that
// cannot read it is INCONCLUSIVE, never a PASS. The answer's own firing alerts
// are judged first, so a critical alert it already proves cannot be softened
// by a failed second read. An alert whose rule says it is not about the env's
// workloads (a build machine's load, a fleet the env watches: label
// release_health=exclude) judges no release, whichever side judged the
// report. The alert state, read once, names such a rule when an alert_firing
// finding's answer lists no alert of it. An alert that already fired in the
// baseline window before the promotion was flapping before the release
// (IdentityLatency, rc.6): a warn, not a failure. The history is read only
// when an alert_firing finding could fail; a read that fails discounts
// nothing. overrides are the request's --threshold pairs.
func judgeCheckAlerts(ctx context.Context, d obsDeps, b obsbackend.Backend, r releasehealth.Report, overrides map[string]string) releasehealth.Report {
	ar, readable := b.(obsbackend.AlertReader)
	var live []releasehealth.Alert
	var aerr error
	read := false
	readLive := func() {
		if read {
			return
		}
		read = true
		var alerts []obsbackend.Alert
		if alerts, aerr = ar.Alerts(ctx); aerr == nil {
			live = firingHealthAlerts(alerts)
		}
	}
	if readable && slices.ContainsFunc(r.Findings, func(f releasehealth.Finding) bool { return f.Code == release.HealthAlertFiring }) {
		readLive()
	}
	r = releasehealth.WithoutExcludedAlerts(r, live)
	r = withAlertBaseline(ctx, d, b, r, live, overrides)
	r = withPreExistingAlerts(ctx, d, b, r, live, overrides)
	r = releasehealth.WithStandingAlerts(r, nil)
	if readable && r.Verdict != releasehealth.Fail {
		readLive()
		if aerr != nil {
			r = releasehealth.WithAlertStateUnread(r, aerr.Error())
		} else {
			r = releasehealth.WithStandingAlerts(r, live)
		}
	}
	return r
}

// earlyPassVersionShare is how much of each judgeable service's traffic the
// judged version must serve before an open window may pass early: the rollout
// is over, so the window is the new release's, not a mix with the old one.
const earlyPassVersionShare = 0.99

// earlyPassWhy says why an open after window is good enough to PASS now, or ""
// when it is not: at least min of it observed, every service the window can
// judge, or that served requests in it, with a measured version share served by
// the judged version, every one it can judge with at least min_requests for its
// request figures, the evidence
// a finished window would pass on, no finding of any policy (a warn too), no
// new or regressed issue, firing alert or workload restart, and no critical
// alert standing or unread.
func earlyPassWhy(r releasehealth.Report, min time.Duration) string {
	observed := r.After.To.Sub(r.After.From)
	if r.AfterComplete || observed < min {
		return ""
	}
	if len(r.Findings) > 0 || len(r.NewIssues) > 0 || len(r.RegressedIssues) > 0 || len(r.FiringAlerts) > 0 ||
		len(r.Workloads) > 0 || len(r.StandingCritical) > 0 || r.AlertStateUnread != "" ||
		r.WindowNotLive != "" || r.RolloutIncomplete != "" {
		return ""
	}
	// Attribution may rejudge the service/window evidence, but unread or
	// quiet AI evidence still cannot prove the release good early, nor can a
	// check the env's fail_on names that its source cannot judge
	// (releasehealth.SourceHeld). A
	// service with no AI calls, or a tool below ai_min_calls, holds nothing
	// (releasehealth.AIHolds).
	if len(r.AIHeld()) > 0 || len(r.InferenceHeld()) > 0 || len(r.SourceHeld()) > 0 {
		return ""
	}
	minReq := release.DefaultReleaseHealth().MinRequests
	for _, th := range r.Thresholds {
		if th.Name == releasehealth.ThresholdMinRequests {
			if n, err := strconv.Atoi(th.Value); err == nil && n > 0 {
				minReq = n
			}
		}
	}
	// Every service the window can judge must supply its own evidence: a
	// measured version share served by the judged version and enough
	// requests, or enough page views for its browser figures. One that is
	// quiet or unmeasured keeps the wait going to the end of the window.
	//
	// A service the window can never judge is not waited for: its before
	// window is complete and too thin to compare against, so no amount of
	// after window brings its figures into the verdict (Report.Judgeable).
	// Waiting on it held every early pass of an env with one quiet
	// workload (control-plane prod: identity-reconciler, admin-api, three
	// frontends with a handful of page views) to the end of the window, to
	// reach the verdict it already had. One that serves requests in the after
	// window must still have finished its rollout, as every judgeable service
	// must: a measured share of the judged version, or the wait goes on.
	var proven, browserProven, requestsSeen bool
	var unjudged []string
	for _, s := range r.Services {
		requestsSeen = requestsSeen || s.After.Requests > 0
		requests, browser := r.Judgeable(s)
		if (requests || browser || s.After.Requests > 0) && (s.VersionShare == nil || *s.VersionShare < earlyPassVersionShare) {
			return ""
		}
		if requests {
			if s.After.Requests < int64(minReq) || !r.Compared(s) {
				return ""
			}
			proven = true
		}
		if browser {
			if !r.BrowserCompared(s) {
				return ""
			}
			browserProven = true
		}
		switch {
		case !requests && !browser:
			unjudged = append(unjudged, s.Service)
		case !requests && s.After.Requests > 0:
			unjudged = append(unjudged, s.Service+" (its requests)")
		}
	}
	// What proves the finished window good proves the open one: a compared
	// service, or browser figures of an app nobody reached by request
	// (releasehealth verdictOf). No such evidence, no early pass.
	if !proven && (!browserProven || requestsSeen) {
		return ""
	}
	why := fmt.Sprintf("%s of the after window observed (until %s), the judged version serving all traffic, nothing found",
		observed.Round(time.Second), r.After.To.UTC().Format(time.RFC3339))
	if len(unjudged) > 0 {
		why += fmt.Sprintf("; not waited for, too quiet before the promotion to judge in any window: %s", strings.Join(unjudged, ", "))
	}
	return why
}

// withAlertBaseline applies the baseline-alert rule (pkg/releasehealth
// alert_baseline.go) over the env's alert history, read from the backend when
// a counted alert_firing finding is in the report. A backend with no history,
// or a read that fails, leaves the report as judged: without the history
// nothing proves an alert was flapping, so it counts.
func withAlertBaseline(ctx context.Context, d obsDeps, b obsbackend.Backend, r releasehealth.Report, live []releasehealth.Alert, overrides map[string]string) releasehealth.Report {
	hr, ok := b.(obsbackend.AlertHistoryReader)
	if !ok || r.Subject.PromotedAt.IsZero() || !slices.ContainsFunc(r.Findings, func(f releasehealth.Finding) bool {
		return f.Code == release.HealthAlertFiring && f.Unattributed == ""
	}) {
		return r
	}
	since := r.Subject.PromotedAt.Add(-checkBaselineWindow(r.Thresholds))
	events, err := hr.AlertHistory(ctx, since)
	if err != nil {
		fmt.Fprintf(d.Stderr, "could not read the alert history, so an alert that was firing before the promotion counts as the release's: %v\n", err)
		return r
	}
	history := make([]releasehealth.AlertEvent, 0, len(events))
	for _, e := range events {
		history = append(history, releasehealth.AlertEvent{Rule: e.Rule, Fingerprint: e.Fingerprint, Labels: e.Labels, Transition: e.Transition, At: e.At})
	}
	return releasehealth.WithAlertBaseline(r, history, live, overrides)
}

// withPreExistingAlerts applies the pre-existing-alert rule (pkg/releasehealth
// pre_existing_alerts.go): it reads the issue each counted alert_firing alert
// names twice, its events by version in the baseline window before the
// promotion and in the after window from it, so neither side counts the
// other's events. An issue that cannot be read leaves its alert counted:
// nothing proves the condition is old.
//
// The baseline is read over whole hours inside [P - baseline_window, P): the
// control plane counts an issue's events by the hour, so a range that cuts
// an hour answers for all of it, and an hour holding the promotion would
// count the release's rollout as the baseline. The after window is read as
// it is, [P, its end); an hour it cuts shows as events outside it, and the
// rule then counts the alert (releasehealth.IssueWindow).
func withPreExistingAlerts(ctx context.Context, d obsDeps, b obsbackend.Backend, r releasehealth.Report, live []releasehealth.Alert, overrides map[string]string) releasehealth.Report {
	ir, ok := b.(issueVersionReader)
	ids := releasehealth.AlertIssueIDs(r, live)
	p := r.Subject.PromotedAt
	if !ok || len(ids) == 0 || p.IsZero() || r.Subject.Release == "" {
		return r
	}
	beforeFrom := p.Add(-checkBaselineWindow(r.Thresholds))
	if t := beforeFrom.Truncate(time.Hour); t.Before(beforeFrom) {
		beforeFrom = t.Add(time.Hour)
	}
	beforeTo := p.Truncate(time.Hour)
	afterTo := r.After.To
	if now := d.Now(); afterTo.IsZero() || afterTo.After(now) {
		afterTo = now
	}
	read := func(id string, from, to time.Time) (obsbackend.GetIssueResult, releasehealth.IssueWindow, error) {
		w := releasehealth.IssueWindow{From: from, To: to}
		if !from.Before(to) {
			return obsbackend.GetIssueResult{}, w, nil // an empty window: no evidence
		}
		res, err := ir.GetIssue(ctx, obsbackend.GetIssueRequest{Narrow: obsbackend.Narrow{Range: obsbackend.Range{From: from, To: to}}, ID: id})
		for _, v := range res.ByVersion {
			w.Versions = append(w.Versions, releasehealth.IssueVersionEvents{Version: v.Version, Events: v.Events, FirstSeenAt: v.FirstSeen, LastSeenAt: v.LastSeen})
		}
		return res, w, err
	}
	var issues []releasehealth.AlertIssue
	for _, id := range ids[:min(len(ids), maxAttributedIssues)] {
		res, after, err := read(id, p, afterTo)
		if err == nil && res.Issue.ID == "" {
			err = fmt.Errorf("no issue %s in the after window", id)
		}
		var before releasehealth.IssueWindow
		if err == nil {
			_, before, err = read(id, beforeFrom, beforeTo)
		}
		if err != nil {
			fmt.Fprintf(d.Stderr, "could not read issue %s, so the alert that names it counts as the release's: %v\n", id, err)
			continue
		}
		issues = append(issues, releasehealth.AlertIssue{ID: id, FirstSeenAt: res.Issue.FirstSeen, FirstVersion: res.Issue.FirstVersion, Before: before, After: after})
	}
	return releasehealth.WithPreExistingAlerts(r, issues, live, overrides)
}

// checkBaselineWindow is the baseline window a report was judged with.
func checkBaselineWindow(ths []releasehealth.Threshold) time.Duration {
	for _, th := range ths {
		if th.Name == releasehealth.ThresholdBaselineWindow {
			if v, err := time.ParseDuration(th.Value); err == nil && v > 0 {
				return v
			}
		}
	}
	return release.DefaultHealthBaselineWindow
}

// firingHealthAlerts maps the firing alerts onto the rule's vocabulary.
func firingHealthAlerts(alerts []obsbackend.Alert) []releasehealth.Alert {
	var out []releasehealth.Alert
	for _, a := range alerts {
		if a.State != obsbackend.AlertFiring {
			continue
		}
		out = append(out, releasehealth.Alert{Rule: a.Rule, Fingerprint: a.Fingerprint, FiringAt: a.FiringAt, Labels: a.Labels})
	}
	return out
}

// checkOptions parses and validates the threshold flags, so a bad flag is
// exit 1 before anything is read.
func checkOptions(o obsCheckOpts) (releasehealth.Options, error) {
	opts := releasehealth.Options{Window: o.window}
	var err error
	if o.failOn != "" {
		if opts.FailOn, err = releasehealth.ParseFailOn(o.failOn); err != nil {
			return opts, obsbackend.Wrong("%s", unwrapInvalid(err))
		}
	}
	if opts.Overrides, err = releasehealth.ParseOverrides(o.thresholds); err != nil {
		return opts, obsbackend.Wrong("%s", unwrapInvalid(err))
	}
	if _, err := releasehealth.Resolve(opts); err != nil {
		return opts, obsbackend.Wrong("%s", unwrapInvalid(err))
	}
	return opts, nil
}

func unwrapInvalid(err error) string {
	return strings.TrimPrefix(err.Error(), releasehealth.ErrInvalid.Error()+": ")
}

// localPromotedAt is P for a local env: --since, else the start of the last
// `forge env up`.
func localPromotedAt(now time.Time, env string, o obsCheckOpts) (time.Time, error) {
	if o.release != "" || o.promotion != "" {
		return time.Time{}, obsbackend.Wrong("a local env has no promotions to pick by --release or --promotion; use --since")
	}
	if o.since != "" {
		return sinceInstant(now, o.since)
	}
	t, ok, err := obsLocalSessionStart(env)
	if err != nil {
		return time.Time{}, obsbackend.Undetermined("cannot read this machine's ledger for %s's last start", env).Cause(err).
			With(obsbackend.Cmd("forge", "obs", "check", env, "--since", "20m"))
	}
	if !ok {
		return time.Time{}, obsbackend.Undetermined("no `forge env up %s` is recorded on this machine, so there is no release to judge from", env).
			With(obsbackend.Cmd("forge", "obs", "check", env, "--since", "20m"))
	}
	return t.UTC(), nil
}

// sinceInstant reads --since: a duration ago (20m) or an RFC 3339 time.
func sinceInstant(now time.Time, since string) (time.Time, error) {
	if dur, err := time.ParseDuration(since); err == nil {
		if dur <= 0 {
			return time.Time{}, obsbackend.Wrong("--since must be positive")
		}
		return now.Add(-dur).UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return time.Time{}, obsbackend.Wrong("--since %q is neither a duration (20m) nor an RFC 3339 time", since)
	}
	return t.UTC(), nil
}

func explainLocalCheck(ctx context.Context, d obsDeps, b obsbackend.Backend, env string, o obsCheckOpts, opts releasehealth.Options, doc *obsCheckDoc) (obsCheckDoc, error) {
	l, ok := b.(obsbackend.Local)
	if !ok {
		return *doc, obsbackend.Wrong("--explain compiles a local env's statements; this env is read through the control plane")
	}
	p, err := localPromotedAt(d.Now(), env, o)
	if err != nil {
		return *doc, err
	}
	l.Runner = explainRunner{}
	res, err := l.ReleaseHealth(ctx, obsbackend.HealthRequest{PromotedAt: p, Now: d.Now(), Options: opts})
	doc.Statements = res.Statements
	if err == nil {
		// The changed ops' figures are read by statements of their own.
		if ch := d.opChanges()(ctx, env, res.Report.Subject); ch.Read {
			_, stmts, _ := changedOpHealth(ctx, l, res.Report, ch.Ops, true)
			doc.Statements = append(doc.Statements, stmts...)
		}
	}
	doc.Scope = obsout.Scope{Env: env, Backend: obsbackend.BackendLocal}
	return *doc, err
}

func verdictError(r releasehealth.Report, allowInconclusive bool) error {
	switch r.Verdict {
	case releasehealth.Pass:
		return nil
	case releasehealth.Fail:
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s failed its health check: %s", subjectName(r), failSummary(r))}
	}
	if allowInconclusive {
		return nil
	}
	return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: INCONCLUSIVE — %s", subjectName(r), releasehealth.InconclusiveWhy(r))}
}

func failSummary(r releasehealth.Report) string {
	var parts []string
	for _, f := range r.Findings {
		if f.Policy == releasehealth.PolicyFail {
			parts = append(parts, f.Message)
		}
	}
	return strings.Join(parts, "; ")
}

func subjectName(r releasehealth.Report) string {
	switch {
	case r.Subject.Release != "" && r.Subject.Inferred:
		return "release " + r.Subject.Release + " (inferred marker: first seen in telemetry)"
	case r.Subject.Release != "":
		return "release " + r.Subject.Release
	case r.Subject.PromotionID != "":
		return "promotion " + r.Subject.PromotionID
	}
	return "the release started " + r.Subject.PromotedAt.UTC().Format(time.RFC3339)
}

// fillCheckDoc renders a judged report. base is the commit the changed ops
// were diffed from ("" when none were read), for their suggestions.
func fillCheckDoc(doc *obsCheckDoc, info obsbackend.Info, env string, res obsbackend.HealthResult, o obsCheckOpts, base string) {
	r := res.Report
	doc.Scope = obsout.Scope{Env: env, Backend: info.Backend, EnvID: info.EnvID, Source: info.Source, From: r.Before.From, To: r.After.To}
	doc.Verdict = string(r.Verdict)
	if r.Verdict == releasehealth.Inconclusive {
		doc.Reason = releasehealth.InconclusiveWhy(r)
		doc.ReasonCode = releasehealth.InconclusiveCode(r)
	}
	sub := r.Subject
	doc.Subject = &sub
	doc.Windows = &obsCheckWindows{
		Before:        obsCheckRange{From: r.Before.From, To: r.Before.To},
		After:         obsCheckRange{From: r.After.From, To: r.After.To},
		AfterComplete: r.AfterComplete,
	}
	doc.Services = r.Services
	doc.ChangedOps = r.ChangedOps
	doc.AI = r.AI
	doc.AIScores = r.AIScores
	doc.Inference = r.Inference
	doc.Runs = r.Runs
	if r.Findings != nil {
		doc.Findings = r.Findings
	}
	doc.NewIssues, doc.RegressedIssues = checkIssues(r.NewIssues, r.IssueWindowVersions), checkIssues(r.RegressedIssues, r.IssueWindowVersions)
	doc.FiringAlerts, doc.WorkloadFindings = r.FiringAlerts, r.Workloads
	doc.StandingCritical, doc.ExcludedAlerts, doc.IssueAlerts, doc.BaselineAlerts = r.StandingCritical, r.ExcludedAlerts, r.IssueAlerts, r.BaselineAlerts
	doc.PreExistingAlerts = r.PreExistingAlerts
	doc.Thresholds, doc.NotEvaluated = r.Thresholds, r.NotEvaluated
	doc.Statements = res.Statements
	if !o.explain {
		doc.Statements = nil
	}
	doc.VersionShare, doc.WindowNotLive, doc.RolloutIncomplete = r.VersionShare, r.WindowNotLive, r.RolloutIncomplete
	doc.LiveByTraffic = r.LiveByTraffic
	switch {
	case r.Verdict == releasehealth.Fail:
		doc.Suggested = checkSuggestions(env, r, base)
	case len(r.StandingCritical) > 0:
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "status", env), obsout.Command("forge", "obs", "workloads", env))
	case r.Verdict == releasehealth.Inconclusive:
		doc.Suggested = inconclusiveSuggestions(env, r)
	}
	// A changed op that regressed is a warn by default: name its traces and
	// blast radius whatever the verdict, when nothing else is suggested.
	if len(doc.Suggested) == 0 {
		doc.Suggested = obsout.Suggest(changedOpSuggestions(env, r, base)...)
	}
}

// inconclusiveSuggestions are the next commands for an INCONCLUSIVE report,
// by its reason.
func inconclusiveSuggestions(env string, r releasehealth.Report) []string {
	return inconclusiveSuggestionsFor(env, r, releasehealth.InconclusiveCode(r))
}

// inconclusiveSuggestionsFor is inconclusiveSuggestions for the reason code.
func inconclusiveSuggestionsFor(env string, r releasehealth.Report, code string) []string {
	switch code {
	case releasehealth.ReasonNoRuns:
		return obsout.Suggest(runsSuggestions(env, r)...)
	case releasehealth.ReasonNoRequestTelemetry:
		// What forge can see of an uninstrumented app: its logs and its
		// workloads' health.
		return obsout.Suggest(obsout.Command("forge", "obs", "workloads", env), obsout.Command("forge", "obs", "logs", env), obsout.Command("forge", "skill", "load", "observability"))
	case releasehealth.ReasonWindowNotLive:
		if cmd := liveWindowCheck(env, r); cmd != "" {
			return obsout.Suggest(cmd)
		}
	}
	return nil
}

// liveWindowCheck is the check that judges a window the release was live for,
// when the judged after window ended before it went live (window_not_live): a
// control plane anchors the after window at the promotion's promoted_at, and a
// release whose deploy gates took it live later was measured before it. The
// window, which starts at promoted_at, must run past the live time by a whole
// window, and must be at least twice the delay so the release serves at least
// [releasehealth.MinVersionShare] of it. "" when the release has no live time
// or that window is wider than a check may judge.
func liveWindowCheck(env string, r releasehealth.Report) string {
	from := r.After.From
	if from.IsZero() {
		from = r.Subject.PromotedAt
	}
	live := r.Subject.LiveAt
	if from.IsZero() || live.IsZero() || !live.After(from) {
		return ""
	}
	delay := live.Sub(from)
	w := max(delay+r.AfterEnds().Sub(from), 2*delay)
	if w <= 0 {
		return ""
	}
	minutes := int64((w + time.Minute - 1) / time.Minute)
	if time.Duration(minutes)*time.Minute > release.MaxHealthWindow {
		return ""
	}
	width := fmt.Sprintf("%dm", minutes)
	if minutes%60 == 0 {
		width = fmt.Sprintf("%dh", minutes/60)
	}
	args := []string{"forge", "obs", "check", env}
	switch {
	case r.Subject.PromotionID != "":
		args = append(args, "--promotion", r.Subject.PromotionID)
	case r.Subject.Release != "":
		args = append(args, "--release", r.Subject.Release)
	}
	return obsout.Command(append(args, "--window", width)...)
}

// checkSuggestions are the next commands after a FAIL: each new or regressed
// issue, each regressed changed op (base is the commit its diff started
// from), then the failing endpoints.
func checkSuggestions(env string, r releasehealth.Report, base string) []string {
	var cmds []string
	for _, is := range r.NewIssues {
		cmds = append(cmds, obsout.Command("forge", "obs", "issue", is.ID, env))
	}
	for _, is := range r.RegressedIssues {
		cmds = append(cmds, obsout.Command("forge", "obs", "issue", is.ID, env))
	}
	cmds = append(cmds, changedOpSuggestions(env, r, base)...)
	if r.Runs != nil {
		// An env judged by its runs has no endpoints: its runs are the evidence.
		return obsout.Suggest(append(cmds, runsSuggestions(env, r)...)...)
	}
	cmds = append(cmds, obsout.Command("forge", "obs", "endpoints", env, "--sort", "errors"))
	return obsout.Suggest(cmds...)
}

// writeCheckGate writes the gate document `forge gate record --from` reads.
// PASS is passed, FAIL is failed; INCONCLUSIVE, a wait that timed out and a
// check that could not look are all `error` — the gate vocabulary's "could not
// reach a verdict", the same distinction as exit 2.
func writeCheckGate(path, env string, doc obsCheckDoc, verr error, started, finished time.Time) error {
	status := release.GateStatusError
	summary := "could not look: " + checkErrText(verr)
	details := map[string]any{"env": env, "backend": doc.Scope.Backend}
	if doc.Scope.Source != "" {
		details["source"] = doc.Scope.Source
	}
	if doc.Verdict != "" {
		details["verdict"], details["findings"] = doc.Verdict, len(doc.Findings)
		if doc.Subject != nil {
			details["release"], details["promotion_id"] = doc.Subject.Release, doc.Subject.PromotionID
		}
		switch releasehealth.Verdict(doc.Verdict) {
		case releasehealth.Pass:
			status, summary = release.GateStatusPassed, "release health PASS"
		case releasehealth.Fail:
			status, summary = release.GateStatusFailed, "release health FAIL: "+failSummaryOf(doc)
		default:
			summary = "release health INCONCLUSIVE: " + doc.Reason
		}
		if exitCodeForError(verr) == exitTimedOut {
			status, summary = release.GateStatusError, "release health: "+checkErrText(verr)
		}
	}
	return writeGateWithRun(path, gateWindow(release.Gate{
		Name: "release-health", Status: status, Summary: summary, Details: details,
	}, started, finished))
}

func failSummaryOf(doc obsCheckDoc) string {
	var parts []string
	for _, f := range doc.Findings {
		if f.Policy == releasehealth.PolicyFail {
			parts = append(parts, f.Message)
		}
	}
	return strings.Join(parts, "; ")
}

func checkErrText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func writeCheckText(w io.Writer, doc obsCheckDoc) {
	if doc.Subject == nil {
		explainText(w, doc.Statements)
		return
	}
	writeCheckHeader(w, doc)
	writeCheckServices(w, doc.Services)
	if doc.Subject.LiveAt.After(doc.Subject.PromotedAt) {
		anchor := "its deploy gates say when it shipped"
		if doc.Windows != nil && doc.Windows.After.From.Equal(doc.Subject.LiveAt) {
			anchor += "; the after window starts there"
		}
		fmt.Fprintf(w, "live   %s (promoted %s; %s)\n",
			doc.Subject.LiveAt.Format(time.RFC3339), doc.Subject.PromotedAt.Format(time.RFC3339), anchor)
	}
	if len(doc.ChangedOps) > 0 {
		writeChangedOpsText(w, doc.ChangedOps)
	}
	if len(doc.AI) > 0 {
		writeAIText(w, doc.AI)
	}
	if len(doc.AIScores) > 0 {
		writeAIScoresText(w, doc.AIScores)
	}
	if len(doc.Inference) > 0 {
		writeInferenceText(w, doc.Inference)
	}
	if doc.Runs != nil {
		writeRunsText(w, doc.Runs)
	}
	writeCheckFindings(w, doc.Findings)
	writeCheckAlerts(w, doc)
	if len(doc.NotEvaluated) > 0 {
		fmt.Fprintf(w, "\nnot evaluated: %s\n", strings.Join(doc.NotEvaluated, ", "))
	}
	for _, th := range doc.Thresholds {
		if th.Source == releasehealth.SourceRequest {
			fmt.Fprintf(w, "threshold %s=%s (from this call)\n", th.Name, th.Value)
		}
	}
}

// writeCheckHeader is the check's verdict line and what qualifies it: an
// inferred marker, the windows, the source judged, an early pass, an
// unjudgeable window, the serving state and why it is inconclusive.
func writeCheckHeader(w io.Writer, doc obsCheckDoc) {
	fmt.Fprintf(w, "%s  %s on %s (%s backend)\n", doc.Verdict, doc.Subject.Release, doc.Scope.Env, doc.Scope.Backend)
	if doc.Subject.Inferred {
		fmt.Fprintf(w, "marker INFERRED: no deploy of %s was recorded; %s is the first time its telemetry showed service.version=%s "+
			"(a recorded deploy gives an exact marker)\n",
			doc.Subject.Release, doc.Subject.PromotedAt.Format(time.RFC3339), doc.Subject.Release)
	}
	if doc.Windows != nil {
		fmt.Fprintf(w, "before %s .. %s\nafter  %s .. %s%s\n",
			doc.Windows.Before.From.Format(time.RFC3339), doc.Windows.Before.To.Format(time.RFC3339),
			doc.Windows.After.From.Format(time.RFC3339), doc.Windows.After.To.Format(time.RFC3339),
			map[bool]string{true: "", false: "  (still open)"}[doc.Windows.AfterComplete])
	}
	if doc.Scope.Source != "" {
		fmt.Fprintln(w, sourceLine(doc))
	}
	if doc.EarlyPass != "" {
		fmt.Fprintf(w, "early pass (--early-pass): %s\n", doc.EarlyPass)
	}
	if doc.Unjudgeable {
		fmt.Fprintln(w, "not waited for: no after window can judge this release by its traffic")
	}
	if doc.Serving != nil {
		fmt.Fprintf(w, "serving %s: %s\n", strings.ToUpper(doc.Serving.State), doc.Serving.Detail)
	}
	if doc.Reason != "" {
		fmt.Fprintf(w, "inconclusive: %s\n", doc.Reason)
	}
}

// writeCheckServices is the per-service table of the before and after
// windows; nothing when no service was judged.
func writeCheckServices(w io.Writer, services []releasehealth.ServiceHealth) {
	if len(services) == 0 {
		return
	}
	rows := make([][]string, len(services))
	for i, s := range services {
		share := ""
		if s.VersionShare != nil {
			share = fmt.Sprintf("%.0f%%", *s.VersionShare*100)
		}
		name := s.Service
		if s.Signal == releasehealth.SignalIngress || s.Signal == releasehealth.SignalBrowser {
			name += " (" + s.Signal + ")" // judged without server spans of its own
		}
		if s.TimeOnly {
			name += " (time-only)" // every version's traffic: no version label
		}
		rows[i] = []string{name,
			fmt.Sprintf("%d -> %d", s.Before.Requests, s.After.Requests),
			fmt.Sprintf("%.1f%% -> %.1f%%", s.Before.ErrorRate*100, s.After.ErrorRate*100),
			fmt.Sprintf("%.0fms -> %.0fms", s.Before.P95Ms, s.After.P95Ms), share}
	}
	fmt.Fprintln(w)
	obsout.Table(w, []string{"SERVICE", "REQUESTS", "ERRORS", "P95", "ON RELEASE"}, rows, 40)
}

// writeCheckFindings lists the findings, one a line, with why a finding
// is not this release's beneath it; nothing when there are none.
func writeCheckFindings(w io.Writer, findings []releasehealth.Finding) {
	if len(findings) == 0 {
		return
	}
	fmt.Fprintln(w)
	// The code column fits the longest code shown (changed_op_latency
	// outgrew the old fixed 17).
	width := 17
	for _, f := range findings {
		width = max(width, len(f.Code))
	}
	for _, f := range findings {
		fmt.Fprintf(w, "%-4s %-*s %s\n", f.Policy, width, f.Code, f.Message)
		if f.Unattributed != "" {
			fmt.Fprintf(w, "     %-*s not this release's: %s\n", width, "", f.Unattributed)
		}
	}
}

// writeCheckAlerts is the alerts that fail no release on their own: the
// critical ones firing before the promotion, and those not counted, each
// kind its own paragraph.
func writeCheckAlerts(w io.Writer, doc obsCheckDoc) {
	if len(doc.StandingCritical) > 0 {
		fmt.Fprintln(w)
		for _, a := range doc.StandingCritical {
			fmt.Fprintf(w, "critical alert %s firing since %s (before the promotion)%s\n", a.Rule, a.FiringAt.UTC().Format(time.RFC3339), alertSubject(a.Labels))
		}
	}
	if len(doc.ExcludedAlerts) > 0 {
		fmt.Fprintln(w)
		for _, a := range doc.ExcludedAlerts {
			fmt.Fprintf(w, "alert %s firing%s: not counted (its rule says %s=%s: not about this env's workloads)\n",
				a.Rule, alertSubject(a.Labels), releasehealth.LabelReleaseHealth, releasehealth.ReleaseHealthExclude)
		}
	}
	if len(doc.IssueAlerts) > 0 {
		fmt.Fprintln(w)
		for _, a := range doc.IssueAlerts {
			fmt.Fprintf(w, "alert %s firing for issue %s: judged as the issue (%s), not counted again\n",
				a.Rule, a.Labels[releasehealth.LabelIssueID], a.IssueCode())
		}
	}
	if len(doc.BaselineAlerts) > 0 {
		fmt.Fprintln(w)
		for _, a := range doc.BaselineAlerts {
			fmt.Fprintf(w, "alert %s firing%s: not counted (it also fired %d time(s) in the baseline window before the promotion: flapping before this release)\n",
				a.Rule, alertSubject(a.Labels), a.BaselineFirings)
		}
	}
	if len(doc.PreExistingAlerts) > 0 {
		fmt.Fprintln(w)
		for _, a := range doc.PreExistingAlerts {
			fmt.Fprintf(w, "alert %s firing%s: not counted (its issue %s was first seen %s, before the promotion, and fires no faster under this release)\n",
				a.Rule, alertSubject(a.Labels), a.Issue.ID, firstNonEmptyStr(a.Issue.FirstVersion, a.Issue.FirstSeenAt.UTC().Format(time.RFC3339)))
		}
	}
}

// sourceLine says, for an env read from a declared source, what that source
// judged and what it could not: "source prometheus prom.example.com:9090:
// judged error_rate, latency, alert_firing, inference_*; not evaluated:
// new_issue, regressed_issue, ...".
func sourceLine(doc obsCheckDoc) string {
	notEvaluated := map[string]bool{}
	var not []string
	for _, e := range doc.NotEvaluated {
		if c := releasehealth.NotEvaluatedCode(e); c != "" && !notEvaluated[c] {
			notEvaluated[c] = true
			not = append(not, c)
		}
	}
	var judged []string
	for _, c := range []string{release.HealthErrorRate, release.HealthLatency, release.HealthAlertFiring, release.HealthWorkloadRestarts} {
		if !notEvaluated[c] {
			judged = append(judged, c)
		}
	}
	if len(doc.Inference) > 0 {
		judged = append(judged, "inference_*")
	}
	line := "source " + doc.Scope.Source + ": judged " + strings.Join(judged, ", ")
	if len(not) > 0 {
		line += "; not evaluated: " + strings.Join(not, ", ")
	}
	return line
}

// alertSubject names what an alert is about, from its namespace/name labels.
func alertSubject(labels map[string]string) string {
	var parts []string
	for _, k := range []string{"namespace", "name", "workload", "job", "pod", "machine"} {
		if v := labels[k]; v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "  " + strings.Join(parts, " ")
}

// explainRunner answers every statement with no rows, so a local check
// compiles all its statements and runs none.
type explainRunner struct{}

func (explainRunner) Run(context.Context, obsquery.Stmt, obsbackend.Limits) (obsbackend.Result, error) {
	return obsbackend.Result{}, nil
}
