// Copyright (c) 2025 Reliant Labs
package heavyjob

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/hostslot"
	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/testcmd"
)

// TestMain lets this test binary stand in for the reliant binary: run with
// WrapperArg first, it is the slot wrapper, exactly as cmd/reliant's main is.
// Run as credsandbox's helper, it is that.
func TestMain(m *testing.M) {
	credsandbox.Dispatch()
	DispatchForTest()
	dispatchHelper()
	os.Exit(m.Run())
}

// dispatchHelper runs a test's own helper process and exits, when this
// process was started as one.
var dispatchHelper = func() {}

// testSelf runs the wrapper as this test binary.
func testSelf(t *testing.T) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return []string{exe, WrapperArg}
}

// oneSlotGate is a gate over a private one-slot pool.
func oneSlotGate(t *testing.T) (*Gate, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("drives sh")
	}
	dir := t.TempDir()
	g, err := New(Config{Env: []string{"FORGE_SLOTS_DIR=" + dir, "FORGE_HEAVY_SLOTS=1"}, Self: testSelf(t)})
	if err != nil {
		t.Fatal(err)
	}
	return g, dir
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// testEnv is the test's own environment without what the slot this test
// binary may run in put there: a held slot, a share, a lane.
func testEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if key != hostslot.EnvHeld && !slices.Contains([]string{gomaxprocsVar, "UV_THREADPOOL_SIZE", shareEnvVar}, key) && key != "GOFLAGS" && key != laneEnv {
			env = append(env, kv)
		}
	}
	return env
}

type started struct {
	cmd    *exec.Cmd
	out    *syncBuf
	done   chan struct{}
	err    error
	heavy  bool
	cancel context.CancelFunc
}

// start runs line through g the way a daemon exec path does: build the shell
// command, let the gate rewrite it, and terminate (not kill) on cancel.
func start(t *testing.T, g *Gate, line string, declared bool, env ...string) *started {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c := exec.CommandContext(ctx, "sh", "-c", line)
	c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
	c.WaitDelay = hang
	c.Env = append(testEnv(), env...)
	s := &started{cmd: c, out: &syncBuf{}, done: make(chan struct{}), cancel: cancel}
	c.Stdout, c.Stderr = s.out, s.out
	heavy, err := g.Prepare(c, Job{Command: line, Declared: declared})
	if err != nil {
		t.Fatal(err)
	}
	s.heavy = heavy
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { s.err = c.Wait(); close(s.done) }()
	t.Cleanup(func() {
		cancel()
		<-s.done
	})
	return s
}

// hang bounds a wait for something that must happen. How long a command takes
// is not what these tests check, and a loaded machine needed over 10s for one.
const hang = 2 * time.Minute

// wait returns once the command has ended.
func (s *started) wait(t *testing.T) {
	t.Helper()
	defer func() {
		if t.Failed() {
			t.Logf("output:\n%s", s.out)
		}
	}()
	testkit.Receive(t, "the end of the command", s.done, testkit.Within(hang))
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	testkit.Eventually(t, what, cond, testkit.Within(hang))
}

// holder starts a heavy command that holds the only slot until release() is
// called.
func holder(t *testing.T, g *Gate) (release func(), s *started) {
	t.Helper()
	flag := filepath.Join(t.TempDir(), "release")
	s = start(t, g, "echo holding; "+testcmd.Until("[ -f "+flag+" ]"), true)
	eventually(t, "the holder to start", func() bool { return strings.Contains(s.out.String(), "holding") })
	return func() { _ = os.WriteFile(flag, nil, 0o644) }, s
}

// writeLog records each Write it receives as its own entry.
type writeLog struct{ writes []string }

func (w *writeLog) Write(p []byte) (int, error) {
	w.writes = append(w.writes, string(p))
	return len(p), nil
}

// The waiting header and hostslot's first line, which names the holders, go
// out in one write: a reader that sees WaitedFor's marker also sees who holds
// the slot. Written separately, a reader polling the output (an agent reading
// a tool's streamed output) could catch the header alone.
func TestWaitNoticeWritesHeaderWithTheFirstLine(t *testing.T) {
	log := &writeLog{}
	n := &waitNotice{w: log, label: "make test"}
	first := "⏳ forge: waiting for a heavy slot (0s) — 1 of 1 held: pid 1 (make build) 3s.\n"
	if got, err := n.Write([]byte(first)); err != nil || got != len(first) {
		t.Fatalf("Write = %d, %v; want %d, nil", got, err, len(first))
	}
	later := "⏳ forge: waiting for a heavy slot (30s) — 1 of 1 held: pid 1 (make build) 33s.\n"
	if got, err := n.Write([]byte(later)); err != nil || got != len(later) {
		t.Fatalf("Write = %d, %v; want %d, nil", got, err, len(later))
	}
	if len(log.writes) != 2 {
		t.Fatalf("got %d writes, want 2 (header+first line, then the later line): %q", len(log.writes), log.writes)
	}
	if !WaitedFor(log.writes[0]) || !strings.Contains(log.writes[0], "`make test`") || !strings.HasSuffix(log.writes[0], first) {
		t.Fatalf("first write must carry the header and the first line together: %q", log.writes[0])
	}
	if log.writes[1] != later {
		t.Fatalf("later lines are written as they are: %q", log.writes[1])
	}
}

func TestCancelWhileWaitingLeavesNoTicket(t *testing.T) {
	g, dir := oneSlotGate(t)
	release, _ := holder(t, g)

	waiting := start(t, g, "echo RAN-$((1+1))", true)
	eventually(t, "the command to queue", func() bool { return WaitedFor(waiting.out.String()) })
	waiting.cancel()
	waiting.wait(t)
	out := waiting.out.String()
	if strings.Contains(out, "RAN-2") || !strings.Contains(out, "never started") {
		t.Fatalf("cancelled-while-waiting output:\n%s", out)
	}
	if code := waiting.cmd.ProcessState.ExitCode(); code != 128+int(syscall.SIGTERM) {
		t.Fatalf("exit code %d, want %d", code, 128+int(syscall.SIGTERM))
	}
	rep, err := hostslot.Status(hostslot.Heavy, hostslot.Options{Dir: dir, Slots: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Waiting) != 0 {
		t.Fatalf("a cancelled waiter is still queued: %+v", rep.Waiting)
	}

	// The slot frees for the next command as usual.
	release()
	next := start(t, g, "echo next ran", true)
	next.wait(t)
	if !strings.Contains(next.out.String(), "next ran") {
		t.Fatalf("next command output:\n%s", next.out)
	}
}

func TestNestedHeavyCommandRunsInsideItsParentsSlot(t *testing.T) {
	g, dir := oneSlotGate(t)
	self := testSelf(t)
	// The heavy command itself runs a heavy command through the wrapper, as
	// `make test` does through `forge machine slot run`. With one slot, a nested
	// waiter would wait on its own parent forever.
	inner := fmt.Sprintf("%s %s --dir %s --slots 1 --label inner -- sh -c 'echo inner ran'", self[0], self[1], dir)
	outer := start(t, g, inner, true)
	outer.wait(t)
	if outer.err != nil {
		t.Fatalf("nested command failed: %v\n%s", outer.err, outer.out)
	}
	out := outer.out.String()
	if !strings.Contains(out, "inner ran") || WaitedFor(out) {
		t.Fatalf("nested command waited or did not run:\n%s", out)
	}
}

func TestLightCommandNeverWaits(t *testing.T) {
	g, _ := oneSlotGate(t)
	release, held := holder(t, g)
	defer release()

	light := start(t, g, "echo light ran", false)
	if light.heavy {
		t.Fatal("a light command was routed through the slot wrapper")
	}
	light.wait(t)
	select {
	case <-held.done:
		t.Fatal("the holder ended before the light command did: nothing shows that it did not wait")
	default:
	}
	if !strings.Contains(light.out.String(), "light ran") {
		t.Fatalf("light command output:\n%s", light.out)
	}
}

func TestWrapperPropagatesExitStatus(t *testing.T) {
	g, _ := oneSlotGate(t)
	s := start(t, g, "exit 3", true)
	s.wait(t)
	if code := s.cmd.ProcessState.ExitCode(); code != 3 {
		t.Fatalf("exit code %d, want 3; output:\n%s", code, s.out)
	}
}
