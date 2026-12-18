// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// recordingImporter records the imports a snapshot asks for.
type recordingImporter struct {
	mu   sync.Mutex
	reqs []memory.ImportRequest
}

func (r *recordingImporter) ImportFiles(_ context.Context, req memory.ImportRequest) (*memory.ImportResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
	return &memory.ImportResult{Imported: len(req.Files)}, nil
}

func (r *recordingImporter) calls() []memory.ImportRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]memory.ImportRequest(nil), r.reqs...)
}

func TestConfigSnapshot_FileMemoriesAreImportedForTheMachineOwner(t *testing.T) {
	f := newGitFlagFixture(t, true, "")
	imp := &recordingImporter{}
	f.svc.deps.Memories = imp
	push := func(ts int64, files ...*reliantv1.FileMemory) {
		t.Helper()
		require.NoError(t, f.svc.persistProjectConfigSnapshot(context.Background(), f.conn, &reliantv1.ProjectConfigSnapshot{
			ProjectPath: f.path, ConfigVersion: "v", DaemonTimestampUnixMs: ts, IsGitRepo: boolPtr(true),
			ForgeProjectName: testStringPtr(""), ForgeApps: &reliantv1.SyncedForgeApps{},
			FileMemories: files,
		}, false))
	}

	// A daemon older than the field, or a machine with no memory files:
	// nothing is imported.
	push(1000)
	require.Empty(t, imp.calls())

	push(2000,
		&reliantv1.FileMemory{Path: f.path + "/.claude/memory/a.md", Content: []byte("a"), Origin: reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_PROJECT},
		&reliantv1.FileMemory{Path: "/home/u/.claude/memory/b.md", Content: []byte("b"), Origin: reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_HOME},
		&reliantv1.FileMemory{Path: "/x.md", Content: []byte("x")}, // no origin: dropped
	)
	calls := imp.calls()
	require.Len(t, calls, 1)
	require.Equal(t, f.userID, calls[0].ActorUserID)
	require.Equal(t, f.conn.daemonID, calls[0].MachineID)
	require.NotEmpty(t, calls[0].MachineID)
	require.Equal(t, f.projectID, calls[0].ProjectID)
	require.Equal(t, []memory.ImportFile{
		{Path: f.path + "/.claude/memory/a.md", Content: "a", Origin: memory.FileOriginProject},
		{Path: "/home/u/.claude/memory/b.md", Content: "b", Origin: memory.FileOriginHome},
	}, calls[0].Files)

	// A stale snapshot is not stored, so nothing is imported from it.
	push(1500, &reliantv1.FileMemory{Path: "/y.md", Content: []byte("y"), Origin: reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_PROJECT})
	require.Len(t, imp.calls(), 1)
}
