// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/gitutil"
	"github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"golang.org/x/sync/singleflight"
)

// mcpMgrPtr is the package-level MCP manager instance used by MCP runtime
// commands. Atomic for the same reason as terminalMgr: written by
// newDaemonClient, read from handler goroutines with no happens-before between
// them.
var mcpMgrPtr atomic.Pointer[mcp.Manager]

// SetMCPManager sets the MCP manager used by MCP runtime command handlers.
// Safe for concurrent use.
func SetMCPManager(m *mcp.Manager) {
	mcpMgrPtr.Store(m)
}

// mcpMgr returns the current MCP manager, or nil if unset.
func mcpMgr() *mcp.Manager {
	return mcpMgrPtr.Load()
}

func init() {
	RegisterCommand("mcp.write_config", handleWriteConfig)
	RegisterCommand("mcp.ensure_gitignore", handleEnsureGitignore)
	RegisterCommand("mcp.install_bundle", handleInstallBundle)
	RegisterCommand("mcp.install_skill_bundle", handleInstallSkillBundle)
	RegisterCommand("mcp.check_resource", handleCheckResource)
	RegisterCommand("mcp.server_status", handleMCPServerStatus)
	RegisterCommand("mcp.manage_server", handleMCPManageServer)
	RegisterCommand("mcp.list_tools", handleMCPListTools)
	RegisterCommand("mcp.call_tool", handleMCPCallTool)
	RegisterCommand("mcp.ensure_loaded", handleMCPEnsureLoaded)
}

// --- mcp.write_config ---

type writeConfigRequest struct {
	Scope       string `json:"scope"`
	ProjectPath string `json:"project_path"`
	Content     string `json:"content"`
}

type writeConfigResponse struct {
	Success bool   `json:"success"`
	Path    string `json:"path"`
	Error   string `json:"error,omitempty"`
}

func mcpConfigPathForScope(scope, projectPath string) (string, error) {
	switch scope {
	case "user", "global":
		return filepath.Join(projectconfig.GetUserConfigDir(), projectconfig.MCPConfigFileName), nil
	case "local", "project_local":
		if projectPath == "" {
			return "", fmt.Errorf("project_path is required for local scope")
		}
		return filepath.Join(projectPath, projectconfig.ReliantLocalDir, projectconfig.MCPConfigFileName), nil
	case "", "project":
		if projectPath == "" {
			return "", fmt.Errorf("project_path is required for project scope")
		}
		return filepath.Join(projectPath, projectconfig.ReliantDir, projectconfig.MCPConfigFileName), nil
	default:
		return "", fmt.Errorf("unsupported scope: %s", scope)
	}
}

func handleWriteConfig(_ context.Context, payload []byte) ([]byte, error) {
	var req writeConfigRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	mcpPath, err := mcpConfigPathForScope(req.Scope, req.ProjectPath)
	if err != nil {
		return json.Marshal(writeConfigResponse{Error: err.Error()})
	}

	dir := filepath.Dir(mcpPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return json.Marshal(writeConfigResponse{Error: fmt.Sprintf("failed to create config directory: %v", err)})
	}

	if err := os.WriteFile(mcpPath, []byte(req.Content), 0o644); err != nil {
		return json.Marshal(writeConfigResponse{Error: fmt.Sprintf("failed to write mcp.json: %v", err)})
	}

	return json.Marshal(writeConfigResponse{Success: true, Path: mcpPath})
}

// --- mcp.ensure_gitignore ---

type ensureGitignoreRequest struct {
	ProjectPath string `json:"project_path"`
	Pattern     string `json:"pattern"`
}

type ensureGitignoreResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

func handleEnsureGitignore(_ context.Context, payload []byte) ([]byte, error) {
	var req ensureGitignoreRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	if err := gitutil.EnsureGitignoreContains(req.ProjectPath, req.Pattern); err != nil {
		return json.Marshal(ensureGitignoreResponse{Error: err.Error()})
	}

	return json.Marshal(ensureGitignoreResponse{Success: true})
}

// --- mcp.install_bundle ---

type installBundleFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type installBundleRequest struct {
	TargetDir      string              `json:"target_dir"`
	Files          []installBundleFile `json:"files"`
	ConflictPolicy string              `json:"conflict_policy"`
}

type installBundleResponse struct {
	Installed int    `json:"installed"`
	Skipped   int    `json:"skipped"`
	Error     string `json:"error,omitempty"`
}

// handleInstallBundle writes a bundle under the absolute TargetDir the server
// computed.
//
// Deprecated: servers send mcp.install_skill_bundle, which names a scope and
// lets this machine resolve it. The server cannot know this machine's home
// directory, so a global-scope TargetDir it computed was its own. Kept for
// servers that still send it.
func handleInstallBundle(_ context.Context, payload []byte) ([]byte, error) {
	var req installBundleRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	if strings.TrimSpace(req.TargetDir) == "" {
		return json.Marshal(installBundleResponse{Error: "target_dir is required"})
	}
	return json.Marshal(installBundleFiles(req.TargetDir, req.Files, req.ConflictPolicy))
}

// --- mcp.install_skill_bundle ---

// installSkillBundleRequest names where a bundle goes by scope, the same
// scopes mcp.write_config takes, so this machine resolves the directory: the
// global one is under this machine's user config dir, which the server has no
// way to know.
type installSkillBundleRequest struct {
	Scope          string              `json:"scope"`
	ProjectPath    string              `json:"project_path"`
	Files          []installBundleFile `json:"files"`
	ConflictPolicy string              `json:"conflict_policy"`
}

// skillsDirForScope is the skills directory beside the mcp.json that
// mcpConfigPathForScope resolves for the same scope.
func skillsDirForScope(scope, projectPath string) (string, error) {
	mcpPath, err := mcpConfigPathForScope(scope, projectPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(mcpPath), "skills"), nil
}

func handleInstallSkillBundle(_ context.Context, payload []byte) ([]byte, error) {
	var req installSkillBundleRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	targetDir, err := skillsDirForScope(req.Scope, req.ProjectPath)
	if err != nil {
		return json.Marshal(installBundleResponse{Error: err.Error()})
	}
	return json.Marshal(installBundleFiles(targetDir, req.Files, req.ConflictPolicy))
}

func installBundleFiles(targetDir string, files []installBundleFile, conflictPolicy string) installBundleResponse {
	installed := 0
	skipped := 0

	for _, f := range files {
		safePath, err := safeInstallBundlePath(targetDir, f.Path)
		if err != nil {
			return installBundleResponse{Error: err.Error()}
		}

		if err := os.MkdirAll(filepath.Dir(safePath), 0o755); err != nil {
			return installBundleResponse{Error: fmt.Sprintf("failed to create directory: %v", err)}
		}

		_, statErr := os.Stat(safePath)
		exists := statErr == nil
		shouldWrite, _ := applyBundleConflictPolicy(exists, conflictPolicy)
		if !shouldWrite {
			skipped++
			continue
		}

		if err := os.WriteFile(safePath, []byte(f.Content), 0o644); err != nil {
			return installBundleResponse{Error: fmt.Sprintf("failed to write file %s: %v", f.Path, err)}
		}
		installed++
	}

	return installBundleResponse{Installed: installed, Skipped: skipped}
}

func safeInstallBundlePath(root, rel string) (string, error) {
	cleanRel := filepath.Clean(rel)
	if cleanRel == "." || cleanRel == "" {
		return "", fmt.Errorf("empty bundle file path")
	}
	if filepath.IsAbs(cleanRel) {
		return "", fmt.Errorf("absolute bundle file path is not allowed: %s", rel)
	}
	if strings.HasPrefix(cleanRel, "..") || strings.Contains(cleanRel, string(filepath.Separator)+"..") {
		return "", fmt.Errorf("path traversal is not allowed: %s", rel)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absPath, err := filepath.Abs(filepath.Join(root, cleanRel))
	if err != nil {
		return "", err
	}
	if absPath != absRoot && !strings.HasPrefix(absPath, absRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("bundle path escapes target root: %s", rel)
	}
	return absPath, nil
}

func applyBundleConflictPolicy(existing bool, policy string) (shouldWrite bool, requiresPrompt bool) {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "", "skip":
		if existing {
			return false, false
		}
		return true, false
	case "overwrite":
		return true, false
	case "prompt":
		if existing {
			return false, true
		}
		return true, false
	default:
		if existing {
			return false, false
		}
		return true, false
	}
}

// --- mcp.check_resource ---

type checkResourceRequest struct {
	Path string `json:"path"`
}

type checkResourceResponse struct {
	Exists bool   `json:"exists"`
	Error  string `json:"error,omitempty"`
}

func handleCheckResource(_ context.Context, payload []byte) ([]byte, error) {
	var req checkResourceRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	expandedPath := os.ExpandEnv(req.Path) //nolint:forbidigo // expands the $VAR references in a user's MCP resource path against the daemon's (the user's) environment, as their shell would; not configuration
	_, err := os.Stat(expandedPath)
	exists := err == nil

	return json.Marshal(checkResourceResponse{Exists: exists})
}

// --- mcp.server_status ---

type mcpServerStatusRequest struct {
	ProjectPath string `json:"project_path"`
}

type mcpServerStatusEntry struct {
	Name             string          `json:"name"`
	Connected        bool            `json:"connected"`
	Healthy          bool            `json:"healthy"`
	LastError        string          `json:"last_error,omitempty"`
	ServerInfo       *mcp.ServerInfo `json:"server_info,omitempty"`
	ToolCount        int             `json:"tool_count"`
	ResourcesEnabled bool            `json:"resources_enabled"`
	PromptsEnabled   bool            `json:"prompts_enabled"`
}

type mcpServerStatusResponse struct {
	Servers []mcpServerStatusEntry `json:"servers"`
}

func handleMCPServerStatus(ctx context.Context, payload []byte) ([]byte, error) {
	// Load once: a concurrent SetMCPManager must not swap the manager out from
	// under this handler mid-way through.
	mgr := mcpMgr()
	if mgr == nil {
		return json.Marshal(mcpServerStatusResponse{Servers: []mcpServerStatusEntry{}})
	}

	var req mcpServerStatusRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	var clients map[string]mcp.Client
	var healthStatus map[string]bool
	if req.ProjectPath != "" {
		clients = mgr.GetProjectClients(req.ProjectPath)
		healthStatus = mgr.GetProjectHealthStatus(req.ProjectPath)
		// A server another checkout of the project started (a worktree) is
		// running for this one too when this one declares it the same way;
		// left out, it read as disconnected here. SharedProjectClients
		// leaves out whatever this project would not run as it is, so
		// nothing beyond the project's own config is reported.
		if shared := mgr.SharedProjectClients(ctx, req.ProjectPath); len(shared) > 0 {
			if clients == nil {
				clients = make(map[string]mcp.Client, len(shared))
			}
			health := mgr.GetHealthStatus()
			for name, client := range shared {
				clients[name] = client
				healthStatus[name] = health[name]
			}
		}
	} else {
		clients = mgr.GetAllClients()
		healthStatus = mgr.GetHealthStatus()
	}

	entries := make([]mcpServerStatusEntry, 0, len(clients))
	for name, client := range clients {
		entry := mcpServerStatusEntry{
			Name:      name,
			Connected: client.IsConnected(),
			Healthy:   healthStatus[name],
		}
		if info := client.ServerInfo(); info != nil {
			entry.ServerInfo = info
			entry.ResourcesEnabled = info.Capabilities.Resources != nil
			entry.PromptsEnabled = info.Capabilities.Prompts != nil
		}
		// A project's count never starts a server: a dir-scoped server's
		// first start can outlast the caller's whole status budget, and the
		// count is only what is known. Its tools come from mcp.list_tools.
		if req.ProjectPath != "" {
			if n, ok := mgr.ProjectToolCount(req.ProjectPath, name); ok {
				entry.ToolCount = n
			}
		} else if tools, err := client.ListTools(); err == nil {
			entry.ToolCount = len(tools)
		}

		var lastErr error
		if req.ProjectPath != "" {
			lastErr = mgr.GetProjectLastError(req.ProjectPath, name)
		} else {
			lastErr = mgr.GetLastError(name)
		}
		if lastErr != nil {
			entry.LastError = lastErr.Error()
		}

		entries = append(entries, entry)
	}

	// Also include servers that have errors but no running client
	// (they failed to start and are in healthChecks but not in clients)
	healthAll := mgr.GetHealthStatus()
	for name := range healthAll {
		if _, exists := clients[name]; exists {
			continue // already included
		}
		var lastErr error
		if req.ProjectPath != "" {
			lastErr = mgr.GetProjectLastError(req.ProjectPath, name)
		} else {
			lastErr = mgr.GetLastError(name)
		}
		if lastErr != nil {
			entries = append(entries, mcpServerStatusEntry{
				Name:      name,
				Connected: false,
				Healthy:   false,
				LastError: lastErr.Error(),
			})
		}
	}

	return json.Marshal(mcpServerStatusResponse{Servers: entries})
}

// --- mcp.manage_server ---

type mcpManageServerRequest struct {
	Action      string                   `json:"action"` // "add", "remove", "restart"
	ProjectPath string                   `json:"project_path"`
	ServerName  string                   `json:"server_name"`
	Config      *projectconfig.MCPServer `json:"config,omitempty"` // required for add/restart

	// PreferProjectConfig asks an add or restart for a project to start the
	// server as the project's config files on this machine declare it now,
	// and to use Config only when they declare no such server. The server
	// sends Config from its synced copy of those files, which trails an edit
	// by a few seconds. A daemon that predates the field ignores it and starts
	// Config, which is what every daemon did before.
	PreferProjectConfig bool `json:"prefer_project_config,omitempty"`
}

type mcpManageServerResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// manageServerRemovalReason is what a removal through mcp.manage_server logs:
// the server asked, on behalf of a user's MCP settings change (uninstall,
// disable, move scope, edit config).
const manageServerRemovalReason = "manage_server remove (MCP settings change)"

func handleMCPManageServer(ctx context.Context, payload []byte) ([]byte, error) {
	mgr := mcpMgr()
	if mgr == nil {
		return json.Marshal(mcpManageServerResponse{Error: "MCP manager not initialized"})
	}

	var req mcpManageServerRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	if req.PreferProjectConfig && req.ProjectPath != "" && (req.Action == "add" || req.Action == "restart") {
		if current, ok := mgr.ProjectServerConfig(ctx, req.ProjectPath, req.ServerName); ok {
			if !current.Enabled {
				return json.Marshal(mcpManageServerResponse{Error: fmt.Sprintf("MCP server %q is disabled in this project's MCP config", req.ServerName)})
			}
			req.Config = &current
		}
	}

	var err error
	switch req.Action {
	case "add":
		if req.Config == nil {
			return json.Marshal(mcpManageServerResponse{Error: "config is required for add action"})
		}
		if req.ProjectPath != "" {
			err = mgr.AddProjectServer(ctx, req.ProjectPath, req.ServerName, *req.Config)
		} else {
			err = mgr.AddServer(ctx, req.ServerName, *req.Config)
		}
	case "remove":
		if req.ProjectPath != "" {
			err = mgr.RemoveProjectServer(req.ProjectPath, req.ServerName, manageServerRemovalReason)
		} else {
			err = mgr.RemoveServer(req.ServerName, manageServerRemovalReason)
		}
	case "restart":
		if req.Config == nil {
			return json.Marshal(mcpManageServerResponse{Error: "config is required for restart action"})
		}
		if req.ProjectPath != "" {
			err = mgr.RestartProjectServer(ctx, req.ProjectPath, req.ServerName, *req.Config)
		} else {
			// restart = remove + add
			_ = mgr.RemoveServer(req.ServerName, "manage_server restart")
			err = mgr.AddServer(ctx, req.ServerName, *req.Config)
		}
	default:
		return json.Marshal(mcpManageServerResponse{Error: fmt.Sprintf("unknown action: %s", req.Action)})
	}

	if err != nil {
		return json.Marshal(mcpManageServerResponse{Error: err.Error()})
	}
	return json.Marshal(mcpManageServerResponse{Success: true})
}

// --- mcp.list_tools ---

type mcpListToolsRequest struct {
	ProjectPath string `json:"project_path"`
	ServerName  string `json:"server_name"`
}

type mcpListToolsResponse struct {
	Tools []mcp.Tool `json:"tools"`
	Error string     `json:"error,omitempty"`
}

func handleMCPListTools(_ context.Context, payload []byte) ([]byte, error) {
	mgr := mcpMgr()
	if mgr == nil {
		return json.Marshal(mcpListToolsResponse{Error: "MCP manager not initialized"})
	}

	var req mcpListToolsRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// A project's listing resolves the way its tool calls do: a dir-scoped
	// server lists from the project's own client, not the shared one.
	if req.ProjectPath != "" {
		tools, err := mgr.ProjectListTools(req.ProjectPath, req.ServerName)
		if err != nil {
			return json.Marshal(mcpListToolsResponse{Error: err.Error()})
		}
		return json.Marshal(mcpListToolsResponse{Tools: tools})
	}

	client, exists := mgr.GetClient(req.ServerName)
	if !exists {
		return json.Marshal(mcpListToolsResponse{Error: fmt.Sprintf("server %q not found", req.ServerName)})
	}

	tools, err := client.ListTools()
	if err != nil {
		return json.Marshal(mcpListToolsResponse{Error: err.Error()})
	}

	return json.Marshal(mcpListToolsResponse{Tools: tools})
}

// --- mcp.call_tool ---

type mcpCallToolRequest struct {
	// SessionKey identifies the caller whose view of a stateful MCP server must
	// stay private (the agent thread). Absent — from an older caller, or a CLI
	// with no thread — it degrades to the shared client, which is how every
	// non-session-scoped server behaves anyway. See internal/mcp/session.go.
	SessionKey  string                 `json:"session_key,omitempty"`
	ProjectPath string                 `json:"project_path"`
	ServerName  string                 `json:"server_name"`
	ToolName    string                 `json:"tool_name"`
	Arguments   map[string]interface{} `json:"arguments"`
}

type mcpCallToolResponse struct {
	Result *mcp.ToolResult `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

func handleMCPCallTool(_ context.Context, payload []byte) ([]byte, error) {
	mgr := mcpMgr()
	if mgr == nil {
		return json.Marshal(mcpCallToolResponse{Error: "MCP manager not initialized"})
	}

	var req mcpCallToolRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	if req.ServerName == "" || req.ToolName == "" {
		return json.Marshal(mcpCallToolResponse{Error: "server_name and tool_name are required"})
	}

	var (
		result *mcp.ToolResult
		err    error
	)
	if req.ProjectPath != "" {
		result, err = mgr.ProjectCallTool(req.SessionKey, req.ProjectPath, req.ServerName, req.ToolName, req.Arguments)
	} else {
		result, err = mgr.CallTool(req.SessionKey, req.ServerName, req.ToolName, req.Arguments)
	}
	if err != nil {
		return json.Marshal(mcpCallToolResponse{Error: err.Error()})
	}
	return json.Marshal(mcpCallToolResponse{Result: result})
}

// --- mcp.ensure_loaded ---

type mcpEnsureLoadedRequest struct {
	ProjectPath string `json:"project_path"`
	// OrgPolicy is the run's org stamp: a server it does not allow is not
	// started for this load (mcp.Manager). Absent: today's behaviour.
	OrgPolicy *daemonpolicy.OrgStamp `json:"org_policy,omitempty"`
}

type mcpEnsureLoadedResponse struct {
	LoadedServers []string          `json:"loaded_servers"`
	FailedServers []string          `json:"failed_servers"`
	Errors        map[string]string `json:"errors,omitempty"`
}

// ensureLoadedFlights dedupes concurrent mcp.ensure_loaded by project path.
var ensureLoadedFlights singleflight.Group

// ensureLoadedMaxDuration bounds one shared load: the callers' own timeout.
const ensureLoadedMaxDuration = 2 * time.Minute

func handleMCPEnsureLoaded(ctx context.Context, payload []byte) ([]byte, error) {
	mgr := mcpMgr()
	if mgr == nil {
		return json.Marshal(mcpEnsureLoadedResponse{})
	}

	var req mcpEnsureLoadedRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	if req.ProjectPath == "" {
		return nil, fmt.Errorf("project_path is required")
	}

	// One load per project at a time. Every turn of every chat on this machine
	// asks, and each load resolves the project's whole config and may spawn
	// servers; on a busy machine concurrent loads of the same project piled up
	// behind one another until none answered inside the caller's timeout.
	// Later callers share the load already running.
	// A load under an org's MCP allowlist starts only what it allows, so it
	// is shared only with loads under the same allowlist.
	flight := req.ProjectPath
	if req.OrgPolicy != nil && req.OrgPolicy.MCP != nil {
		raw, _ := json.Marshal(req.OrgPolicy.MCP)
		flight += "\x00org_policy=" + string(raw)
	}
	ch := ensureLoadedFlights.DoChan(flight, func() (interface{}, error) {
		// Detached from the first caller, who may give up before it ends,
		// and bounded on its own.
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ensureLoadedMaxDuration)
		defer cancel()
		loadCtx = daemonpolicy.WithOrgStamp(loadCtx, req.OrgPolicy)
		return mgr.EnsureProjectServersLoaded(loadCtx, req.ProjectPath), nil
	})
	var result *mcp.ProjectServerLoadResult
	select {
	case res := <-ch:
		result = res.Val.(*mcp.ProjectServerLoadResult)
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	resp := mcpEnsureLoadedResponse{
		LoadedServers: result.LoadedServers,
		FailedServers: result.FailedServers,
	}
	if len(result.Errors) > 0 {
		resp.Errors = make(map[string]string, len(result.Errors))
		for name, err := range result.Errors {
			resp.Errors[name] = err.Error()
		}
	}

	return json.Marshal(resp)
}
