package releasehealth

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestJudgeClient(t *testing.T) {
	p := DefaultClientPolicy()
	healthyPrev := &ClientFigures{Build: "411", Sessions: 5000, CrashedSessions: 10} // 99.8%
	for name, tc := range map[string]struct {
		p        ClientPolicy
		build    ClientFigures
		prev     *ClientFigures
		verdict  Verdict
		reason   string
		findings []string
	}{
		"healthy": {p, ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 4}, healthyPrev, Pass, "", nil},
		"below the bar": {p, ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 20}, nil, Fail, "",
			[]string{ClientCrashFreeSessions}},
		// 99.0% passes the 0.99 bar but is 0.8 points... below 99.8%: within one point.
		"a small drop passes": {p, ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 10}, healthyPrev, Pass, "", nil},
		"a drop past max_drop": {ClientPolicy{CrashFreeSessionsMin: 0.95, MinSessions: 100, MaxDrop: 0.01}, ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 30}, healthyPrev, Fail, "",
			[]string{ClientCrashFreeDrop}},
		"a thin previous build is no baseline": {ClientPolicy{CrashFreeSessionsMin: 0.95, MinSessions: 100, MaxDrop: 0.01}, ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 30},
			&ClientFigures{Build: "411", Sessions: 50}, Pass, "", nil},
		"low adoption": {p, ClientFigures{Build: "412", Sessions: 40, CrashedSessions: 40}, healthyPrev, Inconclusive, ReasonLowAdoption, nil},
		"no telemetry": {p, ClientFigures{Build: "412"}, nil, Inconclusive, ReasonNoClientTelemetry, nil},
		"users judged when asked": {ClientPolicy{CrashFreeSessionsMin: 0.9, CrashFreeUsersMin: 0.99, MinSessions: 100}, ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 30, Users: 500, CrashedUsers: 30}, nil, Fail, "",
			[]string{ClientCrashFreeUsers}},
		"too few users are not judged": {ClientPolicy{CrashFreeSessionsMin: 0.9, CrashFreeUsersMin: 0.99, MinSessions: 100}, ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 30, Users: 20, CrashedUsers: 10}, nil, Pass, "", nil},
		"MetricKit exits without sessions": {p, ClientFigures{Build: "410", Exits: 2000, CrashExits: 60}, nil, Fail, "",
			[]string{ClientCrashFreeExits}},
		"MetricKit catches the crashes sessions miss": {p, ClientFigures{Build: "412", Sessions: 1000, Exits: 2000, CrashExits: 60}, nil, Fail, "",
			[]string{ClientCrashFreeExits}},
		"exits below min_sessions are not judged": {p, ClientFigures{Build: "412", Sessions: 1000, Exits: 50, CrashExits: 40}, nil, Pass, "", nil},
		"sessions are not compared with exits":    {p, ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 9}, &ClientFigures{Build: "411", Exits: 5000}, Pass, "", nil},
		// Sessions unchanged at 100%; MetricKit's exits fell 0.5 points, past
		// max_drop, while above the bar: each source is compared on its own.
		"an exits drop fails beside unchanged sessions": {ClientPolicy{CrashFreeSessionsMin: 0.99, MinSessions: 100, MaxDrop: 0.001},
			ClientFigures{Build: "412", Sessions: 1000, Exits: 2000, CrashExits: 10}, &ClientFigures{Build: "411", Sessions: 5000, Exits: 5000}, Fail, "",
			[]string{ClientCrashFreeDrop}},
		"both sources dropping are both reported": {ClientPolicy{CrashFreeSessionsMin: 0.9, MinSessions: 100, MaxDrop: 0.001},
			ClientFigures{Build: "412", Sessions: 1000, CrashedSessions: 10, Exits: 2000, CrashExits: 10}, &ClientFigures{Build: "411", Sessions: 5000, Exits: 5000}, Fail, "",
			[]string{ClientCrashFreeDrop, ClientCrashFreeDrop}},
		"a thin previous MetricKit is no baseline for exits": {ClientPolicy{CrashFreeSessionsMin: 0.99, MinSessions: 100, MaxDrop: 0.001},
			ClientFigures{Build: "412", Sessions: 1000, Exits: 2000, CrashExits: 10}, &ClientFigures{Build: "411", Sessions: 5000, Exits: 50}, Pass, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := JudgeClient(tc.p, tc.build, tc.prev)
			if r.Verdict != tc.verdict || r.ReasonCode != tc.reason || !slices.Equal(codes(r.Findings), tc.findings) {
				t.Errorf("= %s %q %v, want %s %q %v (%+v)", r.Verdict, r.ReasonCode, codes(r.Findings), tc.verdict, tc.reason, tc.findings, r)
			}
			for _, f := range r.Findings {
				if f.Policy != PolicyFail || f.Message == "" || f.Ref != tc.build.Build || !slices.Contains(ClientFindings, f.Code) {
					t.Errorf("finding = %+v", f)
				}
			}
		})
	}
}

func TestClientPolicyValidate(t *testing.T) {
	if err := DefaultClientPolicy().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []ClientPolicy{{CrashFreeSessionsMin: 1.5, MinSessions: 1}, {CrashFreeSessionsMin: 0.9, MinSessions: 0}, {CrashFreeSessionsMin: 0.9, MinSessions: 1, MaxDrop: -0.1}} {
		if p.Validate() == nil {
			t.Errorf("%+v validated", p)
		}
	}
	// A non-finite threshold is no threshold: NaN compares false with every
	// rate, so it would judge nothing.
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		for name, set := range map[string]func(*ClientPolicy){
			"crash_free_sessions_min": func(p *ClientPolicy) { p.CrashFreeSessionsMin = v },
			"crash_free_users_min":    func(p *ClientPolicy) { p.CrashFreeUsersMin = v },
			"max_drop":                func(p *ClientPolicy) { p.MaxDrop = v },
		} {
			p := DefaultClientPolicy()
			set(&p)
			if err := p.Validate(); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s=%v: %v", name, v, err)
			}
		}
	}
}
