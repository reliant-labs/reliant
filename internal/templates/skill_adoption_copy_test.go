package templates_test

import (
	"strings"
	"testing"
)

// The skills an agent reads first decide whether it tells a user "forge does
// not support your stack". forge adopts an existing app in any language with
// no rewrite (monitoring, recorded deploys, deploys of its own Dockerfile), so
// the entry points must route existing code into those steps, not away from
// forge. These pin the routing; each skill's depth stays in `adopt`.

func skillBody(t *testing.T, path string) string {
	t.Helper()
	body, ok := shippedSkills(t)[path]
	if !ok {
		t.Fatalf("%s is not shipped", path)
	}
	return strings.Join(strings.Fields(body), " ")
}

// The start-here skill lists code forge will not build or deploy (a mobile
// app, a BaaS backend) as a way in of its own, with the two commands that work
// on it and no Dockerfile.
func TestForgeStartHereSkill_CodeForgeWillNotBuildIsAWayIn(t *testing.T) {
	t.Parallel()
	body := skillBody(t, "forge/SKILL.md")
	for _, want := range []string{
		"## Four ways in, all first-class",
		"**Code forge will not build or deploy**",
		"`forge obs init`",
		"`forge release record`",
		"`observability/monitoring-only`",
		"`deploy/record`",
		"Never call a stack unsupported",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("forge/SKILL.md lost %q", want)
		}
	}
	if strings.Contains(body, "Three ways in") {
		t.Error("forge/SKILL.md still says \"Three ways in\"")
	}
}

// `migration/port-go` (formerly `migration`, which still loads it) is what an
// agent loads when asked to "migrate X to forge". It must send an app that
// keeps its code to `adopt` before it teaches a Go port.
func TestMigrationSkill_RoutesToAdoptBeforeThePort(t *testing.T) {
	t.Parallel()
	body := skillBody(t, "forge/migration/port-go/SKILL.md")
	router := strings.Index(body, "Most existing projects are adopted, not ported")
	port := strings.Index(body, "## Pre-flight")
	if router < 0 || port < 0 || router > port {
		t.Fatalf("migration must open with the adopt-or-port router before the port (router at %d, pre-flight at %d)", router, port)
	}
	for _, want := range []string{"`adopt`", "`adopt/deploy`", "`observability/monitoring-only`", "Porting is the deepest step, never the entry fee"} {
		if !strings.Contains(body, want) {
			t.Errorf("migration/port-go/SKILL.md lost %q", want)
		}
	}
}

// compare covers keeping a platform as well as replacing it.
func TestCompareSkill_KeepYourPlatform(t *testing.T) {
	t.Parallel()
	body := skillBody(t, "forge/compare/SKILL.md")
	for _, want := range []string{
		"## Keep your platform, add forge on top",
		"| Keep Supabase, Vercel, Firebase, Fly.io or your own cluster |",
		"@benefits claims monitoring-any-language record-deploys external-deploy-tooling",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("compare/SKILL.md lost %q", want)
		}
	}
}

// Server issues are grouped from ERROR log records (pkg/obsquery/fingerprint.go,
// server_issues.go), never from a span's exception event; the monitoring-only
// contract must not tell a team its span exceptions open issues.
func TestMonitoringOnlySkill_IssuesComeFromErrorLogs(t *testing.T) {
	t.Parallel()
	body := skillBody(t, "forge/observability/monitoring-only/SKILL.md")
	if strings.Contains(body, "Issues are grouped from those exception events") {
		t.Error("monitoring-only still says issues are grouped from span exception events")
	}
	if !strings.Contains(body, "issues are grouped from log records at ERROR or above, not from a span's exception event") {
		t.Error("monitoring-only does not say issues come from ERROR log records")
	}
}
