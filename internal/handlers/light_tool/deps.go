package light_tool

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/mcpserver"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// ChatRows reads the caller's own chat (store.ChatExtStore).
type ChatRows interface {
	// GetChatRowWithUserCheck is core.ErrChatNotFound for a chat that is
	// missing, another person's, or only shared with the caller.
	GetChatRowWithUserCheck(ctx context.Context, id, userID string) (*core.ChatRow, error)
}

// Projects reads what a tool's words and defaults are fitted to: the chat's
// project, and the forge apps of the person's projects (rowreads.Reads).
type Projects interface {
	GetProject(ctx context.Context, id string) (*core.Project, error)
	ListProjects(ctx context.Context, filters core.ProjectFilters) ([]*core.Project, error)
	ListRepoForgeAppsByProject(ctx context.Context, projectID string) ([]core.RepoForgeApp, error)
}

// Executor is the executor agents' tools run through
// (*toolexec.RemoteExecutor).
type Executor interface {
	ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error)
}

// Connections says which integrations the chat's owner could authenticate
// with now, asked of the source the executor's integration tools use
// (*tools.ToolsFactory).
type Connections interface {
	UsableIntegrations(ctx context.Context, chatID, thread string, integrationIDs []string) (map[string]bool, error)
}

// Forge runs one read tool of Reliant Cloud's hosted MCP connector
// (*mcpserver.ForgeReader).
type Forge interface {
	Read(ctx context.Context, r mcpserver.ForgeRead) (*mcpserver.ForgeReadResult, error)
}
