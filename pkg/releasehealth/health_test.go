package releasehealth

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// The after window of input() is [t0, t0+15m), the before window the 15
// minutes before it, and a check probes once a minute: 15 samples each.

func okWindow(status string) CheckWindow {
	return CheckWindow{Probes: 15, Samples: 15, Passed: 15, NewestPasses: 15, NewestNon4xx: 15, PassStatus: status, LastStatus: status, P50Ms: 40}
}

// downWindow is a window whose last n probes failed.
func downWindow(n int) CheckWindow {
	w := CheckWindow{Probes: 15, Samples: 15, Passed: 15 - n, FailureRun: n, Or4xxRun: n, NewestFailures: n,
		PassStatus: "200", LastStatus: "503", FailingSince: t0.Add(time.Duration(15-n) * time.Minute)}
	if n == 15 {
		w.PassStatus, w.FailingSince = "", t0.Add(-15*time.Minute)
	}
	return w
}

// statusWindow is a window in which every probe passed and answered status, a
// 4xx: what a check that is up below 500 records.
func statusWindow(status string) CheckWindow {
	return CheckWindow{Probes: 15, Samples: 15, Passed: 15, NewestPasses: 15, Answered4xx: 15, Or4xxRun: 15, PassStatus: status, LastStatus: status}
}

func check(target string, before, after CheckWindow) HealthCheck {
	return HealthCheck{Name: target, Target: target, Path: "/", Interval: time.Minute, Before: before, After: after}
}

func upContainers() *ContainerState {
	return &ContainerState{LastSeen: t0.Add(14 * time.Minute), Readiness: ReadinessReady}
}

func target(name, kind string) HealthTarget {
	h := HealthTarget{Name: name, Kind: kind, Rollout: RolloutSucceeded, Digest: "sha256:ab12", Replicas: 3}
	if kind != TargetStatic {
		h.Containers = upContainers()
	}
	return h
}

// quietInput is a release of one service, api, with 4 requests before and 2
// after, on a platform that saw everything healthy.
func quietInput(t *testing.T) Input {
	in := input(t, true, svc("api", 4, 2, 0, 0, 50, 50))
	in.Health = &HealthEvidence{
		Targets:    []HealthTarget{target("api", TargetService)},
		Checks:     []HealthCheck{check("api", okWindow("200"), okWindow("200"))},
		AlertsRead: true, IssuesRead: true,
	}
	return in
}

func findingCodes(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return out
}

func TestHealthVerdicts(t *testing.T) {
	tests := []struct {
		name     string
		edit     func(*Input)
		verdict  Verdict
		reason   string // InconclusiveCode
		why      string // in InconclusiveWhy, or in a finding's message
		findings []string
		judgedBy string
		warning  string
	}{
		{name: "a healthy quiet release passes on health checks", edit: func(*Input) {}, verdict: Pass, judgedBy: JudgedByHealthChecks},
		{name: "a first deploy has no before and passes", verdict: Pass, judgedBy: JudgedByHealthChecks, edit: func(in *Input) {
			in.Services = nil
			in.Health.Checks[0].Before = CheckWindow{}
		}},
		{name: "a release nobody called at all passes", verdict: Pass, judgedBy: JudgedByHealthChecks, edit: func(in *Input) {
			in.Services = nil
		}},

		// Outside checks.
		{name: "3 failures in a row fail it", verdict: Fail, findings: []string{FindingHealthCheckFailed},
			why:  "api: check api failed 3 times in a row after the promotion (last: 503)",
			edit: func(in *Input) { in.Health.Checks[0].After = downWindow(3) }},
		{name: "a failure run that recovered still fails it", verdict: Fail, findings: []string{FindingHealthCheckFailed},
			edit: func(in *Input) {
				w := okWindow("200")
				w.Passed, w.FailureRun, w.Or4xxRun, w.NewestPasses, w.NewestNon4xx = 12, 3, 3, 6, 6
				in.Health.Checks[0].After = w
			}},
		{name: "200 before and 404 after fails it", verdict: Fail, findings: []string{FindingHealthCheckFailed},
			why: "failed, or answered 4xx where it answered 200 before, 15 times in a row",
			edit: func(in *Input) {
				in.Health.Checks[0].ExpectStatus = []string{"2xx", "3xx", "4xx"}
				in.Health.Checks[0].After = statusWindow("404")
			}},
		{name: "404 before and after is a reachable API", verdict: Pass, judgedBy: JudgedByHealthChecks, edit: func(in *Input) {
			in.Health.Checks[0].ExpectStatus = []string{"2xx", "3xx", "4xx"}
			in.Health.Checks[0].Before, in.Health.Checks[0].After = statusWindow("404"), statusWindow("404")
		}},
		{name: "404 on the last probe holds it", verdict: Inconclusive, reason: ReasonChecksNotPassing,
			why: "answered 4xx at the end of the after window (last: 404) where it answered 200 before",
			edit: func(in *Input) {
				w := okWindow("200")
				w.Answered4xx, w.Or4xxRun, w.NewestNon4xx, w.LastStatus = 1, 1, 0, "404"
				in.Health.Checks[0].After = w
			}},
		{name: "one isolated 404 is a warning", verdict: Pass, judgedBy: JudgedByHealthChecks, warning: "answered 4xx 1 time(s)",
			edit: func(in *Input) {
				w := okWindow("200")
				w.Answered4xx, w.Or4xxRun, w.NewestNon4xx = 1, 1, 6
				in.Health.Checks[0].After = w
			}},
		{name: "two isolated failures are a warning", verdict: Pass, judgedBy: JudgedByHealthChecks, warning: "failed 2 of 15 probes",
			edit: func(in *Input) {
				w := okWindow("200")
				w.Passed, w.FailureRun, w.Or4xxRun, w.NewestPasses, w.NewestNon4xx = 13, 1, 1, 4, 4
				in.Health.Checks[0].After = w
			}},
		{name: "failing on the last probe holds it", verdict: Inconclusive, reason: ReasonChecksNotPassing,
			why:  "did not end the after window passing (14 of 15 passed, last: 503)",
			edit: func(in *Input) { in.Health.Checks[0].After = downWindow(1) }},
		{name: "a check failing before the deploy is not the release's", verdict: Inconclusive, reason: ReasonChecksFailingBefore,
			why: "was already failing before the promotion since at least 2026-10-22T11:45:00Z; fix that first",
			edit: func(in *Input) {
				in.Health.Checks[0].Before, in.Health.Checks[0].After = downWindow(15), downWindow(15)
			}},
		{name: "a check that never passed on a first deploy holds it", verdict: Inconclusive, reason: ReasonChecksNotPassing,
			edit: func(in *Input) {
				in.Health.Checks[0].Before, in.Health.Checks[0].After = CheckWindow{}, downWindow(15)
			}},
		{name: "no check covers the target", verdict: Inconclusive, reason: ReasonChecksNotRun,
			why:  `no uptime check covers it; add one: forge.UptimeCheck {name = "api-ready", target = "api", path = "/"}`,
			edit: func(in *Input) { in.Health.Checks = nil }},
		{name: "a check with no samples is not run", verdict: Inconclusive, reason: ReasonChecksNotRun,
			why:  "check api took 0 of the 12 samples the after window needs",
			edit: func(in *Input) { in.Health.Checks[0].After = CheckWindow{} }},
		{name: "a check with too few samples is not run", verdict: Inconclusive, reason: ReasonChecksNotRun,
			edit: func(in *Input) {
				w := okWindow("200")
				w.Probes, w.Samples, w.Passed, w.NewestPasses, w.NewestNon4xx = 11, 11, 11, 11, 11
				in.Health.Checks[0].After = w
			}},
		{name: "an interval too long to sample the window says so", verdict: Inconclusive, reason: ReasonChecksNotRun,
			why: "it probes every 5m0s; 5 samples need a shorter interval",
			edit: func(in *Input) {
				in.Health.Checks[0].Interval = 5 * time.Minute
				in.Health.Checks[0].After = CheckWindow{Probes: 3, Samples: 3, Passed: 3, NewestPasses: 3, NewestNon4xx: 3, PassStatus: "200", LastStatus: "200"}
			}},
		{name: "a second check with no samples does not undo a sampled one", verdict: Pass, judgedBy: JudgedByHealthChecks,
			warning: "check new took 0 of the 12 samples",
			edit: func(in *Input) {
				c := check("api", CheckWindow{}, CheckWindow{})
				c.Name = "new"
				in.Health.Checks = append(in.Health.Checks, c)
			}},

		// Rollout.
		{name: "a rollout nobody observed", verdict: Inconclusive, reason: ReasonChecksNotRun, why: "its rollout was not observed",
			edit: func(in *Input) { in.Health.Targets[0].Rollout = "" }},
		{name: "a rollout still moving", verdict: Inconclusive, reason: ReasonRolloutIncomplete,
			edit: func(in *Input) { in.Health.Targets[0].Rollout = RolloutProgressing }},
		{name: "a degraded workload fails it", verdict: Fail, findings: []string{FindingWorkloadUnhealthy, release.HealthWorkloadRestarts},
			edit: func(in *Input) {
				in.Health.Targets[0].Rollout = RolloutDegraded
				in.Workloads = []Workload{{Workload: "api", Restarts: 1}}
			}},
		{name: "another digest at the end of the window fails it", verdict: Fail, findings: []string{FindingWorkloadUnhealthy},
			why:  "api does not serve the pinned digest at the end of the after window",
			edit: func(in *Input) { in.Health.Targets[0].Rollout = RolloutWrongDigest }},

		// Containers.
		{name: "restart data that was not read never passes", verdict: Inconclusive, reason: ReasonChecksNotRun,
			why:  "no restart data was read",
			edit: func(in *Input) { in.Health.Targets[0].Containers = nil }},
		{name: "a zero ContainerState never passes", verdict: Inconclusive, reason: ReasonChecksNotRun,
			edit: func(in *Input) { in.Health.Targets[0].Containers = &ContainerState{} }},
		{name: "restart data that stops early never passes", verdict: Inconclusive, reason: ReasonChecksNotRun,
			why:  "its restart data stops before the end of the after window",
			edit: func(in *Input) { in.Health.Targets[0].Containers.LastSeen = t0.Add(8 * time.Minute) }},
		{name: "a container not ready at the end", verdict: Inconclusive, reason: ReasonRolloutIncomplete,
			why:  "a container was not ready at the end of the after window",
			edit: func(in *Input) { in.Health.Targets[0].Containers.Readiness = ReadinessNotReady }},
		{name: "a readiness value nobody knows holds it", verdict: Inconclusive, reason: ReasonRolloutIncomplete,
			edit: func(in *Input) { in.Health.Targets[0].Containers.Readiness = "unsure" }},
		{name: "readiness nothing reported is a warning", verdict: Pass, judgedBy: JudgedByHealthChecks,
			warning: "api: its containers' readiness was not reported",
			edit:    func(in *Input) { in.Health.Targets[0].Containers.Readiness = ReadinessUnreported }},
		{name: "one restart is a warning", verdict: Pass, judgedBy: JudgedByHealthChecks, warning: "api restarted 1 time(s)",
			edit: func(in *Input) {
				in.Health.Targets[0].Containers.Restarts, in.Health.Targets[0].Containers.MaxContainerRestarts = 1, 1
			}},
		{name: "one container restarting twice fails it", verdict: Fail, findings: []string{FindingWorkloadUnhealthy},
			why: "a container of api restarted 2 times",
			edit: func(in *Input) {
				in.Health.Targets[0].Containers.Restarts, in.Health.Targets[0].Containers.MaxContainerRestarts = 2, 2
			}},
		{name: "three replicas restarting once each hold it", verdict: Inconclusive, reason: ReasonChecksNotPassing,
			why: "3 containers restarted once each", warning: "api restarted 3 time(s)",
			edit: func(in *Input) {
				in.Health.Targets[0].Containers.Restarts, in.Health.Targets[0].Containers.MaxContainerRestarts = 3, 1
			}},
		{name: "a listed total says nothing of any one container", verdict: Inconclusive, reason: ReasonChecksNotPassing,
			findings: []string{release.HealthWorkloadRestarts},
			why:      "4 restarts after the promotion, and no container is known to have restarted more than once",
			edit:     func(in *Input) { in.Workloads = []Workload{{Workload: "api", Restarts: 4}} }},
		{name: "one OOM kill fails it", verdict: Fail, findings: []string{FindingWorkloadUnhealthy}, why: "api was OOM killed",
			edit: func(in *Input) {
				c := in.Health.Targets[0].Containers
				c.Restarts, c.MaxContainerRestarts, c.OOMKilled = 1, 1, true
			}},

		{name: "an OOM kill the workload list names fails it", verdict: Fail, why: "api was OOM killed",
			findings: []string{FindingWorkloadUnhealthy, release.HealthWorkloadRestarts},
			edit: func(in *Input) {
				in.Workloads = []Workload{{Workload: "api", Restarts: 1, LastTerminatedReason: "OOMKilled"}}
			}},

		// Alerts and issues.
		{name: "alerts that were not read never pass", verdict: Inconclusive, reason: ReasonAlertStateUnread,
			edit: func(in *Input) { in.Health.AlertsRead = false }},
		{name: "alerts listed as not evaluated never pass", verdict: Inconclusive, reason: ReasonAlertStateUnread,
			edit: func(in *Input) { in.NotEvaluated = []string{release.HealthAlertFiring} }},
		{name: "issues that were not read never pass", verdict: Inconclusive, reason: ReasonChecksNotRun, why: "issues were not read",
			edit: func(in *Input) { in.Health.IssuesRead = false }},
		{name: "a small new issue is shown", verdict: Pass, judgedBy: JudgedByHealthChecks, warning: "new issue i1 below new_issue_min_events",
			edit: func(in *Input) {
				in.NewIssues = []Issue{{ID: "i1", Title: "nil map", Events: 2, FirstSeenAt: t0.Add(time.Minute)}}
			}},
		{name: "a new issue still fails it", verdict: Fail, findings: []string{release.HealthNewIssue},
			edit: func(in *Input) {
				in.NewIssues = []Issue{{ID: "i1", Title: "nil map", Events: 3, FirstSeenAt: t0.Add(time.Minute)}}
			}},
		{name: "a standing critical alert still holds it", verdict: Inconclusive, reason: ReasonStandingCritical,
			edit: func(in *Input) {
				in.Alerts = []Alert{{Rule: "Down", FiringAt: t0.Add(-time.Hour), Labels: map[string]string{"severity": "critical"}}}
			}},

		// Traffic.
		{name: "200 requests before and none after is traffic_dropped", verdict: Inconclusive, reason: ReasonTrafficDropped,
			why:  "api had 200 requests before the promotion and 0 after",
			edit: func(in *Input) { in.Services = []ServiceHealth{svc("api", 200, 0, 0, 0, 50, 0)} }},
		{name: "a service that vanished from the figures after is traffic_dropped", verdict: Inconclusive, reason: ReasonTrafficDropped,
			edit: func(in *Input) {
				in.Health.Checks = nil
				in.Health.Targets = []HealthTarget{target("api", TargetWorker)}
				in.Services = []ServiceHealth{svc("api", 60, 0, 0, 0, 50, 0)}
			}},
		{name: "traffic that fell to a tenth is quiet, not gone", verdict: Pass, judgedBy: JudgedByHealthChecks,
			edit: func(in *Input) {
				in.Health.Checks = nil
				in.Health.Targets = []HealthTarget{target("api", TargetWorker)}
				in.Services = []ServiceHealth{svc("api", 200, 20, 0, 0, 50, 50)}
			}},
		{name: "page views that vanished are traffic_dropped", verdict: Inconclusive, reason: ReasonTrafficDropped,
			why: "api had 80 page views before the promotion and 0 after",
			edit: func(in *Input) {
				in.Services = []ServiceHealth{{Service: "api", Signal: SignalBrowser, Browser: &BrowserHealth{Before: BrowserStats{PageViews: 80}}}}
			}},
		{name: "a busy neighbour does not hide dropped traffic", verdict: Inconclusive, reason: ReasonTrafficDropped,
			edit: func(in *Input) {
				in.Services = []ServiceHealth{svc("api", 200, 0, 0, 0, 50, 0), svc("admin", 500, 500, 0, 0, 50, 50)}
			}},

		// Our own checks are not traffic.
		{name: "four route checks are not 60 requests", verdict: Pass, judgedBy: JudgedByHealthChecks,
			edit: func(in *Input) {
				in.Services = []ServiceHealth{svc("api", 60, 60, 0, 0, 5, 5)}
				for _, n := range []string{"b", "c", "d"} {
					c := check("api", okWindow("200"), okWindow("200"))
					c.Name = n
					in.Health.Checks = append(in.Health.Checks, c)
				}
			}},
		{name: "probes the prober lost the samples of are not traffic either", verdict: Pass, judgedBy: JudgedByHealthChecks,
			edit: func(in *Input) {
				in.Services = []ServiceHealth{svc("api", 64, 64, 0, 0, 5, 5)}
				// 15 a window by the interval, though fewer were recorded.
				in.Health.Checks[0].Before = CheckWindow{Probes: 6, Samples: 6, Passed: 6, NewestPasses: 6, NewestNon4xx: 6, PassStatus: "200"}
			}},
		{name: "real traffic that vanished behind our checks is traffic_dropped", verdict: Inconclusive, reason: ReasonTrafficDropped,
			why:  "api had 200 requests before the promotion and 0 after (not counting 15 our own checks may have sent)",
			edit: func(in *Input) { in.Services = []ServiceHealth{svc("api", 215, 15, 0, 0, 50, 5)} }},
		{name: "a drop our probes could have masked is still traffic_dropped", verdict: Inconclusive, reason: ReasonTrafficDropped,
			why:  "api had 50 requests before the promotion and 3 after",
			edit: func(in *Input) { in.Services = []ServiceHealth{svc("api", 50, 3, 0, 0, 50, 50)} }},
		{name: "traffic that was only our checks never passes on traffic", verdict: Inconclusive, reason: ReasonChecksNotPassing,
			edit: func(in *Input) {
				in.Services = []ServiceHealth{svc("api", 60, 60, 0, 0, 5, 5)}
				for _, n := range []string{"b", "c", "d"} {
					c := check("api", okWindow("200"), okWindow("200"))
					c.Name = n
					in.Health.Checks = append(in.Health.Checks, c)
				}
				in.Health.Checks[0].After = downWindow(2)
			}},
		{name: "a service only our checks call is quiet, not dropped", verdict: Inconclusive, reason: ReasonChecksNotPassing,
			edit: func(in *Input) {
				in.Services = []ServiceHealth{svc("api", 15, 15, 0, 0, 5, 5)}
				in.Health.Checks[0].After = downWindow(2)
			}},

		// Workers and static sites.
		{name: "a static site passes on its check", verdict: Pass, judgedBy: JudgedByHealthChecks, edit: func(in *Input) {
			in.Services = nil
			in.Health.Targets = []HealthTarget{target("api", TargetStatic)}
		}},
		{name: "a static site does not pass an open window", verdict: Inconclusive, reason: ReasonWindowOpen, edit: func(in *Input) {
			in.Services = nil
			in.Health.Targets = []HealthTarget{target("api", TargetStatic)}
			in.Windows.AfterComplete = false
		}},
		{name: "a static site with no check is not run", verdict: Inconclusive, reason: ReasonChecksNotRun, edit: func(in *Input) {
			in.Health.Targets = []HealthTarget{target("api", TargetStatic)}
			in.Health.Targets[0].Private = true
			in.Health.Checks = nil
		}},
		{name: "a private workload of an unknown kind is held to restarts", verdict: Inconclusive, reason: ReasonChecksNotRun,
			edit: func(in *Input) {
				in.Health.Targets = []HealthTarget{{Name: "api", Private: true, Rollout: RolloutSucceeded}}
				in.Health.Checks = nil
			}},
		{name: "evidence that names no target passes nothing", verdict: Inconclusive, reason: ReasonChecksNotRun,
			why:  "the promotion pins no workload or static site",
			edit: func(in *Input) { in.Health.Targets = nil }},

		// The window.
		{name: "an open window passes nothing", verdict: Inconclusive, reason: ReasonWindowOpen,
			edit: func(in *Input) { in.Windows.AfterComplete = false }},
		{name: "a window cut before 5 samples keeps the traffic's reason", verdict: Inconclusive, reason: ReasonLowTraffic,
			why: "before the after window finished, so health checks could not judge this one",
			edit: func(in *Input) {
				in.Windows.After.To = t0.Add(3 * time.Minute)
				in.Health.Targets[0].Containers.LastSeen = t0.Add(2 * time.Minute)
				in.Health.Targets[0].Rollout = RolloutWrongDigest // the next release's rollout
				in.Health.Checks[0].After = CheckWindow{Probes: 3, Samples: 3, Passed: 3, NewestPasses: 3, NewestNon4xx: 3, PassStatus: "200"}
			}},
		{name: "require_baseline every still holds a thin baseline", verdict: Inconclusive, reason: ReasonThinBaseline,
			edit: func(in *Input) {
				in.Thresholds.RequireBaseline = release.BaselineEvery
				in.Services = []ServiceHealth{svc("api", 4, 80, 0, 0, 50, 50)}
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := quietInput(t)
			tc.edit(&in)
			r := Evaluate(in)
			if r.Verdict != tc.verdict {
				t.Fatalf("verdict = %s (%s), want %s; findings %+v health %+v", r.Verdict, InconclusiveWhy(r), tc.verdict, r.Findings, r.Health)
			}
			if got := findingCodes(r.Findings); !slices.Equal(got, tc.findings) && (tc.findings != nil || tc.verdict != Fail) {
				t.Errorf("findings = %v, want %v", got, tc.findings)
			}
			if r.JudgedBy != tc.judgedBy {
				t.Errorf("judged_by = %q, want %q", r.JudgedBy, tc.judgedBy)
			}
			if tc.judgedBy == JudgedByHealthChecks && !slices.Equal(r.NotCompared, []string{"error_rate", "latency"}) {
				t.Errorf("not_compared = %v", r.NotCompared)
			}
			if tc.verdict != Pass && r.NotCompared != nil {
				t.Errorf("not_compared = %v on %s", r.NotCompared, r.Verdict)
			}
			switch tc.verdict {
			case Inconclusive:
				if got := InconclusiveCode(r); got != tc.reason {
					t.Errorf("reason_code = %q, want %q (%s)", got, tc.reason, InconclusiveWhy(r))
				}
				if !strings.Contains(InconclusiveWhy(r), tc.why) {
					t.Errorf("reason = %q, want it to say %q", InconclusiveWhy(r), tc.why)
				}
			case Fail:
				if tc.why != "" && !slices.ContainsFunc(r.Findings, func(f Finding) bool { return strings.Contains(f.Message, tc.why) }) {
					t.Errorf("findings %+v, want one saying %q", r.Findings, tc.why)
				}
				for _, f := range r.Findings {
					if (f.Code == FindingHealthCheckFailed || f.Code == FindingWorkloadUnhealthy) && f.Policy != PolicyFail {
						t.Errorf("%s policy = %s", f.Code, f.Policy)
					}
				}
			}
			if tc.warning != "" && (r.Health == nil || !slices.ContainsFunc(r.Health.Warnings, func(w string) bool { return strings.Contains(w, tc.warning) })) {
				t.Errorf("health = %+v, want a warning saying %q", r.Health, tc.warning)
			}
		})
	}
}

// A worker has no outside check: it passes on rollout and restarts, with the
// caveat saying what that does not show, unless the switch says otherwise.
func TestHealthWorker(t *testing.T) {
	worker := func() Input {
		in := quietInput(t)
		in.Services = nil
		in.Health.Targets = []HealthTarget{target("jobs", TargetWorker)}
		in.Health.Checks = nil
		return in
	}
	r := Evaluate(worker())
	if r.Verdict != Pass || r.JudgedBy != JudgedByHealthChecks || r.Health.Targets[0].Caveat != CaveatNoOutsideCheck {
		t.Fatalf("worker = %s %s %+v", r.Verdict, r.JudgedBy, r.Health)
	}
	if n := r.Health.Targets[0].Restarts; n == nil || *n != 0 {
		t.Errorf("restarts = %v, want a measured 0", n)
	}
	beat := worker()
	beat.Health.Targets[0].HeartbeatSeen = true
	if r := Evaluate(beat); r.Health.Targets[0].Caveat != "" {
		t.Errorf("a worker whose heartbeat checked in carries %q", r.Health.Targets[0].Caveat)
	}

	workloadsWithoutOutsideCheckMayPass = false
	t.Cleanup(func() { workloadsWithoutOutsideCheckMayPass = true })
	r = Evaluate(worker())
	if r.Verdict != Inconclusive || InconclusiveCode(r) != ReasonChecksNotRun {
		t.Errorf("with the switch off = %s %s, want INCONCLUSIVE checks_not_run", r.Verdict, InconclusiveCode(r))
	}
}

// Compared is what --early-pass trusts: our own checks are not traffic there
// either.
func TestHealthComparedLeavesOurChecksOut(t *testing.T) {
	in := quietInput(t)
	in.Services = []ServiceHealth{svc("api", 60, 60, 0, 0, 5, 5)}
	if r := Evaluate(in); r.Compared(r.Services[0]) {
		t.Error("45 requests and 15 probes were compared")
	}
	in.Health = nil
	if r := Evaluate(in); !r.Compared(r.Services[0]) {
		t.Error("without evidence 60 requests are compared")
	}
}

// Missing probe records must not let a fractional interval's extra probe
// count as the real request that reaches min_requests.
func TestHealthPartialIntervalProbeBound(t *testing.T) {
	for name, real := range map[string]int{"below minimum": 49, "at minimum": 50} {
		t.Run(name, func(t *testing.T) {
			in := quietInput(t)
			in.Windows.Before.From = in.Windows.Before.From.Add(-30 * time.Second)
			in.Windows.After.To = in.Windows.After.To.Add(30 * time.Second)
			in.Thresholds.MinRequests = 50
			in.Services = []ServiceHealth{svc("api", int64(real+16), int64(real+16), 0, 0, 50, 50)}
			// Only fifteen of the sixteen possible probes were recorded;
			// the check ends in a failure that traffic must not bypass.
			in.Health.Checks[0].After = downWindow(1)
			r := Evaluate(in)
			if c := r.HealthChecks[0]; c.ProbesBefore != 16 || c.ProbesAfter != 16 {
				t.Fatalf("probe bounds = %d, %d; want 16 each", c.ProbesBefore, c.ProbesAfter)
			}
			if real == 49 {
				if r.Verdict != Inconclusive || InconclusiveCode(r) != ReasonChecksNotPassing || r.Compared(r.Services[0]) {
					t.Fatalf("below min_requests = %s %s, compared=%v", r.Verdict, InconclusiveCode(r), r.Compared(r.Services[0]))
				}
			} else if r.Verdict != Pass || r.JudgedBy != JudgedByRequests || !r.Compared(r.Services[0]) {
				t.Fatalf("at min_requests = %s %s, compared=%v", r.Verdict, r.JudgedBy, r.Compared(r.Services[0]))
			}
		})
	}
}

// A service with traffic to compare is judged by it, whatever the health
// evidence says: its figures, findings and verdict are the ones it has today.
func TestHealthLeavesABusyServiceAlone(t *testing.T) {
	for name, after := range map[string]float64{"pass": 0.001, "fail": 0.2} {
		t.Run(name, func(t *testing.T) {
			without := input(t, true, svc("api", 1000, 1000, 0.001, after, 100, 100))
			with := without
			with.Health = &HealthEvidence{
				Targets: []HealthTarget{{Name: "api", Kind: TargetService, Rollout: RolloutDegraded}},
				Checks:  []HealthCheck{check("api", okWindow("200"), downWindow(15))},
			}
			a, b := Evaluate(without), Evaluate(with)
			if a.Verdict != b.Verdict || !slices.Equal(findingCodes(a.Findings), findingCodes(b.Findings)) {
				t.Fatalf("with health evidence %s %v, without %s %v", b.Verdict, findingCodes(b.Findings), a.Verdict, findingCodes(a.Findings))
			}
			if a.JudgedBy != "" || a.Health != nil || a.HealthChecks != nil {
				t.Errorf("a report without evidence carries %q %v %v", a.JudgedBy, a.Health, a.HealthChecks)
			}
			if want := map[Verdict]string{Pass: JudgedByRequests}[b.Verdict]; b.JudgedBy != want || b.NotCompared != nil {
				t.Errorf("judged_by = %q %v, want %q", b.JudgedBy, b.NotCompared, want)
			}
			if b.Health == nil {
				t.Fatal("the report carries no health judgement")
			}
			if o := b.Health.Targets[0].Outcome; o != "" {
				t.Errorf("a target its traffic judged has outcome %q", o)
			}
		})
	}
}

// What one compared service proves is unchanged: a quiet target beside it
// whose evidence is missing does not hold the release, and one the release
// broke still fails it.
func TestHealthBesideAComparedService(t *testing.T) {
	in := input(t, true, svc("api", 1000, 1000, 0, 0, 100, 100))
	in.Health = &HealthEvidence{Targets: []HealthTarget{target("api", TargetService), {Name: "jobs", Kind: TargetWorker, Rollout: RolloutSucceeded}}}
	r := Evaluate(in)
	if r.Verdict != Pass || r.JudgedBy != JudgedByRequests || r.Health.Targets[1].ReasonCode != ReasonChecksNotRun {
		t.Fatalf("unmeasured worker = %s %q %+v", r.Verdict, r.JudgedBy, r.Health)
	}
	in.Health.Targets[1].Containers = upContainers()
	in.Health.Targets[1].Containers.Restarts, in.Health.Targets[1].Containers.MaxContainerRestarts = 4, 4
	r = Evaluate(in)
	if r.Verdict != Fail || !slices.Equal(findingCodes(r.Findings), []string{FindingWorkloadUnhealthy}) || r.JudgedBy != "" {
		t.Fatalf("crash-looping worker = %s %v %q", r.Verdict, findingCodes(r.Findings), r.JudgedBy)
	}
}

// One service compared and one too quiet: the release says it was judged both
// ways, and each service says which.
func TestHealthMixed(t *testing.T) {
	in := quietInput(t)
	in.Services = append(in.Services, svc("web", 500, 500, 0, 0, 50, 50))
	in.Health.Targets = append(in.Health.Targets, target("web", TargetService))
	r := Evaluate(in)
	if r.Verdict != Pass || r.JudgedBy != JudgedByMixed || r.Services[0].JudgedBy != JudgedByHealthChecks || r.Services[1].JudgedBy != JudgedByRequests {
		t.Fatalf("mixed = %s %q %+v", r.Verdict, r.JudgedBy, r.Services)
	}
	if in.Services[0].JudgedBy != "" {
		t.Error("Evaluate wrote into the caller's services")
	}
}

// Crons never prove the services beside them.
func TestHealthRunsDoNotProveServices(t *testing.T) {
	in := quietInput(t)
	in.Services = nil
	in.Health.Checks = nil
	runs := []Run{{Name: "tick-1", Workload: "tick", Result: RunSucceeded, Release: "v2", StartedAt: t0.Add(time.Minute)}}
	if r := WithRuns(Evaluate(in), []string{"tick"}, runs); r.Verdict != Inconclusive || InconclusiveCode(r) != ReasonChecksNotRun {
		t.Errorf("a cron beside an uncovered service = %s %s", r.Verdict, InconclusiveCode(r))
	}
	in.Health.Targets = nil
	if r := WithRuns(Evaluate(in), []string{"tick"}, runs); r.Verdict != Pass || r.JudgedBy != JudgedByRuns {
		t.Errorf("a cron-only env = %s %q", r.Verdict, r.JudgedBy)
	}
}

// A report crosses a wire between the control plane and `forge obs check`,
// which folds it again: the folds recompute the same verdict from the report
// alone, and one that takes the PASS away takes its basis with it.
func TestHealthSurvivesTheWireAndTheFolds(t *testing.T) {
	r := Evaluate(quietInput(t))
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var got Report
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	got.Before, got.After = r.Before, r.After
	got = WithErrorRateMinErrors(WithServiceSkips(WithThinBaselines(Rejudge(got, nil))), nil)
	if got.Verdict != Pass || got.JudgedBy != JudgedByHealthChecks || got.Services[0].JudgedBy != JudgedByHealthChecks {
		t.Fatalf("after the folds = %s %q", got.Verdict, got.JudgedBy)
	}
	for _, key := range []string{`"judged_by":"health_checks"`, `"not_compared":["error_rate","latency"]`, `"health_checks":[{"check":"api"`, `"strength":"expected"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("JSON lacks %s: %s", key, raw)
		}
	}
	held := WithAlertStateUnread(got, "timeout")
	if held.Verdict != Inconclusive || held.JudgedBy != "" || held.NotCompared != nil || held.Services[0].JudgedBy != "" {
		t.Errorf("unread alerts = %s %q %v", held.Verdict, held.JudgedBy, held.NotCompared)
	}
	if got.Unjudgeable() {
		t.Error("a report with health evidence can still be judged")
	}
}
