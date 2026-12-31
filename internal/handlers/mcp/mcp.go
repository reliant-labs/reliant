// Copyright (c) 2025 Reliant Labs
package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/logging"
	mcpclient "github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

const (
	installServerStartupTimeout = 120 * time.Second
)

// mcpManagerRuntime starts and stops a user's MCP servers. What they are
// doing is read through Service.serverStatus instead.
type mcpManagerRuntime interface {
	AddProjectServer(ctx context.Context, projectPath, serverName string, cfg projectconfig.MCPServer) error
	RemoveProjectServer(projectPath, serverName string) error
	RestartProjectServer(ctx context.Context, projectPath, serverName string, cfg projectconfig.MCPServer) error
	// StartProjectServerFromProjectConfig starts a server from the machine's
	// current project config, cfg being the fallback (RestartServer).
	StartProjectServerFromProjectConfig(ctx context.Context, projectPath, serverName string, cfg projectconfig.MCPServer) error
}

// mcpManagerForUser returns an mcpManagerRuntime that proxies through the daemon
// for the given user. MCP servers run on the user's machine (tools daemon), so
// all runtime operations are dispatched via daemon commands.
// mcpManagerFor runs a project's MCP servers on the machine holding its
// checkout (the one its chats run on), never on whichever machine default
// resolution picks: the server config it starts from lives under that
// checkout.
func (s *Service) mcpManagerFor(userID string, checkout projectcheckout.Target) mcpManagerRuntime {
	proxy := s.mcpProxy(userID, checkout)
	proxy.onChange = func() {
		s.statuses.invalidateUser(userID)
		s.stampToolsChanged(userID)
	}
	return proxy
}

// stampToolsChanged tells the user's agents to list their MCP tools again. It
// runs after the machine answered, so a list made while the server was still
// changing is older than the stamp. Best effort, and off the request's
// context: the server has changed whether or not the caller still waits.
func (s *Service) stampToolsChanged(userID string) {
	if s.deps.SetUserSetting == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.deps.SetUserSetting(ctx, userID, mcpclient.ToolsChangedSettingKey, stamp); err != nil {
		logging.WarnContext(ctx, "Could not record that an MCP server changed; agents may list its earlier tools for some minutes",
			"userID", userID, "error", err)
	}
}

// mcpProxy is the daemon proxy pinned to the checkout's machine.
func (s *Service) mcpProxy(userID string, checkout projectcheckout.Target) *daemonMCPProxy {
	return newDaemonMCPProxy(checkout.Pinned(s.deps.Router), userID)
}

// serverStatus is the project's MCP server status as the daemon last reported
// it, or nil when it is not known (no machine, or one too slow to answer in
// time). It never waits on the daemon for long: see mcpStatusCache.
func (s *Service) serverStatus(ctx context.Context, userID string, checkout projectcheckout.Target) *daemonMCPServerStatus {
	if s.deps.Router == nil || s.statuses == nil {
		return nil
	}
	return s.statuses.get(ctx, userID, checkout)
}

// applyServerStatus fills in a server's runtime state from the daemon's
// report. An enabled server the daemon has never heard of is configured but
// not running; with no report at all its status is unknown (UNSPECIFIED),
// which the UI shows as "Status unknown", never as disconnected.
func applyServerStatus(server *reliantv1.MCPServer, status *daemonMCPServerStatus) {
	server.Connected = false
	server.Healthy = false
	if status == nil {
		server.Status = reliantv1.MCPServerStatus_MCP_SERVER_STATUS_UNSPECIFIED
		return
	}
	entry, ok := status.entry(server.Name)
	if !ok {
		server.Status = reliantv1.MCPServerStatus_MCP_SERVER_STATUS_DISCONNECTED
		return
	}
	server.Connected = entry.Connected
	server.Healthy = entry.Healthy
	switch {
	case entry.Connected && entry.Healthy:
		server.Status = reliantv1.MCPServerStatus_MCP_SERVER_STATUS_HEALTHY
	case entry.Connected:
		server.Status = reliantv1.MCPServerStatus_MCP_SERVER_STATUS_UNHEALTHY
	default:
		server.Status = reliantv1.MCPServerStatus_MCP_SERVER_STATUS_DISCONNECTED
	}
	if info := entry.ServerInfo; info != nil {
		server.ServerInfo = &reliantv1.MCPServerInfo{Name: info.Name, Version: info.Version}
		server.ResourcesEnabled = info.Capabilities.Resources != nil
		server.PromptsEnabled = info.Capabilities.Prompts != nil
	} else {
		server.ResourcesEnabled = entry.ResourcesEnabled
		server.PromptsEnabled = entry.PromptsEnabled
	}
	server.ToolCount = int32(entry.ToolCount)
	if entry.LastError != "" {
		lastErr := entry.LastError
		server.LastError = &lastErr
	}
}

// mcpServerFromConfig is a server as configured, before any runtime status.
// Its env and header values are masked: they are write-only over the API.
func mcpServerFromConfig(name string, scoped serverScopeConfig) *reliantv1.MCPServer {
	cfg := scoped.Config
	cfgType := cfg.Type
	if cfgType == "" {
		cfgType = string(projectconfig.MCPStdio)
	}
	server := &reliantv1.MCPServer{
		Name: name,
		Config: &reliantv1.MCPServerConfig{
			Command: cfg.Command,
			Args:    cfg.Args,
			Headers: maskSecretMap(cfg.Headers),
			Type:    cfgType,
		},
		Enabled: cfg.IsEnabled(),
		Scope:   scoped.Scope,
	}
	if cfg.URL != "" {
		server.Config.Url = &cfg.URL
	}
	for k, v := range cfg.Env {
		server.Config.Env = append(server.Config.Env, k+"="+maskSecretValue(v))
	}
	return server
}

// projectBelongsToUser checks if a project belongs to the authenticated user.
func (s *Service) projectBelongsToUser(ctx context.Context, projectID string, userID string) error {
	_, err := s.deps.Projects.GetProjectWithUserCheck(ctx, projectID, userID)
	if svcerr.IsNotFound(err) {
		return svcerr.NotFound("project")
	}
	return svcerr.WrapOr(err, svcerr.Internal("database error"))
}

// projectCheckout resolves the project to the machine holding its checkout
// and its path there (projectcheckout.Resolve), enforcing that the caller
// owns it. MCP config, server processes and their status all live under
// that checkout, on that machine — never at projects.path, the creating
// machine's path.
func (s *Service) projectCheckout(ctx context.Context, projectID string, userID string) (projectcheckout.Target, error) {
	if strings.TrimSpace(projectID) == "" {
		return projectcheckout.Target{}, svcerr.InvalidArgument("project_id is required")
	}
	project, err := s.deps.Projects.GetProjectWithUserCheck(ctx, projectID, userID)
	if svcerr.IsNotFound(err) || (err == nil && project == nil) {
		return projectcheckout.Target{}, svcerr.NotFound("project")
	}
	if err != nil {
		return projectcheckout.Target{}, svcerr.WrapOr(err, svcerr.Internal("failed to get project"))
	}
	// A nil interface, not a typed nil, when there is no router: Resolve
	// then names the OLDEST INSTALL, which is not the placement machine (the
	// one the project's chats are placed on). That is enough for the
	// read-only config this answers with no router; the sends check for the
	// router and refuse without one.
	var machines daemonplacement.Machines
	if s.deps.Router != nil {
		machines = s.deps.Router
	}
	return projectcheckout.Resolve(ctx, s.deps.Repo, machines, userID, project, "manage its MCP servers")
}

func normalizeScope(scope reliantv1.ConfigScope) reliantv1.ConfigScope {
	if scope == reliantv1.ConfigScope_CONFIG_SCOPE_UNSPECIFIED {
		return reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT
	}
	return scope
}
