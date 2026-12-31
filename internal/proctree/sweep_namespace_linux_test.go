// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// holderEnv makes the test binary a daemon that has prepared a command and not
// started it: it holds a cgroup in the directory the variable names, prints its
// path and waits to be killed.
const holderEnv = "PROCTREE_TEST_HOLDER"

func holdAsAnotherDaemon(dir string) {
	l := &Limiter{commands: dir}
	prepared := filepath.Join(dir, fmt.Sprintf("%s%d-%d", cmdPrefix, os.Getpid(), 0))
	if _, err := l.hold(prepared); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println(prepared)
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

// sweeperEnv makes the test binary a daemon that starts: it sweeps the
// directory the variable names as New does, and says whether it could see the
// process sweepOwnerEnv names.
const (
	sweeperEnv    = "PROCTREE_TEST_SWEEPER"
	sweepOwnerEnv = "PROCTREE_TEST_SWEEP_OWNER"
)

func sweepAsAnotherDaemon(dir string) {
	owner, err := strconv.Atoi(os.Getenv(sweepOwnerEnv))
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println("owner visible:", !errors.Is(unix.Kill(owner, 0), unix.ESRCH))
	sweep(dir, false)
	os.Exit(0)
}

// startAnotherDaemonOver runs sweepAsAnotherDaemon over dir in a pid namespace
// of its own, as a daemon started inside a `credentials: none` command is: it
// writes the same cgroups and cannot see this process.
func startAnotherDaemonOver(t *testing.T, dir string) {
	t.Helper()
	skipWithoutUserNamespaces(t)
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), sweeperEnv+"="+dir, sweepOwnerEnv+"="+strconv.Itoa(os.Getpid()))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the other daemon: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "owner visible: false") {
		t.Skipf("pid %d names a process in the new namespace too: %s", os.Getpid(), out)
	}
}

// A daemon that starts in another pid namespace leaves the cgroup of a command
// this process has prepared and not started yet. Plain directories stand in
// for cgroups.
func TestADaemonInAnotherPidNamespaceSparesHeldCgroups(t *testing.T) {
	dir := t.TempDir()
	l := &Limiter{commands: dir}
	prepared := filepath.Join(dir, fmt.Sprintf("%s%d-%d", cmdPrefix, os.Getpid(), 0))
	if _, err := l.hold(prepared); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.drop(prepared) })
	startAnotherDaemonOver(t, dir)
	if _, err := os.Stat(prepared); err != nil {
		t.Fatalf("a daemon in another pid namespace removed the cgroup of a command not yet started: %v", err)
	}
}

// The same with a real cgroup, made by Prepare.
func TestADaemonInAnotherPidNamespaceSparesAPreparedCommandsCgroup(t *testing.T) {
	testkit.Slow(t, "starts real processes in new namespaces and cgroups")
	l := cgroupLimiter(t, 30, 1000)
	tree := l.Prepare(exec.Command("true"), Owner{})
	t.Cleanup(func() { tree.Started(0) })
	if tree.Cgroup() == "" {
		t.Fatal("a prepared command has no cgroup")
	}
	startAnotherDaemonOver(t, l.commands)
	if _, err := os.Stat(tree.Cgroup()); err != nil {
		t.Fatalf("a daemon in another pid namespace removed the cgroup of a command not yet started: %v", err)
	}
}

// The cgroup of a daemon that died before it started its command is a leftover
// like any other: the kernel frees the lock with the process, and the next
// daemon's sweep takes it, in the same pid namespace or in another.
func TestSweepTakesTheHeldCgroupOfADaemonThatDied(t *testing.T) {
	for name, sweepIt := range map[string]func(*testing.T, string){
		"same namespace":    func(_ *testing.T, dir string) { sweep(dir, false) },
		"another namespace": startAnotherDaemonOver,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			holder := exec.Command(os.Args[0])
			holder.Env = append(os.Environ(), holderEnv+"="+dir)
			stdin, err := holder.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := holder.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := holder.Start(); err != nil {
				t.Fatal(err)
			}
			kill := sync.OnceFunc(func() {
				_ = holder.Process.Kill()
				_ = holder.Wait()
				_ = stdin.Close()
			})
			t.Cleanup(kill)
			line, err := bufio.NewReader(stdout).ReadString('\n')
			prepared := strings.TrimSpace(line)
			if err != nil || filepath.Dir(prepared) != dir {
				t.Fatalf("the holder: %q, %v", line, err)
			}

			sweepIt(t, dir)
			if _, err := os.Stat(prepared); err != nil {
				t.Fatalf("the sweep took the cgroup of a daemon that still runs: %v", err)
			}
			kill()
			sweepIt(t, dir)
			if _, err := os.Stat(prepared); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the sweep left the cgroup of a daemon that died: %v", err)
			}
		})
	}
}

// A sweep that meets a cgroup between its creation and its lock takes it, and
// makeLocked makes it again: what it returns is there and locked. Only a sweep
// that kept the lock for as long as makeLocked tries for it may still take what
// was returned, and it is no error either: a loaded machine can stop a sweep
// at any point.
func TestMakeLockedOutlivesASweepBeforeTheLock(t *testing.T) {
	dir := t.TempDir()
	const tries = (makeLockedTries - 1) * time.Millisecond
	// The rounds after the first 500 meet a sweep that is slow to let go.
	for i := range 540 {
		cg := filepath.Join(dir, strconv.Itoa(i))
		hold := time.Duration(max(0, i-500)) * tries / 20
		swept := make(chan time.Duration, 1)
		ready := make(chan struct{})
		go func() {
			close(ready)
			for range 1000 {
				if _, err := os.Stat(cg); err == nil {
					began := time.Now()
					if fd, err := unix.Open(cg, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err == nil {
						if unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) == nil {
							time.Sleep(hold)
						}
						retireOpened(fd, cg)
						_ = unix.Close(fd)
					}
					swept <- time.Since(began)
					return
				}
			}
			swept <- 0
		}()
		<-ready
		fd, err := makeLocked(cg)
		if err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
		took := <-swept
		if took >= tries {
			_ = unix.Close(fd)
			_ = os.Remove(cg)
			continue
		}
		if !isDir(fd, cg) {
			t.Fatalf("round %d: the cgroup makeLocked returned is not at its path, after a sweep of %v", i, took)
		}
		if retire(cg) {
			t.Fatalf("round %d: a sweep took a cgroup makeLocked had returned, after a sweep of %v", i, took)
		}
		_ = unix.Close(fd)
		if !retire(cg) {
			t.Fatalf("round %d: a sweep left an empty cgroup nobody holds", i)
		}
	}
}

// The lock ends when the command has started: its slot wrapper waits for the
// same one (internal/heavyjob, lockCgroup), and would wait for ever.
func TestAStartedCommandsCgroupIsUnlocked(t *testing.T) {
	testkit.Slow(t, "starts a real process in a cgroup")
	l := cgroupLimiter(t, 30, 1000)
	cmd := exec.Command("cat")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	tree := l.Prepare(cmd, Owner{})
	t.Cleanup(tree.Release)
	if tree.Cgroup() == "" {
		t.Fatal("a prepared command has no cgroup")
	}
	if err := tryLock(t, tree.Cgroup()); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("locking a prepared command's cgroup: %v, want it taken", err)
	}
	if err := tree.Start(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	if err := tryLock(t, tree.Cgroup()); err != nil {
		t.Fatalf("locking a started command's cgroup: %v, want it free", err)
	}
}

// tryLock takes and frees the flock on dir, without waiting.
func tryLock(t *testing.T, dir string) error {
	t.Helper()
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}
