// Copyright (c) 2025 Reliant Labs

// Package testdocker labels the containers a test starts with the test
// process that owns them, so a host reaper can remove what a killed run left
// behind.
//
// WHY. A test's cleanup (t.Cleanup, TestMain after m.Run) does not run when
// its binary is killed: a `go test -timeout` panic, SIGKILL, `timeout -k`, an
// agent session ending. On 2026-12-17 eight ClickHouse containers from
// internal/dashspeccontract had run on cicd for 4-5 days at ~70% CPU and
// 5.6 GiB, and nothing could prove their owner gone. Labelled with Labels,
// such a container names its owner, and control-plane's disk janitor
// force-removes it once that process is provably dead.
//
// The label keys and value formats are a contract shared with forge and
// control-plane (control-plane internal/testdocker/owner.go); the janitor's
// one rule matches any container carrying LabelOwnerPID, whatever repo made
// it. Change them only together with those.
//
// Test-only by intent: only _test.go files import it.
//
//forge:exclude-contract: test-only helper imported by _test.go files; `docker run` label flags over /proc, nothing to mock
package testdocker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// LabelTest marks a test's container; its value names the suite.
	LabelTest = "forge.test"
	// LabelOwnerHost is the owner's kernel boot id and pid namespace:
	// "<boot_id>/pid:[<inode>]".
	LabelOwnerHost = "forge.test.owner.host"
	// LabelOwnerPID is the owner's pid, in decimal.
	LabelOwnerPID = "forge.test.owner.pid"
	// LabelOwnerStart is the owner's start time, field 22 of /proc/<pid>/stat.
	LabelOwnerStart = "forge.test.owner.start"
)

// Labels is the `docker run` flags marking a container as suite's, owned by
// this process. Where /proc cannot say who this process is (not Linux), the
// owner labels are omitted: nothing then proves the owner gone, so no reaper
// removes the container by owner.
func Labels(suite string) []string {
	f := []string{"--label", LabelTest + "=" + suite}
	for _, kv := range ownerLabels() {
		f = append(f, "--label", kv)
	}
	return f
}

// RemoveOwnOnSignal makes an interrupted run (SIGINT, SIGTERM, SIGHUP)
// force-remove the containers it labelled for suite before it exits with 128
// plus the signal: TestMain's cleanup and t.Cleanup do not run on a signal. A
// SIGKILL or a `go test -timeout` panic still skips it; the owner labels are
// what lets a host reaper remove those. Cleanup gets at most three seconds,
// even if Docker is unresponsive. Call it from TestMain.
func RemoveOwnOnSignal(suite string) {
	removeOwnOnSignal(suite, func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 3*time.Second)
	})
}

func removeOwnOnSignal(suite string, shutdownContext func() (context.Context, context.CancelFunc)) {
	filters := []string{"--filter", "label=" + LabelTest + "=" + suite}
	owner := ownerLabels()
	if owner == nil {
		return // nothing proves which containers are ours
	}
	for _, kv := range owner {
		filters = append(filters, "--filter", "label="+kv)
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		sig := <-ch
		ctx, cancel := shutdownContext()
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			out, _ := exec.CommandContext(ctx, "docker", append([]string{"ps", "-aq"}, filters...)...).Output()
			if ids := strings.Fields(string(out)); len(ids) > 0 {
				_ = exec.CommandContext(ctx, "docker", append([]string{"rm", "-fv"}, ids...)...).Run()
				fmt.Fprintf(os.Stderr, "testdocker: interrupted; removed this run's %s containers: %v\n", suite, ids)
			}
		}()
		// Even a child retaining stdout or a blocked diagnostic must not
		// keep the interrupted test process alive past the shared deadline.
		select {
		case <-done:
		case <-ctx.Done():
		}
		code := 1
		if s, ok := sig.(syscall.Signal); ok {
			code = 128 + int(s)
		}
		os.Exit(code)
	}()
}

// ownerLabels is the owner labels as key=value, or nil where /proc cannot say.
func ownerLabels() []string {
	host, ok := hostKey()
	if !ok {
		return nil
	}
	pid := os.Getpid()
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return nil
	}
	start, err := parseStatStart(string(stat))
	if err != nil {
		return nil
	}
	return []string{LabelOwnerHost + "=" + host, LabelOwnerPID + "=" + strconv.Itoa(pid), LabelOwnerStart + "=" + start}
}

// hostKey names the process table a pid belongs to: the kernel's boot id plus
// the pid namespace.
func hostKey() (string, bool) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", false
	}
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(boot)) + "/" + ns, true
}

// parseStatStart reads field 22 (starttime) of a /proc/<pid>/stat line. The
// comm field before it may hold spaces and parentheses, so fields are counted
// after the last ')'.
func parseStatStart(stat string) (string, error) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return "", errors.New("testdocker: unreadable /proc stat")
	}
	// After ')': field 3 (state) onward, so starttime (22) is index 19.
	f := strings.Fields(stat[i+1:])
	if len(f) < 20 {
		return "", errors.New("testdocker: short /proc stat")
	}
	return f[19], nil
}
