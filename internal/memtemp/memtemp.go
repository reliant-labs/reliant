// Copyright (c) 2025 Reliant Labs

// Package memtemp gives a test a temporary directory in memory (tmpfs) when the
// machine has one, so the fsyncs the code under test makes cost nothing.
//
// WHY. Credential stores and the prove_test journal fsync every write, as they
// must: a credential or a journal entry that is not durable is lost on a crash.
// In a test that durability buys nothing, and on a shared disk it costs
// seconds. The test lanes run ~100 packages at once on the one disk every agent
// on the machine writes to, and a single fsync there was measured at 0.4-0.8s,
// with a test's few fsyncs summing to 8-70s under load (cmd/reliant/cmd's auth
// tests, internal/llm/tools' prove_test tests, 2026-10-22). That pushed whole
// packages past their 60s `-short` budget. On tmpfs an fsync returns at once.
//
// Where there is no tmpfs (macOS), or it is nearly full, Dir is t.TempDir().
//
// LEAKS. t.Cleanup removes the directory, but it does not run when a test
// binary panics on its -timeout or is killed, and a directory left in tmpfs
// holds memory. Each directory therefore carries its process's pid namespace
// and pid, and the first Dir of a process removes the directories of processes
// that are gone. It never touches a directory of a live process, or anything
// not made here.
//
// The namespace matters: /dev/shm is shared by every pid namespace on the
// machine (each agent sandbox is one), and a pid from another namespace reads
// as dead from this one. Reaping by pid alone let a test started in a sandbox
// delete the release gate's live credentials directory mid-test, failing
// cmd/reliant/cmd's TestAuthStatus_SaysWhenTheLoginCannotManageMachines with
// "not logged in" (RC set v1.57.0-rc.3). So a directory is reaped by pid only
// from its own namespace; any other, and one named before the namespace was
// (prefix + pid), only once it has gone untouched for staleAfter.
//
// Test-only by intent: nothing outside _test.go files imports it.
//
//forge:exclude-contract: test-only: hands tests a tmpfs temp directory and reaps the ones dead test processes left; imported only by _test.go files
package memtemp

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// root is where the tmpfs directories go; a var so tests can point it at a
// directory of their own.
var root = "/dev/shm"

const (
	prefix = "reliant-memtemp-"
	// minFree is the tmpfs space Dir wants before using it: tests write
	// kilobytes, and a nearly full /dev/shm belongs to someone else's need.
	minFree = 64 << 20
	// staleAfter is how long a directory Dir cannot judge by pid (another pid
	// namespace's, or a legacy name's) must go unmodified before Reap removes
	// it. No test runs for a day.
	staleAfter = 24 * time.Hour
)

// pidNamespace names this process's pid namespace ("4026531836"), or "0"
// where the system has none to name: every process there shares one.
func pidNamespace() string {
	link, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return "0"
	}
	ino := strings.TrimSuffix(strings.TrimPrefix(link, "pid:["), "]")
	if _, err := strconv.ParseUint(ino, 10, 64); err != nil {
		return "0"
	}
	return ino
}

var reapOnce sync.Once

// Dir returns a new empty directory for t, in tmpfs when this machine has
// room in one, removed when t finishes.
func Dir(t testing.TB) string {
	t.Helper()
	if !usable(root) {
		return t.TempDir()
	}
	reapOnce.Do(func() { Reap(root) })
	// The namespace leads the name so an older Reap, which reads the pid as
	// the first field, never parses one and so never removes it.
	dir, err := os.MkdirTemp(root, prefix+"ns"+pidNamespace()+"-"+strconv.Itoa(os.Getpid())+"-")
	if err != nil {
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// Reap removes the directories Dir made under dir for processes that are no
// longer running, and returns what it removed. A directory whose name does not
// carry Dir's prefix is never touched; one from another pid namespace, or
// named before Dir recorded the namespace, is removed only once stale.
func Reap(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	ns := pidNamespace()
	var removed []string
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok || !e.IsDir() {
			continue
		}
		if !gone(e, rest, ns) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if os.RemoveAll(path) == nil {
			removed = append(removed, path)
		}
	}
	return removed
}

// gone reports whether the process that made e (its name less prefix is rest)
// has finished with it: its pid is dead in this namespace, or e is stale.
func gone(e os.DirEntry, rest, ns string) bool {
	if nsPID, ok := strings.CutPrefix(rest, "ns"); ok {
		owner, pidText, _ := strings.Cut(nsPID, "-")
		pidText, _, ok = strings.Cut(pidText, "-")
		pid, err := strconv.Atoi(pidText)
		if !ok || err != nil || pid <= 0 {
			return false
		}
		if owner == ns {
			return !alive(pid)
		}
	} else {
		pidText, _, ok := strings.Cut(rest, "-")
		if pid, err := strconv.Atoi(pidText); !ok || err != nil || pid <= 0 {
			return false
		}
	}
	info, err := e.Info()
	return err == nil && time.Since(info.ModTime()) > staleAfter
}
