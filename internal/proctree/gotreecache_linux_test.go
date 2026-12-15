// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const (
	forgeProg = "/usr/local/libexec/forge-cache/forge cache prog --trusted /var/cache/workspace/go-build-trusted"
	agentID   = "3b68c6a9-917d-5fcf-82ef-caad4a2803b6"
	chatID    = "4d6e6e12-6c8c-5293-89be-271c3ea2b0a0"
)

// goTreeMachine is a home with a worktree root, a scratch root and a shared
// GOCACHE, and the daemon's own GOCACHE pointing at it.
type goTreeMachine struct {
	home, worktrees, scratch, shared string
}

func newGoTreeMachine(t *testing.T) goTreeMachine {
	t.Helper()
	root := t.TempDir()
	m := goTreeMachine{
		home:      filepath.Join(root, "home"),
		worktrees: filepath.Join(root, "home", ".reliant", "worktrees"),
		scratch:   filepath.Join(root, "home", ".reliant", "scratch"),
		shared:    filepath.Join(root, "cache", "go-build"),
	}
	for _, d := range []string{
		filepath.Join(m.worktrees, "reliant-labs", "wt-one", "reliant", "internal"),
		filepath.Join(m.worktrees, "reliant-labs", "wt-two", "reliant"),
		filepath.Join(m.scratch, chatID, agentID, "clone"),
		filepath.Join(m.scratch, chatID, "notes"),
		filepath.Join(root, "elsewhere"),
		m.shared,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GOCACHE", m.shared)
	return m
}

func (m goTreeMachine) limiter(t *testing.T, goTreeCache string) *Limiter {
	t.Helper()
	return New(Config{CgroupRoot: "-", GoTreeCache: goTreeCache, WorktreeRoots: []string{m.worktrees}, ScratchRoots: []string{m.scratch}})
}

// env is a command's environment: no go env file, its own GOTMPDIR (so
// Prepare makes no root), and the given extras.
func (m goTreeMachine) env(extra ...string) []string {
	return append([]string{"HOME=" + m.home, "GOENV=off", "GOTMPDIR=" + m.home, "GOCACHE=" + m.shared}, extra...)
}

// prepare prepares a command in dir with env and returns the GOCACHE it was
// given, "" when Prepare set none.
func prepare(t *testing.T, l *Limiter, dir string, env []string) string {
	t.Helper()
	cmd := exec.Command("true")
	cmd.Dir, cmd.Env = dir, append([]string(nil), env...)
	l.Prepare(cmd, Owner{})
	if len(cmd.Env) == len(env) {
		return ""
	}
	return lastEnv(cmd.Env[len(env):], "GOCACHE")
}

func TestPrepare_GivesTransientTreesTheirOwnGoCacheOverlay(t *testing.T) {
	m := newGoTreeMachine(t)
	l := m.limiter(t, "on")
	env := m.env("GOCACHEPROG=" + forgeProg)
	trees := filepath.Join(filepath.Dir(m.shared), GoTreeCachesDirName)
	for _, tc := range []struct{ name, dir, tree string }{
		{"worktree", filepath.Join(m.worktrees, "reliant-labs", "wt-one", "reliant", "internal"), filepath.Join(m.worktrees, "reliant-labs", "wt-one")},
		{"scratch agent", filepath.Join(m.scratch, chatID, agentID, "clone"), filepath.Join(m.scratch, chatID, agentID)},
		{"scratch chat", filepath.Join(m.scratch, chatID, "notes"), filepath.Join(m.scratch, chatID)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := prepare(t, l, tc.dir, env)
			want := filepath.Join(trees, goTreeCacheKey(tc.tree))
			if got != want {
				t.Fatalf("GOCACHE = %q, want %q", got, want)
			}
			b, err := os.ReadFile(filepath.Join(got, GoTreeCacheStamp))
			if err != nil || string(b) != tc.tree+"\n" {
				t.Fatalf("TREE = %q (%v), want %q", b, err, tc.tree)
			}
			if fi, err := os.Stat(got); err != nil || fi.Mode().Perm() != 0o700 {
				t.Fatalf("overlay %v (%v), want a 0700 directory", fi, err)
			}
		})
	}
}

func TestPrepare_GoCacheOverlayStampIsTouchedOnEveryCommand(t *testing.T) {
	m := newGoTreeMachine(t)
	l := m.limiter(t, "on")
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t.Cleanup(func() { goTreeNow = time.Now })
	goTreeNow = func() time.Time { return at }
	dir := filepath.Join(m.worktrees, "reliant-labs", "wt-one", "reliant")
	env := m.env("GOCACHEPROG=" + forgeProg)
	overlay := prepare(t, l, dir, env)
	at = at.Add(3 * time.Hour)
	if again := prepare(t, l, dir, env); again != overlay {
		t.Fatalf("the same tree got %q, then %q", overlay, again)
	}
	fi, err := os.Stat(filepath.Join(overlay, GoTreeCacheStamp))
	if err != nil || !fi.ModTime().Equal(at) {
		t.Fatalf("stamp mtime %v (%v), want %v", fi.ModTime(), err, at)
	}
}

func TestPrepare_NoGoCacheOverlay(t *testing.T) {
	m := newGoTreeMachine(t)
	inTree := filepath.Join(m.worktrees, "reliant-labs", "wt-one", "reliant")
	for _, tc := range []struct {
		name, setting, dir string
		env                []string
	}{
		{"outside any tree", "on", filepath.Join(filepath.Dir(m.home), "elsewhere"), m.env("GOCACHEPROG=" + forgeProg)},
		{"the worktree root's project dir", "on", filepath.Join(m.worktrees, "reliant-labs"), m.env("GOCACHEPROG=" + forgeProg)},
		{"no GOCACHEPROG", "on", inTree, m.env()},
		{"another GOCACHEPROG", "on", inTree, m.env("GOCACHEPROG=/usr/bin/gocacheprog --dir /x")},
		{"forge's cache prog with its own overlay", "on", inTree, m.env("GOCACHEPROG=" + forgeProg + " --overlay /x")},
		{"the caller's own GOCACHE", "on", inTree, m.env("GOCACHEPROG="+forgeProg, "GOCACHE=/w/mine")},
		{"switched off", "off", inTree, m.env("GOCACHEPROG=" + forgeProg)},
		{"unset: off by default", "", inTree, m.env("GOCACHEPROG=" + forgeProg)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := prepare(t, m.limiter(t, tc.setting), tc.dir, tc.env); got != "" {
				t.Fatalf("GOCACHE = %q, want none", got)
			}
		})
	}
	t.Run("no limiter", func(t *testing.T) {
		if got := prepare(t, nil, inTree, m.env("GOCACHEPROG="+forgeProg)); got != "" {
			t.Fatalf("GOCACHE = %q, want none", got)
		}
	})
}

// A credentials-none command keeps what its sandbox gives it.
func TestPrepare_NoGoCacheOverlayForACredsandboxInit(t *testing.T) {
	m := newGoTreeMachine(t)
	cmd := sandboxInitCmd(t)
	cmd.Dir = filepath.Join(m.worktrees, "reliant-labs", "wt-one", "reliant")
	cmd.Env = m.env("GOCACHEPROG=" + forgeProg)
	n := len(cmd.Env)
	m.limiter(t, "on").Prepare(cmd, Owner{})
	if got := lastEnv(cmd.Env[n:], "GOCACHE"); got != "" {
		t.Fatalf("a credsandbox init got GOCACHE %q", got)
	}
}

// The go env file (GOENV, else ~/.config/go/env) names forge's cache prog on
// a cloud machine; it is read when the environment does not set one.
func TestPrepare_GoCacheOverlayFromTheGoEnvFile(t *testing.T) {
	m := newGoTreeMachine(t)
	file := filepath.Join(m.home, ".config", "go", "env")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("GOCACHEPROG="+forgeProg+"\nGOFLAGS=-trimpath\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := m.limiter(t, "on")
	dir := filepath.Join(m.worktrees, "reliant-labs", "wt-two", "reliant")
	env := []string{"HOME=" + m.home, "GOTMPDIR=" + m.home, "GOCACHE=" + m.shared}
	if got := prepare(t, l, dir, env); got == "" {
		t.Fatal("no overlay with forge's cache prog in ~/.config/go/env")
	}
	// The file changes: the next command reads it again.
	if err := os.WriteFile(file, []byte("GOFLAGS=-trimpath\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	if got := prepare(t, l, dir, env); got != "" {
		t.Fatalf("GOCACHE = %q after GOCACHEPROG left the go env file", got)
	}
}

func TestPrepare_RejectsUnsafeGoCacheOverlays(t *testing.T) {
	for _, tc := range []struct {
		name    string
		parent  bool
		mode    os.FileMode
		symlink bool
	}{
		{name: "group writable parent", parent: true, mode: 0o720},
		{name: "world writable parent", parent: true, mode: 0o702},
		{name: "group writable overlay", mode: 0o720},
		{name: "world writable overlay", mode: 0o702},
		{name: "symlink TREE", symlink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newGoTreeMachine(t)
			tree := filepath.Join(m.worktrees, "reliant-labs", "wt-one")
			parent := filepath.Join(filepath.Dir(m.shared), GoTreeCachesDirName)
			overlay := filepath.Join(parent, goTreeCacheKey(tree))
			if err := os.MkdirAll(overlay, 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(m.home, "target")
			const contents = "do not modify\n"
			if err := os.WriteFile(target, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.symlink {
				if err := os.Symlink(target, filepath.Join(overlay, GoTreeCacheStamp)); err != nil {
					t.Fatal(err)
				}
			} else {
				dir := overlay
				if tc.parent {
					dir = parent
				}
				if err := os.Chmod(dir, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			if got := prepare(t, m.limiter(t, "on"), filepath.Join(tree, "reliant"), m.env("GOCACHEPROG="+forgeProg)); got != "" {
				t.Fatalf("unsafe overlay assigned: %q", got)
			}
			if b, err := os.ReadFile(target); err != nil || string(b) != contents {
				t.Fatalf("target = %q (%v), want unchanged", b, err)
			}
			if !tc.symlink {
				if _, err := os.Lstat(filepath.Join(overlay, GoTreeCacheStamp)); !os.IsNotExist(err) {
					t.Fatalf("unsafe overlay stamped: %v", err)
				}
			}
		})
	}
}

func TestGoTreeCacheKey(t *testing.T) {
	a := goTreeCacheKey("/home/w/.reliant/worktrees/p/feat-x")
	if a != goTreeCacheKey("/home/w/.reliant/worktrees/p/feat-x") {
		t.Fatal("the same tree got two keys")
	}
	if a == goTreeCacheKey("/home/w/.reliant/worktrees/q/feat-x") {
		t.Fatal("two trees of the same name got one key")
	}
	if got := goTreeCacheKey("/s/c/we ird/../na:me"); filepath.Base(got) != got || got[:len(GoTreeCachePrefix)] != GoTreeCachePrefix {
		t.Fatalf("key %q is not one safe file name", got)
	}
}
