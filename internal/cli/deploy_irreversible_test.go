package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// storeBuildRelease is a release carrying an app build (a file artifact, as a
// declared output records it) for ios-app and an image for api.
func storeBuildRelease(version, build string, day int) release.Release {
	r := ociRelease(version, map[string]string{"api": sha(version[1:])})
	r.Artifacts["ios-app/build/Acme.ipa"] = release.Artifact{
		Kind: release.KindFile, Mode: release.ModeShared, Version: build,
		Integrity: "sha256:" + strings.Repeat(build[len(build)-1:], 64),
	}
	r.CreatedAt = time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC)
	return r
}

// storeBuildEntities is the env's render: ios-app bound to an OnExternal upload
// (irreversible when reason is set), api to a cluster.
func storeBuildEntities(reason string) *KCLEntities {
	return &KCLEntities{Project: "acme", Workloads: []WorkloadEntity{
		{Name: "api", Image: "api", Runtime: RuntimeEntity{Type: RuntimeCluster, Cluster: &ClusterRuntime{}}},
		{Name: "ios-app", Runtime: RuntimeEntity{Type: RuntimeExternal, External: &deploytarget.ExternalRuntime{
			Deploy: []string{"xcrun", "altool", "--upload-package", "$FORGE_ARTIFACT_FILE"}, Irreversible: reason,
		}}},
	}}
}

// releaseMap is a releaseGetter over fixed releases.
type releaseMap map[string]release.Release

func (m releaseMap) Get(_ context.Context, version string) (*release.Release, error) {
	if r, ok := m[version]; ok {
		return &r, nil
	}
	return nil, nil
}

func TestRefuseIrreversibleRollbackFailedBinding(t *testing.T) {
	rels := releaseMap{}
	for i, v := range []string{"v1", "v2", "v3"} {
		rels[v] = storeBuildRelease(v, "4"+v[1:], i+1)
	}
	for _, tc := range []struct {
		bound, live string
		direction   promoteDirection
		refused     bool
	}{
		{"v3", "v1", promoteDirectionBehind, false},
		{"v1", "v3", promoteDirectionAhead, true},
	} {
		t.Run(tc.bound+"/"+tc.live, func(t *testing.T) {
			plan := promotePlan{Env: "prod", Direction: tc.direction,
				Current: promotePlanBinding{Bound: true, Release: tc.bound, NotApplied: true, LiveRelease: tc.live},
				Target:  promotePlanTarget{Release: "v2"}}
			err := refuseIrreversibleRollback(context.Background(), plan, storeBuildEntities("cannot take builds back"), rels, nil)
			if (err != nil) != tc.refused {
				t.Fatalf("bound %s, live %s, target v2: %v; want refusal %v", tc.bound, tc.live, err, tc.refused)
			}
			plan.Scope = []string{"api"}
			if err := refuseIrreversibleRollback(context.Background(), plan, storeBuildEntities("cannot take builds back"), rels, nil); err != nil {
				t.Fatalf("out of scope: %v", err)
			}
		})
	}
}

func TestRefuseIrreversibleRollback(t *testing.T) {
	ctx := context.Background()
	rels := releaseMap{
		"v0": storeBuildRelease("v0", "42", 1), // the same build as v2
		"v1": storeBuildRelease("v1", "41", 1),
		"v2": storeBuildRelease("v2", "42", 2),
	}
	plan := func(dir promoteDirection, from, to string, scope ...string) promotePlan {
		return promotePlan{Env: "prod", Direction: dir, Scope: scope,
			Current: promotePlanBinding{Bound: from != "", Release: from}, Target: promotePlanTarget{Release: to}}
	}
	const why = "App Store Connect refuses a build number it has seen"

	err := refuseIrreversibleRollback(ctx, plan(promoteDirectionBehind, "v2", "v1"), storeBuildEntities(why), rels, nil)
	if code := exitCodeForError(err); code != exitWrong {
		t.Fatalf("a rollback of an irreversible build = %v (exit %d), want exit %d", err, code, exitWrong)
	}
	for _, want := range []string{"prod cannot roll back to v1", "ios-app", "version 42", "version 41", why, "--target api", "Nothing was built or written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not say %q", err, want)
		}
	}
	// An automated caller (a pipeline, the platform's rollback after a
	// regressed check) branches on the reason and runs the next action,
	// never parsing the sentence.
	facts := errorFactsOf(err)
	if facts.ErrorReason != ReasonIrreversibleRollback || len(facts.NextActions) != 1 || facts.NextActions[0] != "forge env deploy prod v1 --target api" {
		t.Errorf("--json facts = %+v, want reason %s and the scoped rollback as next action", facts, ReasonIrreversibleRollback)
	}

	// The bound release's apply failed: what RUNS is the live one, and
	// going back to it takes nothing back.
	failed := plan(promoteDirectionBehind, "v2", "v1")
	failed.Current.NotApplied, failed.Current.LiveRelease = true, "v1"
	cases := []struct {
		name     string
		plan     promotePlan
		entities *KCLEntities
	}{
		{"forward", plan(promoteDirectionAhead, "v1", "v2"), storeBuildEntities(why)},
		{"not irreversible: the hook redeploys the older build", plan(promoteDirectionBehind, "v2", "v1"), storeBuildEntities("")},
		{"scoped to the rest of the env", plan(promoteDirectionBehind, "v2", "v1", "api"), storeBuildEntities(why)},
		{"the build did not change between the two releases", plan(promoteDirectionBehind, "v2", "v0"), storeBuildEntities(why)},
		{"current release not in the ledger", plan(promoteDirectionBehind, "v9", "v1"), storeBuildEntities(why)},
		{"the live release is the target's build", failed, storeBuildEntities(why)},
		{"no render", plan(promoteDirectionBehind, "v2", "v1"), nil},
	}
	for _, c := range cases {
		if err := refuseIrreversibleRollback(ctx, c.plan, c.entities, rels, nil); err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
	}
}

// End to end on the machine ledger: a backwards deploy of an env whose app
// build cannot be taken back is refused before anything is written; the rest
// of the env rolls back with --target; and an image-less workload's release
// is bounded by the env's rollback floor like any other.
func TestRunPromote_RollbackOfAnIrreversibleWorkload(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for i, v := range []string{"v1", "v2", "v3"} {
		if err := testCutRelease(t, dir, storeBuildRelease(v, "4"+v[1:], i+1)); err != nil {
			t.Fatal(err)
		}
	}
	run := func(v, irreversible string, targets []string, floor string) (string, error) {
		ledger := declaredLedger(t, dir, "prod")
		ledger.Rendered = storeBuildEntities(irreversible)
		var err error
		out := captureStdout(t, func() {
			err = runPromote(context.Background(), v, "prod", promoteOptions{
				ProjectDir: dir, Git: allCommitsPresent(), Ledger: ledger, Targets: targets, RaiseFloorReason: floor,
			})
		})
		return out, err
	}
	current := func() string {
		cur, _, _ := testBindings(t, dir).Current(context.Background(), "prod")
		return cur.Release
	}
	const why = "App Store Connect refuses a build number it has seen"
	for _, v := range []string{"v1", "v2"} {
		if _, err := run(v, why, nil, ""); err != nil {
			t.Fatal(err)
		}
	}

	_, err := run("v1", why, nil, "")
	if code := exitCodeForError(err); code != exitWrong || !strings.Contains(err.Error(), why) {
		t.Fatalf("rollback with an irreversible build = %v (exit %d), want exit %d naming why", err, code, exitWrong)
	}
	if got := current(); got != "v2" {
		t.Fatalf("a refused rollback moved prod to %s", got)
	}
	// The next action it names rolls back everything else.
	if _, err := run("v1", why, []string{"api"}, ""); err != nil {
		t.Fatalf("the scoped rollback the refusal names must run: %v", err)
	}
	if cur, _, _ := testBindings(t, dir).Current(context.Background(), "prod"); cur.Release != "v1" || strings.Join(cur.Targets, ",") != "api" {
		t.Fatalf("scoped rollback recorded %s for %v, want v1 for api", cur.Release, cur.Targets)
	}
	if _, err := run("v2", why, nil, ""); err != nil {
		t.Fatal(err)
	}

	// The same rollback of an env whose upload CAN go back runs: the hook
	// is handed v1's build, and the plan says BEHIND.
	out, err := run("v1", "", nil, "")
	if err != nil {
		t.Fatalf("a rollback of a re-deployable build must run: %v", err)
	}
	if !strings.Contains(out, "direction BEHIND") || current() != "v1" {
		t.Fatalf("want prod on v1, labelled BEHIND; prod on %s, plan:\n%s", current(), out)
	}

	// A floor bounds an image-less workload's rollback like any other: v3
	// with a roll-forward-only floor, then v2 is refused below it.
	if _, err := run("v3", "", nil, "v3 migrated the receipts table"); err != nil {
		t.Fatal(err)
	}
	_, err = run("v2", "", nil, "")
	wantBelowFloor(t, err)
	if r := errorFactsOf(err).ErrorReason; r != reasonBelowRollbackFloor {
		t.Errorf("--json error_reason of a floor refusal = %q, want %s", r, reasonBelowRollbackFloor)
	}
	if got := current(); got != "v3" {
		t.Fatalf("a deploy below the floor moved prod to %s", got)
	}
}

// After a scoped deploy the env's binding and what each workload runs
// differ, and an irreversible workload is judged by what IT runs. Both
// deploys below handed the app an earlier build while the env-level check
// saw no rollback: a whole deploy of the release a scoped rollback left the
// env bound to (NO MOVE for the env), and a deploy AHEAD of that binding but
// behind the app.
func TestRunPromote_IrreversibleIsJudgedPerWorkloadAfterAScopedDeploy(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for i, v := range []string{"v1", "v2", "v3"} {
		if err := testCutRelease(t, dir, storeBuildRelease(v, "4"+v[1:], i+1)); err != nil {
			t.Fatal(err)
		}
	}
	const why = "App Store Connect refuses a build number it has seen"
	run := func(v string, targets ...string) error {
		ledger := declaredLedger(t, dir, "prod")
		ledger.Rendered = storeBuildEntities(why)
		var err error
		captureStdout(t, func() {
			err = runPromote(context.Background(), v, "prod", promoteOptions{
				ProjectDir: dir, Git: allCommitsPresent(), Ledger: ledger, Targets: targets,
			})
		})
		return err
	}
	current := func() string {
		cur, _, _ := testBindings(t, dir).Current(context.Background(), "prod")
		return cur.Release
	}
	refused := func(err error, what string) {
		t.Helper()
		if code := exitCodeForError(err); code != exitWrong || !strings.Contains(err.Error(), "ios-app runs") || !strings.Contains(err.Error(), "from v3") {
			t.Fatalf("%s = %v (exit %d), want refused: ios-app runs v3's build", what, err, code)
		}
	}
	for _, v := range []string{"v1", "v2", "v3"} {
		if err := run(v); err != nil {
			t.Fatal(err)
		}
	}
	// Roll api alone back to v2: the env is bound to v2, the app runs v3.
	if err := run("v2", "api"); err != nil {
		t.Fatalf("scoped rollback of api: %v", err)
	}
	refused(run("v2"), "a whole deploy of v2 (NO MOVE for the env, BEHIND for the app)")
	if got := current(); got != "v2" {
		t.Fatalf("a refused deploy moved prod to %s", got)
	}

	// Roll api further back, to v1; then v2 is AHEAD of the env's binding
	// and still behind the app.
	if err := run("v1", "api"); err != nil {
		t.Fatalf("scoped rollback of api: %v", err)
	}
	refused(run("v2"), "a whole deploy of v2 (AHEAD of the env, BEHIND for the app)")

	// What the app runs is admitted: v3 moves api forward and the app nowhere.
	if err := run("v3"); err != nil {
		t.Fatalf("a deploy of the release the app already runs: %v", err)
	}
	if got := current(); got != "v3" {
		t.Fatalf("prod on %s, want v3", got)
	}
}

// workloadRunsFromLedger reads each workload's release from the history:
// the newest promotion that moved it.
func TestWorkloadRunsFromLedger(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for i, v := range []string{"v1", "v2"} {
		if err := testCutRelease(t, dir, storeBuildRelease(v, "4"+v[1:], i+1)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	bindings := testBindings(t, dir)
	runs := workloadRunsFromLedger(ctx, bindings, dir, "prod")
	if v, known := runs("ios-app"); v != "" || !known {
		t.Fatalf("never promoted: runs = %q, %v; want none, known", v, known)
	}
	ledger := declaredLedger(t, dir, "prod")
	ledger.Rendered = storeBuildEntities("")
	for _, step := range []struct {
		v       string
		targets []string
	}{{"v1", nil}, {"v2", []string{"api"}}} {
		captureStdout(t, func() {
			if err := runPromote(ctx, step.v, "prod", promoteOptions{ProjectDir: dir, Git: allCommitsPresent(), Ledger: ledger, Targets: step.targets}); err != nil {
				t.Fatal(err)
			}
		})
	}
	runs = workloadRunsFromLedger(ctx, bindings, dir, "prod")
	for workload, want := range map[string]string{"api": "v2", "ios-app": "v1"} {
		if v, known := runs(workload); v != want || !known {
			t.Errorf("%s runs %q (known %v), want %q", workload, v, known, want)
		}
	}
	if runs := workloadRunsFromLedger(ctx, struct{ bindingStore }{bindings}, dir, "prod"); runs != nil {
		t.Error("a ledger that cannot list history must leave the judgement to the env's binding")
	}
}
