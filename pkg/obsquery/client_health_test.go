package obsquery

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// The client statements are sql panels: only scope parameters, so the local
// ClickStack and the control plane's QueryPanel bind them the same way.
func TestClientStatementsUseOnlyScopeParameters(t *testing.T) {
	for name, sql := range map[string]string{"builds": ClientBuildsSQL(), "exits": ClientExitsSQL()} {
		for _, want := range []string{"{from:DateTime64(9)}", "{to:DateTime64(9)}", "{env_ids:Array(String)}", "{envs:Array(String)}", "{services:Array(String)}"} {
			if !strings.Contains(sql, want) {
				t.Errorf("%s lacks %s", name, want)
			}
		}
		rest := sql
		for _, p := range []string{"{from:DateTime64(9)}", "{to:DateTime64(9)}", "{env_ids:Array(String)}", "{envs:Array(String)}", "{services:Array(String)}"} {
			rest = strings.ReplaceAll(rest, p, "")
		}
		if strings.Contains(rest, "{") {
			t.Errorf("%s binds a parameter the control plane does not: %s", name, sql)
		}
	}
	if !strings.Contains(ClientBuildsSQL(), ClientCrashSQL) || !strings.Contains(ClientCrashSQL, sqlCrash) {
		t.Errorf("a client crash is #3542's crash predicate or more")
	}
}

func TestCrashFreeRates(t *testing.T) {
	b := ClientBuild{Sessions: 1000, CrashedSessions: 4, Exits: 10, CrashExits: 12}
	if r, ok := b.CrashFreeSessions(); !ok || r != 0.996 {
		t.Errorf("sessions = %v %v", r, ok)
	}
	if _, ok := b.CrashFreeUsers(); ok {
		t.Error("no users is unknown, not 100%")
	}
	if r, ok := b.CrashFreeExits(); !ok || r != 0 {
		t.Errorf("more crash exits than exits clamps to 0, got %v %v", r, ok)
	}
}

func TestMergeClientExits(t *testing.T) {
	day := time.Date(2026, 10, 22, 9, 0, 0, 0, time.UTC)
	got := MergeClientExits(
		[]ClientBuild{{Build: "412", Version: "1.4.0", Sessions: 5, FirstSeen: day}, {Build: "411", Version: "1.3.9", Sessions: 3, FirstSeen: day.AddDate(0, 0, -5)}},
		[]ClientExits{{Build: "411", Exits: 7, CrashExits: 1, Payloads: 2, FirstSeen: day.AddDate(0, 0, -6)}, {Build: "409", Version: "1.3.0", Exits: 4, FirstSeen: day.AddDate(0, 0, -20)}},
	)
	if len(got) != 3 || got[1].Exits != 7 || got[1].Sessions != 3 || got[2].Build != "409" || got[2].Version != "1.3.0" || got[0].Exits != 0 {
		t.Errorf("merged = %+v", got)
	}
	if !got[1].FirstSeen.Equal(day.AddDate(0, 0, -6)) || !got[2].FirstSeen.Equal(day.AddDate(0, 0, -20)) {
		t.Errorf("a build is first seen at the earlier sighting of either source: %v %v", got[1].FirstSeen, got[2].FirstSeen)
	}
}

// EAS Update ids: otaA's first group is letters, otaB's all digits.
const (
	otaA = "a3f1c2d4-5b6e-4f70-8a9b-0c1d2e3f4a5b"
	otaB = "12345678-9abc-4def-8012-3456789abcde"
)

// Builds are newest first: by version then build as numbers when both builds'
// identifiers are dotted numbers, else by when each was first seen. Never by
// the order the rows came in, and never by the text alone.
func TestMergeClientExitsOrdersByChronology(t *testing.T) {
	day := time.Date(2026, 10, 22, 9, 0, 0, 0, time.UTC)
	order := func(bs []ClientBuild) []string {
		var out []string
		for _, b := range bs {
			out = append(out, b.Build)
		}
		return out
	}
	for name, tc := range map[string]struct {
		builds []ClientBuild
		exits  []ClientExits
		want   []string
	}{
		// An old build still in use, its rows first: the build first seen
		// later is the newer, however the rows were ordered.
		"old and new builds both active": {
			builds: []ClientBuild{{Build: "411", Version: "1.3.9", FirstSeen: day.AddDate(0, 0, -10)}, {Build: "412", Version: "1.4.0", FirstSeen: day.AddDate(0, 0, -3)}},
			want:   []string{"412", "411"},
		},
		// MetricKit-only builds of one day: 10 is after 9.
		"MetricKit-only builds 9 and 10": {
			exits: []ClientExits{{Build: "9", Version: "2.0", Exits: 5, FirstSeen: day}, {Build: "10", Version: "2.0", Exits: 5, FirstSeen: day.Add(-time.Hour)}},
			want:  []string{"10", "9"},
		},
		// By version, then build, whenever each was first seen.
		"version before build": {
			builds: []ClientBuild{{Build: "7", Version: "1.4.9", FirstSeen: day}, {Build: "3", Version: "1.4.10", FirstSeen: day.Add(-time.Hour)}, {Build: "8", Version: "1.4.9", FirstSeen: day.Add(time.Hour)}},
			want:   []string{"3", "8", "7"},
		},
		// Both shipped before retention began: 412's first retained record
		// is a day earlier than the less active 411's. The numbers decide.
		"original sightings expired": {
			builds: []ClientBuild{{Build: "412", Version: "1.4.0", FirstSeen: day.AddDate(0, 0, -29)}, {Build: "411", Version: "1.3.9", FirstSeen: day.AddDate(0, 0, -28)}},
			want:   []string{"412", "411"},
		},
		// Identifiers that are not dotted numbers: first seen decides.
		"unnumbered builds": {
			builds: []ClientBuild{{Build: "dev-z9", Version: "dev", FirstSeen: day.AddDate(0, 0, -5)}, {Build: "dev-a1", Version: "dev", FirstSeen: day}},
			want:   []string{"dev-a1", "dev-z9"},
		},
		// Equal numbers (one build reported under two spellings): first seen.
		"equal numbers": {
			builds: []ClientBuild{{Build: "v412", Version: "1.4.0", FirstSeen: day.AddDate(0, 0, -5)}, {Build: "412", Version: "1.4.0", FirstSeen: day}},
			want:   []string{"412", "v412"},
		},
		// A numbered build is newer than an unnumbered one.
		"numbered and unnumbered": {
			builds: []ClientBuild{{Build: "413", Version: "1.4.1", FirstSeen: day.AddDate(0, 0, -5)}, {Build: "dev-a1", Version: "dev", FirstSeen: day}},
			want:   []string{"413", "dev-a1"},
		},
		// React Native over-the-air updates of binary 412
		// (observability/instrument/react-native): 412.<update id>. An
		// update is newer than its binary, however each was first seen;
		// two updates of one binary are ordered by first sighting (an
		// update id carries no order, even one whose first group is all
		// digits); the next binary, 413, is newer than both.
		"OTA updates of a binary": {
			builds: []ClientBuild{
				{Build: "412", Version: "1.4.0+412", FirstSeen: day.AddDate(0, 0, -3)},
				{Build: "412." + otaB, Version: "1.4.0+412." + otaB, FirstSeen: day.AddDate(0, 0, -2)},
				{Build: "412." + otaA, Version: "1.4.0+412." + otaA, FirstSeen: day.AddDate(0, 0, -1)},
			},
			want: []string{"412." + otaA, "412." + otaB, "412"},
		},
		"an update first retained before its binary": {
			builds: []ClientBuild{
				{Build: "412." + otaA, Version: "1.4.0+412." + otaA, FirstSeen: day.AddDate(0, 0, -29)},
				{Build: "412", Version: "1.4.0+412", FirstSeen: day.AddDate(0, 0, -28)},
			},
			want: []string{"412." + otaA, "412"},
		},
		"the next binary after an update": {
			builds: []ClientBuild{
				{Build: "412", Version: "1.4.0+412", FirstSeen: day.AddDate(0, 0, -3)},
				{Build: "413", Version: "1.4.1+413", FirstSeen: day.AddDate(0, 0, -2)},
				{Build: "412." + otaA, Version: "1.4.0+412." + otaA, FirstSeen: day.AddDate(0, 0, -1)},
			},
			want: []string{"413", "412." + otaA, "412"},
		},
		// Session telemetry reports service.version 1.4.0+412; MetricKit
		// reports the marketing version alone, 1.4.0. The marketing
		// versions are equal, so the builds decide: 413 is newer, however
		// early it was first seen.
		"a MetricKit-only build of the same marketing version": {
			builds: []ClientBuild{{Build: "412", Version: "1.4.0+412", FirstSeen: day.AddDate(0, 0, -1)}},
			exits:  []ClientExits{{Build: "413", Version: "1.4.0", Exits: 5, FirstSeen: day.AddDate(0, 0, -5)}},
			want:   []string{"413", "412"},
		},
		// No app.build: the build is the service.version, its number the
		// part after '+'.
		"a build named by its service.version": {
			builds: []ClientBuild{{Build: "1.4.0+414", Version: "1.4.0+414", FirstSeen: day.AddDate(0, 0, -6)}},
			exits:  []ClientExits{{Build: "413", Version: "1.4.0", Exits: 5, FirstSeen: day}},
			want:   []string{"1.4.0+414", "413"},
		},
		// A session build and a MetricKit-only one: the numbers decide.
		"sessions and MetricKit": {
			builds: []ClientBuild{{Build: "9", Version: "2.0", FirstSeen: day.AddDate(0, 0, -4)}},
			exits:  []ClientExits{{Build: "10", Version: "2.0", Exits: 5, FirstSeen: day}},
			want:   []string{"10", "9"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := order(MergeClientExits(tc.builds, tc.exits)); !slices.Equal(got, tc.want) {
				t.Errorf("order = %v, want %v", got, tc.want)
			}
		})
	}
}
