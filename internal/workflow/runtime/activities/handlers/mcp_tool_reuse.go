// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/mcp"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// mcpMachineLease is how recently a machine must have renewed its connection
// for its MCP tool list to be reused.
const mcpMachineLease = 90 * time.Second

// turnMCPTools is the MCP tools of one turn: an earlier turn's complete list
// while it still holds (tools.MCPReuseKey), else the machine's own answer after
// it has loaded the project's servers. The load's result is nil when nothing
// was loaded. ctx carries the turn's daemon selector.
func (a *CallLLMActivity) turnMCPTools(ctx context.Context, factory *tools.ToolsFactory, runtime tools.MCPRuntime, chat *db.Chat, scopePath string, cfg *cfgpkg.Config) (tools.MCPToolSet, *mcp.ProjectServerLoadResult) {
	if runtime == nil {
		return factory.GetMCPToolSet(nil), nil
	}
	if a.machines == nil || chat == nil {
		// No router, so no machine to tell apart from another.
		load := runtime.EnsureProjectServersLoaded(ctx, scopePath)
		return factory.GetMCPToolSet(runtime), load
	}
	key := a.mcpReuseKey(ctx, chat, cfg)
	if set, ok := factory.ReuseMCPToolSet(runtime, key); ok {
		return set, nil
	}
	load := runtime.EnsureProjectServersLoaded(ctx, scopePath)
	return factory.ListMCPToolSet(ctx, runtime, load, tools.MCPReuse{
		Key:     key,
		Current: func(ctx context.Context) (tools.MCPReuseKey, bool) { return a.mcpReuseKey(ctx, chat, cfg), true },
		Expect:  mcpServersEverywhere(cfg),
	}), load
}

// mcpReuseKey is what this turn's tool list depends on, read now. What cannot
// be read leaves the key one that reuses nothing.
func (a *CallLLMActivity) mcpReuseKey(ctx context.Context, chat *db.Chat, cfg *cfgpkg.Config) tools.MCPReuseKey {
	key := tools.MCPReuseKey{OrgID: chatOrgID(chat), Config: mcpConfigFingerprint(cfg), MachineID: a.mcpMachine(ctx, chat.UserID)}
	if key.MachineID == "" {
		return key
	}
	// The user's setting before the machine's connection: with no connection
	// nothing is reused, so a failed read here needs no session either.
	changed, err := a.mcpToolsChanged(ctx, chat.UserID)
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not read when the user's MCP servers last changed; asking the machine", "error", err)
		return key
	}
	key.Changed = changed
	attached, err := a.repo.ListFreshDaemonAttachmentsForUser(ctx, chat.UserID, mcpMachineLease)
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not read the machine's connection; asking it for its MCP tools", "error", err)
		return key
	}
	for _, at := range attached {
		if at != nil && at.DaemonID == key.MachineID {
			key.Session = at.AttachedAt
		}
	}
	return key
}

// mcpMachine is the machine the turn's MCP commands reach, or, when it cannot
// be resolved because it sleeps, the one its record names. "" when it is not
// known which.
func (a *CallLLMActivity) mcpMachine(ctx context.Context, userID string) string {
	selector := toolexec.DaemonSelectorFromContext(ctx)
	if id := configMachine(ctx, a.machines, userID, selector); id != "" {
		return id
	}
	daemons, err := a.repo.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return ""
	}
	return toolexec.RecordedDaemonID(daemons, selector)
}

// mcpToolsChanged is the user's mcp.ToolsChangedSettingKey, "" when never set.
func (a *CallLLMActivity) mcpToolsChanged(ctx context.Context, userID string) (string, error) {
	rows, err := a.repo.ListSettingsByKey(ctx, userID, mcp.ToolsChangedSettingKey)
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		// The key is read as a LIKE pattern, whose _ matches any character.
		if row != nil && row.Key == mcp.ToolsChangedSettingKey && row.ProjectID == nil {
			return row.Value, nil
		}
	}
	return "", nil
}

// mcpConfigFingerprint identifies the MCP servers of a synced config: equal for
// equal configs, whatever order their environment was parsed in. A config with
// no servers has a fingerprint of its own; "" says the config is not known, and
// then nothing is reused. It is a hash because a config carries secrets.
func mcpConfigFingerprint(cfg *cfgpkg.Config) string {
	if cfg == nil {
		return ""
	}
	servers := make(map[string]cfgpkg.MCPServer, len(cfg.MCPServers))
	for name, server := range cfg.MCPServers {
		// By name alone and stable: of two entries for one name the later
		// one counts, so their order is part of the config.
		server.Env = slices.Clone(server.Env)
		slices.SortStableFunc(server.Env, func(a, b string) int {
			ka, _, _ := strings.Cut(a, "=")
			kb, _, _ := strings.Cut(b, "=")
			return strings.Compare(ka, kb)
		})
		servers[name] = server
	}
	raw, err := json.Marshal(servers)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// mcpServersEverywhere are the servers cfg runs in every folder of the project:
// enabled, and asking for no files the folder may lack.
func mcpServersEverywhere(cfg *cfgpkg.Config) []string {
	if cfg == nil {
		return nil
	}
	var names []string
	for name, server := range cfg.MCPServers {
		if server.Enabled && len(server.RequiresFiles) == 0 {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
