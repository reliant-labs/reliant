package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/phasehook"
)

// redirectStdio points os.Stdout and os.Stderr at files in dir for the test
// (files, so the deploy record tees them as it does a CI runner's output) and
// returns their paths.
func redirectStdio(t *testing.T, dir string) (stdoutPath, stderrPath string) {
	t.Helper()
	stdoutPath, stderrPath = filepath.Join(dir, "stdout"), filepath.Join(dir, "stderr")
	stdout, err := os.Create(stdoutPath)
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.Create(stderrPath)
	if err != nil {
		t.Fatal(err)
	}
	realStdout, realStderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdout, stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = realStdout, realStderr
		_ = stdout.Close()
		_ = stderr.Close()
	})
	return stdoutPath, stderrPath
}

// runRecordedDeploy is one writing deploy's record from start to end, with
// a build stage holding a push and a promote stage, the way
// dispatchDeployCmd drives it.
func runRecordedDeploy(t *testing.T, runErr error) string {
	t.Helper()
	f := deployCmdFlags{}
	ctx, run := beginDeployRecord(context.Background(), "prod", f)
	if run == nil {
		t.Fatal("a writing deploy started no record")
	}
	session := beginDeployBuildLog("prod", f)
	run.openLog(session)
	noteDeployPhase(ctx, "build")
	_, push := phasehook.Start(ctx, "push")
	push.Target("web")
	push.Add(phasehook.BytesPushed, 3<<20)
	push.End(nil)
	fmt.Println("forge says: pushed web")
	fmt.Println("  Claim:  https://app.reliant.dev/claim#" + recordClaimToken)
	noteDeployPhase(ctx, "promote")
	run.finish(ctx, runErr, nil)
	_ = session.End()
	return run.attemptID()
}

// recordClaimToken is a claim token of the real shape: a claimable deploy
// prints its claim link, and neither deploy.log nor deploys.jsonl may keep it.
const recordClaimToken = "rcl_Zk3pQ8vN1xT7bW2mR9cY4hL6sD0fJ5gA_uE-oIqKwXz"

func readDeployRecords(t *testing.T) []deployRecord {
	t.Helper()
	f, err := os.Open(filepath.Join(".forge", "logs", "prod", deployRecordFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var recs []deployRecord
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r deployRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("deploys.jsonl line %q: %v", sc.Text(), err)
		}
		recs = append(recs, r)
	}
	return recs
}

// Every writing deploy appends one line to deploys.jsonl and its phases to
// deploy.log, and a later deploy never erases an earlier one's.
func TestDeployRecordIsAppendOnly(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	_, stderrPath := redirectStdio(t, dir)

	first := runRecordedDeploy(t, nil)
	second := runRecordedDeploy(t, errors.New("promote refused; claim it: https://app.reliant.dev/claim#"+recordClaimToken))
	if first == second || !strings.HasPrefix(first, "att_") {
		t.Fatalf("attempt ids %q, %q: want two distinct att_ ids", first, second)
	}

	recs := readDeployRecords(t)
	if len(recs) != 2 {
		t.Fatalf("deploys.jsonl has %d lines, want one per attempt (2)", len(recs))
	}
	if recs[0].AttemptID != first || recs[1].AttemptID != second {
		t.Errorf("lines are attempts %q, %q; want %q, %q", recs[0].AttemptID, recs[1].AttemptID, first, second)
	}
	if recs[0].Status != "ok" || recs[1].Status != "failed" || recs[1].Error != "promote refused; claim it: https://…/claim#<redacted>" || recs[1].ExitCode == 0 {
		t.Errorf("outcomes = %+v / %+v", recs[0], recs[1])
	}
	r := recs[0]
	if r.Schema != deployRecordSchema || r.Env != "prod" || r.EndedAt.Before(r.StartedAt) {
		t.Errorf("record header = %+v", r)
	}
	byName := map[string]upPhaseRecord{}
	for _, p := range r.Phases {
		byName[p.Name] = p
	}
	push, ok := byName["build/push"]
	if !ok {
		t.Fatalf("phases %+v: the push did not nest under the build stage", r.Phases)
	}
	if push.Parent != "build" || push.Target != "web" || push.Counters[phasehook.BytesPushed] != 3<<20 || push.Status != "ok" {
		t.Errorf("push phase = %+v", push)
	}
	if byName["build"].Status != "ok" || byName["promote"].Status != "ok" {
		t.Errorf("stages = %+v / %+v: the build stage ends when promote begins, promote with the run", byName["build"], byName["promote"])
	}
	if got := recs[1].Phases; got[len(got)-1].Name != "promote" || got[len(got)-1].Status != "failed" {
		t.Errorf("the failed run's last stage = %+v, want promote failed", got[len(got)-1])
	}

	log, err := os.ReadFile(filepath.Join(".forge", "logs", "prod", "deploy.log"))
	if err != nil {
		t.Fatal(err)
	}
	jsonl, _ := os.ReadFile(filepath.Join(".forge", "logs", "prod", deployRecordFile))
	for name, b := range map[string][]byte{"deploy.log": log, deployRecordFile: jsonl} {
		if strings.Contains(string(b), recordClaimToken) {
			t.Errorf("%s keeps the claim token:\n%s", name, b)
		}
	}
	if !strings.Contains(string(log), "Claim:  https://…/claim#<redacted>") {
		t.Errorf("deploy.log lacks the redacted claim line:\n%s", log)
	}
	for _, want := range []string{
		"═══ deploy " + first, "═══ deploy " + second,
		"── phase build/push: ok", "target=web", "3.0 MB pushed",
		"forge says: pushed web", // this process's own output, not only a step's
		"═══ deploy " + first + ": ok", "═══ deploy " + second + ": failed",
	} {
		if !strings.Contains(string(log), want) {
			t.Errorf("deploy.log lacks %q:\n%s", want, log)
		}
	}

	table, _ := os.ReadFile(stderrPath)
	// The failed run's table shows its failed stage; every phase of the run
	// that took under a second and went fine is counted, not listed.
	for _, want := range []string{"[deploy] timings — ok", "[deploy] timings — failed", "  promote", "failed", "phases under 1.0s each: in the record"} {
		if !strings.Contains(string(table), want) {
			t.Errorf("stderr's phase table lacks %q:\n%s", want, table)
		}
	}
}

// deploys.jsonl rotates by size and never truncates: the line that would
// push it past the limit moves the old file to deploys.jsonl.1 first.
func TestDeployRecordRotatesBySize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, deployRecordFile)
	old := deployRecordMaxBytes
	deployRecordMaxBytes = 10
	t.Cleanup(func() { deployRecordMaxBytes = old })
	for _, id := range []string{"att_1", "att_2"} {
		if err := appendDeployRecord(path, deployRecord{AttemptID: id}); err != nil {
			t.Fatal(err)
		}
	}
	rotated, err := os.ReadFile(path + ".1")
	if err != nil || !strings.Contains(string(rotated), "att_1") {
		t.Fatalf("deploys.jsonl.1 = %q, %v; want the first line kept", rotated, err)
	}
	live, _ := os.ReadFile(path)
	if !strings.Contains(string(live), "att_2") || strings.Contains(string(live), "att_1") {
		t.Errorf("deploys.jsonl = %q, want only the second line", live)
	}
}

// A preview records nothing.
func TestDeployRecordSkipsPreviews(t *testing.T) {
	for _, f := range []deployCmdFlags{{dryRun: true}, {explain: true}, {promote: promoteCmdFlags{plan: true}}, {promote: promoteCmdFlags{planOnly: true}}} {
		if _, run := beginDeployRecord(context.Background(), "prod", f); run != nil {
			t.Errorf("%+v started a deploy record", f)
		}
	}
}

// The control plane's attempt opens under the record's id, so the local
// line, the trace and the attempt row join.
func TestDeployAttemptAdoptsTheRecordID(t *testing.T) {
	a := &deployAttempt{}
	a.adoptID("att_record")
	if a.id != "att_record" {
		t.Fatalf("attempt id = %q", a.id)
	}
	a.opened = true
	a.adoptID("att_other")
	if a.id != "att_record" {
		t.Errorf("an opened attempt changed its id to %q", a.id)
	}
}

// The --json document carries the attempt id and the phases so far.
func TestDeployReportCarriesPhases(t *testing.T) {
	ctx, run := beginDeployRecord(context.Background(), "prod", deployCmdFlags{jsonOut: true})
	noteDeployPhase(ctx, "build")
	_, s := phasehook.Start(ctx, "pack")
	s.Add(phasehook.BytesPacked, 42)
	s.End(nil)
	report := newDeployReport("prod", true)
	report.setRun(run)
	b, err := json.Marshal(report.document())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		AttemptID string `json:"attempt_id"`
		Phases    []struct {
			Name     string           `json:"name"`
			Status   string           `json:"status"`
			Counters map[string]int64 `json:"counters"`
		} `json:"phases"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.AttemptID != run.attemptID() || len(doc.Phases) != 2 {
		t.Fatalf("document = %s", b)
	}
	if doc.Phases[0].Name != "build" || doc.Phases[0].Status != upSpanRunning {
		t.Errorf("the open stage = %+v, want build running", doc.Phases[0])
	}
	if doc.Phases[1].Name != "build/pack" || doc.Phases[1].Counters["bytes_packed"] != 42 {
		t.Errorf("the pack phase = %+v", doc.Phases[1])
	}
}

// The forge that handed off says how long obtaining the delegate took, and
// the delegate's record opens with it.
func TestDeployRecordImportsTheHandoff(t *testing.T) {
	started := time.Now().Add(-90 * time.Second)
	t.Setenv(handoffTimingEnv, handoffTiming{Started: started, Took: 80 * time.Second, Kind: "downloaded", Want: "forge_version v1.29.1"}.env())
	_, run := beginDeployRecord(context.Background(), "prod", deployCmdFlags{})
	if os.Getenv(handoffTimingEnv) != "" {
		t.Error("the variable survived: a forge this deploy runs would record the hand-off again")
	}
	_, phases := run.t.finish()
	if len(phases) != 1 {
		t.Fatalf("phases = %+v", phases)
	}
	p := phases[0]
	if p.Name != "forge-handoff" || p.StartMS != 0 || p.DurationMS != 80_000 || p.Target != "forge_version v1.29.1 (downloaded)" || p.named {
		t.Errorf("hand-off span = %+v", p)
	}
}

// The table shows what took time or went wrong, with the phases enclosing
// it; the rest are counted, and kept in the record.
func TestDeployTablePhases(t *testing.T) {
	shown, hidden := deployTablePhases([]upPhaseRecord{
		{Name: "build", DurationMS: 300_000, Status: "ok"},
		{Name: "build/cut", Parent: "build", DurationMS: 400, Status: "ok"},
		{Name: "build/cut/push", Parent: "build/cut", DurationMS: 200, Status: "failed"},
		{Name: "build/ledger", Parent: "build", DurationMS: 30, Status: "ok"},
		{Name: "promote", DurationMS: 2_000, Status: "ok"},
	})
	var names []string
	for _, p := range shown {
		names = append(names, p.Name)
	}
	if got := strings.Join(names, ","); got != "build,build/cut,build/cut/push,promote" || hidden != 1 {
		t.Errorf("shown %s, hidden %d", got, hidden)
	}
}

func TestPhaseCountersText(t *testing.T) {
	p := upPhaseRecord{DurationMS: 2000, Counters: map[string]int64{
		phasehook.BytesDownloaded: 4 << 20, phasehook.Files: 12, phasehook.Maps: 3,
	}}
	if got, want := phaseCountersText(p), "4.0 MB downloaded (2.0 MB/s), 12 files, 3 source maps"; got != want {
		t.Errorf("phaseCountersText = %q, want %q", got, want)
	}
}
