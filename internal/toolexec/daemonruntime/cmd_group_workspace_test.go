// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/groupworkspace"
)

const testGroupChat = "6e81f2f7-327d-5645-a11b-399efe7e5c7f"

// groupWorkspaceFixture is a home directory and two checkouts on this
// machine, each holding a file the tests check is never touched.
type groupWorkspaceFixture struct {
	g       *groupWorkspaces
	home    string
	reliant string
	landing string
	now     time.Time
}

func newGroupWorkspaceFixture(t *testing.T) *groupWorkspaceFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need the right to create them on Windows")
	}
	f := &groupWorkspaceFixture{home: t.TempDir(), reliant: t.TempDir(), landing: t.TempDir(), now: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	for _, dir := range []string{f.reliant, f.landing} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("keep me"), 0o644))
	}
	f.g = newGroupWorkspaces()
	f.g.home = func() (string, error) { return f.home, nil }
	f.g.now = func() time.Time { return f.now }
	return f
}

func (f *groupWorkspaceFixture) dir() string {
	return filepath.Join(f.home, ".reliant", "group-workspaces", testGroupChat)
}

func (f *groupWorkspaceFixture) ensure(t *testing.T, links ...groupworkspace.Link) *groupworkspace.EnsureResponse {
	t.Helper()
	resp, err := f.g.ensure(context.Background(), groupworkspace.EnsureRequest{ChatID: testGroupChat, Links: links})
	require.NoError(t, err)
	return resp
}

func readLink(t *testing.T, path string) string {
	t.Helper()
	dest, err := os.Readlink(path)
	require.NoError(t, err)
	return dest
}

func requireUntouched(t *testing.T, checkout string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(checkout, "README.md"))
	require.NoError(t, err, "the checkout a link pointed to is never touched")
	assert.Equal(t, "keep me", string(got))
}

// The folder is made under ~/.reliant/group-workspaces/<chat>, with a link
// per project, and the projects are reachable side by side through it.
func TestGroupWorkspaceEnsure_MakesTheFolderOfLinks(t *testing.T) {
	t.Parallel()
	f := newGroupWorkspaceFixture(t)
	resp := f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant}, groupworkspace.Link{Name: "landing", Target: f.landing})

	assert.Equal(t, f.dir(), resp.Path)
	assert.Equal(t, []groupworkspace.LinkResult{
		{Name: "reliant", Target: f.reliant, Status: groupworkspace.LinkReady},
		{Name: "landing", Target: f.landing, Status: groupworkspace.LinkReady},
	}, resp.Links)
	assert.Equal(t, f.reliant, readLink(t, filepath.Join(f.dir(), "reliant")))
	got, err := os.ReadFile(filepath.Join(f.dir(), "landing", "README.md"))
	require.NoError(t, err)
	assert.Equal(t, "keep me", string(got))

	again := f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant}, groupworkspace.Link{Name: "landing", Target: f.landing})
	assert.Equal(t, resp, again, "idempotent")
}

// A machine that restarted, a member re-cloned elsewhere, a member detached:
// the next ensure puts the folder back to what it is sent.
func TestGroupWorkspaceEnsure_Reconciles(t *testing.T) {
	t.Parallel()
	f := newGroupWorkspaceFixture(t)
	f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant}, groupworkspace.Link{Name: "landing", Target: f.landing})

	// The folder vanished (a wiped volume): made again.
	require.NoError(t, os.RemoveAll(f.dir()))
	requireUntouched(t, f.reliant)
	resp := f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant}, groupworkspace.Link{Name: "landing", Target: f.landing})
	assert.True(t, resp.Ready("reliant"))
	assert.True(t, resp.Ready("landing"))

	// landing was cloned somewhere else: its link is repointed, and the old
	// checkout keeps its files.
	moved := t.TempDir()
	resp = f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant}, groupworkspace.Link{Name: "landing", Target: moved})
	assert.True(t, resp.Ready("landing"))
	assert.Equal(t, moved, readLink(t, filepath.Join(f.dir(), "landing")))
	requireUntouched(t, f.landing)

	// landing was detached: its link goes, its checkout stays.
	f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant})
	_, err := os.Lstat(filepath.Join(f.dir(), "landing"))
	assert.True(t, errors.Is(err, os.ErrNotExist), "a detached project's link is removed")
	requireUntouched(t, f.landing)
	assert.Equal(t, f.reliant, readLink(t, filepath.Join(f.dir(), "reliant")))
}

func TestGroupWorkspaceEnsure_CaseOnlyRename(t *testing.T) {
	t.Parallel()
	for _, changedTarget := range []bool{false, true} {
		t.Run(fmt.Sprint(changedTarget), func(t *testing.T) {
			f := newGroupWorkspaceFixture(t)
			f.ensure(t, groupworkspace.Link{Name: "api", Target: f.reliant})
			target := f.reliant
			if changedTarget {
				target = f.landing
			}
			resp := f.ensure(t, groupworkspace.Link{Name: "API", Target: target})
			require.True(t, resp.Ready("API"))
			assert.Equal(t, target, readLink(t, filepath.Join(f.dir(), "API")))
			entries, err := os.ReadDir(f.dir())
			require.NoError(t, err)
			require.Len(t, entries, 1, "no obsolete case-only alias remains")
			assert.Equal(t, target, readLink(t, filepath.Join(f.dir(), entries[0].Name())))
			requireUntouched(t, f.reliant)
			requireUntouched(t, f.landing)
		})
	}
}

// A checkout that is not on the machine gets no link (and loses a stale one);
// something the user put in the folder under a project's name is left alone.
func TestGroupWorkspaceEnsure_MissingCheckoutsAndConflicts(t *testing.T) {
	t.Parallel()
	f := newGroupWorkspaceFixture(t)
	f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant}, groupworkspace.Link{Name: "landing", Target: f.landing})

	gone := filepath.Join(t.TempDir(), "gone")
	require.NoError(t, os.Mkdir(filepath.Join(f.dir(), "docs"), 0o755))
	resp := f.ensure(t,
		groupworkspace.Link{Name: "reliant", Target: f.reliant},
		groupworkspace.Link{Name: "landing", Target: gone},
		groupworkspace.Link{Name: "docs", Target: f.landing},
	)
	assert.Equal(t, groupworkspace.LinkReady, resp.Links[0].Status)
	assert.Equal(t, groupworkspace.LinkMissing, resp.Links[1].Status)
	assert.Equal(t, groupworkspace.LinkConflict, resp.Links[2].Status)
	_, err := os.Lstat(filepath.Join(f.dir(), "landing"))
	assert.True(t, errors.Is(err, os.ErrNotExist), "no dangling link")
	fi, err := os.Lstat(filepath.Join(f.dir(), "docs"))
	require.NoError(t, err)
	assert.True(t, fi.IsDir(), "the user's directory is left as it is")
	requireUntouched(t, f.landing)
}

// Names that could leave the folder, duplicates, relative targets and a chat
// id that is not one path element are refused without touching the disk
// outside the folder.
func TestGroupWorkspaceEnsure_RefusesUnsafeInput(t *testing.T) {
	t.Parallel()
	f := newGroupWorkspaceFixture(t)
	_, err := f.g.ensure(context.Background(), groupworkspace.EnsureRequest{ChatID: "../escape"})
	require.Error(t, err)

	resp := f.ensure(t,
		groupworkspace.Link{Name: "../out", Target: f.reliant},
		groupworkspace.Link{Name: "reliant", Target: "relative/path"},
		groupworkspace.Link{Name: "landing", Target: f.landing},
		groupworkspace.Link{Name: "Landing", Target: f.reliant},
		groupworkspace.Link{Name: "loop", Target: filepath.Join(f.home, ".reliant", "group-workspaces")},
	)
	statuses := make([]string, len(resp.Links))
	for i, l := range resp.Links {
		statuses[i] = l.Status
	}
	assert.Equal(t, []string{groupworkspace.LinkFailed, groupworkspace.LinkFailed, groupworkspace.LinkReady, groupworkspace.LinkFailed, groupworkspace.LinkFailed}, statuses)
	_, err = os.Lstat(filepath.Join(f.home, ".reliant", "group-workspaces", "out"))
	assert.True(t, errors.Is(err, os.ErrNotExist))
}

// A file system that refuses symlinks (Windows without the right to make
// them) fails the link and says why; the server then keeps the chat in its
// primary's checkout.
func TestGroupWorkspaceEnsure_ALinkThatCannotBeMadeFails(t *testing.T) {
	t.Parallel()
	f := newGroupWorkspaceFixture(t)
	f.g.symlink = func(string, string) error { return errors.New("A required privilege is not held by the client.") }
	resp := f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant})
	require.Len(t, resp.Links, 1)
	assert.Equal(t, groupworkspace.LinkFailed, resp.Links[0].Status)
	assert.Contains(t, resp.Links[0].Detail, "privilege")
	assert.False(t, resp.Ready("reliant"))
}

// Removing the folder removes its links and then the folder, never what they
// point to; anything that is not a link keeps the folder in place.
func TestGroupWorkspaceRemove_RemovesOnlyLinks(t *testing.T) {
	t.Parallel()
	f := newGroupWorkspaceFixture(t)
	f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant}, groupworkspace.Link{Name: "landing", Target: f.landing})

	resp, err := f.g.remove(context.Background(), groupworkspace.RemoveRequest{ChatID: testGroupChat})
	require.NoError(t, err)
	assert.True(t, resp.Removed)
	_, err = os.Lstat(f.dir())
	assert.True(t, errors.Is(err, os.ErrNotExist))
	requireUntouched(t, f.reliant)
	requireUntouched(t, f.landing)

	resp, err = f.g.remove(context.Background(), groupworkspace.RemoveRequest{ChatID: testGroupChat})
	require.NoError(t, err)
	assert.True(t, resp.Removed, "already gone is removed")

	f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant})
	notes := filepath.Join(f.dir(), "notes.md")
	require.NoError(t, os.WriteFile(notes, []byte("mine"), 0o644))
	resp, err = f.g.remove(context.Background(), groupworkspace.RemoveRequest{ChatID: testGroupChat})
	require.NoError(t, err)
	assert.False(t, resp.Removed)
	assert.Equal(t, []string{notes}, resp.Left)
	_, err = os.Lstat(filepath.Join(f.dir(), "reliant"))
	assert.True(t, errors.Is(err, os.ErrNotExist), "the links went all the same")
	requireUntouched(t, f.reliant)
}

// A folder no ensure has used for the idle TTL (its chat archived while the
// machine was away) is removed by the next ensure of another chat; a recent
// one is kept.
func TestGroupWorkspaceEnsure_SweepsIdleFolders(t *testing.T) {
	t.Parallel()
	f := newGroupWorkspaceFixture(t)
	root := filepath.Join(f.home, ".reliant", "group-workspaces")
	idle := filepath.Join(root, "11111111-2222-3333-4444-555555555555")
	recent := filepath.Join(root, "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
	for _, dir := range []string{idle, recent} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.Symlink(f.landing, filepath.Join(dir, "landing")))
	}
	old := f.now.Add(-groupWorkspaceIdleTTL - time.Hour)
	require.NoError(t, os.Chtimes(idle, old, old))
	require.NoError(t, os.Chtimes(recent, f.now, f.now))

	f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant})
	_, err := os.Lstat(idle)
	assert.True(t, errors.Is(err, os.ErrNotExist), "the idle folder is removed")
	_, err = os.Lstat(filepath.Join(recent, "landing"))
	assert.NoError(t, err, "a folder in use is kept")
	requireUntouched(t, f.landing)
}

// The wire: the registered handlers answer the command's JSON.
func TestGroupWorkspaceCommands_AreRegistered(t *testing.T) {
	t.Parallel()
	for _, command := range []string{groupworkspace.EnsureCommand, groupworkspace.RemoveCommand} {
		_, err := DefaultRegistry().Handle(context.Background(), command, []byte(`{"chat_id":"../x"}`))
		require.Error(t, err, command)
		assert.Contains(t, err.Error(), "invalid chat id", command)
	}
	_, err := DefaultRegistry().Handle(context.Background(), groupworkspace.EnsureCommand, []byte("{"))
	require.Error(t, err, "a payload that is not JSON")
}

// The handler's answer decodes as the server reads it.
func TestGroupWorkspaceEnsure_AnswerIsTheWireShape(t *testing.T) {
	t.Parallel()
	f := newGroupWorkspaceFixture(t)
	resp := f.ensure(t, groupworkspace.Link{Name: "reliant", Target: f.reliant})
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	var decoded groupworkspace.EnsureResponse
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, f.dir(), decoded.Path)
	assert.True(t, decoded.Ready("reliant"))
}
