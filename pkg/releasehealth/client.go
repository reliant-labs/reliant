package releasehealth

// Release health of a mobile app's build (forge.ClientApp, `forge obs check
// --client`).
//
// A server release is judged by a window before and after its promotion. An
// app build has no promotion: a store rollout reaches its users over days,
// and the old build keeps running beside it. So a build is judged by its own
// adoption cohort — every session that ran it in the range — against the
// app's policy (ClientPolicy) and against the build before it:
//
//   - crash_free_sessions: the share of its sessions with no crash is below
//     CrashFreeSessionsMin;
//   - crash_free_users: the share of its users with no crash is below
//     CrashFreeUsersMin (when set and the telemetry names users);
//   - crash_free_exits: the share of process exits (MetricKit on iOS,
//     ApplicationExitInfo on Android) that were no crash is below
//     CrashFreeSessionsMin (judged beside the sessions, each with its own
//     min_sessions);
//   - crash_free_drop: its crash-free sessions, or its crash-free exits, are
//     more than MaxDrop below the previous build's, each source compared
//     when both builds have MinSessions of it.
//
// Too few sessions is INCONCLUSIVE with ReasonLowAdoption, which unlike a
// server's low_traffic is NOT final: adoption grows, and a later check reads
// more of it. No session telemetry and no process exits at all is
// ReasonNoClientTelemetry.

import (
	"fmt"
	"math"
)

// The client check's finding codes. They are not release.HealthFindings: a
// release's recorded fail_on never names them, and every one fails the build.
const (
	ClientCrashFreeSessions = "crash_free_sessions"
	ClientCrashFreeUsers    = "crash_free_users"
	ClientCrashFreeExits    = "crash_free_exits"
	ClientCrashFreeDrop     = "crash_free_drop"
	// ClientNewCrashIssue is a crash issue no earlier build had: a crash
	// site this build introduced (JudgeClientNewCrashes).
	ClientNewCrashIssue = "new_crash_issue"
)

// ClientFindings is every client finding code, in a stable order.
var ClientFindings = []string{ClientCrashFreeSessions, ClientCrashFreeUsers, ClientCrashFreeExits, ClientCrashFreeDrop, ClientNewCrashIssue}

// Why a client check is INCONCLUSIVE.
const (
	// ReasonLowAdoption: the build has fewer than MinSessions sessions (or
	// process exits) in the range. Check again later: adoption grows.
	ReasonLowAdoption = "low_adoption"
	// ReasonNoClientTelemetry: the app sent no session telemetry and no
	// process exits for the build: nothing to judge it by.
	ReasonNoClientTelemetry = "no_client_telemetry"
	// ReasonBuildNotSeen: the build asked for has no telemetry in the range.
	ReasonBuildNotSeen = "build_not_seen"
)

// ClientPolicy is a forge.ClientApp's release_health.
type ClientPolicy struct {
	// CrashFreeSessionsMin is the lowest crash-free session rate a build may
	// have (also the bar for crash-free exits). Default 0.99.
	CrashFreeSessionsMin float64 `json:"crash_free_sessions_min"`
	// CrashFreeUsersMin is the lowest crash-free user rate; 0 judges none.
	CrashFreeUsersMin float64 `json:"crash_free_users_min"`
	// MinSessions is how many sessions (or exits) a build needs to be
	// judged, and the previous build to be compared with. Default 100.
	MinSessions int `json:"min_sessions"`
	// MaxDrop is how far, as a fraction, a build's crash-free rate may fall
	// below the previous build's. Default 0.01 (one point); 0 compares none.
	MaxDrop float64 `json:"max_drop"`
	// NewCrashIssueMinEvents is how many events a crash issue the build
	// introduced needs to fail it. 0 (the default) reports every new crash
	// issue as a warning and fails none.
	NewCrashIssueMinEvents int `json:"new_crash_issue_min_events,omitempty"`
}

// DefaultClientPolicy is a forge.ClientApp's release_health when it declares
// none: the KCL schema's defaults.
func DefaultClientPolicy() ClientPolicy {
	return ClientPolicy{CrashFreeSessionsMin: 0.99, MinSessions: 100, MaxDrop: 0.01}
}

// Validate refuses a policy no build could be judged by, a non-finite
// threshold included: NaN compares false with every rate, so it would judge
// nothing.
func (p ClientPolicy) Validate() error {
	for _, t := range []struct {
		name string
		v    float64
	}{{"crash_free_sessions_min", p.CrashFreeSessionsMin}, {"crash_free_users_min", p.CrashFreeUsersMin}, {"max_drop", p.MaxDrop}} {
		if math.IsNaN(t.v) || math.IsInf(t.v, 0) || t.v < 0 || t.v > 1 {
			return fmt.Errorf("%s %v must be a fraction from 0 to 1", t.name, t.v)
		}
	}
	if p.MinSessions < 1 {
		return fmt.Errorf("min_sessions %d must be at least 1", p.MinSessions)
	}
	if p.NewCrashIssueMinEvents < 0 {
		return fmt.Errorf("new_crash_issue_min_events %d must not be negative", p.NewCrashIssueMinEvents)
	}
	return nil
}

// ClientFigures are one build's counts (pkg/obsquery's ClientBuild).
type ClientFigures struct {
	Build, Version            string
	Sessions, CrashedSessions uint64
	Users, CrashedUsers       uint64
	Exits, CrashExits         float64
}

// rates are the build's crash-free rates by source: from sessions, and from
// its process exits, each with the count it is over (0 when it has none).
func (f ClientFigures) rates() (sessions, sessionsOver, exits, exitsOver float64) {
	if f.Sessions > 0 {
		sessionsOver = float64(f.Sessions)
		sessions = 1 - min(float64(f.CrashedSessions), sessionsOver)/sessionsOver
	}
	if f.Exits > 0 {
		exitsOver = f.Exits
		exits = 1 - min(f.CrashExits, f.Exits)/f.Exits
	}
	return sessions, sessionsOver, exits, exitsOver
}

// ClientReport is a judged build.
type ClientReport struct {
	Verdict Verdict `json:"verdict"`
	// ReasonCode and Reason say why the verdict is INCONCLUSIVE.
	ReasonCode string    `json:"reason_code,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Findings   []Finding `json:"findings"`
}

// JudgeClient judges build against p, and against previous (the build before
// it; nil when there is none). Sessions and MetricKit's exits are judged each
// on its own when it has min_sessions: a crash MetricKit reports (a day later,
// with no session) never marks a session crashed, so an iOS app reporting its
// crashes only through MetricKit shows crash-free sessions it does not have,
// and its exits are what catch it.
func JudgeClient(p ClientPolicy, build ClientFigures, previous *ClientFigures) ClientReport {
	r := ClientReport{Findings: []Finding{}}
	sessions, sessionsOver, exits, exitsOver := build.rates()
	need := float64(p.MinSessions)
	switch {
	case sessionsOver == 0 && exitsOver == 0:
		r.Verdict, r.ReasonCode = Inconclusive, ReasonNoClientTelemetry
		r.Reason = fmt.Sprintf("build %s sent no session telemetry (session.id) and no process exits (MetricKit, ApplicationExitInfo): nothing to judge it by", build.Build)
		return r
	case sessionsOver < need && exitsOver < need:
		r.Verdict, r.ReasonCode = Inconclusive, ReasonLowAdoption
		r.Reason = fmt.Sprintf("build %s has %.0f sessions and %.0f process exits, below min_sessions %d: check again as adoption grows", build.Build, sessionsOver, exitsOver, p.MinSessions)
		return r
	}
	fail := func(code string, value, threshold float64, msg string) {
		r.Findings = append(r.Findings, Finding{Code: code, Ref: build.Build, Value: value, Threshold: threshold, Policy: PolicyFail, Message: msg})
	}
	if sessionsOver >= need && sessions < p.CrashFreeSessionsMin {
		fail(ClientCrashFreeSessions, sessions, p.CrashFreeSessionsMin, fmt.Sprintf("build %s: %s of %d sessions were crash-free, below %s",
			build.Build, clientPct(sessions), build.Sessions, clientPct(p.CrashFreeSessionsMin)))
	}
	if exitsOver >= need && exits < p.CrashFreeSessionsMin {
		fail(ClientCrashFreeExits, exits, p.CrashFreeSessionsMin, fmt.Sprintf("build %s: %s of %.0f process exits were no crash, below %s",
			build.Build, clientPct(exits), build.Exits, clientPct(p.CrashFreeSessionsMin)))
	}
	if p.CrashFreeUsersMin > 0 && build.Users >= uint64(p.MinSessions) {
		users := 1 - math.Min(float64(build.CrashedUsers), float64(build.Users))/float64(build.Users)
		if users < p.CrashFreeUsersMin {
			fail(ClientCrashFreeUsers, users, p.CrashFreeUsersMin, fmt.Sprintf("build %s: %s of %d users were crash-free, below %s",
				build.Build, clientPct(users), build.Users, clientPct(p.CrashFreeUsersMin)))
		}
	}
	if previous != nil && p.MaxDrop > 0 {
		prevSessions, prevSessionsOver, prevExits, prevExitsOver := previous.rates()
		drop := func(source string, prev, now float64) {
			if prev-now > p.MaxDrop {
				fail(ClientCrashFreeDrop, prev-now, p.MaxDrop, fmt.Sprintf("build %s: crash-free %s fell from %s (build %s) to %s, more than %s",
					build.Build, source, clientPct(prev), previous.Build, clientPct(now), clientPct(p.MaxDrop)))
			}
		}
		// Each source is compared with the previous build's own, whenever
		// both builds have min_sessions of it: a crash only MetricKit sees
		// leaves the sessions unchanged.
		if sessionsOver >= need && prevSessionsOver >= need {
			drop("sessions", prevSessions, sessions)
		}
		if exitsOver >= need && prevExitsOver >= need {
			drop("exits", prevExits, exits)
		}
	}
	r.Verdict = Pass
	if len(r.Findings) > 0 {
		r.Verdict = Fail
	}
	return r
}

func clientPct(f float64) string { return fmt.Sprintf("%.2f%%", f*100) }

// ClientNewCrash is a crash issue a build introduced: its records are of the
// judged build and of no build first seen before it.
type ClientNewCrash struct {
	// ID is the issue's id where the backend has one to give (a local
	// issue's); Fingerprint its grouping key.
	ID, Fingerprint string
	Title           string
	// Events are its crash records in the judged build.
	Events int64
}

// JudgeClientNewCrashes adds a new_crash_issue finding to r for each crash
// issue the build introduced: a warning, or, with NewCrashIssueMinEvents set
// and reached, a failure. A failure fails the build whatever its adoption: a
// crash it introduced is evidence, not a rate that needs a cohort.
func JudgeClientNewCrashes(p ClientPolicy, build string, crashes []ClientNewCrash, r *ClientReport) {
	for _, c := range crashes {
		ref := c.ID
		if ref == "" {
			ref = c.Fingerprint
		}
		f := Finding{Code: ClientNewCrashIssue, Ref: ref, Value: float64(c.Events), Threshold: float64(p.NewCrashIssueMinEvents), Policy: PolicyWarn,
			Message: fmt.Sprintf("build %s: new crash issue %s (%d events): %s", build, ref, c.Events, c.Title)}
		if p.NewCrashIssueMinEvents > 0 && c.Events >= int64(p.NewCrashIssueMinEvents) {
			f.Policy = PolicyFail
			f.Message += fmt.Sprintf(", at least new_crash_issue_min_events %d", p.NewCrashIssueMinEvents)
			r.Verdict, r.ReasonCode, r.Reason = Fail, "", ""
		}
		r.Findings = append(r.Findings, f)
	}
}
