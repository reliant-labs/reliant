package releasehealth

// HEALTH CHECKS. A service with too little traffic to compare can be judged by
// what the platform already watches after a deploy: the rollout of each pinned
// workload, its containers' restarts, and the outside-in uptime checks
// (release.UptimeMetric*). The caller reads them into Input.Health; with none
// the rule is exactly what it was, and every field this file adds stays empty.
//
//   - It applies to a target (a workload or a static site the promotion pins)
//     only when its traffic did not judge it. A service that was compared is
//     judged as before.
//   - PASS needs, for every such target, measured over the after window: its
//     rollout succeeded; its containers' restart data is current, with at most
//     HealthMaxRestarts restarts in all, no OOM kill and none reported not
//     ready at the end (readiness nothing reports is a warning, not a hold:
//     the rollout already says every replica served); and, when it has a
//     public address, a check with enough samples whose newest
//     HealthCheckRun passed. The env's alerts and issues must have been read.
//     The report then says so: judged_by and not_compared.
//   - health_check_failed: HealthCheckRun probes in a row failed on a check
//     that was passing before the promotion, or one that answered 2xx or 3xx
//     before answered 4xx that often. workload_unhealthy: the workload is
//     degraded or on another digest when the window ends, one of its
//     containers restarted more than HealthMaxRestarts times, or one was OOM
//     killed. Several containers that restarted within that limit are
//     checks_not_passing: not proof of health, nor of a fault. Both findings fail the release
//     whatever fail_on says and, like job_run_failed, are no fail_on code.
//   - A check already failing before the promotion is not the release's:
//     INCONCLUSIVE checks_failing_before.
//   - TRAFFIC THAT DISAPPEARS IS NOT QUIET. min_requests before the promotion
//     and under TrafficDroppedShare of that rate after it is INCONCLUSIVE
//     traffic_dropped, whatever else passed: it is what a broken route or DNS
//     record looks like.
//   - OUR OWN CHECKS ARE NOT TRAFFIC. No request carries a trusted mark saying
//     the prober sent it (its User-Agent is any client's to set), so the rule
//     does not try to recognise one. What the prober recorded and what each
//     check's interval allows bound how many of a service's requests can have
//     been its checks, and each comparison takes the bound that cannot
//     approve: see [Report.realRequests] and [trafficDrops]. Requests a check
//     causes further in (a page that calls a second service) are not bounded.
//   - What one compared service proves is unchanged: it passes the release,
//     and a quiet target beside it that could not be judged does not hold it.
//     That target's own health findings still fail it.
//
// Missing or unreadable evidence is never a pass: every zero value in
// HealthEvidence reads as "not seen". Only readiness not seen does not hold a
// target, since agents may send restarts without it.

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// The health rule's numbers, in one place. Each is a proposal to be revisited
// once stored verdicts show how it behaves.
const (
	// HealthCheckMinSampleShare is the share of the probes a check's interval
	// puts in the after window that must have been taken: a few lost to a
	// prober restart are expected, a fifth is an outage of the watcher.
	HealthCheckMinSampleShare = 0.8
	// HealthCheckMinSamples is the fewest probes that can pass a target,
	// however long the check's interval: below it one lucky answer counts for
	// too much.
	HealthCheckMinSamples = 5
	// HealthCheckRun is how many probes in a row decide: that many failures
	// are an outage (the uptime incident rule: one or two are noise), and that
	// many passes end the window well.
	HealthCheckRun = 3
	// HealthMaxRestarts is the restarts after the promotion within which
	// nothing is wrong: one is often a dependency that was not up yet, two of
	// one container is a pattern. A container above it fails the release; a
	// workload above it in all, but no container, only holds it.
	HealthMaxRestarts = 1
	// TrafficDroppedShare is the share of the before window's request rate
	// below which traffic has disappeared rather than quietened: an order of
	// magnitude is not the noise of a quiet service.
	TrafficDroppedShare = 0.10
	// RestartDataMaxAge is how old a workload's newest container sample may be
	// at the end of the after window and still say it did not restart. Node
	// agents report every 60s (the control plane's collector) or every 5m
	// (forge's dev agent): this covers both, with a margin.
	RestartDataMaxAge = 6 * time.Minute
)

// workloadsWithoutOutsideCheckMayPass is the switch for a workload with no
// public address (a worker, an internal service), which nothing probes: true
// passes it on rollout and restarts alone, with [CaveatNoOutsideCheck] in the
// result; false leaves it checks_not_run.
var workloadsWithoutOutsideCheckMayPass = true

// Kinds of a [HealthTarget]. Crons and jobs are not targets: their runs judge
// them (runs.go), and they never prove a service.
const (
	// TargetService is a long-running workload that serves requests. An
	// unknown kind is held to it.
	TargetService = "service"
	// TargetWorker is a long-running workload that serves none.
	TargetWorker = "worker"
	// TargetStatic is a static site: no process, so no restarts.
	TargetStatic = "static"
)

// Rollout states of a [HealthTarget]. Any other value, "" included, is a
// rollout nobody has seen succeed.
const (
	// RolloutSucceeded means the workload was observed, freshly, serving its
	// pinned digest with every replica, and stayed so; a static site, that it
	// serves the release.
	RolloutSucceeded = "succeeded"
	// RolloutProgressing means it does not serve the pin yet.
	RolloutProgressing = "progressing"
	// RolloutDegraded means it is not serving.
	RolloutDegraded = "degraded"
	// RolloutWrongDigest means it serves a digest other than the pinned one.
	RolloutWrongDigest = "wrong_digest"
)

// Readiness of a workload's containers ([ContainerState.Readiness]). They are
// pkg/obsquery's Container* values. Any other value holds the target, as
// ReadinessNotReady does.
const (
	// ReadinessUnreported means nothing reported it.
	ReadinessUnreported = ""
	// ReadinessReady means every container that reported it was ready.
	ReadinessReady = "ready"
	// ReadinessNotReady means a container reported that it was not.
	ReadinessNotReady = "not_ready"
)

// HealthEvidence is what the platform saw of a release besides its traffic.
type HealthEvidence struct {
	// Targets are every workload and static site the promotion pins, the
	// unobserved ones too: a target left out is one nothing has to prove.
	Targets []HealthTarget
	// Checks are every uptime check the env declares, with its probes over
	// both windows, those that recorded none too: a check left out has its
	// requests counted as the service's traffic.
	Checks []HealthCheck
	// AlertsRead and IssuesRead say the env's alert state and its issues were
	// read. Unset, nothing passes on health checks.
	AlertsRead bool
	IssuesRead bool
}

// HealthTarget is one workload or static site the promotion pins.
type HealthTarget struct {
	// Name is the workload's or site's name, which is also the service name of
	// its telemetry.
	Name string
	// Kind is TargetService, TargetWorker or TargetStatic.
	Kind string
	// Private says the target has no public address, so no outside check can
	// cover it. A worker never has one.
	Private bool
	// Rollout is one of the Rollout* states.
	Rollout string // as of the end of the after window
	// Digest and Replicas describe what serves, for the report.
	Digest   string
	Replicas int
	// Containers is what the node agent saw of its containers; nil when it saw
	// nothing. A static site has none.
	Containers *ContainerState
	// HeartbeatSeen says a declared heartbeat of the workload checked in
	// inside the after window: it shows work was done.
	HeartbeatSeen bool
}

// ContainerState is one workload's containers over the after window. Its
// fields are pkg/obsquery.ContainerFigures', in the same order, so one
// converts to the other.
type ContainerState struct {
	// LastSeen is the newest restart sample of the after window.
	LastSeen time.Time
	// Restarts counts the restarts inside the after window, over every
	// container of every replica.
	Restarts int64
	// MaxContainerRestarts is the most of them any one container had; 0 when
	// that is not known.
	MaxContainerRestarts int64
	// OOMKilled says one of them was an out-of-memory kill.
	OOMKilled bool
	// Readiness is one of the Readiness* values, at the end of the window.
	Readiness string
}

// HealthCheck is one uptime check over both windows.
type HealthCheck struct {
	// Name is the check's name.
	Name string
	// Target is the HealthTarget that answers the check: its own hostname, or
	// a route or URL it serves. "" only for an address none of the env's
	// targets serves.
	Target string
	// Path is the path requested.
	Path string
	// Interval is how often the check probes; zero reads as the shortest
	// interval a check may declare, which asks for the most samples.
	Interval time.Duration
	// ExpectStatus is the check's declared statuses; empty is 2xx and 3xx.
	ExpectStatus []string
	// Before and After are its probes in the two windows.
	Before CheckWindow
	After  CheckWindow
}

// CheckWindow is one check's probes in one window. Probes made inside a
// maintenance window count in Probes alone. Its fields are
// pkg/obsquery.CheckFigures', in the same order, so one converts to the other.
type CheckWindow struct {
	// Probes is every request the prober sent, Samples the ones judged, Passed
	// the judged ones that passed.
	Probes  int
	Samples int
	Passed  int
	// FailureRun is the most failures in a row; NewestPasses and
	// NewestFailures the unbroken run that ends the window (one of them is 0).
	FailureRun     int
	NewestPasses   int
	NewestFailures int
	// FailingSince is the first failure of the run that ends the window; zero
	// when it ends on a pass.
	FailingSince time.Time
	// Answered4xx counts the 4xx answers. Or4xxRun and NewestNon4xx are
	// FailureRun and NewestPasses with a 4xx answer counted as a failure too,
	// for a check that answered 2xx or 3xx before the promotion.
	Answered4xx  int
	Or4xxRun     int
	NewestNon4xx int
	// PassStatus is the HTTP status of the newest passing probe; LastStatus
	// the newest probe's status, or its error type when nothing answered.
	PassStatus string
	LastStatus string
	// P50Ms is the median probe time in milliseconds: information, never a
	// latency judgement.
	P50Ms float64
}

// What judged a release ([Report.JudgedBy]) or one of its services
// ([ServiceHealth.JudgedBy]).
const (
	JudgedByRequests     = "requests"
	JudgedByHealthChecks = "health_checks"
	JudgedByRuns         = "runs"
	// JudgedByMixed is a release whose services were judged in different ways.
	JudgedByMixed = "mixed"
)

// How much a check's answer says ([HealthCheckReport.Strength]).
const (
	// StrengthExpected is a check that expects particular success statuses.
	StrengthExpected = "expected"
	// StrengthReachable is one that also accepts 4xx: it shows DNS, TLS,
	// routing and a live process, not a working endpoint.
	StrengthReachable = "reachable"
)

// HealthCheckReport is one check as a report lists it.
type HealthCheckReport struct {
	Check  string `json:"check"`
	Target string `json:"target,omitempty"`
	Path   string `json:"path,omitempty"`
	// Samples and Passed are the after window's judged probes.
	Samples    int    `json:"samples"`
	Passed     int    `json:"passed"`
	LastStatus string `json:"last_status,omitempty"`
	// Strength is StrengthExpected or StrengthReachable.
	Strength string `json:"strength"`
	// ProbesBefore and ProbesAfter are the most requests the check can have
	// sent in each window (the probes recorded, or what its interval allows
	// when samples are missing): what may not count as the service's traffic.
	ProbesBefore int     `json:"probes_before"`
	ProbesAfter  int     `json:"probes_after"`
	P50MsBefore  float64 `json:"p50_ms_before,omitempty"`
	P50MsAfter   float64 `json:"p50_ms_after,omitempty"`
}

// Outcomes of a [TargetHealth].
const (
	HealthPassed = "pass"
	HealthHeld   = "hold"
	HealthFailed = "fail"
)

// CaveatNoOutsideCheck is the caveat of a workload that passed with nothing
// showing it did any work.
const CaveatNoOutsideCheck = "nothing checks it from outside: it passed on its rollout and restarts, and nothing here shows it did any work"

// TargetHealth is what the health evidence said of one target.
type TargetHealth struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Outcome is HealthPassed, HealthHeld or HealthFailed; "" for a target its
	// traffic judged, whose health was not looked at.
	Outcome string `json:"outcome,omitempty"`
	// ReasonCode and Detail say why a target is held. The code is "" when the
	// next promotion cut the window short and that is what keeps the target
	// from passing: the traffic's own reason stands.
	ReasonCode string `json:"reason_code,omitempty"`
	Detail     string `json:"detail,omitempty"`
	// Caveat limits what a pass means.
	Caveat   string `json:"caveat,omitempty"`
	Digest   string `json:"digest,omitempty"`
	Replicas int    `json:"replicas,omitempty"`
	// Restarts is the restarts inside the after window; nil when not measured.
	Restarts *int64 `json:"restarts,omitempty"`
}

// TrafficDrop is a service whose traffic disappeared after the promotion.
type TrafficDrop struct {
	Service string `json:"service"`
	Before  int64  `json:"before"`
	After   int64  `json:"after"`
	// OwnChecks is the most after-window requests taken off After as ones our
	// own checks may have sent; 0 when the counts are the figures as they
	// stand.
	OwnChecks int64 `json:"own_checks,omitempty"`
	// Unit is "requests" or "page views".
	Unit string `json:"unit"`
}

// HealthJudgement is the health evidence of a judged report
// ([Report.Health]): what the verdict is recomputed from after it has crossed
// a wire.
type HealthJudgement struct {
	Targets        []TargetHealth `json:"targets"`
	TrafficDropped []TrafficDrop  `json:"traffic_dropped,omitempty"`
	// Warnings are what was seen and did not decide anything: isolated check
	// failures, and new issues below new_issue_min_events.
	Warnings   []string `json:"warnings,omitempty"`
	AlertsRead bool     `json:"alerts_read"`
	IssuesRead bool     `json:"issues_read"`
}

// The findings health evidence adds. Like job_run_failed they fail the release
// whatever fail_on says and are not fail_on codes (release.HealthFindings), so
// no recorded policy names them.
const (
	// FindingHealthCheckFailed is an uptime check the release broke.
	FindingHealthCheckFailed = "health_check_failed"
	// FindingWorkloadUnhealthy is a workload the release left unhealthy.
	FindingWorkloadUnhealthy = "workload_unhealthy"
)

// INCONCLUSIVE reasons a report with health evidence can give.
const (
	// ReasonChecksNotRun means evidence a pass needs is missing or was not
	// read: a check or its samples, restart data, the rollout, the issues.
	ReasonChecksNotRun = "checks_not_run"
	// ReasonChecksNotPassing means a check ran and did not end the window
	// passing, without being one the release can be failed for: it never
	// passed before (a first deploy), or failed fewer than HealthCheckRun
	// times in a row.
	ReasonChecksNotPassing = "checks_not_passing"
	// ReasonChecksFailingBefore means a check was already failing before the
	// promotion and still is.
	ReasonChecksFailingBefore = "checks_failing_before"
	// ReasonTrafficDropped means a service's traffic disappeared after the
	// promotion.
	ReasonTrafficDropped = "traffic_dropped"
)

// notCompared are the findings a pass on health checks did not judge.
var notCompared = []string{"error_rate", "latency"}

// ── judging ─────────────────────────────────────────────────────────────

// judgeHealth puts the health evidence of in on r: the checks, the traffic
// that disappeared, each quiet target's outcome, and through add the findings
// that fail the release.
func judgeHealth(r *Report, in Input, add func(Finding)) {
	ev := in.Health
	h := &HealthJudgement{Targets: []TargetHealth{}, AlertsRead: ev.AlertsRead, IssuesRead: ev.IssuesRead}
	r.Health = h
	for _, c := range ev.Checks {
		r.HealthChecks = append(r.HealthChecks, checkReport(c, in.Windows))
	}
	g := in.Thresholds.gauge()
	h.TrafficDropped = trafficDrops(*r, in, g)
	h.Warnings = minorIssueWarnings(in)

	for _, t := range ev.Targets {
		kind := t.Kind
		if kind != TargetWorker && kind != TargetStatic {
			kind = TargetService
		}
		out := TargetHealth{Name: t.Name, Kind: kind, Digest: t.Digest, Replicas: t.Replicas}
		listed := false // the total is higher than the containers' own count
		if t.Containers != nil && kind != TargetStatic {
			c := withWorkloads(*t.Containers, t.Name, in.Workloads)
			listed = c.Restarts > t.Containers.Restarts
			t.Containers, out.Restarts = &c, &c.Restarts
		}
		if !r.trafficJudged(g, t.Name) {
			j := targetJudge{in: in, target: t, kind: kind, listed: listed, add: add, out: &out}
			j.judge(h)
		}
		h.Targets = append(h.Targets, out)
	}
}

// cutShort reports whether the next promotion ended the after window before it
// reached the env's window.
func cutShort(w Windows, window time.Duration) bool {
	return w.AfterComplete && w.After.To.Sub(w.After.From) < window
}

// withWorkloads is c with what Input.Workloads, the restarts the report
// already lists, say of the same workload: whichever saw more. A termination
// reason an agent delivers as an event reaches only those. They are totals, so
// they say nothing of any one container: MaxContainerRestarts stands.
func withWorkloads(c ContainerState, name string, workloads []Workload) ContainerState {
	var n int64
	for _, w := range workloads {
		if w.Workload != name || w.Restarts < 1 {
			continue
		}
		n += w.Restarts
		c.OOMKilled = c.OOMKilled || w.LastTerminatedReason == "OOMKilled"
	}
	c.Restarts = max(c.Restarts, n)
	return c
}

// targetJudge judges one target whose traffic did not.
type targetJudge struct {
	in     Input
	target HealthTarget
	kind   string
	listed bool // Restarts is Input.Workloads' total, above the containers' own
	add    func(Finding)
	out    *TargetHealth
}

// The order holds are reported in, when a target has several.
var holdRank = []string{ReasonChecksFailingBefore, ReasonChecksNotPassing, ReasonRolloutIncomplete, ReasonChecksNotRun, ""}

// hold keeps the target from passing. In a window the next promotion cut
// short, missing evidence and an unfinished rollout are that release's to
// answer for, so they give no reason of their own.
func (j targetJudge) hold(code, format string, a ...any) {
	if (code == ReasonChecksNotRun || code == ReasonRolloutIncomplete) && cutShort(j.in.Windows, j.in.Thresholds.Window) {
		code = ""
	}
	switch {
	case j.out.Outcome == HealthFailed:
		return
	case j.out.Outcome == HealthHeld && slices.Index(holdRank, code) >= slices.Index(holdRank, j.out.ReasonCode):
		return
	}
	j.out.Outcome, j.out.ReasonCode, j.out.Detail = HealthHeld, code, j.target.Name+": "+fmt.Sprintf(format, a...)
}

func (j targetJudge) fail(f Finding) {
	f.Service = j.target.Name
	j.add(f)
	j.out.Outcome, j.out.ReasonCode, j.out.Detail = HealthFailed, "", ""
}

func (j targetJudge) judge(h *HealthJudgement) {
	j.out.Outcome = HealthPassed
	j.rollout()
	if j.kind != TargetStatic {
		j.containers(h)
	}
	j.checks(h)
}

func (j targetJudge) rollout() {
	name, state := j.target.Name, j.target.Rollout
	switch state {
	case RolloutSucceeded:
		return
	case RolloutDegraded, RolloutWrongDigest:
		// A workload mid-rollout can read as either; it is the state the
		// window ends in that is the release's. A window the next promotion
		// cut short ends in that release's rollout.
		if j.in.Windows.AfterComplete && !cutShort(j.in.Windows, j.in.Thresholds.Window) {
			what := "is degraded"
			if state == RolloutWrongDigest {
				what = "does not serve the pinned digest"
			}
			j.fail(Finding{Code: FindingWorkloadUnhealthy, Ref: name, Value: 1, Threshold: 1,
				Message: fmt.Sprintf("%s %s at the end of the after window", name, what)})
			return
		}
	case RolloutProgressing:
	default:
		j.hold(ReasonChecksNotRun, "its rollout was not observed")
		return
	}
	j.hold(ReasonRolloutIncomplete, "its rollout has not succeeded (%s)", state)
}

func (j targetJudge) containers(h *HealthJudgement) {
	name, c := j.target.Name, j.target.Containers
	if c == nil {
		j.hold(ReasonChecksNotRun, "no restart data was read, so a crash loop cannot be ruled out")
		return
	}
	switch {
	case c.OOMKilled:
		j.fail(Finding{Code: FindingWorkloadUnhealthy, Ref: name, Value: float64(c.Restarts), Threshold: 1,
			Message: fmt.Sprintf("%s was OOM killed after the promotion", name)})
		return
	case c.MaxContainerRestarts > HealthMaxRestarts:
		j.fail(Finding{Code: FindingWorkloadUnhealthy, Ref: name, Value: float64(c.MaxContainerRestarts), Threshold: HealthMaxRestarts + 1,
			Message: fmt.Sprintf("a container of %s restarted %d times after the promotion", name, c.MaxContainerRestarts)})
		return
	}
	after := j.in.Windows.After
	if c.Restarts > 0 {
		h.Warnings = append(h.Warnings, fmt.Sprintf("%s restarted %d time(s) after the promotion", name, c.Restarts))
	}
	if c.LastSeen.Before(after.From) || c.LastSeen.Before(after.To.Add(-RestartDataMaxAge)) {
		j.hold(ReasonChecksNotRun, "its restart data stops before the end of the after window")
	}
	switch {
	case c.Restarts <= HealthMaxRestarts:
	case c.MaxContainerRestarts == 1 && !j.listed:
		j.hold(ReasonChecksNotPassing, "%d containers restarted once each after the promotion: not proof of health, nor of a fault (a slow crash loop looks like this too)", c.Restarts)
	default:
		j.hold(ReasonChecksNotPassing, "%d restarts after the promotion, and no container is known to have restarted more than once: not proof of health, nor of a fault", c.Restarts)
	}
	switch c.Readiness {
	case ReadinessReady:
	case ReadinessUnreported:
		h.Warnings = append(h.Warnings, name+": its containers' readiness was not reported")
	default:
		j.hold(ReasonRolloutIncomplete, "a container was not ready at the end of the after window")
	}
}

func (j targetJudge) checks(h *HealthJudgement) {
	name := j.target.Name
	private := j.target.Private || j.kind == TargetWorker
	required := !private || j.kind == TargetStatic
	var mine []HealthCheck
	for _, c := range j.in.Health.Checks {
		if c.Target == name && name != "" {
			mine = append(mine, c)
		}
	}
	after := j.in.Windows.After
	if len(mine) == 0 {
		switch {
		case required:
			j.hold(ReasonChecksNotRun, "no uptime check covers it; add one: forge.UptimeCheck {name = %q, target = %q, path = \"/\"}", name+"-ready", name)
		case !workloadsWithoutOutsideCheckMayPass:
			j.hold(ReasonChecksNotRun, "it has no public address, so no uptime check can cover it")
		case cutShort(j.in.Windows, j.in.Thresholds.Window):
			// With nothing sampling it, only the whole window can pass it.
			j.hold("", "nothing samples it, so only a whole window can pass it")
		case j.out.Outcome == HealthPassed && !j.target.HeartbeatSeen:
			j.out.Caveat = CaveatNoOutsideCheck
		}
		return
	}

	sampled, short := false, []string{}
	for _, c := range mine {
		need := c.requiredSamples(after)
		enough := c.After.Samples >= need
		sampled = sampled || enough
		if !enough {
			why := fmt.Sprintf("check %s took %d of the %d samples the after window needs", c.Name, c.After.Samples, need)
			if c.Interval > 0 && c.expectedProbes(after) < HealthCheckMinSamples {
				why += fmt.Sprintf(" (it probes every %s; %d samples need a shorter interval)", c.Interval, HealthCheckMinSamples)
			}
			short = append(short, why)
		}
		j.check(c, h)
	}
	if !sampled {
		j.hold(ReasonChecksNotRun, "%s", short[0])
		return
	}
	// One sampled check covers the target; the thin ones are still said.
	for _, why := range short {
		h.Warnings = append(h.Warnings, name+": "+why)
	}
}

// check judges one check of a target on what it answered; whether it answered
// often enough to pass the target is checks' to say.
func (j targetJudge) check(c HealthCheck, h *HealthJudgement) {
	b, a := c.Before, c.After
	// Passing before: it was not in an outage when the release was promoted.
	passing := b.Passed > 0 && b.NewestFailures < HealthCheckRun
	failingBefore := b.Samples > 0 && !passing
	run, newest, how := a.FailureRun, a.NewestPasses, "failed"
	if passing && succeeds(b.PassStatus) {
		run, newest = a.Or4xxRun, a.NewestNon4xx
		if a.Or4xxRun > a.FailureRun {
			how = fmt.Sprintf("failed, or answered 4xx where it answered %s before,", b.PassStatus)
		}
	}
	bad := run >= HealthCheckRun || (a.Samples > 0 && newest < min(HealthCheckRun, a.Samples))
	switch {
	case !bad:
		if passing && succeeds(b.PassStatus) && a.Answered4xx > 0 {
			h.Warnings = append(h.Warnings, fmt.Sprintf("%s: check %s answered 4xx %d time(s), never %d in a row; it answered %s before",
				j.target.Name, c.Name, a.Answered4xx, HealthCheckRun, b.PassStatus))
		}
		if n := a.Samples - a.Passed; n > 0 {
			h.Warnings = append(h.Warnings, fmt.Sprintf("%s: check %s failed %d of %d probes, never %d in a row",
				j.target.Name, c.Name, n, a.Samples, HealthCheckRun))
		}
	case passing && run >= HealthCheckRun:
		j.fail(Finding{Code: FindingHealthCheckFailed, Ref: c.Name, Value: float64(run), Threshold: HealthCheckRun,
			Message: fmt.Sprintf("%s: check %s %s %d times in a row after the promotion (last: %s)",
				j.target.Name, c.Name, how, run, nameOr(a.LastStatus, "no answer"))})
	case failingBefore:
		since := ""
		if !b.FailingSince.IsZero() {
			since = " since " + stamp(b.FailingSince)
			if b.Passed == 0 {
				// It failed the whole before window: it may be far older.
				since = " since at least " + stamp(b.FailingSince)
			}
		}
		now := "fix that first"
		if a.NewestPasses >= HealthCheckRun {
			now = fmt.Sprintf("it failed %d times in a row after it and passes now", a.FailureRun)
		}
		j.hold(ReasonChecksFailingBefore, "check %s was already failing before the promotion%s; %s", c.Name, since, now)
	case a.NewestPasses >= min(HealthCheckRun, a.Samples) && a.FailureRun >= HealthCheckRun:
		j.hold(ReasonChecksNotPassing, "check %s failed %d times in a row in the after window, though it passes now", c.Name, a.FailureRun)
	case a.NewestPasses >= min(HealthCheckRun, a.Samples):
		j.hold(ReasonChecksNotPassing, "check %s answered 4xx at the end of the after window (last: %s) where it answered %s before",
			c.Name, nameOr(a.LastStatus, "no answer"), b.PassStatus)
	default:
		j.hold(ReasonChecksNotPassing, "check %s did not end the after window passing (%d of %d passed, last: %s)",
			c.Name, a.Passed, a.Samples, nameOr(a.LastStatus, "no answer"))
	}
}

// requiredSamples is the probes c needs in the window to pass its target.
func (c HealthCheck) requiredSamples(w Range) int {
	return max(HealthCheckMinSamples, int(math.Ceil(HealthCheckMinSampleShare*float64(c.expectedProbes(w)))))
}

// succeeds reports whether an HTTP status is 2xx or 3xx.
func succeeds(status string) bool {
	return len(status) == 3 && (status[0] == '2' || status[0] == '3')
}

// mostProbes is the most requests a check can have sent in a window: the
// probes it recorded, or as many as its interval fits when some were lost.
func (c HealthCheck) mostProbes(recorded CheckWindow, w Range) int {
	return max(recorded.Probes, recorded.Samples, c.expectedProbes(w))
}

// expectedProbes rounds up: depending on the schedule's phase, a partial
// interval can contain a probe too. This must bound even unrecorded probes.
func (c HealthCheck) expectedProbes(w Range) int {
	interval := c.Interval
	if interval <= 0 {
		interval = release.MinUptimeInterval
	}
	return max(0, int(math.Ceil(float64(w.To.Sub(w.From))/float64(interval))))
}

func checkReport(c HealthCheck, w Windows) HealthCheckReport {
	strength := StrengthExpected
	if slices.ContainsFunc(c.ExpectStatus, func(s string) bool { return strings.HasPrefix(s, "4") || strings.HasPrefix(s, "5") }) {
		strength = StrengthReachable
	}
	return HealthCheckReport{
		Check: c.Name, Target: c.Target, Path: c.Path, Strength: strength,
		Samples: c.After.Samples, Passed: c.After.Passed, LastStatus: c.After.LastStatus,
		ProbesBefore: c.mostProbes(c.Before, w.Before), ProbesAfter: c.mostProbes(c.After, w.After),
		P50MsBefore: c.Before.P50Ms, P50MsAfter: c.After.P50Ms,
	}
}

// minorIssueWarnings are the release's new issues too small to be findings,
// which a pass on health checks must not hide.
func minorIssueWarnings(in Input) []string {
	var out []string
	for _, is := range in.NewIssues {
		if in.Subject.Release != "" && is.FirstVersion != "" && is.FirstVersion != in.Subject.Release {
			continue
		}
		if (!is.FirstSeenAt.IsZero() && is.FirstSeenAt.Before(in.Subject.PromotedAt)) || afterWindowEnd(is.FirstSeenAt, in.Windows.After.To) {
			continue
		}
		if is.Events < 1 || is.Events >= int64(in.Thresholds.NewIssueMinEvents) {
			continue
		}
		out = append(out, fmt.Sprintf("new issue %s below new_issue_min_events: %s (%d events)", is.ID, firstNonEmpty(is.Title, is.Culprit), is.Events))
	}
	return out
}

// ── traffic ─────────────────────────────────────────────────────────────

// ownProbes are the requests the checks of service's public address sent in
// each window.
func (r Report) ownProbes(service string) (before, after int64) {
	if service == "" {
		return 0, 0
	}
	for _, c := range r.HealthChecks {
		if c.Target == service {
			before += int64(c.ProbesBefore)
			after += int64(c.ProbesAfter)
		}
	}
	return before, after
}

// realRequests is s with the fewest requests that can be someone else's: every
// probe our checks sent it taken off each window. It decides only whether
// traffic may PROVE a release good; the comparative findings read every
// request, so nothing that fails a release is weakened.
func (r Report) realRequests(s ServiceHealth) ServiceHealth {
	before, after := r.ownProbes(s.Service)
	s.Before.Requests = max(0, s.Before.Requests-before)
	s.After.Requests = max(0, s.After.Requests-after)
	return s
}

// trafficProves reports whether s's requests alone can prove the release good.
func (r Report) trafficProves(g gauge, s ServiceHealth) bool { return g.comparable(r.realRequests(s)) }

// trafficJudged reports whether the target of that name was judged by its
// traffic: its requests, or its page views when no service saw a request at
// all (verdictOf's rule: a busy frontend never stands in for a backend).
func (r Report) trafficJudged(g gauge, name string) bool {
	s, ok := r.service(name)
	return ok && (r.trafficProves(g, s) || (g.browserComparable(s) &&
		!slices.ContainsFunc(r.Services, func(o ServiceHealth) bool { return o.After.Requests > 0 })))
}

// trafficDrops are the services whose traffic disappeared: not compared,
// min_requests before the promotion, and a rate after it under
// TrafficDroppedShare of that. A service that was compared is left alone.
//
// Whether our probes are in the figures is not known (a service traces no
// request for a path it serves nothing at), so the figures are read both ways,
// as they stand and with the probes taken off, and either reading showing a
// drop is one: it can only hold a release. What is taken off is at most what
// the after window holds, for a service that answered nothing after the
// promotion cannot have been counting our probes.
func trafficDrops(r Report, in Input, g gauge) []TrafficDrop {
	w := in.Windows
	beforeFor, afterFor := w.Before.To.Sub(w.Before.From), w.After.To.Sub(w.After.From)
	if !w.AfterComplete || beforeFor <= 0 || afterFor <= 0 {
		return nil
	}
	// expected is what the after window would hold at the before rate. A
	// window the next promotion cut to a moment, which would have held only a
	// handful, says nothing either way.
	dropped := func(before, after int64) bool {
		expected := float64(before) * afterFor.Seconds() / beforeFor.Seconds()
		return before >= int64(g.minRequests) && expected >= TrafficDroppedShare*float64(g.minRequests) &&
			float64(after) < TrafficDroppedShare*expected
	}
	var out []TrafficDrop
	for _, s := range in.Services {
		if r.trafficProves(g, s) {
			continue
		}
		probesBefore, probesAfter := r.ownProbes(s.Service)
		own := min(probesAfter, s.After.Requests)
		before, after := s.Before.Requests-min(probesBefore, own, s.Before.Requests), s.After.Requests-own
		if !dropped(before, after) {
			before, after, own = s.Before.Requests, s.After.Requests, 0
		}
		if dropped(before, after) {
			out = append(out, TrafficDrop{Service: s.Service, Before: before, After: after, OwnChecks: own, Unit: "requests"})
		} else if b := s.Browser; b != nil && !g.browserComparable(s) && dropped(b.Before.PageViews, b.After.PageViews) {
			out = append(out, TrafficDrop{Service: s.Service, Before: b.Before.PageViews, After: b.After.PageViews, Unit: "page views"})
		}
	}
	return out
}

func (r Report) trafficDropped() bool { return r.Health != nil && len(r.Health.TrafficDropped) > 0 }

// ── proof ───────────────────────────────────────────────────────────────

// alertsSeen and issuesSeen report whether the env's alerts and issues were
// read, as the evidence says and nothing since has said otherwise.
func (r Report) alertsSeen() bool {
	return r.Health.AlertsRead && r.AlertStateUnread == "" && !r.notEvaluatedCode(release.HealthAlertFiring)
}

func (r Report) issuesSeen() bool {
	return r.Health.IssuesRead && !r.notEvaluatedCode(release.HealthNewIssue) && !r.notEvaluatedCode(release.HealthRegressedIssue)
}

func (r Report) notEvaluatedCode(code string) bool {
	return slices.ContainsFunc(r.NotEvaluated, func(e string) bool { return NotEvaluatedCode(e) == code })
}

// healthProves reports whether health evidence proves the release good: every
// target its traffic did not judge passed, and there is at least one.
func (r Report) healthProves(g gauge) bool {
	if r.Health == nil || !r.alertsSeen() || !r.issuesSeen() {
		return false
	}
	passed := false
	for _, t := range r.Health.Targets {
		if r.trafficJudged(g, t.Name) {
			continue
		}
		if t.Outcome != HealthPassed {
			return false
		}
		passed = true
	}
	return passed
}

// setVerdict gives r its verdict and, on a PASS with health evidence, says
// what it rests on. Without evidence it sets the verdict alone.
func (r *Report) setVerdict(v Verdict) {
	r.Verdict = v
	if r.Health == nil {
		if v != Pass {
			// A judge's basis for a PASS does not survive a later fold
			// that takes the PASS away. Empty already without one.
			r.JudgedBy, r.NotCompared = "", nil
		}
		return
	}
	r.JudgedBy, r.NotCompared = "", nil
	r.Services = slices.Clone(r.Services)
	for i := range r.Services {
		r.Services[i].JudgedBy = ""
	}
	if v != Pass {
		return
	}
	g := gaugeOf(r.Thresholds)
	var by []string
	note := func(how string) {
		if !slices.Contains(by, how) {
			by = append(by, how)
		}
	}
	passed := map[string]bool{}
	for _, t := range r.Health.Targets {
		if t.Outcome == HealthPassed && !r.trafficJudged(g, t.Name) && r.alertsSeen() && r.issuesSeen() {
			passed[t.Name] = true
			note(JudgedByHealthChecks)
		}
	}
	for i, s := range r.Services {
		switch {
		case passed[s.Service]:
			r.Services[i].JudgedBy = JudgedByHealthChecks
		case r.trafficJudged(g, s.Service):
			r.Services[i].JudgedBy = JudgedByRequests
			note(JudgedByRequests)
		}
	}
	switch {
	case len(by) == 0 && r.Runs.proves():
		r.JudgedBy = JudgedByRuns
	case len(by) == 1:
		r.JudgedBy = by[0]
	case len(by) > 1:
		r.JudgedBy = JudgedByMixed
	}
	if len(passed) > 0 {
		r.NotCompared = slices.Clone(notCompared)
	}
}

// ── why ─────────────────────────────────────────────────────────────────

// healthCode is the INCONCLUSIVE reason the health evidence gives, or "" when
// the report has none, or the traffic's own reason is the one to give.
func (r Report) healthCode() string {
	g := gaugeOf(r.Thresholds)
	if r.Health == nil || g.holds(r.Services) {
		return ""
	}
	if r.trafficDropped() {
		return ReasonTrafficDropped
	}
	if len(r.Health.Targets) == 0 {
		if r.Runs != nil {
			return ""
		}
		return ReasonChecksNotRun
	}
	code, quiet := "", false
	for _, t := range r.Health.Targets {
		if r.trafficJudged(g, t.Name) {
			continue
		}
		quiet = true
		if t.Outcome == HealthHeld && slices.Index(holdRank, t.ReasonCode) < slices.Index(holdRank, code) {
			code = t.ReasonCode
		}
	}
	switch {
	case !quiet:
		return ""
	case !r.alertsSeen():
		return ReasonAlertStateUnread
	case code == "" && !r.issuesSeen():
		return ReasonChecksNotRun
	}
	return code
}

// prover names what would have passed a release its AI, inference or source
// evidence holds.
func (r Report) prover() string {
	g := gaugeOf(r.Thresholds)
	if r.Health != nil && !slices.ContainsFunc(r.Services, func(s ServiceHealth) bool { return r.trafficProves(g, s) }) {
		return "the health checks"
	}
	return "the requests"
}

// cutNote says, after the traffic's own reason, that a window the next
// promotion cut short was too short for the checks as well.
func (r Report) cutNote() string {
	if r.Health == nil {
		return ""
	}
	for _, t := range r.Health.Targets {
		if t.Outcome == HealthHeld && t.ReasonCode == "" {
			return ". The next release was promoted before the after window finished, so health checks could not judge this one (" +
				t.Detail + "): that release is judged instead"
		}
	}
	return ""
}

// healthWhy is InconclusiveWhy for a healthCode.
func (r Report) healthWhy(code string) string {
	switch {
	case code == ReasonTrafficDropped:
		var parts []string
		for _, d := range r.Health.TrafficDropped {
			part := fmt.Sprintf("%s had %d %s before the promotion and %d after", d.Service, d.Before, d.Unit, d.After)
			if d.OwnChecks > 0 {
				part += fmt.Sprintf(" (not counting %d our own checks may have sent)", d.OwnChecks)
			}
			parts = append(parts, part)
		}
		return "traffic disappeared after the promotion: " + strings.Join(parts, "; ") +
			". Check DNS and routing: health checks do not pass a release whose traffic disappeared"
	case code == ReasonAlertStateUnread:
		return "health checks cannot pass the release: the env's alert state was not read, so a firing alert cannot be ruled out"
	}
	g := gaugeOf(r.Thresholds)
	var parts []string
	for _, t := range r.Health.Targets {
		if t.Outcome == HealthHeld && t.ReasonCode == code && !r.trafficJudged(g, t.Name) {
			parts = append(parts, t.Detail)
		}
	}
	const shown = 3
	if len(parts) > shown {
		parts = append(parts[:shown], fmt.Sprintf("%d more", len(parts)-shown))
	}
	switch {
	case len(parts) > 0:
	case len(r.Health.Targets) == 0:
		parts = []string{"the promotion pins no workload or static site to check"}
	default:
		parts = []string{"the env's issues were not read"}
	}
	return "there is too little traffic to compare, and health checks cannot decide: " + strings.Join(parts, "; ")
}
