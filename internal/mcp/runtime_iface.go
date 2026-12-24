package mcp

import "context"

// Compile-time interface assertion: *Manager must implement Runtime.
var _ Runtime = (*Manager)(nil)

// Runtime is the execution-time MCP interface consumed by tool/runtime code.
// Implementations may be backed by a local Manager or a daemon/NATS proxy.
//
// The leading `session` on the call methods identifies the caller whose view of
// a stateful server must stay private — in practice the agent thread. It is
// honoured only by session-scoped servers (see session.go); for every other
// server the callers share one client and the key is ignored. Empty means "no
// session", which is what a CLI or one-off daemon command passes.
type Runtime interface {
	EnsureProjectServersLoaded(ctx context.Context, projectPath string) *ProjectServerLoadResult
	ListProjectTools(projectPath string) (map[string][]Tool, error)
	ListAllTools() (map[string][]Tool, error)
	ProjectCallTool(session, projectPath, serverName, toolName string, arguments map[string]interface{}) (*ToolResult, error)
	CallTool(session, serverName, toolName string, arguments map[string]interface{}) (*ToolResult, error)
}

// ListReport says which servers a listing asked, by how each answered. A
// listing leaves out the tools of a server that could not list them, so the
// tools alone do not say whether they are all there.
type ListReport struct {
	// Answered are the servers that listed their tools, however many.
	Answered []string
	// Failed are the servers that could not: still starting, or failed to
	// start. A machine reports the ones other projects' servers failed on too.
	Failed []string
}

// ToolsChangedSettingKey is the user-level setting stamped whenever one of the
// user's MCP servers is started, stopped or restarted from Settings. A list of
// their servers' tools made under an older stamp is not reused: a restart can
// change what a server offers with its config unchanged. It is the user's, not
// a project's, because projects share one process per server name.
const ToolsChangedSettingKey = "mcp.tools_changed_at"
