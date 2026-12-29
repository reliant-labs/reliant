package lint

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// errExit1 is a golangci-lint that reported issues.
var errExit1 = errors.New("exit status 1")

func TestGolangciPassWorkers(t *testing.T) {
	for _, tc := range []struct {
		n, share       int
		workers, procs int
	}{
		{n: 1, share: 48, workers: 1, procs: 0},  // one pass keeps the share it always had
		{n: 3, share: 3, workers: 1, procs: 0},   // every slot held: one at a time
		{n: 3, share: 7, workers: 1, procs: 0},   // too small to split
		{n: 3, share: 8, workers: 2, procs: 4},   // a laptop alone
		{n: 3, share: 16, workers: 3, procs: 5},  // the measured case
		{n: 2, share: 48, workers: 2, procs: 24}, // never more workers than passes
	} {
		w, p := golangciPassWorkers(tc.n, tc.share)
		if w != tc.workers || p != tc.procs {
			t.Errorf("golangciPassWorkers(%d, %d) = %d, %d; want %d, %d", tc.n, tc.share, w, p, tc.workers, tc.procs)
		}
	}
}

// passToolchain is a golangci-lint whose run is fn, on a module with no go
// directive (resolveGolangciLint takes PATH's binary as it is).
func passToolchain(fn func(ctx context.Context, args []string) golangciOutput) golangciToolchain {
	return golangciToolchain{
		lookPath: func(string) (string, error) { return "/fake/golangci-lint", nil },
		run:      func(ctx context.Context, _ string, args []string) golangciOutput { return fn(ctx, args) },
	}
}

func passTree(t *testing.T) *lintRunCtx {
	t.Helper()
	dir := writeTagTree(t, map[string]string{
		"go.mod":                  "module example.com/m\n",
		"a/a.go":                  "package a\n",
		"a/a_integration_test.go": "//go:build integration\n\npackage a\n",
		"a/a_e2e_test.go":         "//go:build e2e\n\npackage a\n",
	})
	return &lintRunCtx{ctx: context.Background(), cwd: dir, paths: []string{"./..."}}
}

func tagOf(args []string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--build-tags="); ok {
			return v
		}
	}
	return "default"
}

// The default pass and the tag passes are in flight together when the
// share allows, each on its part of it, and their findings still merge in
// plan order: default, then the tags sorted.
func TestGolangciPassesRunAtOnceOnASplitShare(t *testing.T) {
	prev := golangciShare
	golangciShare = func() int { return 12 }
	t.Cleanup(func() { golangciShare = prev })

	var (
		mu      sync.Mutex
		procs   = map[string]any{}
		started = make(chan string, 3)
		release = make(chan struct{})
	)
	rc := passTree(t)
	// Passes must not render through the parent lane's unsynchronized state.
	var output bytes.Buffer
	rc.progress, rc.installOut = &output, &output
	rc.emit = func(lintStepOutcome) { output.WriteString("unexpected outcome") }
	rc.golangciMemo = newGolangciMemo(passToolchain(func(ctx context.Context, args []string) golangciOutput {
		tag := tagOf(args)
		mu.Lock()
		procs[tag] = ctx.Value(golangciProcsKey{})
		mu.Unlock()
		started <- tag
		<-release
		return golangciOutput{
			stdout: "a/" + tag + ".go:1:1: finding of the " + tag + " pass (unused)\n",
			err:    errExit1,
		}
	}))

	done := make(chan struct{})
	var (
		fs    []lintJSONFinding
		gated bool
	)
	go func() {
		defer close(done)
		fs, gated = collectGolangciLintJSON(rc)
	}()
	// All three passes start before any is let go: they run at once.
	var got []string
	for range 3 {
		got = append(got, testkit.Receive(t, "a golangci-lint pass to start", started))
	}
	output.WriteString("parent lane")
	close(release)
	testkit.Receive(t, "the lane to finish", done)
	if output.String() != "parent lane" {
		t.Fatalf("passes wrote to the parent lane: %q", output.String())
	}

	slices.Sort(got)
	if want := []string{"default", "e2e", "integration"}; !slices.Equal(got, want) {
		t.Fatalf("passes started = %v, want %v", got, want)
	}
	for tag, p := range procs {
		if p != 4 {
			t.Errorf("the %s pass ran with GOMAXPROCS %v, want 4 (a share of 12 split three ways)", tag, p)
		}
	}
	if !gated {
		t.Errorf("the passes' findings did not gate: %+v", fs)
	}
	var order []string
	for _, f := range fs {
		order = append(order, f.File)
	}
	if want := []string{"a/default.go", "a/e2e.go", "a/integration.go"}; !slices.Equal(order, want) {
		t.Errorf("findings merged as %v, want plan order %v", order, want)
	}
}

// A share too small to split runs the passes one at a time, in plan order,
// on the environment's own GOMAXPROCS — the lane as it always ran.
func TestGolangciPassesRunInTurnOnASmallShare(t *testing.T) {
	prev := golangciShare
	golangciShare = func() int { return 3 }
	t.Cleanup(func() { golangciShare = prev })

	var ran []string
	rc := passTree(t)
	rc.golangciMemo = newGolangciMemo(passToolchain(func(ctx context.Context, args []string) golangciOutput {
		if p := ctx.Value(golangciProcsKey{}); p != nil {
			t.Errorf("a pass running alone was given GOMAXPROCS %v", p)
		}
		ran = append(ran, tagOf(args))
		return golangciOutput{stdout: "0 issues.\n"}
	}))
	if fs, gated := collectGolangciLintJSON(rc); gated || len(fs) != 0 {
		t.Fatalf("clean passes gated: %v %+v", gated, fs)
	}
	if want := []string{"default", "e2e", "integration"}; !slices.Equal(ran, want) {
		t.Errorf("passes ran as %v, want %v in turn", ran, want)
	}
}

func TestGolangciPassesDrainMorePassesThanWorkers(t *testing.T) {
	prev := golangciShare
	golangciShare = func() int { return 8 }
	t.Cleanup(func() { golangciShare = prev })

	started := make(chan struct{}, 3)
	release := make(chan struct{})
	rc := passTree(t)
	rc.golangciMemo = newGolangciMemo(passToolchain(func(ctx context.Context, _ []string) golangciOutput {
		if p := ctx.Value(golangciProcsKey{}); p != 4 {
			t.Errorf("pass GOMAXPROCS = %v, want 4", p)
		}
		started <- struct{}{}
		<-release
		return golangciOutput{stdout: "0 issues.\n"}
	}))

	done := make(chan []golangciPassResult, 1)
	go func() {
		done <- runGolangciPasses(rc, [][]string{{"run"}, {"run"}, {"run"}})
	}()
	for range 2 {
		testkit.Receive(t, "a worker to start", started)
	}
	// Free one worker so the queued pass can start while the other is held.
	release <- struct{}{}
	testkit.Receive(t, "the queued pass to start", started)
	close(release)
	results := testkit.Receive(t, "all passes to finish", done)
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3", len(results))
	}
	for i, result := range results {
		if result.gated || len(result.findings) != 0 {
			t.Errorf("clean pass %d gated: %+v", i, result)
		}
	}
}

func TestGolangciPassesAlreadyCanceled(t *testing.T) {
	for _, share := range []int{3, 12} {
		t.Run(strconv.Itoa(share), func(t *testing.T) {
			prev := golangciShare
			golangciShare = func() int { return share }
			t.Cleanup(func() { golangciShare = prev })
			rc := passTree(t)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			rc.ctx = ctx
			rc.golangciMemo = newGolangciMemo(passToolchain(func(context.Context, []string) golangciOutput {
				t.Error("canceled pass invoked golangci-lint")
				return golangciOutput{}
			}))
			fs, gated := collectGolangciLintJSON(rc)
			if !gated || len(fs) == 0 || fs[0].Rule != ruleGolangciUnavailable {
				t.Fatalf("canceled lane must gate as unavailable: %v %+v", gated, fs)
			}
		})
	}
}

func TestGolangciPassesCancelWithQueuedWorkers(t *testing.T) {
	prev := golangciShare
	golangciShare = func() int { return 8 }
	t.Cleanup(func() { golangciShare = prev })
	rc := passTree(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rc.ctx = ctx
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	rc.golangciMemo = newGolangciMemo(passToolchain(func(context.Context, []string) golangciOutput {
		started <- struct{}{}
		<-release
		return golangciOutput{}
	}))
	done := make(chan []golangciPassResult, 1)
	go func() { done <- runGolangciPasses(rc, [][]string{{"run"}, {"run"}, {"run"}}) }()
	for range 2 {
		testkit.Receive(t, "an active worker", started)
	}
	cancel()
	close(release)
	results := testkit.Receive(t, "canceled workers to finish", done)
	if len(started) != 0 {
		t.Fatal("queued worker invoked golangci-lint after cancellation")
	}
	for i, result := range results {
		if !result.gated || len(result.findings) != 1 || result.findings[0].Rule != ruleGolangciUnavailable {
			t.Errorf("canceled pass %d must gate as unavailable: %+v", i, result)
		}
	}
}

func TestGolangciProcsEnv(t *testing.T) {
	env := []string{"GOMAXPROCS=16", "HOME=/h"}
	if got := golangciProcsEnv(context.Background(), env); !slices.Equal(got, env) {
		t.Errorf("no share in ctx changed env: %v", got)
	}
	got := golangciProcsEnv(withGolangciProcs(context.Background(), 5), env)
	if got[len(got)-1] != "GOMAXPROCS=5" {
		t.Errorf("the pass's share must be the last GOMAXPROCS (exec keeps the last): %v", got)
	}
}
