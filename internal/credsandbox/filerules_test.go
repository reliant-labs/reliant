// Copyright (c) 2026 Reliant Labs

package credsandbox

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// filesMachine is a machine laid out as a cloud one: a home, a projects
// directory with a shared checkout, a Reliant worktree, and a cache root of its
// own (XDG_CACHE_HOME outside the home).
type filesMachine struct{ home, projects, shared, worktree, cache string }

func newFilesMachine(t *testing.T) filesMachine {
	t.Helper()
	root := canonicalDir(t.TempDir())
	m := filesMachine{
		home:     filepath.Join(root, "home"),
		projects: filepath.Join(root, "projects"),
		cache:    filepath.Join(root, "var", "cache"),
	}
	m.shared = filepath.Join(m.projects, "labs", "app")
	m.worktree = filepath.Join(m.home, ".reliant", "worktrees", "app", "fix-1")
	for _, d := range []string{
		filepath.Join(m.shared, ".git"), filepath.Join(m.worktree, ".git"),
		filepath.Join(m.home, ".ssh"), filepath.Join(m.cache, "pr", "run-1", "wt"),
	} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	put(t, filepath.Join(m.home, ".ssh", "id_rsa"), "key")
	put(t, filepath.Join(m.home, ".bashrc"), "rc")
	put(t, filepath.Join(m.shared, "main.go"), "package main")
	put(t, filepath.Join(m.worktree, "a.go"), "package a")
	put(t, filepath.Join(m.cache, "pr", "run-1", "task.md"), "task")

	old := managedProjectsDir
	managedProjectsDir = m.projects
	t.Cleanup(func() { managedProjectsDir = old })
	t.Setenv("HOME", m.home)
	t.Setenv("XDG_CACHE_HOME", m.cache)
	return m
}

func put(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func (m filesMachine) rules(t *testing.T, scope daemonpolicy.FileScope) *FileRules {
	t.Helper()
	return FileRulesFor(t.Context(), &scope)
}

func TestFileRules_WhereAnAgentMayWrite(t *testing.T) {
	m := newFilesMachine(t)
	run := filepath.Join(m.cache, "pr", "run-1")
	scratch := filepath.Join(m.home, ".reliant", "scratch")
	inWorktree := daemonpolicy.FileScope{Dir: m.worktree, ChatID: "chat-1"}
	// The pipelines' fixers start in the project root and are given a clone of
	// their own in the cache.
	inProjectRoot := daemonpolicy.FileScope{Dir: filepath.Dir(m.shared), ChatID: "chat-1",
		WritableCheckouts: []string{filepath.Join(run, "wt"), filepath.Join(run, "out")}}

	for _, c := range []struct {
		name  string
		scope daemonpolicy.FileScope
		path  string
		ok    bool
	}{
		{"its worktree", inWorktree, filepath.Join(m.worktree, "a.go"), true},
		{"a new directory in its worktree", inWorktree, filepath.Join(m.worktree, "x", "y", "b.go"), true},
		{"its chat's scratch, which does not exist yet", inWorktree, filepath.Join(scratch, "chat-1", "notes.md"), true},
		{"another chat's scratch", inWorktree, filepath.Join(scratch, "chat-2", "notes.md"), false},
		{"a shared checkout", inWorktree, filepath.Join(m.shared, "main.go"), false},
		{"the home", inWorktree, filepath.Join(m.home, ".bashrc"), false},
		{"the real /tmp", inWorktree, "/tmp/reliant-file-rules-test", false},
		{"a run's directory it was not given", inWorktree, filepath.Join(run, "wt", "a.go"), false},
		{"the clone it was given", inProjectRoot, filepath.Join(run, "wt", "a.go"), true},
		{"an output directory it was given, not made yet", inProjectRoot, filepath.Join(run, "out", "report.json"), true},
		{"beside what it was given", inProjectRoot, filepath.Join(run, "task.md"), false},
		{"a shared checkout under its directory", inProjectRoot, filepath.Join(m.shared, "main.go"), false},
		{"its project's workflows", inProjectRoot, filepath.Join(filepath.Dir(m.shared), ".reliant", "workflows", "pr.yaml"), false},
		{"its project's own files", inProjectRoot, filepath.Join(filepath.Dir(m.shared), "notes.md"), true},
		{"started in the home", daemonpolicy.FileScope{Dir: m.home, ChatID: "chat-1"}, filepath.Join(m.home, "x"), false},
		{"with no directory", daemonpolicy.FileScope{ChatID: "chat-1"}, filepath.Join(m.worktree, "a.go"), false},
		{"with no directory, its scratch", daemonpolicy.FileScope{ChatID: "chat-1"}, filepath.Join(scratch, "chat-1", "n"), true},
		{"a chat id that is a path", daemonpolicy.FileScope{ChatID: "../worktrees"}, filepath.Join(m.worktree, "a.go"), false},
		{"a shared checkout named as writable", daemonpolicy.FileScope{Dir: m.worktree, WritableCheckouts: []string{m.shared}}, filepath.Join(m.shared, "main.go"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := m.rules(t, c.scope).CheckWrite(c.path)
			if c.ok {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrFileScope)
			}
		})
	}
}

// A refused write names the directories the agent may use, so that it goes
// there instead of trying again.
func TestFileRules_ARefusedWriteSaysWhereItMayWrite(t *testing.T) {
	m := newFilesMachine(t)
	err := m.rules(t, daemonpolicy.FileScope{Dir: m.worktree, ChatID: "chat-1"}).CheckWrite("/tmp/out.md")
	require.ErrorIs(t, err, ErrFileScope)
	assert.Contains(t, err.Error(), "/tmp/out.md")
	assert.Contains(t, err.Error(), m.worktree)
	assert.Contains(t, err.Error(), filepath.Join(m.home, ".reliant", "scratch", "chat-1"))
}

func TestFileRules_Reads(t *testing.T) {
	m := newFilesMachine(t)
	r := m.rules(t, daemonpolicy.FileScope{Dir: m.worktree, ChatID: "chat-1"})
	link := filepath.Join(m.worktree, "key")
	require.NoError(t, os.Symlink(filepath.Join(m.home, ".ssh", "id_rsa"), link))
	dirLink := filepath.Join(m.worktree, "store")
	require.NoError(t, os.Symlink(filepath.Join(m.home, ".ssh"), dirLink))
	tmp := filepath.Join(t.TempDir(), "handed-over.md")
	put(t, tmp, "x")

	for _, p := range []string{
		filepath.Join(m.home, ".ssh", "id_rsa"), filepath.Join(m.home, ".ssh", "missing"), filepath.Join(m.home, ".ssh"),
		link, filepath.Join(dirLink, "id_rsa"), filepath.Join(m.home, CredScratchRel, "step"),
	} {
		_, err := r.OpenRead(p)
		assert.ErrorIs(t, err, ErrFileScope, p)
	}
	for _, p := range []string{filepath.Join(m.worktree, "a.go"), filepath.Join(m.shared, "main.go"),
		filepath.Join(m.cache, "pr", "run-1", "task.md"), filepath.Join(m.home, ".bashrc"), tmp} {
		f, err := r.OpenRead(p)
		if assert.NoError(t, err, p) {
			_ = f.Close()
		}
	}
	_, err := r.OpenRead(filepath.Join(m.worktree, "missing"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
	assert.ErrorIs(t, r.CheckReadTree(m.home), ErrFileScope, "the home holds the stores")
	assert.NoError(t, r.CheckReadTree(m.shared))
}

// The file tools hide the list the sandbox hides, whatever is added to it.
func TestFileRules_HideWhatTheSandboxHides(t *testing.T) {
	m := newFilesMachine(t)
	r := m.rules(t, daemonpolicy.FileScope{Dir: m.worktree})
	for _, h := range PlanFor(m.worktree, nil, Writable{}).Hide {
		if p := placeOf(h); p.info != nil && p.info.Mode()&os.ModeCharDevice != 0 {
			continue
		}
		assert.ErrorIs(t, r.CheckRead(h), ErrFileScope, h)
		assert.ErrorIs(t, r.CheckWrite(h), ErrFileScope, h)
	}
}

func TestFileRules_NoSymlinkLeadsAWriteOut(t *testing.T) {
	m := newFilesMachine(t)
	r := m.rules(t, daemonpolicy.FileScope{Dir: m.worktree, ChatID: "chat-1"})
	outside := filepath.Join(m.home, ".bashrc")
	link := filepath.Join(m.worktree, "rc")
	require.NoError(t, os.Symlink(outside, link))
	require.NoError(t, os.Symlink(m.home, filepath.Join(m.worktree, "up")))
	require.NoError(t, os.Symlink(filepath.Join(m.home, "new"), filepath.Join(m.worktree, "dangling")))
	scratch := filepath.Join(m.home, ".reliant", "scratch")
	require.NoError(t, os.MkdirAll(scratch, 0o755))
	require.NoError(t, os.Symlink(m.home, filepath.Join(scratch, "chat-1")))

	for _, p := range []string{link, filepath.Join(m.worktree, "up", "new"), filepath.Join(m.worktree, "dangling"), filepath.Join(scratch, "chat-1", "new")} {
		_, err := r.Target(p)
		assert.ErrorIs(t, err, ErrFileScope, p)
	}
	assert.NoFileExists(t, filepath.Join(m.home, "new"))

	// One put there after the check, before the open.
	target := filepath.Join(m.worktree, "late.go")
	w, err := r.Target(target)
	require.NoError(t, err)
	defer w.Close()
	require.NoError(t, os.Symlink(outside, target))
	_, err = w.Open()
	assert.Error(t, err)
	_, err = w.Create()
	assert.Error(t, err)
}

// A link swapped in between the check and the open does not hand a read the
// file it points at.
func TestFileRules_ASwappedLinkIsNotRead(t *testing.T) {
	m := newFilesMachine(t)
	r := m.rules(t, daemonpolicy.FileScope{Dir: m.worktree})
	path := filepath.Join(m.worktree, "swap")
	key := filepath.Join(m.home, ".ssh", "id_rsa")
	require.NoError(t, os.Symlink(key, path))
	// The check's own answer, with the link already swapped back.
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, os.Remove(path))
	put(t, path, "harmless")
	real, err := openedPath(f, path)
	assert.True(t, err != nil || r.hides(chainOf(real)), "got %s", real)
}

func TestFileRules_OpenReadRefusesHardLinks(t *testing.T) {
	m := newFilesMachine(t)
	r := m.rules(t, daemonpolicy.FileScope{Dir: m.worktree})
	for _, source := range []string{filepath.Join(m.home, ".ssh", "id_rsa"), filepath.Join(m.shared, "main.go")} {
		t.Run(filepath.Base(source), func(t *testing.T) {
			path := filepath.Join(m.worktree, filepath.Base(source))
			require.NoError(t, os.Link(source, path))
			f, err := r.OpenRead(path)
			if f != nil {
				_ = f.Close()
			}
			require.ErrorIs(t, err, ErrFileScope)
			require.Nil(t, f)
		})
	}
	// Directory link counts include child directories; those remain readable.
	f, err := r.OpenRead(m.worktree)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func TestFileRules_WriteTargetRefusesHardLinks(t *testing.T) {
	m := newFilesMachine(t)
	r := m.rules(t, daemonpolicy.FileScope{Dir: m.worktree, ChatID: "chat-1"})
	outside := filepath.Join(m.shared, "main.go")
	inside := filepath.Join(m.worktree, "linked.go")
	require.NoError(t, os.Link(outside, inside))
	w, err := r.Target(inside)
	require.NoError(t, err)
	defer w.Close()
	_, err = w.Open()
	require.ErrorIs(t, err, ErrFileScope)
	data, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, "package main", string(data))
}

func TestFileRules_DirectoryCreationRefusesSwappedProtectedAncestor(t *testing.T) {
	for _, create := range []bool{false, true} {
		for _, depth := range []string{"", "deep", filepath.Join("deep", "more")} {
			name := "mkdir"
			if create {
				name = "create"
			}
			name += "-" + depth
			t.Run(name, func(t *testing.T) {
				m := newFilesMachine(t)
				project := filepath.Dir(m.shared)
				r := m.rules(t, daemonpolicy.FileScope{Dir: project})
				ancestor := filepath.Join(project, "new")
				require.NoError(t, os.Mkdir(ancestor, 0o755))
				path := filepath.Join(ancestor, depth)
				if create {
					path = filepath.Join(path, "file.txt")
				}
				w, err := r.Target(path)
				require.NoError(t, err)
				defer w.Close()
				require.NoError(t, os.Remove(ancestor))
				// This link stays inside the held project root.
				require.NoError(t, os.Symlink(filepath.Base(m.shared), ancestor))
				require.ErrorIs(t, r.CheckWrite(path), ErrFileScope)
				if create {
					f, err := w.Create()
					if f != nil {
						_ = f.Close()
					}
					require.ErrorIs(t, err, ErrFileScope)
				} else {
					require.ErrorIs(t, w.MkdirAll(), ErrFileScope)
				}
				assert.NoDirExists(t, filepath.Join(m.shared, "deep"))
				assert.NoFileExists(t, filepath.Join(m.shared, depth, "file.txt"))
			})
		}
	}
}

func TestFileRules_DirectoryCreationInWritableProject(t *testing.T) {
	m := newFilesMachine(t)
	project := filepath.Dir(m.shared)
	r := m.rules(t, daemonpolicy.FileScope{Dir: project})
	path := filepath.Join(project, "new", "deep")
	w, err := r.Target(path)
	require.NoError(t, err)
	defer w.Close()
	require.NoError(t, w.MkdirAll())
	require.NoError(t, w.MkdirAll())
	assert.DirExists(t, path)
	file, err := r.Target(filepath.Join(path, "more", "file.txt"))
	require.NoError(t, err)
	defer file.Close()
	f, err := file.Create()
	require.NoError(t, err)
	require.NoError(t, f.Close())
	assert.FileExists(t, filepath.Join(path, "more", "file.txt"))
}

func TestFileRules_WriteTarget(t *testing.T) {
	m := newFilesMachine(t)
	r := m.rules(t, daemonpolicy.FileScope{Dir: m.worktree, ChatID: "chat-1"})
	path := filepath.Join(m.home, ".reliant", "scratch", "chat-1", "sub", "n.md")
	w, err := r.Target(path)
	require.NoError(t, err)
	defer w.Close()
	_, err = w.Open()
	require.ErrorIs(t, err, fs.ErrNotExist)
	f, err := w.Create()
	require.NoError(t, err)
	_ = f.Close()
	assert.FileExists(t, path)
	_, err = w.Create()
	assert.ErrorIs(t, err, fs.ErrExist)

	root, err := r.Target(m.worktree)
	require.NoError(t, err)
	defer root.Close()
	assert.NoError(t, root.MkdirAll(), "a directory that is the root itself")
}
