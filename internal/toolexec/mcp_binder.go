package toolexec

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// MCPContextBinder attaches an execution-time MCP runtime to a tool context.
type MCPContextBinder interface {
	Bind(toolCtx *rctx.ToolContext) *rctx.ToolContext
}

// MCPContextBinderFunc adapts a function to MCPContextBinder.
type MCPContextBinderFunc func(toolCtx *rctx.ToolContext) *rctx.ToolContext

func (f MCPContextBinderFunc) Bind(toolCtx *rctx.ToolContext) *rctx.ToolContext {
	if f == nil {
		return toolCtx
	}
	return f(toolCtx)
}

// NewLocalMCPContextBinder binds a local manager-backed MCP runtime.
func NewLocalMCPContextBinder(runtime mcp.Runtime) MCPContextBinder {
	return MCPContextBinderFunc(func(toolCtx *rctx.ToolContext) *rctx.ToolContext {
		if toolCtx == nil || runtime == nil {
			return toolCtx
		}
		return toolCtx.WithMCP(runtime)
	})
}

// NewDaemonMCPContextBinder binds a daemon-backed MCP runtime resolved from execution context.
func NewDaemonMCPContextBinder(router DaemonRouter) MCPContextBinder {
	loads := newMCPLoads()
	return MCPContextBinderFunc(func(toolCtx *rctx.ToolContext) *rctx.ToolContext {
		// A run with no machine has no MCP servers: every user-configured
		// server runs on the daemon. A call refused a machine has none either.
		if toolCtx == nil || router == nil || nomachine.Is(toolCtx.Context) || daemon.RefusalOf(toolCtx.Daemon) != nil {
			return toolCtx
		}
		userID, ok := auth.GetUserIDFromContext(toolCtx.Context)
		if !ok || userID == "" {
			return toolCtx
		}
		return toolCtx.WithMCP(&daemonMCPRuntime{router: router, userID: userID, chatID: nomachine.ChatID(toolCtx.Context), selector: DaemonSelectorFromContext(toolCtx.Context), loads: loads})
	})
}

type daemonMCPRuntime struct {
	router   DaemonRouter
	userID   string
	selector *DaemonSelector
	// chatID is nomachine.ChatID of the context this was bound to: listing and
	// calling take no context, and the router must still be told whose work
	// they are.
	chatID string
	// loads bounds how long a caller waits on this machine's MCP loading
	// (mcp_load_budget.go). Nil waits for the daemon's answer, as before.
	loads *mcpLoads
}

// MCPListIdentity names whose listing this is: the user, and the daemon the
// selector points at. Two callers with the same project path but a different
// user or daemon see different servers, so they must never share a cached list
// (tools.MCPListIdentity). A nil selector is "default resolution", a distinct
// identity of its own.
func (r *daemonMCPRuntime) MCPListIdentity() string {
	var b strings.Builder
	b.WriteString("user=")
	b.WriteString(r.userID)
	if s := r.selector; s != nil {
		fmt.Fprintf(&b, "|id=%s|name=%s|type=%s", s.ID, s.Name, s.Type)
		keys := make([]string, 0, len(s.Labels))
		for k := range s.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "|label:%s=%s", k, s.Labels[k])
		}
	}
	return b.String()
}

func (r *daemonMCPRuntime) send(ctx context.Context, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if r.chatID != "" {
		ctx = nomachine.WithChat(ctx, r.chatID)
	}
	return SendDaemonCommandForSelector(ctx, r.router, r.userID, r.selector, commandType, payload, timeoutMs)
}

func (r *daemonMCPRuntime) EnsureProjectServersLoaded(ctx context.Context, projectPath string) *mcp.ProjectServerLoadResult {
	if projectPath == "" {
		return &mcp.ProjectServerLoadResult{LoadedServers: []string{}, FailedServers: []string{}, Errors: map[string]error{}}
	}
	if r.loads == nil {
		result, err := r.ensureLoaded(ctx, projectPath)
		if err != nil {
			return failedMCPLoad(projectPath, err)
		}
		return result
	}
	// A run whose org stamps an MCP allowlist loads only what it allows: its
	// load is not shared with a run under another (or no) allowlist.
	identity := r.MCPListIdentity()
	if stamp := daemonpolicy.OrgStampFromContext(ctx); stamp != nil && stamp.MCP != nil {
		raw, _ := json.Marshal(stamp.MCP)
		identity += "|org_policy=" + string(raw)
	}
	return r.loads.ensure(ctx, identity, projectPath, func(ctx context.Context) (*mcp.ProjectServerLoadResult, error) {
		return r.ensureLoaded(ctx, projectPath)
	})
}

// ensureLoaded sends mcp.ensure_loaded and waits for the answer. The error is
// a failure to get one — the machine did not answer, or answered garbage —
// and is distinct from servers the machine tried and failed to start, which
// are in the result.
func (r *daemonMCPRuntime) ensureLoaded(ctx context.Context, projectPath string) (*mcp.ProjectServerLoadResult, error) {
	// The run's org stamp rides along: a machine that reads it starts no
	// server the org does not allow (mcp.Manager); one that predates it
	// ignores the field.
	req := map[string]interface{}{"project_path": projectPath}
	if v := daemonpolicy.OrgStampFromContext(ctx).ContextValue(); v != nil {
		req[daemonpolicy.OrgStampContextKey] = v
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	respData, err := r.send(ctx, "mcp.ensure_loaded", payload, int32(mcpLoadCommandTimeout.Milliseconds()))
	if err != nil {
		return nil, err
	}
	var resp struct {
		LoadedServers []string          `json:"loaded_servers"`
		FailedServers []string          `json:"failed_servers"`
		Errors        map[string]string `json:"errors,omitempty"`
	}
	if err := json.Unmarshal(respData, &resp); err != nil {
		return nil, err
	}
	result := &mcp.ProjectServerLoadResult{
		LoadedServers: resp.LoadedServers,
		FailedServers: resp.FailedServers,
		Errors:        make(map[string]error, len(resp.Errors)),
	}
	for name, msg := range resp.Errors {
		result.Errors[name] = fmt.Errorf("%s", msg)
	}
	return result, nil
}

func (r *daemonMCPRuntime) ListProjectTools(projectPath string) (map[string][]mcp.Tool, error) {
	listed, _, err := r.listTools(projectPath)
	return listed, err
}

// ListProjectToolsReport is ListProjectTools with how each server answered
// (tools.MCPListReporter).
func (r *daemonMCPRuntime) ListProjectToolsReport(projectPath string) (map[string][]mcp.Tool, mcp.ListReport, error) {
	return r.listTools(projectPath)
}

func (r *daemonMCPRuntime) ListAllTools() (map[string][]mcp.Tool, error) {
	listed, _, err := r.listTools("")
	return listed, err
}

func (r *daemonMCPRuntime) ProjectCallTool(session, projectPath, serverName, toolName string, arguments map[string]interface{}) (*mcp.ToolResult, error) {
	return r.callTool(session, projectPath, serverName, toolName, arguments)
}

func (r *daemonMCPRuntime) CallTool(session, serverName, toolName string, arguments map[string]interface{}) (*mcp.ToolResult, error) {
	return r.callTool(session, "", serverName, toolName, arguments)
}

func (r *daemonMCPRuntime) callTool(session, projectPath, serverName, toolName string, arguments map[string]interface{}) (*mcp.ToolResult, error) {
	payload, err := json.Marshal(map[string]interface{}{
		"session_key":  session,
		"project_path": projectPath,
		"server_name":  serverName,
		"tool_name":    toolName,
		"arguments":    arguments,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal mcp call payload: %w", err)
	}
	respData, err := r.send(context.Background(), "mcp.call_tool", payload, int32((120 * time.Second).Milliseconds()))
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result *mcp.ToolResult `json:"result,omitempty"`
		Error  string          `json:"error,omitempty"`
	}
	if err := json.Unmarshal(respData, &resp); err != nil {
		return nil, fmt.Errorf("unmarshal mcp.call_tool response: %w", err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	if resp.Result == nil {
		return nil, fmt.Errorf("empty tool result from daemon")
	}
	return resp.Result, nil
}

// noteBusy records a listing the machine refused as busy, so the turns behind
// this one do not each ask to be refused.
func (r *daemonMCPRuntime) noteBusy(err error) {
	if r.loads != nil && IsRecoveryFinalizing(err) {
		r.loads.recordBusy(r.MCPListIdentity())
	}
}

func (r *daemonMCPRuntime) listTools(projectPath string) (listed map[string][]mcp.Tool, report mcp.ListReport, err error) {
	// A machine that is not answering MCP commands would hold this listing
	// for its full timeout. The error makes the caller keep the last good
	// listing instead.
	if r.loads != nil {
		if err := r.loads.unresponsive(r.MCPListIdentity()); err != nil {
			return nil, report, err
		}
	}
	payload, err := json.Marshal(map[string]string{"project_path": projectPath})
	if err != nil {
		return nil, report, fmt.Errorf("marshal mcp server status payload: %w", err)
	}
	respData, err := r.send(context.Background(), "mcp.server_status", payload, int32((10 * time.Second).Milliseconds()))
	if err != nil {
		r.noteBusy(err)
		return nil, report, err
	}
	var status struct {
		Servers []struct {
			Name string `json:"name"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(respData, &status); err != nil {
		return nil, report, fmt.Errorf("unmarshal mcp.server_status response: %w", err)
	}

	// One server that cannot list its tools (it failed to start, or its
	// command is gone) leaves out only its own tools, as mcp.Manager's
	// listing does. It used to fail the whole listing, so every other
	// server's tools went missing from the turn with it.
	result := make(map[string][]mcp.Tool)
	var failures []string
	for _, server := range status.Servers {
		listPayload, err := json.Marshal(map[string]string{
			"project_path": projectPath,
			"server_name":  server.Name,
		})
		if err != nil {
			return nil, report, fmt.Errorf("marshal mcp.list_tools payload: %w", err)
		}
		listRespData, err := r.send(context.Background(), "mcp.list_tools", listPayload, int32((10 * time.Second).Milliseconds()))
		if err != nil {
			r.noteBusy(err)
			return nil, report, err
		}
		var listResp struct {
			Tools []mcp.Tool `json:"tools"`
			Error string     `json:"error,omitempty"`
		}
		if err := json.Unmarshal(listRespData, &listResp); err != nil {
			return nil, report, fmt.Errorf("unmarshal mcp.list_tools response: %w", err)
		}
		if listResp.Error != "" {
			failures = append(failures, server.Name+": "+listResp.Error)
			report.Failed = append(report.Failed, server.Name)
			continue
		}
		report.Answered = append(report.Answered, server.Name)
		if len(listResp.Tools) > 0 {
			result[server.Name] = listResp.Tools
		}
	}
	if len(failures) > 0 && len(result) == 0 {
		return nil, report, fmt.Errorf("failed to list tools from any MCP server: %s", strings.Join(failures, "; "))
	}
	return result, report, nil
}
