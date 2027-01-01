package obsquery

import (
	"strings"
	"testing"
	"time"
)

func stacksScope() Scope {
	end := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	return Scope{Database: LocalDatabase, Local: true, Start: end.Add(-time.Hour), End: end}
}

// Without a rekey every issue statement groups by the server fingerprint,
// byte for byte; with one, a re-keyed record's key replaces it, the server
// fingerprint staying the fallback of every other record.
func TestIssueStatementsGroupByTheRekey(t *testing.T) {
	plain, err := ServerIssues{Scope: stacksScope(), Limit: 5}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain.SQL, "SELECT "+ServerFingerprintSQL+" AS fingerprint") || strings.Contains(plain.SQL, "transform(") {
		t.Fatalf("no rekey changed the grouping:\n%s", plain.SQL)
	}
	rekey := ClientRekey{ClientStackKey("shop", "412", "abc"): "0123456789abcdef"}
	for name, compile := range map[string]func() (Stmt, error){
		"list":     ServerIssues{Scope: stacksScope(), Limit: 5, Rekey: rekey}.Compile,
		"one":      ServerIssues{Scope: stacksScope(), Limit: 1, Fingerprint: "0123456789abcdef", Rekey: rekey}.Compile,
		"events":   ServerIssueEvents{Scope: stacksScope(), Limit: 1, Fingerprint: "0123456789abcdef", Rekey: rekey}.Compile,
		"versions": ServerIssueVersions{Scope: stacksScope(), Fingerprint: "0123456789abcdef", Rekey: rekey}.Compile,
		"co":       ServerIssueCoOccurring{Scope: stacksScope(), Fingerprint: "0123456789abcdef", Rekey: rekey}.Compile,
		"incident": ServerIssueIncidents{Scope: stacksScope(), Rekey: rekey}.Compile,
	} {
		st, err := compile()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(st.SQL, "transform("+ClientStackKeySQL) || !strings.Contains(st.SQL, ", "+ServerFingerprintSQL+")") {
			t.Errorf("%s does not group by the rekey:\n%s", name, st.SQL)
		}
		found := false
		for _, v := range st.Params {
			if strings.Contains(v, "0123456789abcdef") && strings.HasPrefix(v, "[") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s binds no rekey values: %v", name, st.Params)
		}
	}
}

// The stacks statement reads only the named apps' records that name no group
// of their own and carry a stack.
func TestClientIssueStacksCompile(t *testing.T) {
	st, err := ClientIssueStacks{Scope: stacksScope(), Services: []string{"shop"}, Limit: MaxClientStacks}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GROUP BY service, build, hash", "LogAttributes['error.group'] = ''", "LogAttributes['exception.stacktrace'] != ''", "LIMIT 201", "if(LogAttributes['app.exit.build'] != '', LogAttributes['app.exit.build'], " + ClientBuildSQL + ") AS build"} {
		if !strings.Contains(st.SQL, want) {
			t.Errorf("statement lacks %q:\n%s", want, st.SQL)
		}
	}
	if !strings.Contains(ClientStackKeySQL, "if(LogAttributes['app.exit.build'] != '', LogAttributes['app.exit.build'], "+ClientBuildSQL+")") {
		t.Errorf("rekey does not use the exited build with resource fallback: %s", ClientStackKeySQL)
	}
	if _, err := (ClientIssueStacks{Scope: stacksScope(), Limit: 1}).Compile(); err == nil {
		t.Error("no app was accepted")
	}
}

func TestLocalIssueIDsOfBothGroupings(t *testing.T) {
	for _, id := range []string{"sfp1-0123456789abcdef", "csfp1-0123456789abcdef"} {
		fp, err := ParseLocalIssueID(id)
		if err != nil || fp != "0123456789abcdef" || !IsLocalIssueID(id) {
			t.Errorf("ParseLocalIssueID(%s) = %q, %v", id, fp, err)
		}
	}
	if _, err := ParseLocalIssueID("cfp1-0123456789abcdef"); err == nil {
		t.Error("an unknown prefix was accepted")
	}
}

// A crash issue is new in a build when no older build had it, older as every
// client read orders builds (CompareClientBuilds); a build the history does
// not know counts as older.
func TestNewCrashIssues(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	builds := []ClientBuild{
		{Build: "410", Version: "1.4.0", FirstSeen: t0},
		{Build: "411", Version: "1.4.0", FirstSeen: t0.Add(24 * time.Hour)},
		{Build: "412", Version: "1.4.1", FirstSeen: t0.Add(48 * time.Hour)},
		{Build: "413", Version: "1.4.2", FirstSeen: t0.Add(72 * time.Hour)},
		// A hotfix of an older line, first seen after 412: its numbers
		// make it older, whatever its first sighting.
		{Build: "409", Version: "1.3.9", FirstSeen: t0.Add(96 * time.Hour)},
	}
	rows := []ClientCrashIssueBuild{
		{Fingerprint: "old", Build: "411", Events: 9}, {Fingerprint: "old", Build: "412", Events: 2},
		{Fingerprint: "new", Build: "412", Events: 5}, {Fingerprint: "new", Build: "413", Events: 50},
		{Fingerprint: "newer", Build: "412", Events: 7},
		{Fingerprint: "unknown", Build: "412", Events: 1}, {Fingerprint: "unknown", Build: "399", Events: 1},
		{Fingerprint: "hotfix", Build: "412", Events: 3}, {Fingerprint: "hotfix", Build: "409", Events: 4},
	}
	got := NewCrashIssues(rows, builds, "412")
	if len(got) != 2 || got[0].Fingerprint != "newer" || got[1].Fingerprint != "new" || got[1].Events != 5 {
		t.Fatalf("NewCrashIssues = %+v, want newer (7) and new (5)", got)
	}
	if got := NewCrashIssues(rows, builds, "999"); got != nil {
		t.Errorf("an unknown build introduced %+v", got)
	}
}
