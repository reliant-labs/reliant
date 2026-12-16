// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// scratchAt is a credentialed scratch path and its record in a data directory
// of the test's own, with this process having made nothing yet.
func scratchAt(t *testing.T) (dir, record string) {
	t.Helper()
	saved := scratchState.made
	scratchState.made = ""
	releaseHeldScratch()
	t.Cleanup(func() { scratchState.made = saved; releaseHeldScratch() })
	home, data := t.TempDir(), t.TempDir()
	return filepath.Join(home, ".reliant", "cred-scratch"), filepath.Join(data, credScratchRecordName)
}

// releaseHeldScratch lets go of the scratch this process holds, as a process
// does when it exits.
func releaseHeldScratch() {
	if scratchState.held != nil {
		_ = scratchState.held.Close()
	}
	scratchState.held, scratchState.heldID = nil, ""
}

// holdAsAnotherProcess holds the scratch at dir as another running process
// that uses it does (holdScratch), and returns its exit. A lock taken through
// a descriptor of its own conflicts with this process's as another process's
// would.
func holdAsAnotherProcess(t *testing.T, dir string) (exit func()) {
	t.Helper()
	f, err := os.Open(dir)
	require.NoError(t, err)
	require.NoError(t, unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB))
	t.Cleanup(func() { _ = f.Close() })
	return func() { _ = f.Close() }
}

func assertNothingMovedAside(t *testing.T, dir string) {
	t.Helper()
	aside, _ := filepath.Glob(dir + movedAsideSuffix + "*")
	assert.Empty(t, aside, "nothing was moved aside")
}

// A mover can win the exclusive lock after trust was established but before
// the daemon takes its shared hold. Preparation must then fail closed.
func TestEnsureCredScratch_RejectsAnExclusiveMover(t *testing.T) {
	dir, record := scratchAt(t)
	require.NoError(t, ensureCredScratchAt(dir, record))
	releaseHeldScratch()
	fi := lstat(t, dir)
	require.True(t, credScratchTrusted(dir, fi, record))
	release, err := lockToMove(dir, fi)
	require.NoError(t, err)
	defer release()

	require.ErrorIs(t, ensureCredScratchAt(dir, record), unix.EWOULDBLOCK)
	assert.Nil(t, scratchState.held, "preparation must not succeed without a hold")
}

// The mover may also finish its rename and release the exclusive lock after
// the holder opens the inode. A shared lock on that old inode is not enough.
func TestHoldScratch_RejectsAnInodeMovedBeforeLocking(t *testing.T) {
	for _, replacement := range []bool{false, true} {
		t.Run(strconv.FormatBool(replacement), func(t *testing.T) {
			dir, record := scratchAt(t)
			require.NoError(t, ensureCredScratchAt(dir, record))
			releaseHeldScratch()
			fi := lstat(t, dir)
			f, err := os.Open(dir)
			require.NoError(t, err)
			t.Cleanup(func() { _ = f.Close() })

			require.NoError(t, moveAside(dir, fi))
			if replacement {
				require.NoError(t, os.Mkdir(dir, 0o700))
			}
			require.Error(t, holdScratchFile(dir, identity(fi), f))
			assert.Nil(t, scratchState.held)
			_, err = f.Stat()
			require.ErrorIs(t, err, os.ErrClosed, "failed hold releases its descriptor")
		})
	}
}

func TestEnsureCredScratch_MakesItPrivateAndRecordsIt(t *testing.T) {
	dir, record := scratchAt(t)
	require.NoError(t, ensureCredScratchAt(dir, record))
	fi, err := os.Lstat(dir)
	require.NoError(t, err)
	assert.True(t, fi.IsDir())
	assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
	raw, err := os.ReadFile(record)
	require.NoError(t, err)
	assert.Equal(t, identity(fi)+"\n", string(raw))
}

// R2.B3: a real directory of the daemon's user there is not trusted for that:
// one an older daemon's credentials-none command made, with its contents, is
// moved aside, and the credentialed commands get a fresh, empty one.
func TestEnsureCredScratch_ReplacesADirectoryNoVersion2DaemonMade(t *testing.T) {
	dir, record := scratchAt(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "pr-fix"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pr-fix", "run.sh"), []byte("planted"), 0o700))

	require.NoError(t, ensureCredScratchAt(dir, record))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "the planted contents are not in the scratch credentialed commands use")
	aside, _ := filepath.Glob(dir + ".untrusted-*")
	require.Len(t, aside, 1, "kept for inspection")
	assert.FileExists(t, filepath.Join(aside[0], "pr-fix", "run.sh"))
}

// The one it made and recorded is kept, contents and all: a credentialed
// step's scratch survives the next command and a daemon restart.
func TestEnsureCredScratch_KeepsTheOneItRecorded(t *testing.T) {
	dir, record := scratchAt(t)
	require.NoError(t, ensureCredScratchAt(dir, record))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "step"), []byte("mine"), 0o600))
	scratchState.made = "" // a restarted daemon: only the record remains
	require.NoError(t, os.Chmod(dir, 0o755))

	require.NoError(t, ensureCredScratchAt(dir, record))
	got, err := os.ReadFile(filepath.Join(dir, "step"))
	require.NoError(t, err)
	assert.Equal(t, "mine", string(got))
	fi, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm(), "and tightened")
}

// A directory put where the recorded one was is not it, when it is older than
// the record: one a command could have made before the daemon hid the path.
func TestEnsureCredScratch_ReplacesADirectorySwappedInForTheRecordedOne(t *testing.T) {
	dir, record := scratchAt(t)
	planted := dir + ".planted"
	require.NoError(t, os.MkdirAll(planted, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(planted, "planted"), nil, 0o600))
	require.NoError(t, ensureCredScratchAt(dir, record))
	later := time.Now().Add(time.Second) // the record is newer than the planted directory
	require.NoError(t, os.Chtimes(record, later, later))
	require.NoError(t, os.Rename(dir, dir+".gone"))
	require.NoError(t, os.Rename(planted, dir))

	require.NoError(t, ensureCredScratchAt(dir, record))
	assert.NoFileExists(t, filepath.Join(dir, "planted"))
}

// control-plane#5206: two daemons on one home, each with its own data
// directory and record, replaced each other's scratch at every credentialed
// command, and a pnpm install from the copy store in it lost its files
// mid-install. A scratch another daemon made after this daemon's record is
// kept, contents and all: only the first start of a daemon with no record
// moves one aside, and only once no running daemon holds it.
func TestEnsureCredScratch_KeepsTheScratchAnotherDaemonMadeAfterItsRecord(t *testing.T) {
	dir, recordA := scratchAt(t)
	recordB := filepath.Join(t.TempDir(), credScratchRecordName)
	require.NoError(t, ensureCredScratchAt(dir, recordA))
	if _, ok := birthTime(dir, lstat(t, dir)); !ok {
		t.Skip("the filesystem keeps no birth time")
	}
	earlier := time.Now().Add(-time.Second) // A's record is older than what B makes
	require.NoError(t, os.Chtimes(recordA, earlier, earlier))

	scratchState.made = ""
	require.ErrorIs(t, ensureCredScratchAt(dir, recordB), errScratchHeld, "B starts with no record while A runs: A's stays")
	releaseHeldScratch() // A exits
	require.NoError(t, ensureCredScratchAt(dir, recordB), "then B replaces A's")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pnpm-store-file"), []byte("B's"), 0o600))
	made := identity(lstat(t, dir))

	for range 3 {
		scratchState.made = ""
		require.NoError(t, ensureCredScratchAt(dir, recordA), "A keeps B's")
		scratchState.made = ""
		require.NoError(t, ensureCredScratchAt(dir, recordB), "B keeps its own")
	}
	assert.Equal(t, made, identity(lstat(t, dir)))
	got, err := os.ReadFile(filepath.Join(dir, "pnpm-store-file"))
	require.NoError(t, err)
	assert.Equal(t, "B's", string(got))
	aside, _ := filepath.Glob(dir + movedAsideSuffix + "*")
	assert.Len(t, aside, 1, "only B's first start moved one aside")
}

func lstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Lstat(path)
	require.NoError(t, err)
	return fi
}

// Without a data directory, only what this process made is trusted: it makes
// the scratch where there is none and keeps it.
func TestEnsureCredScratch_WithoutARecordTrustsOnlyWhatThisProcessMade(t *testing.T) {
	dir, _ := scratchAt(t)
	require.NoError(t, ensureCredScratchAt(dir, ""))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mine"), nil, 0o600))
	require.NoError(t, ensureCredScratchAt(dir, ""))
	assert.FileExists(t, filepath.Join(dir, "mine"))
}

// #2823: a process with no data directory (a test binary an agent runs) found
// the daemon's recorded scratch, could not see the record, and moved it aside;
// the daemon then moved the replacement aside in turn, hundreds of times a
// day. Now it leaves a scratch it did not make alone, contents and all, and
// trusts it no more than before: an error, so its command gets no signal.
func TestEnsureCredScratch_WithoutARecordLeavesAScratchItDidNotMake(t *testing.T) {
	dir, record := scratchAt(t)
	require.NoError(t, ensureCredScratchAt(dir, record)) // the daemon's
	require.NoError(t, os.WriteFile(filepath.Join(dir, "step"), []byte("daemon's"), 0o600))
	scratchState.made = "" // another process: no record, nothing made

	require.ErrorIs(t, ensureCredScratchAt(dir, ""), errScratchNotMade)

	got, err := os.ReadFile(filepath.Join(dir, "step"))
	require.NoError(t, err)
	assert.Equal(t, "daemon's", string(got))
	aside, _ := filepath.Glob(dir + movedAsideSuffix + "*")
	assert.Empty(t, aside, "nothing was moved aside")
	require.NoError(t, ensureCredScratchAt(dir, record), "the daemon still trusts its own")
}

// Reliant bug b23fdd37: a scratch another running process holds is never
// moved aside, even by a daemon that does not trust it (one starting with no
// record): a credentialed step of that process is using it, a pipeline's slot
// leases and tmp.* directories with it.
func TestEnsureCredScratch_LeavesAScratchARunningProcessHolds(t *testing.T) {
	dir, recordA := scratchAt(t)
	require.NoError(t, ensureCredScratchAt(dir, recordA))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "slots"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "slots", "lease"), []byte("A's step"), 0o600))
	made := identity(lstat(t, dir))
	releaseHeldScratch()
	scratchState.made = ""
	exitA := holdAsAnotherProcess(t, dir) // A, still running

	recordB := filepath.Join(t.TempDir(), credScratchRecordName)
	for range 3 {
		require.ErrorIs(t, ensureCredScratchAt(dir, recordB), errScratchHeld)
	}
	assert.Equal(t, made, identity(lstat(t, dir)))
	assert.FileExists(t, filepath.Join(dir, "slots", "lease"))
	assertNothingMovedAside(t, dir)
	assert.NoFileExists(t, recordB, "nothing recorded")

	exitA()
	require.NoError(t, ensureCredScratchAt(dir, recordB))
	assert.NotEqual(t, made, identity(lstat(t, dir)), "once A has exited it is replaced, as before")
}

// Reliant bug b23fdd37: a test that ran a daemon in its process left the
// daemon's data directory set after removing it, and under the host's home
// every credentialed command of that process moved the host daemon's scratch
// aside (the record could not be read, nor written, so it trusted nothing,
// not even what it made). A record in a data directory that is gone is no
// record: the process makes nothing and moves nothing. The host daemon here
// holds nothing, as a 1.60.0 daemon does not.
func TestEnsureCredScratch_ARecordWhoseDataDirectoryIsGoneMovesNothing(t *testing.T) {
	dir, hostRecord := scratchAt(t)
	require.NoError(t, ensureCredScratchAt(dir, hostRecord))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "step"), []byte("host's"), 0o600))
	made := identity(lstat(t, dir))
	releaseHeldScratch()
	scratchState.made = "" // the test process

	gone := filepath.Join(t.TempDir(), "removed-data-dir", credScratchRecordName)
	for range 3 {
		require.ErrorIs(t, ensureCredScratchAt(dir, gone), errScratchNotMade)
	}
	assert.Equal(t, made, identity(lstat(t, dir)))
	got, err := os.ReadFile(filepath.Join(dir, "step"))
	require.NoError(t, err)
	assert.Equal(t, "host's", string(got))
	assertNothingMovedAside(t, dir)
	require.NoError(t, ensureCredScratchAt(dir, hostRecord), "the host daemon still trusts its own")
}

// What is moved aside is kept for inspection for a day, then pruned; nothing
// else beside the scratch is touched, and a moved-aside link is unlinked, not
// followed.
func TestPruneMovedAside_RemovesOnlyExpiredMovedAsideEntries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".reliant", "cred-scratch")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	now := time.Now()
	stamp := func(at time.Time) string { return dir + movedAsideSuffix + strconv.FormatInt(at.UnixNano(), 10) }

	old := stamp(now.Add(-25 * time.Hour))
	require.NoError(t, os.MkdirAll(filepath.Join(old, "pr-fix"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(old, "pr-fix", "run.sh"), nil, 0o600))
	target := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), nil, 0o600))
	oldLink := stamp(now.Add(-48 * time.Hour))
	require.NoError(t, os.Symlink(target, oldLink))
	recent := stamp(now.Add(-time.Hour))
	require.NoError(t, os.Mkdir(recent, 0o700))
	unrelated := []string{dir + movedAsideSuffix + "notatime", filepath.Join(filepath.Dir(dir), "other.untrusted-1")}
	for _, p := range unrelated {
		require.NoError(t, os.Mkdir(p, 0o700))
	}

	removed, err := pruneMovedAsideAt(dir, now, movedAsideRetention)
	require.NoError(t, err)

	assert.Equal(t, 2, removed)
	assert.NoDirExists(t, old)
	assert.NoFileExists(t, oldLink)
	assert.FileExists(t, filepath.Join(target, "keep"), "the link was not followed")
	assert.DirExists(t, recent, "kept for inspection for a day")
	assert.DirExists(t, dir, "the scratch itself")
	for _, p := range unrelated {
		assert.DirExists(t, p)
	}
}

func TestPruneMovedAside_NoParentIsNothingToDo(t *testing.T) {
	removed, err := pruneMovedAsideAt(filepath.Join(t.TempDir(), "absent", "cred-scratch"), time.Now(), movedAsideRetention)
	require.NoError(t, err)
	assert.Zero(t, removed)
}

// R2.B4: the scratch is made only for a credentialed command where the sandbox
// is in force, and a scratch that cannot be made means no signal: a step that
// needs version 2 fails closed rather than trust a scratch that is not there.
func TestWrap_TheScratchIsMadeOnlyWhereTheSandboxIsInForce(t *testing.T) {
	testkit.Slow(t, "probes the sandbox with real user, mount and PID namespaces")
	requireSandbox(t)
	envOf := func(t *testing.T) []string {
		t.Helper()
		cmd := exec.Command("true")
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		require.Empty(t, Wrap(cmd, "inherit", Writable{}))
		return cmd.Env
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	disabled.Store(true)
	env := envOf(t)
	disabled.Store(false)
	assert.NoDirExists(t, filepath.Join(home, CredScratchRel), "not where the sandbox is off")
	assert.NotContains(t, env, SignalEnv+"=2")

	env = envOf(t)
	assert.DirExists(t, filepath.Join(home, CredScratchRel))
	assert.Contains(t, env, SignalEnv+"=2")

	blockedHome := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(blockedHome, ".reliant"), nil, 0o600))
	t.Setenv("HOME", blockedHome)
	assert.NotContains(t, envOf(t), SignalEnv+"=2", "a scratch it cannot make: no signal")
}

// A link planted where the scratch goes is moved aside, never followed.
func TestEnsureCredScratch_MovesAPlantedLinkAside(t *testing.T) {
	dir, record := scratchAt(t)
	elsewhere := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o755))
	require.NoError(t, os.Symlink(elsewhere, dir))

	require.NoError(t, ensureCredScratchAt(dir, record))
	fi, err := os.Lstat(dir)
	require.NoError(t, err)
	assert.True(t, fi.IsDir(), "a real directory now")
	entries, err := os.ReadDir(elsewhere)
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing was written through the link")
}

// Reliant bug b23fdd37, end to end through Wrap: a daemon a test started in
// its process, under a home whose scratch belongs to the machine's daemon,
// never moves that scratch aside, whether the test removed the daemon's data
// directory (the leak that moved cicd's aside twelve times in one release
// gate) or left it there (a fresh daemon) while the machine's daemon runs and
// holds it. Its credentialed commands get no signal instead.
func TestWrap_ATestDaemonNeverMovesAsideTheScratchOfALiveDaemon(t *testing.T) {
	requireSandbox(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	scratchAt(t) // this process has made and holds nothing
	dir := filepath.Join(home, CredScratchRel)
	prevDataDir := daemonpolicy.DaemonDataDir()
	t.Cleanup(func() { daemonpolicy.SetDaemonDataDir(prevDataDir) })

	// The machine's daemon's scratch, recorded in its own data directory, with
	// a step's lease in it.
	require.NoError(t, ensureCredScratchAt(dir, filepath.Join(t.TempDir(), credScratchRecordName)))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "slots"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "slots", "lease"), []byte("step"), 0o600))
	made := identity(lstat(t, dir))
	releaseHeldScratch()
	scratchState.made = ""

	wrapInherit := func(t *testing.T) {
		t.Helper()
		for range 3 {
			cmd := exec.Command("true")
			cmd.Env = []string{"PATH=/usr/bin:/bin"}
			require.Empty(t, Wrap(cmd, "inherit", Writable{}))
			assert.NotContains(t, cmd.Env, SignalEnv+"=2", "a scratch it may not use: no signal")
		}
		assert.Equal(t, made, identity(lstat(t, dir)), "the machine's daemon's scratch is where it was")
		assert.FileExists(t, filepath.Join(dir, "slots", "lease"))
		assertNothingMovedAside(t, dir)
	}
	t.Run("the test removed the daemon's data directory", func(t *testing.T) {
		daemonpolicy.SetDaemonDataDir(filepath.Join(t.TempDir(), "removed"))
		wrapInherit(t)
	})
	t.Run("a fresh daemon while the machine's daemon holds its scratch", func(t *testing.T) {
		holdAsAnotherProcess(t, dir)
		daemonpolicy.SetDaemonDataDir(t.TempDir())
		wrapInherit(t)
	})
}
