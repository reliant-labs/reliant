package release

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestDeployFreezeValidate(t *testing.T) {
	ok := DeployFreeze{Env: "prod", StartsAt: utc("2026-12-18T20:00:00Z"), EndsAt: utc("2026-12-21T14:00:00Z"), Reason: "incident 4411"}
	for name, tc := range map[string]struct {
		edit func(*DeployFreeze)
		want string
	}{
		"valid":          {func(*DeployFreeze) {}, ""},
		"no env":         {func(f *DeployFreeze) { f.Env = " " }, "names no environment"},
		"no end":         {func(f *DeployFreeze) { f.EndsAt = time.Time{} }, "a start and an end"},
		"ends first":     {func(f *DeployFreeze) { f.EndsAt = f.StartsAt.Add(-time.Minute) }, "before it starts"},
		"empty":          {func(f *DeployFreeze) { f.EndsAt = f.StartsAt }, "before it starts"},
		"over 31 days":   {func(f *DeployFreeze) { f.EndsAt = f.StartsAt.Add(MaxFreezeWindow + time.Hour) }, "PINNED"},
		"31 days":        {func(f *DeployFreeze) { f.EndsAt = f.StartsAt.Add(MaxFreezeWindow) }, ""},
		"no reason":      {func(f *DeployFreeze) { f.Reason = "  " }, "reason is required"},
		"long reason":    {func(f *DeployFreeze) { f.Reason = strings.Repeat("x", MaxFloorReasonBytes+1) }, "at most"},
		"lift no reason": {func(f *DeployFreeze) { f.Lift = &DeployFreezeLift{At: f.StartsAt} }, "freeze lift"},
	} {
		f := ok
		tc.edit(&f)
		err := f.Validate()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, ErrInvalid)):
			t.Errorf("%s: err = %v, want ErrInvalid containing %q", name, err, tc.want)
		}
	}
}

// The freeze clock, declared windows and ad-hoc freezes together, judged at
// instants either side of each end — including a weekly window that spans
// each of America/New_York's DST changes, whose end must follow the wall
// clock (09:00 local), not a fixed offset.
func TestFreezesInForceAndClearsAt(t *testing.T) {
	weekend := &ShapeFreeze{Mode: DeliveryEnforce, AllowRollback: true, Override: FreezeOverrideReason, Windows: []ShapeFreezeWindow{
		{Name: "weekend", Reason: "no weekend deploys", Timezone: "America/New_York", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"},
	}}
	incident := DeployFreeze{ID: "frz-1", Env: "prod", Reason: "incident", StartsAt: utc("2026-03-09T12:00:00Z"), EndsAt: utc("2026-03-09T15:00:00Z")}
	lifted := incident
	lifted.ID, lifted.Lift = "frz-2", &DeployFreezeLift{Reason: "resolved", At: utc("2026-03-09T12:30:00Z")}
	abutting := DeployFreeze{ID: "frz-3", Env: "prod", Reason: "release night", StartsAt: utc("2026-11-02T14:00:00Z"), EndsAt: utc("2026-11-02T18:00:00Z")}

	for _, tc := range []struct {
		name     string
		declared *ShapeFreeze
		adhoc    []DeployFreeze
		at       string
		want     []string // the in-force periods, by window or freeze id
		clears   string
	}{
		{"weekday", weekend, nil, "2026-03-04T17:00:00Z", nil, "2026-03-04T17:00:00Z"},
		{"friday start, EST", weekend, nil, "2026-03-06T20:00:00Z", []string{"weekend"}, "2026-03-09T13:00:00Z"},
		{"a minute before it", weekend, nil, "2026-03-06T19:59:00Z", nil, "2026-03-06T19:59:00Z"},
		// Spring forward (2026-03-08): Monday 09:00 is EDT, 13:00Z.
		{"spring: 08:59 EDT", weekend, nil, "2026-03-09T12:59:00Z", []string{"weekend"}, "2026-03-09T13:00:00Z"},
		{"spring: 09:00 EDT", weekend, nil, "2026-03-09T13:00:00Z", nil, "2026-03-09T13:00:00Z"},
		{"spring: 09:30 EDT (a fixed EST offset would still freeze)", weekend, nil, "2026-03-09T13:30:00Z", nil, "2026-03-09T13:30:00Z"},
		// Fall back (2026-11-01): Friday 15:00 is EDT (19:00Z), Monday 09:00 EST (14:00Z).
		{"fall: friday 15:00 EDT", weekend, nil, "2026-10-30T19:00:00Z", []string{"weekend"}, "2026-11-02T14:00:00Z"},
		{"fall: the repeated 01:30", weekend, nil, "2026-11-01T06:30:00Z", []string{"weekend"}, "2026-11-02T14:00:00Z"},
		{"fall: 08:30 EST (a fixed EDT offset would clear)", weekend, nil, "2026-11-02T13:30:00Z", []string{"weekend"}, "2026-11-02T14:00:00Z"},
		{"fall: 09:00 EST", weekend, nil, "2026-11-02T14:00:00Z", nil, "2026-11-02T14:00:00Z"},
		// Ad-hoc freezes beside the window, and alone.
		{"window and ad-hoc", weekend, []DeployFreeze{incident}, "2026-03-09T12:30:00Z", []string{"weekend", "frz-1"}, "2026-03-09T15:00:00Z"},
		{"ad-hoc outlasts the window", weekend, []DeployFreeze{incident}, "2026-03-09T13:30:00Z", []string{"frz-1"}, "2026-03-09T15:00:00Z"},
		{"ad-hoc alone", nil, []DeployFreeze{incident}, "2026-03-09T14:59:00Z", []string{"frz-1"}, "2026-03-09T15:00:00Z"},
		{"ad-hoc ended", nil, []DeployFreeze{incident}, "2026-03-09T15:00:00Z", nil, "2026-03-09T15:00:00Z"},
		{"ad-hoc not started", nil, []DeployFreeze{incident}, "2026-03-09T11:59:00Z", nil, "2026-03-09T11:59:00Z"},
		{"a lifted freeze refuses nothing", nil, []DeployFreeze{lifted}, "2026-03-09T12:15:00Z", nil, "2026-03-09T12:15:00Z"},
		{"a freeze that starts as the window ends keeps it frozen", weekend, []DeployFreeze{abutting}, "2026-11-02T13:00:00Z", []string{"weekend"}, "2026-11-02T18:00:00Z"},
	} {
		at := utc(tc.at)
		var got []string
		for _, p := range FreezesInForce(tc.declared, tc.adhoc, at) {
			got = append(got, p.Window+p.FreezeID)
		}
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: in force %v, want %v", tc.name, got, tc.want)
		}
		if c := FreezeClearsAt(tc.declared, tc.adhoc, at); !c.Equal(utc(tc.clears)) {
			t.Errorf("%s: clears at %s, want %s", tc.name, c.UTC().Format(time.RFC3339), tc.clears)
		}
	}
}

func TestStandingDeployFreezes(t *testing.T) {
	now := utc("2026-03-09T12:00:00Z")
	fs := []DeployFreeze{
		{ID: "past", StartsAt: now.Add(-3 * time.Hour), EndsAt: now.Add(-time.Hour)},
		{ID: "now", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)},
		{ID: "later", StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour)},
		{ID: "lifted", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), Lift: &DeployFreezeLift{Reason: "done"}},
	}
	var got []string
	for _, f := range StandingDeployFreezes(fs, now) {
		got = append(got, f.ID)
	}
	if strings.Join(got, ",") != "now,later" {
		t.Errorf("standing = %v, want now, later", got)
	}
}

func TestJudgeSoak(t *testing.T) {
	now := utc("2026-03-09T12:00:00Z")
	soak := ShapeHealthGate{Mode: DeliveryEnforce, After: []string{"staging"}, MinSoak: "1h"}
	ran := ShapeHealthGate{Mode: DeliveryEnforce, After: []string{"qa"}, Require: HealthGateRequireRan}
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	for _, tc := range []struct {
		name     string
		gate     ShapeHealthGate
		stints   []Stint
		want     string
		eligible time.Time
	}{
		{"never ran", soak, nil, SoakNotRan, time.Time{}},
		{"running, short of the soak", soak, []Stint{{Start: ago(20 * time.Minute)}}, SoakPending, ago(20 * time.Minute).Add(time.Hour)},
		{"running, soaked", soak, []Stint{{Start: ago(61 * time.Minute)}}, SoakMet, time.Time{}},
		{"exactly the soak", soak, []Stint{{Start: ago(time.Hour)}}, SoakMet, time.Time{}},
		{"replaced before it soaked", soak, []Stint{{Start: ago(3 * time.Hour), End: ago(150 * time.Minute)}}, SoakCutShort, time.Time{}},
		{"an earlier stint soaked", soak, []Stint{{Start: ago(5 * time.Hour), End: ago(3 * time.Hour)}, {Start: ago(10 * time.Minute)}}, SoakMet, time.Time{}},
		{"judged FAIL there", soak, []Stint{{Start: ago(5 * time.Hour), Failed: true}}, SoakFailed, time.Time{}},
		{"FAIL in any stint", soak, []Stint{{Start: ago(5 * time.Hour), End: ago(3 * time.Hour)}, {Start: ago(2 * time.Hour), Failed: true}}, SoakFailed, time.Time{}},
		{"ran: applied a moment ago", ran, []Stint{{Start: ago(time.Second)}}, SoakMet, time.Time{}},
		{"ran: replaced since", ran, []Stint{{Start: ago(time.Hour), End: ago(time.Minute)}}, SoakMet, time.Time{}},
		{"ran: never", ran, nil, SoakNotRan, time.Time{}},
	} {
		v := tc.gate.JudgeSoak(tc.gate.After[0], tc.stints, now)
		if v.Outcome != tc.want || !v.EligibleAt.Equal(tc.eligible) || v.Env != tc.gate.After[0] {
			t.Errorf("%s: %+v, want %s eligible %v", tc.name, v, tc.want, tc.eligible)
		}
	}
}
