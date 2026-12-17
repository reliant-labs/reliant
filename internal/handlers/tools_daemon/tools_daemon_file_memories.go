package tools_daemon

import (
	"context"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/memory"
)

// importSnapshotFileMemories imports the agent-written memory files a stored
// snapshot carries (.claude/memory, ProjectConfigSnapshot.file_memories) into
// the memory store, as facts of the machine's owner. The daemon is the only
// process that reads files, so the snapshot is how they reach the server.
//
// A snapshot without files — from a daemon older than the field, or a
// machine with none — imports nothing and retires nothing. The import is
// idempotent per file (memory.ImportFiles), so the snapshot pushed on every
// change and connect re-imports only what changed. Best effort: the
// snapshot is already stored, and a failure is logged, never returned.
func (s *Service) importSnapshotFileMemories(ctx context.Context, conn *daemonConnection, project *db.Project, snapshot *reliantv1.ProjectConfigSnapshot) {
	files := snapshot.GetFileMemories()
	if s.deps.Memories == nil || len(files) == 0 || project == nil || conn == nil {
		return
	}
	req := memory.ImportRequest{ActorUserID: conn.userID, MachineID: conn.daemonID, ProjectID: project.ID, Files: make([]memory.ImportFile, 0, len(files))}
	for _, f := range files {
		var origin memory.FileOrigin
		switch f.GetOrigin() {
		case reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_PROJECT:
			origin = memory.FileOriginProject
		case reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_HOME:
			origin = memory.FileOriginHome
		default:
			continue
		}
		req.Files = append(req.Files, memory.ImportFile{Path: f.GetPath(), Content: string(f.GetContent()), Origin: origin})
	}
	res, err := s.deps.Memories.ImportFiles(ctx, req)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Could not import the machine's memory files",
			"error", err, "projectID", project.ID, "daemonID", conn.daemonID)
		return
	}
	if res.Imported+res.Superseded > 0 {
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Imported the machine's memory files",
			"projectID", project.ID, "daemonID", conn.daemonID,
			"imported", res.Imported, "superseded", res.Superseded, "unchanged", res.Unchanged, "skipped", res.Skipped)
	}
}
