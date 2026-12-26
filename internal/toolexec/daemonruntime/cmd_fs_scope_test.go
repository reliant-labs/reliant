// Copyright (c) 2026 Reliant Labs

package daemonruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// scopeFixture is a home with a key in it, a worktree the agent works in, and
// a directory beside it that is not the agent's.
type scopeFixture struct{ home, worktree, other, key string }

func newScopeFixture(t *testing.T) scopeFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	f := scopeFixture{home: filepath.Join(root, "home"), other: filepath.Join(root, "other")}
	f.worktree = filepath.Join(f.home, ".reliant", "worktrees", "app", "fix-1")
	f.key = filepath.Join(f.home, ".ssh", "id_rsa")
	for p, content := range map[string]string{
		f.key: "SECRET\n", filepath.Join(f.other, "x.go"): "old\n",
		filepath.Join(f.worktree, "a.go"): "old\n", filepath.Join(f.worktree, ".git", "HEAD"): "ref\n",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	require.NoError(t, os.Symlink(f.key, filepath.Join(f.worktree, "key")))
	require.NoError(t, os.Symlink(f.other, filepath.Join(f.worktree, "out")))
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	return f
}

// registrySender is a machine: its commands go through the daemon's registry.
// With old set it is one whose Reliant predates the scope, which ran every
// command by its handler alone.
type registrySender struct{ old bool }

func (s registrySender) SendDaemonCommand(ctx context.Context, _, commandType string, payload []byte, _ int32) ([]byte, error) {
	if s.old {
		return defaultRegistry.handlers[commandType](ctx, payload)
	}
	return defaultRegistry.Handle(ctx, commandType, payload)
}

// clients are the two ways a tool reaches the files of a limited agent: from
// the worker over the wire, and on the machine itself.
func (f scopeFixture) clients(chat string) map[string]daemon.Client {
	scope := &daemonpolicy.FileScope{Dir: f.worktree, ChatID: chat, Machine: "machine-1"}
	return map[string]daemon.Client{
		"from the worker": daemon.WithFileScope(daemon.NewRemoteClient(registrySender{}, "user-1"), scope),
		"on the machine":  daemon.WithFileScope(daemon.NewLocalClient(), scope),
	}
}

func requireRefused(t *testing.T, err error, what string) {
	t.Helper()
	require.Error(t, err, what)
	assert.Contains(t, err.Error(), "credentials: none", what)
}

func TestFileScope_LimitsEveryFileOperation(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	for name, c := range f.clients("chat-ops") {
		t.Run(name, func(t *testing.T) {
			// Reads: a credential store, and a link to it.
			for _, p := range []string{f.key, filepath.Join(f.worktree, "key")} {
				_, err := c.ReadFile(ctx, p, nil)
				requireRefused(t, err, "read "+p)
				_, err = c.ReadBinaryFile(ctx, p, 0)
				requireRefused(t, err, "read binary "+p)
				_, err = c.StatFile(ctx, p)
				requireRefused(t, err, "stat "+p)
				_, err = c.PDFPageCount(ctx, p)
				requireRefused(t, err, "pdf "+p)
				_, err = c.ReadPDFPages(ctx, p, "1")
				requireRefused(t, err, "pdf pages "+p)
			}
			_, err := c.ListDirectory(ctx, filepath.Dir(f.key))
			requireRefused(t, err, "list a store")
			got, err := c.ReadFile(ctx, filepath.Join(f.other, "x.go"), nil)
			require.NoError(t, err, "a read outside its worktree that is no credential")
			assert.Equal(t, "old\n", got.Content)

			// Writes: outside, directly and through a link.
			for _, p := range []string{filepath.Join(f.other, "x.go"), filepath.Join(f.worktree, "out", "x.go"), filepath.Join(f.worktree, "out", "new.go")} {
				_, err := c.WriteFile(ctx, p, "new\n")
				requireRefused(t, err, "write "+p)
				assert.Contains(t, err.Error(), f.worktree, "the refusal says where it may write")
				_, err = c.WriteBinaryFile(ctx, p, []byte("new"))
				requireRefused(t, err, "write binary "+p)
				_, err = c.CreateBinaryFile(ctx, p, []byte("new"))
				requireRefused(t, err, "create "+p)
			}
			requireRefused(t, c.CreateDirectory(ctx, filepath.Join(f.other, "d")), "mkdir")
			left, err := os.ReadDir(f.other)
			require.NoError(t, err)
			assert.Len(t, left, 1, "nothing was made outside")

			// Its own worktree and scratch.
			a := filepath.Join(f.worktree, "a.go")
			require.NoError(t, os.WriteFile(a, []byte("a longer old content\n"), 0o600))
			res, err := c.WriteFile(ctx, a, "new\n")
			require.NoError(t, err)
			assert.Equal(t, "a longer old content\n", res.OldContent)
			assert.False(t, res.Created)
			onDisk, err := os.ReadFile(a)
			require.NoError(t, err)
			assert.Equal(t, "new\n", string(onDisk))
			fresh := filepath.Join(f.home, ".reliant", "scratch", "chat-ops", strings.ReplaceAll(name, " ", "-"), "n.bin")
			made, err := c.CreateBinaryFile(ctx, fresh, []byte{0xff, 0})
			require.NoError(t, err)
			assert.True(t, made.Created)
			_, err = c.CreateBinaryFile(ctx, fresh, []byte{1})
			assert.ErrorIs(t, err, daemon.ErrFileExists)
			back, err := c.ReadBinaryFile(ctx, fresh, 10)
			require.NoError(t, err)
			assert.Equal(t, []byte{0xff, 0}, back)
			require.NoError(t, c.CreateDirectory(ctx, filepath.Join(f.worktree, "d", "e")))
			missing, err := c.StatFile(ctx, filepath.Join(f.worktree, "nope"))
			require.NoError(t, err)
			assert.False(t, missing.Exists)

			// An operation with no limited form is refused, not run unlimited.
			requireRefused(t, c.DeletePath(ctx, a), "delete")
			_, err = c.PatchFile(ctx, a, nil)
			requireRefused(t, err, "patch")
		})
	}
}

// Find and replace changes every match or none.
func TestFileScope_FindReplaceIsAllOrNothing(t *testing.T) {
	f := newScopeFixture(t)
	ctx := context.Background()
	for name, c := range f.clients("chat-replace") {
		t.Run(name, func(t *testing.T) {
			a := filepath.Join(f.worktree, "a.go")
			require.NoError(t, os.WriteFile(a, []byte("old old\n"), 0o600))
			res, err := c.FindReplace(ctx, "old", "$1", &daemon.FindReplaceOpts{BaseDir: f.worktree, FileGlob: "a.go"})
			require.NoError(t, err)
			assert.Equal(t, 1, res.FilesChanged)
			got, err := os.ReadFile(a)
			require.NoError(t, err)
			assert.Equal(t, "$1 $1\n", string(got))

			_, err = c.FindReplace(ctx, "old", "new", &daemon.FindReplaceOpts{BaseDir: f.other, FileGlob: "**/*"})
			requireRefused(t, err, "a directory that is not its own")
			res, err = c.FindReplace(ctx, "SECRET", "x", &daemon.FindReplaceOpts{BaseDir: f.worktree, FileGlob: "key", Preview: true})
			require.NoError(t, err)
			assert.Zero(t, res.FilesChanged, "a credential file is no match, by a link either")

			// a.go sorts first, so it would be written before the hard link
			// is found.
			linked := filepath.Join(f.worktree, "linked.go")
			require.NoError(t, os.WriteFile(a, []byte("old\n"), 0o600))
			require.NoError(t, os.Link(filepath.Join(f.other, "x.go"), linked))
			defer os.Remove(linked)
			_, err = c.FindReplace(ctx, "old", "new", &daemon.FindReplaceOpts{BaseDir: f.worktree, FileGlob: "*.go"})
			requireRefused(t, err, "a file with another name")
			for _, path := range []string{a, filepath.Join(f.other, "x.go")} {
				got, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, "old\n", string(got), path)
			}
		})
	}
}

// A command without a scope is what it always was, down to its reply.
func TestFileScope_WithoutOneNothingChanges(t *testing.T) {
	f := newScopeFixture(t)
	c := daemon.NewRemoteClient(registrySender{}, "user-1")
	assert.Same(t, c, daemon.WithFileScope(c, nil))
	out := filepath.Join(f.other, "new.go")
	_, err := c.WriteFile(context.Background(), out, "x")
	require.NoError(t, err)
	assert.FileExists(t, out)

	for _, h := range []string{"fs.stat", "fs.read_file"} {
		payload, err := json.Marshal(map[string]string{"path": f.key})
		require.NoError(t, err)
		direct, err := defaultRegistry.handlers[h](context.Background(), payload)
		require.NoError(t, err)
		handled, err := defaultRegistry.Handle(context.Background(), h, payload)
		require.NoError(t, err)
		assert.Equal(t, string(direct), string(handled))
	}
}

// Every fs.* command sent with a scope is limited or refused: a new one has no
// way to run without the limit.
func TestFileScope_NoCommandIgnoresIt(t *testing.T) {
	f := newScopeFixture(t)
	scope := daemonpolicy.FileScope{Dir: f.worktree, ChatID: "chat-all"}
	for commandType := range defaultRegistry.handlers {
		if !strings.HasPrefix(commandType, "fs.") {
			continue
		}
		payload, err := json.Marshal(map[string]any{
			"path": f.key, "root": f.home, "source": f.key, "destination": filepath.Join(f.other, "copy"),
			"content": "x", "data": "eA==", "pages": "1", "pattern": "SECRET", "replacement": "x",
			"opts":                    map[string]any{"base_dir": f.home, "file_glob": ".ssh/*"},
			daemonpolicy.FileScopeKey: scope,
		})
		require.NoError(t, err)
		reply, err := defaultRegistry.Handle(context.Background(), commandType, payload)
		if commandType == "fs.find_replace" {
			require.NoError(t, err)
			assert.Contains(t, string(reply), `"files_changed":0`)
			continue
		}
		requireRefused(t, err, commandType)
	}
	got, err := os.ReadFile(f.key)
	require.NoError(t, err)
	assert.Equal(t, "SECRET\n", string(got))
}

// A machine whose Reliant predates the scope runs the command as it did, and
// the server says so once for the run, not once a call.
func TestFileScope_OldDaemonIsLoggedOncePerRun(t *testing.T) {
	f := newScopeFixture(t)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	const text = "too old to limit"

	scoped := func(s registrySender, chat string) daemon.Client {
		return daemon.WithFileScope(daemon.NewRemoteClient(s, "user-1"), &daemonpolicy.FileScope{Dir: f.worktree, ChatID: chat, Machine: "machine-old"})
	}
	c := scoped(registrySender{old: true}, "chat-old")
	for range 3 {
		_, err := c.ReadFile(context.Background(), filepath.Join(f.worktree, "a.go"), nil)
		require.NoError(t, err)
	}
	assert.Equal(t, 1, strings.Count(logs.String(), text))
	_, err := scoped(registrySender{old: true}, "chat-old-2").StatFile(context.Background(), f.worktree)
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(logs.String(), text), "another run")
	_, err = scoped(registrySender{}, "chat-current").StatFile(context.Background(), f.worktree)
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(logs.String(), text), "a machine that applies it")
}

func TestFileScope_CopyPathsRechecksOpenedSources(t *testing.T) {
	for _, parent := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "ancestor"}[parent], func(t *testing.T) {
			f := newScopeFixture(t)
			scope := &daemonpolicy.FileScope{Dir: f.worktree}
			ctx := daemonpolicy.WithFileScope(t.Context(), scope)
			dir := filepath.Join(f.worktree, "tree")
			require.NoError(t, os.Mkdir(dir, 0700))
			path := filepath.Join(dir, "id_rsa")
			require.NoError(t, os.WriteFile(path, []byte("allowed"), 0600))
			entry := "tree"
			if parent {
				entry = "tree/id_rsa"
			}
			paths, refused := scopedCopyPaths(ctx, f.worktree, []string{entry})
			require.Empty(t, refused)
			require.Equal(t, []string{entry}, paths)
			// Swap after the pathname authorization, before the copier opens.
			if parent {
				require.NoError(t, os.Rename(dir, dir+"-old"))
				require.NoError(t, os.Symlink(filepath.Dir(f.key), dir))
			} else {
				require.NoError(t, os.Remove(path))
				require.NoError(t, os.Symlink(f.key, path))
			}
			dest := t.TempDir()
			result := copyPathsWithScope(ctx, f.worktree, dest, paths)
			if parent {
				require.Len(t, result.Failed, 1)
			} else {
				// A link may be copied as a link, but never flattened to bytes.
				if info, err := os.Lstat(filepath.Join(dest, "tree", "id_rsa")); err == nil {
					require.NotZero(t, info.Mode()&os.ModeSymlink)
				}
			}
		})
	}
}

func TestFileScope_HardLinksBringNoCredentials(t *testing.T) {
	f := newScopeFixture(t)
	tree := filepath.Join(f.worktree, "tree")
	require.NoError(t, os.Mkdir(tree, 0o700))
	linked := filepath.Join(tree, "notes.txt")
	require.NoError(t, os.Link(f.key, linked))
	for name, c := range f.clients("chat-links") {
		t.Run(name, func(t *testing.T) {
			_, err := c.ReadFile(t.Context(), linked, nil)
			requireRefused(t, err, "read a hard-linked credential")
			_, err = c.ReadBinaryFile(t.Context(), linked, 0)
			requireRefused(t, err, "read a binary hard-linked credential")
			got, err := c.ReadFile(t.Context(), filepath.Join(f.worktree, "a.go"), nil)
			require.NoError(t, err)
			require.Equal(t, "old\n", got.Content)
		})
	}
	ctx := daemonpolicy.WithFileScope(t.Context(), &daemonpolicy.FileScope{Dir: f.worktree})
	for _, entry := range []string{"tree/notes.txt", "tree"} {
		t.Run("copy "+entry, func(t *testing.T) {
			paths, refused := scopedCopyPaths(ctx, f.worktree, []string{entry, "a.go"})
			require.Empty(t, refused)
			dest := t.TempDir()
			result := copyPathsWithScope(ctx, f.worktree, dest, paths)
			require.Len(t, result.Failed, 1)
			require.Equal(t, []string{"a.go"}, result.Copied)
			require.NoFileExists(t, filepath.Join(dest, "tree", "notes.txt"))
			data, err := os.ReadFile(filepath.Join(dest, "a.go"))
			require.NoError(t, err)
			require.Equal(t, "old\n", string(data))
		})
	}
}

func TestFileScope_CopyPathsBringsNoCredentials(t *testing.T) {
	f := newScopeFixture(t)
	dest := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(f.home, ".env"), []byte("A=1\n"), 0o600))
	send := func(scope *daemonpolicy.FileScope) worktreeCopyPathsResponse {
		body := map[string]any{"source_root": f.home, "dest_root": dest, "paths": []string{".env", ".ssh", ".ssh/id_rsa"}}
		if scope != nil {
			body[daemonpolicy.FileScopeKey] = scope
		}
		payload, err := json.Marshal(body)
		require.NoError(t, err)
		raw, err := defaultRegistry.Handle(context.Background(), "worktree.copy_paths", payload)
		require.NoError(t, err)
		var resp worktreeCopyPathsResponse
		require.NoError(t, json.Unmarshal(raw, &resp))
		return resp
	}
	resp := send(&daemonpolicy.FileScope{Dir: f.home, ChatID: "chat-copy"})
	assert.Equal(t, []string{".env"}, resp.Copied)
	assert.Len(t, resp.Failed, 2)
	assert.NoFileExists(t, filepath.Join(dest, ".ssh", "id_rsa"))
	assert.Len(t, send(nil).Copied, 3, "without a scope, as before")
}
