// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// colonFolder is a folder name macOS and Linux both allow, and the way a
// screenshot or a dated folder is often named.
func colonFolder(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return "shop v2"
	}
	return "shop: v2 10:30"
}

// A chat on the main checkout whose folder is gone runs nowhere, is told so
// on every ask, and runs again as soon as the folder is there.
func TestEnsure_AMissingMainCheckoutRunsNowhereUntilItIsBack(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := filepath.Join(t.TempDir(), colonFolder(t))
	e := newWorkspaceEnsurer()
	req := toolexec.WorkspaceEnsureRequest{Path: project, Audience: "thread-a"}

	for range 2 {
		got := ensureVia(t, e, req)
		assert.Equal(t, toolexec.WorkspaceFallback, got.Status)
		assert.Empty(t, got.Path)
		assert.Nil(t, got.Notice)
		assert.NotEmpty(t, got.Detail)
	}

	require.NoError(t, os.Mkdir(project, 0o755))
	got := ensureVia(t, e, req)
	assert.Equal(t, toolexec.WorkspacePresent, got.Status)
	assert.Equal(t, project, got.Path)
	assert.Nil(t, got.Notice, "nothing ran elsewhere, so there is nothing to explain")
	if runtime.GOOS != "windows" {
		res := runExec(t, daemon.RunCommandRequest{Command: "pwd -P", WorkingDir: got.Path, TimeoutMs: 10_000})
		assert.Zero(t, res.ExitCode, res.Combined)
		assert.Contains(t, res.Stdout, filepath.Base(project))
	}
}

// A workspace that is gone with its project runs in the main checkout once
// that alone is back, and says so.
func TestEnsure_RunsInTheMainCheckoutOnceItIsBack(t *testing.T) {
	root := t.TempDir()
	gone, project := filepath.Join(root, "workspace"), filepath.Join(root, "project")
	e := newWorkspaceEnsurer()
	req := toolexec.WorkspaceEnsureRequest{Path: gone, FallbackPath: project, Audience: "thread-a"}
	assert.Empty(t, ensureVia(t, e, req).Path)

	require.NoError(t, os.Mkdir(project, 0o755))
	got := ensureVia(t, e, req)
	assert.Equal(t, project, got.Path)
	require.NotNil(t, got.Notice)
	assert.Equal(t, project, got.Notice.RunningIn)
}

// The file tools create the directories above a new file. Under a folder that
// was just found missing they must not: a stray folder with one file in it
// would pass for the project from then on.
func TestFSWrites_DoNotBringBackAMissingFolder(t *testing.T) {
	project := filepath.Join(t.TempDir(), "shop")
	source := filepath.Join(t.TempDir(), "a.txt")
	require.NoError(t, os.WriteFile(source, []byte("x"), 0o644))
	ensure, err := json.Marshal(toolexec.WorkspaceEnsureRequest{Path: project})
	require.NoError(t, err)
	_, err = handleWorktreeEnsure(context.Background(), ensure)
	require.NoError(t, err)

	file := filepath.Join(project, "docs", "a.txt")
	data := base64.StdEncoding.EncodeToString([]byte("x"))
	writes := map[string]map[string]any{
		"fs.write_file":                {"path": file, "content": "x"},
		"fs.write_binary_file":         {"path": file, "data": data},
		daemon.CreateBinaryFileCommand: {"path": file, "data": data},
		"fs.mkdir":                     {"path": filepath.Dir(file)},
		"fs.copy":                      {"source": source, "destination": file},
	}
	run := func(ctx context.Context, name string) error {
		payload, err := json.Marshal(writes[name])
		require.NoError(t, err)
		if daemonpolicy.FileScopeFromContext(ctx) != nil {
			_, err = scopedFS(ctx, daemonpolicy.FileScopeFromContext(ctx), name, payload)
			return err
		}
		_, err = DefaultRegistry().Handle(ctx, name, payload)
		return err
	}
	for name := range writes {
		require.ErrorContains(t, run(context.Background(), name), "the folder "+project+" does not exist on this machine", name)
		assert.NoDirExists(t, project, name)
	}
	scoped := daemonpolicy.WithFileScope(context.Background(), &daemonpolicy.FileScope{})
	for _, name := range []string{"fs.write_file", "fs.write_binary_file", daemon.CreateBinaryFileCommand, "fs.mkdir"} {
		require.ErrorContains(t, run(scoped, name), "does not exist on this machine", name)
		assert.NoDirExists(t, project, name)
	}

	// A path beside it is no concern of the check, and making the folder
	// itself is how it comes back.
	writes["fs.mkdir"]["path"] = project + "-2"
	require.NoError(t, run(context.Background(), "fs.mkdir"))
	writes["fs.mkdir"]["path"] = project
	require.NoError(t, run(context.Background(), "fs.mkdir"))
	require.NoError(t, run(context.Background(), "fs.write_file"))
	assert.FileExists(t, file)
}

// A folder nobody has asked about for a while is the user's to create.
func TestMissingFolder_IsForgotten(t *testing.T) {
	now := time.Now()
	e := newWorkspaceEnsurer()
	e.now = func() time.Time { return now }
	gone := filepath.Join(t.TempDir(), "shop")
	ensureVia(t, e, toolexec.WorkspaceEnsureRequest{Path: gone})
	assert.Equal(t, gone, e.missingFolder(filepath.Join(gone, "a")))
	assert.Empty(t, e.missingFolder(gone))
	now = now.Add(missingFolderTTL + time.Second)
	assert.Empty(t, e.missingFolder(filepath.Join(gone, "a")))
}

// A command that names no folder would start in the daemon's own.
func TestExec_WithoutAFolderIsRefused(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	payload, err := json.Marshal(daemon.RunCommandRequest{Command: "echo x > '" + marker + "'", TimeoutMs: 10_000})
	require.NoError(t, err)
	_, err = handleExecRun(context.Background(), payload)
	require.ErrorContains(t, err, "no working directory was given")
	_, err = handleExecBGStart(context.Background(), payload)
	require.ErrorContains(t, err, "no working directory was given")
	assert.NoFileExists(t, marker)
}
