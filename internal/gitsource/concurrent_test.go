package gitsource

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The tests in this file pin what happens when one pin is resolved by several
// callers at once. No git and no network: the fetchers below write a tree in
// two halves and stop between them, which is the window a real fetch is in for
// seconds.

const (
	firstHalf  = "first-half.txt"
	secondHalf = "second-half.txt"

	// overlapGrace is how long a paused fetch waits for a second caller to
	// interfere. Interference ends the wait at once, so the grace is only ever
	// spent when there is none; a slow machine cannot turn it into a failure.
	overlapGrace = 300 * time.Millisecond

	// testDeadline bounds every wait on something that must happen.
	testDeadline = 30 * time.Second
)

var concurrentSrc = Source{Repo: "github.com/org/app", Ref: "v1.0.0"}

// writeHalf writes one half of the fake tree. The second half does not create
// dst: like git, a fetch whose directory was deleted under it fails.
func writeHalf(dst, name string) error {
	if name == firstHalf {
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dst, name), []byte("x\n"), 0o644)
}

func checkComplete(dir string) error {
	for _, name := range []string{firstHalf, secondHalf, MetadataFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("the resolved checkout is incomplete: %w", err)
		}
	}
	return nil
}

// pausingFetcher stops every fetch between its halves until release closes.
type pausingFetcher struct {
	calls   atomic.Int32
	started chan struct{} // one value per Fetch, sent between the halves
	release chan struct{}
}

func newPausingFetcher() *pausingFetcher {
	return &pausingFetcher{started: make(chan struct{}, 64), release: make(chan struct{})}
}

func (f *pausingFetcher) Fetch(ctx context.Context, _ Source, dst string) (string, error) {
	f.calls.Add(1)
	if err := writeHalf(dst, firstHalf); err != nil {
		return "", err
	}
	f.started <- struct{}{}
	select {
	case <-f.release:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return "deadbeefcafe", writeHalf(dst, secondHalf)
}

func (f *pausingFetcher) awaitStart(t *testing.T) {
	t.Helper()
	select {
	case <-f.started:
	case <-time.After(testDeadline):
		t.Fatal("no fetch started")
	}
}

func resolverAt(t *testing.T, cacheRoot string, f Fetcher) *Resolver {
	t.Helper()
	r, err := NewResolver(t.TempDir(), WithFetcher(f), WithCacheRoot(cacheRoot), WithOverrides(map[string]string{}))
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	return r
}

// TestResolve_ConcurrentCallersShareOneFetch: callers that arrive while a pin
// is being fetched wait for that fetch. They used to take its directory for an
// interrupted fetch's debris and delete it.
func TestResolve_ConcurrentCallersShareOneFetch(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	fetcher := newPausingFetcher()

	const callers = 8
	errs := make(chan error, callers)
	resolve := func(r *Resolver) {
		res, err := r.Resolve(context.Background(), concurrentSrc)
		if err == nil {
			err = checkComplete(res.Dir)
		}
		errs <- err
	}

	go resolve(resolverAt(t, cacheRoot, fetcher))
	fetcher.awaitStart(t)
	for range callers - 1 {
		go resolve(resolverAt(t, cacheRoot, fetcher))
	}
	select {
	case <-fetcher.started: // a second fetch began beside the first
	case <-time.After(overlapGrace):
	}
	close(fetcher.release)

	for range callers {
		if err := <-errs; err != nil {
			t.Errorf("concurrent Resolve: %v", err)
		}
	}
	if got := fetcher.calls.Load(); got != 1 {
		t.Errorf("fetches = %d, want 1: the other callers should have waited for the first", got)
	}
}

// TestResolve_EntryAppearsOnlyWhenComplete: nothing is at the cache key while
// the fetch is still writing.
func TestResolve_EntryAppearsOnlyWhenComplete(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	fetcher := newPausingFetcher()
	r := resolverAt(t, cacheRoot, fetcher)

	done := make(chan error, 1)
	go func() {
		_, err := r.Resolve(context.Background(), concurrentSrc)
		done <- err
	}()
	fetcher.awaitStart(t)
	entry := filepath.Join(cacheRoot, concurrentSrc.CacheKey())
	if _, err := os.Stat(entry); !os.IsNotExist(err) {
		t.Errorf("a half-fetched tree is visible at the cache key (stat err = %v)", err)
	}
	close(fetcher.release)
	if err := <-done; err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := checkComplete(entry); err != nil {
		t.Error(err)
	}
}

// startFetch starts resolving concurrentSrc and returns once its fetch is under
// way. finish lets the fetch end and returns what Resolve did.
func startFetch(t *testing.T, cacheRoot string) (finish func() error) {
	t.Helper()
	fetcher := newPausingFetcher()
	r := resolverAt(t, cacheRoot, fetcher)
	done := make(chan error, 1)
	go func() {
		res, err := r.Resolve(context.Background(), concurrentSrc)
		if err == nil {
			err = checkComplete(res.Dir)
		}
		done <- err
	}()
	fetcher.awaitStart(t)
	return sync.OnceValue(func() error {
		close(fetcher.release)
		return <-done
	})
}

// TestLockWaitReportsItselfAndObeysCancellation: a caller waiting for another's
// fetch says so, and stops waiting when its context ends. The fetch goes on.
func TestLockWaitReportsItselfAndObeysCancellation(t *testing.T) {
	for name, wait := range map[string]func(context.Context, *Resolver) error{
		"Resolve": func(ctx context.Context, r *Resolver) error { _, err := r.Resolve(ctx, concurrentSrc); return err },
		"Refresh": func(ctx context.Context, r *Resolver) error { return r.Refresh(ctx, concurrentSrc) },
	} {
		t.Run(name, func(t *testing.T) {
			cacheRoot := filepath.Join(t.TempDir(), "cache")
			finish := startFetch(t, cacheRoot)
			defer func() { _ = finish() }()

			waiter := resolverAt(t, cacheRoot, &fakeFetcher{})
			waiter.lockNoticeAfter = time.Millisecond
			ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
			defer cancel()
			var logged []string
			waiter.log = func(line string) {
				logged = append(logged, line)
				cancel() // the wait has been reported: end it
			}
			if err := wait(ctx, waiter); !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			if len(logged) != 1 || !strings.Contains(logged[0], "waiting") || !strings.Contains(logged[0], concurrentSrc.String()) {
				t.Errorf("logged %q, want one line naming the wait and the source", logged)
			}
			if err := finish(); err != nil {
				t.Errorf("the fetch that was waited for: %v", err)
			}
		})
	}
}

// TestEvictRemovesInterruptedFetchesButNotLiveOnes: a fetch directory's owner
// holds the entry's lock, so the lock tells a running fetch from debris.
func TestEvictRemovesInterruptedFetchesButNotLiveOnes(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	finish := startFetch(t, cacheRoot)
	defer func() { _ = finish() }()
	debris := filepath.Join(cacheRoot, fetchingPrefix+"app-bbbbbbbbbbbb-1")
	if err := writeHalf(debris, firstHalf); err != nil {
		t.Fatal(err)
	}

	policy := EvictPolicy{InUse: neverInUse}
	if _, err := Evict(cacheRoot, time.Now(), policy, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(debris); err != nil {
		t.Errorf("a preview removed the interrupted fetch: %v", err)
	}
	if _, err := Evict(cacheRoot, time.Now(), policy, true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(debris); !os.IsNotExist(err) {
		t.Errorf("the interrupted fetch survived (stat err = %v)", err)
	}
	if err := finish(); err != nil {
		t.Errorf("eviction broke a running fetch: %v", err)
	}
}

// TestEvictKeepsAnEntryAnotherProcessHolds: eviction does not wait for an
// entry's lock, it leaves the entry for the next pass.
func TestEvictKeepsAnEntryAnotherProcessHolds(t *testing.T) {
	now := time.Now()
	root := t.TempDir()
	seedEntry(t, root, "app-aaaaaaaaaaaa", now)
	entry := seedEntry(t, root, "app-bbbbbbbbbbbb", now.Add(-90*24*time.Hour))
	unlock, ok, err := tryLockEntry(root, "app-bbbbbbbbbbbb", shared)
	if err != nil || !ok {
		t.Fatalf("lock: ok=%v err=%v", ok, err)
	}
	defer unlock()

	got, err := Evict(root, now, EvictPolicy{KeepPerSlug: 1, InUse: neverInUse}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Removed) != 0 || len(got.Held) != 1 || got.Kept != 2 {
		t.Errorf("removed %v, held %v, kept %d; want none, one, 2", got.Removed, got.Held, got.Kept)
	}
	if _, err := os.Stat(entry); err != nil {
		t.Errorf("a locked entry was evicted: %v", err)
	}
}

// TestEvictKeepsAnEntryResolvedAfterThePlan: eviction decides from the
// last-use times it read first. An entry resolved between that read and the
// removal is in use, whatever the earlier read said.
func TestEvictKeepsAnEntryResolvedAfterThePlan(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name   string
		policy EvictPolicy
	}{
		{"evict", EvictPolicy{KeepPerSlug: 1}},
		{"slim", EvictPolicy{KeepPerSlug: 1, MaxAge: 365 * 24 * time.Hour, SlimAfter: time.Hour}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			seedEntry(t, root, "app-aaaaaaaaaaaa", now)
			entry := seedWithDeps(t, root, "app-bbbbbbbbbbbb", now.Add(-90*24*time.Hour), 10)

			policy := tc.policy
			// The in-use check runs after the plan and before the removal: a
			// Resolve landing there records its use exactly like this.
			policy.InUse = func(e string) bool {
				if err := touchUsed(e, now); err != nil {
					t.Error(err)
				}
				return false
			}
			got, err := Evict(root, now, policy, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Removed) != 0 || len(got.Slimmed) != 0 {
				t.Errorf("removed %v, slimmed %v; want neither: the entry was just resolved", got.Removed, got.Slimmed)
			}
			if _, err := os.Stat(filepath.Join(entry, "web", "node_modules", "pkg", "index.js")); err != nil {
				t.Errorf("an entry resolved after the plan lost files: %v", err)
			}
		})
	}
}

// Separate processes. The child is this test binary running
// TestResolveChildProcess; it coordinates with its parent through files in a
// shared directory, named by pid.

const childDirEnv = "FORGE_TEST_GITSOURCE_CHILD_DIR"

type childFetcher struct{ dir string }

func (f childFetcher) Fetch(_ context.Context, _ Source, dst string) (string, error) {
	if err := writeHalf(dst, firstHalf); err != nil {
		return "", err
	}
	if err := childMark(f.dir, "fetching"); err != nil {
		return "", err
	}
	for start := time.Now(); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(f.dir, "release")); err == nil {
			break
		}
		if time.Since(start) > testDeadline {
			return "", errors.New("the parent never released the fetch")
		}
	}
	return "deadbeefcafe", writeHalf(dst, secondHalf)
}

func childMark(dir, what string) error {
	return os.WriteFile(filepath.Join(dir, what+"-"+strconv.Itoa(os.Getpid())), nil, 0o644)
}

// TestResolveChildProcess is the child half of the multi-process tests, not a
// test of its own.
func TestResolveChildProcess(t *testing.T) {
	dir := os.Getenv(childDirEnv)
	if dir == "" {
		t.Skip("runs only as a child of the multi-process tests")
	}
	r := resolverAt(t, filepath.Join(dir, "cache"), childFetcher{dir: dir})
	if err := childMark(dir, "resolving"); err != nil {
		t.Fatal(err)
	}
	res, err := r.Resolve(context.Background(), concurrentSrc)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := checkComplete(res.Dir); err != nil {
		t.Fatal(err)
	}
}

type child struct {
	cmd *exec.Cmd
	out bytes.Buffer
}

func startChild(t *testing.T, dir string) *child {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := &child{cmd: exec.Command(exe, "-test.run=^TestResolveChildProcess$")}
	c.cmd.Env = append(os.Environ(), childDirEnv+"="+dir)
	c.cmd.Stdout, c.cmd.Stderr = &c.out, &c.out
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.cmd.Process.Kill() }) // only a child a failed test left behind is still running
	return c
}

func childMarks(t *testing.T, dir, what string) int {
	t.Helper()
	marks, err := filepath.Glob(filepath.Join(dir, what+"-*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(marks)
}

func awaitChildMarks(t *testing.T, dir, what string, want int, within time.Duration) bool {
	t.Helper()
	for start := time.Now(); childMarks(t, dir, what) < want; time.Sleep(5 * time.Millisecond) {
		if time.Since(start) > within {
			return false
		}
	}
	return true
}

// TestResolve_ConcurrentProcessesShareOneFetch is the case that failed in the
// field: parallel `go test` packages, each running forge on one pin over an
// empty cache. Nothing held inside one process can make this pass.
func TestResolve_ConcurrentProcessesShareOneFetch(t *testing.T) {
	dir := t.TempDir()
	const procs = 4
	children := []*child{startChild(t, dir)}
	if !awaitChildMarks(t, dir, "fetching", 1, testDeadline) {
		t.Fatal("the first process never started fetching")
	}
	for range procs - 1 {
		children = append(children, startChild(t, dir))
	}
	if !awaitChildMarks(t, dir, "resolving", procs, testDeadline) {
		t.Fatal("not every process reached Resolve")
	}
	awaitChildMarks(t, dir, "fetching", 2, overlapGrace) // interference, if there is any
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i, c := range children {
		wg.Go(func() {
			if err := c.cmd.Wait(); err != nil {
				t.Errorf("process %d: %v\n%s", i, err, c.out.String())
			}
		})
	}
	wg.Wait()
	if got := childMarks(t, dir, "fetching"); got != 1 {
		t.Errorf("%d processes fetched, want 1", got)
	}
}

// TestResolve_KilledFetchDoesNotBlockTheNext: a process killed in the middle of
// a fetch leaves no lock to wait on, and what it wrote is cleaned up.
func TestResolve_KilledFetchDoesNotBlockTheNext(t *testing.T) {
	dir := t.TempDir()
	c := startChild(t, dir)
	if !awaitChildMarks(t, dir, "fetching", 1, testDeadline) {
		t.Fatal("the process never started fetching")
	}
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = c.cmd.Wait()

	cacheRoot := filepath.Join(dir, "cache")
	fetcher := &fakeFetcher{}
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	res, err := resolverAt(t, cacheRoot, fetcher).Resolve(ctx, concurrentSrc)
	if err != nil {
		t.Fatalf("Resolve after a killed fetch: %v", err)
	}
	if res.Cached || fetcher.calls.Load() != 1 {
		t.Errorf("Cached = %v, fetches = %d; want a fresh fetch", res.Cached, fetcher.calls.Load())
	}
	des, err := os.ReadDir(cacheRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range des {
		if de.IsDir() && de.Name() != concurrentSrc.CacheKey() {
			t.Errorf("the killed fetch's debris %s is still there", de.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(res.Dir, firstHalf)); !os.IsNotExist(err) {
		t.Errorf("the killed fetch's files are in the new checkout (stat err = %v)", err)
	}
}
