package light_tool

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/mcpserver"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// ChatRows reads the caller's own chat (store.ChatExtStore).
type ChatRows interface {
	// GetChatRowWithUserCheck is core.ErrChatNotFound for a chat that is
	// missing, another person's, or only shared with the caller.
	GetChatRowWithUserCheck(ctx context.Context, id, userID string) (*core.ChatRow, error)
}

// Projects reads a project the caller may start a chat in, as StartChat does
// (projectaccess.Service).
type Projects interface {
	GetProjectWithUserCheck(ctx context.Context, id, userID string) (*core.Project, error)
}

// Orgs says which organization a new chat acts in (*orgs.Resolver; nil is a
// deployment with none).
type Orgs interface {
	ActingOrg(ctx context.Context, userID, requested string) (string, error)
}

// Rows reads what the tools are fitted to: the chat's project and its apps,
// and the forge apps of the person's projects (projectfacts.AppReads).
type Rows interface {
	GetProject(ctx context.Context, id string) (*core.Project, error)
	ListProjects(ctx context.Context, filters core.ProjectFilters) ([]*core.Project, error)
	ListRepoForgeAppsByProject(ctx context.Context, projectID string) ([]core.RepoForgeApp, error)
	ListProjectHostedAppLinks(ctx context.Context, projectIDs []string) ([]core.ProjectHostedAppLink, error)
}

// AmbientMemory says whether a thread works without Reliant's memory, by the
// rule its own turns follow (rowreads.Reads).
type AmbientMemory interface {
	// ThreadExcludesAmbientMemory only reads: ListLightTools declares no side
	// effects. The thread's next turn records what it finds.
	ThreadExcludesAmbientMemory(ctx context.Context, chatID, threadID string) (bool, error)
}

// ChatAudience says who can see a chat, by the rule Reliant's memory keeps
// personal facts by (store.MemoryScopeExtStore).
type ChatAudience interface {
	// GetMemoryChatContext's SeenOnlyByOwner is true while no one but the
	// chat's owner can read it: not shared with its org, no member added.
	GetMemoryChatContext(ctx context.Context, chatID string) (*store.MemoryChatContext, error)
}

// RuleFiles reads the reliant.md files the person's agents have in a project
// (store.ProjectConfigExtStore).
type RuleFiles interface {
	GetProjectRuleFiles(ctx context.Context, projectID, userID, daemonID string) (*store.ProjectRuleFiles, error)
}

// Memory reads what Reliant remembers, as an agent's prompt has it
// (memory.Service). It decides what may be shown in the chat.
type Memory interface {
	CoreFacts(ctx context.Context, req memory.ScopeRequest) (string, error)
}

// Executor is the executor agents' tools run through
// (*toolexec.RemoteExecutor).
type Executor interface {
	ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error)
}

// Connections says which integrations the chat's owner could authenticate
// with now, or why not, asked of the source the executor's integration tools
// use (*tools.ToolsFactory). One it could not judge may be missing.
type Connections interface {
	IntegrationAccess(ctx context.Context, chatID, thread string, integrationIDs []string) (map[string]httpaction.Access, error)
	// IntegrationAccessBy is the same for a chat the user has yet to start
	// in the org ("" for none).
	IntegrationAccessBy(ctx context.Context, userID, orgID string, integrationIDs []string) (map[string]httpaction.Access, error)
}

// Forge runs one read tool of Reliant Cloud's hosted MCP connector
// (*mcpserver.ForgeReader).
type Forge interface {
	Read(ctx context.Context, r mcpserver.ForgeRead) (*mcpserver.ForgeReadResult, error)
}
