// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestCloneIntoCgroupFailureClassification(t *testing.T) {
	cmd := sandboxLike()
	cmd.SysProcAttr.UseCgroupFD = true
	tree := &Tree{dir: t.TempDir()}
	for _, errno := range []syscall.Errno{syscall.EINVAL, syscall.EPERM, syscall.EBUSY, syscall.ENOSYS, syscall.EOPNOTSUPP, syscall.EAGAIN} {
		if !tree.cloneIntoCgroupFailed(cmd, &os.PathError{Op: "fork/exec", Path: cmd.Path, Err: errno}) {
			t.Errorf("did not recognize possible clone refusal %v", errno)
		}
	}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, exec.ErrNotFound, syscall.ENOENT, syscall.ENOTDIR, syscall.EACCES, syscall.ENOMEM} {
		if tree.cloneIntoCgroupFailed(cmd, err) {
			t.Errorf("unrelated failure %v was classified as a clone refusal", err)
		}
	}
}

func TestFailedSandboxStartDoesNotDisableLaterCgroups(t *testing.T) {
	testkit.Slow(t, "starts real processes in new namespaces and cgroups")
	skipWithoutUserNamespaces(t)
	l := weightedLimiter(t)
	t.Cleanup(func() { cloneIntoCgroupRefused.Store(false) })
	for _, name := range []string{"cancelled", "missing executable", "missing directory", "failed retry"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cmd := sandboxLike()
			switch name {
			case "cancelled":
				attrs := cmd.SysProcAttr
				cmd = exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...)
				cmd.SysProcAttr = attrs
				cancel()
			case "missing executable", "failed retry":
				cmd.Path = filepath.Join(t.TempDir(), "absent")
			case "missing directory":
				cmd.Dir = filepath.Join(t.TempDir(), "absent")
			}
			tree := l.Prepare(cmd, Owner{})
			defer tree.Release()
			if tree.Cgroup() == "" {
				t.Fatal("missing initial cgroup")
			}
			if name == "failed retry" {
				// CLONE_THREAD without CLONE_SIGHAND yields EINVAL, with or
				// without a cgroup. A failed equivalent retry proves no capability.
				cmd.SysProcAttr.Cloneflags |= syscall.CLONE_THREAD
			}
			if err := tree.Start(ctx, cmd); err == nil {
				_ = cmd.Wait()
				t.Fatal("invalid command unexpectedly started")
			}
			if cloneIntoCgroupRefused.Load() {
				t.Fatal("failed command disabled subsequent cgroups")
			}
			if _, _, next := runIn(t, l, sandboxLike(), Owner{CPUWeight: 600}); next.Cgroup() == "" {
				t.Fatal("later sandboxed command lost its cgroup")
			}
		})
	}
}
