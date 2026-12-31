package projectconfig

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/logging"
	"gopkg.in/yaml.v3"
)

// ProjectRef identifies a project for configuration lookups.
type ProjectRef struct {
	ProjectID string
	// DaemonID is the machine the reader runs on (a run's machine). Its
	// skills, memories, MCP servers and config are that machine's own
	// snapshot, not the project record's, whose single-valued parts are the
	// last pusher's: a skill or an MCP server lives on the machine that runs
	// it. Empty, or a machine that has never synced the whole snapshot,
	// reads the project record.
	DaemonID string
}

// ConfigProvider abstracts project configuration loading.
type ConfigProvider interface {
	GetProjectConfig(ctx context.Context, ref ProjectRef) (*Config, error)
}

// SeedDaemonID is the sentinel daemon_id CreateProject writes on the
// placeholder project_configs row it seeds so a workflow can start before the
// daemon has answered. A row still carrying it has never been pushed by a real
// daemon, and every column on it is NULL. It is the ONLY durable signal that
// distinguishes "not synced yet" from "synced and genuinely empty" — see
// Config.SnapshotSynced.
const SeedDaemonID = "seed"

// StoredProjectConfigRecord is a repository-backed config payload.
type StoredProjectConfigRecord struct {
	ProjectID string
	// DaemonID is the daemon that pushed this snapshot, or SeedDaemonID for
	// the placeholder row.
	DaemonID             string
	UserConfigYAML       *string
	ProjectConfigYAML    *string
	LocalConfigYAML      *string
	GlobalMemoryMD       *string
	ProjectMemoryMD      *string
	MCPConfigs           *string // JSON object with scope->mcp.json content
	ProjectWorkflowsJSON *string // JSON array of stored workflows
	ProjectPresetsJSON   *string // JSON array of stored presets
	ProjectScenariosJSON *string // JSON array of stored scenarios
	ProjectSkillsJSON    *string // JSON array of stored skills (SKILL.md)
	RepoMemoriesJSON     *string // JSON object: repo relative path -> memory content
	RuntimeType          *string // Serving daemon's runtime/sandbox type ("kata", "gvisor"); nil for local/unknown
}

// StoredConfigStore reads stored project config records.
type StoredConfigStore interface {
	GetProjectConfigRecord(ctx context.Context, projectID string) (*StoredProjectConfigRecord, error)
}

// MachineConfigStore is a StoredConfigStore that can also read one machine's
// own snapshot of a project (ProjectRef.DaemonID). synced is false when that
// machine has never synced a whole snapshot of the project.
type MachineConfigStore interface {
	GetProjectMachineConfigRecord(ctx context.Context, projectID, daemonID string) (record *StoredProjectConfigRecord, synced bool, err error)
}

// StoredConfigProvider loads project config from persisted records.
type StoredConfigProvider struct {
	store StoredConfigStore
	// cache is nil for an uncached provider (NewStoredConfigProvider). See
	// NewCachedStoredConfigProvider.
	cache *parsedConfigCache
}

// NewStoredConfigProvider returns a provider that reads and parses the
// stored record on every call. Fine for a store that is cheap to read (the
// daemon's filesystem store) or a caller that reads rarely; a hot reader of
// the DB-backed store wants NewCachedStoredConfigProvider.
func NewStoredConfigProvider(store StoredConfigStore) *StoredConfigProvider {
	return &StoredConfigProvider{store: store}
}

func (p *StoredConfigProvider) GetProjectConfig(ctx context.Context, ref ProjectRef) (*Config, error) {
	if p == nil || p.store == nil {
		return nil, fmt.Errorf("stored config provider is not initialized")
	}
	if ref.ProjectID == "" {
		return nil, fmt.Errorf("project ID is required for StoredConfigProvider")
	}

	load := func(ctx context.Context) (*Config, int64, error) { return p.load(ctx, ref) }
	if p.cache != nil {
		key := ref.ProjectID
		if p.machineScoped(ref) {
			key += "\x00" + ref.DaemonID
		}
		return p.cache.get(ctx, ref.ProjectID, key, load)
	}

	cfg, _, err := load(ctx)
	if svcerr.IsNotFound(err) {
		return notSyncedConfig(ref.ProjectID), nil
	}
	return cfg, err
}

// notSyncedConfig is the answer for a project with no stored record: a
// default empty config. This handles the race where a workflow starts before
// the daemon sends the initial config snapshot (e.g. new project first chat).
// The daemon will sync the real config shortly; subsequent LLM calls in the
// same conversation will pick it up.
func notSyncedConfig(projectID string) *Config {
	logging.Warn("Config snapshot not yet synced for project, using default empty config",
		"projectID", projectID,
	)
	return &Config{}
}

// load reads the project's stored record and parses it into a Config. size is
// the record's payload in bytes, the cache's estimate of what the parsed
// Config retains. A project with no record returns svcerr.NotFound.
func (p *StoredConfigProvider) load(ctx context.Context, ref ProjectRef) (cfg *Config, size int64, err error) {
	projectID := ref.ProjectID
	record, err := p.readRecord(ctx, ref)
	if err != nil {
		if svcerr.IsNotFound(err) {
			return nil, 0, err
		}
		return nil, 0, fmt.Errorf("failed to load stored config for project %s: %w", projectID, err)
	}

	cfg, err = mergeStoredConfigRecord(record)
	if err != nil {
		return nil, 0, err
	}

	if err := Validate(cfg); err != nil {
		return nil, 0, fmt.Errorf("stored config validation failed: %w", err)
	}

	return cfg, storedRecordBytes(record), nil
}

// machineScoped reports whether ref reads one machine's snapshot.
func (p *StoredConfigProvider) machineScoped(ref ProjectRef) bool {
	_, ok := p.store.(MachineConfigStore)
	return ok && ref.DaemonID != ""
}

// readRecord reads ref's machine's own snapshot when it names one that has
// synced the whole snapshot, else the project's record, saying so.
func (p *StoredConfigProvider) readRecord(ctx context.Context, ref ProjectRef) (*StoredProjectConfigRecord, error) {
	if p.machineScoped(ref) {
		record, synced, err := p.store.(MachineConfigStore).GetProjectMachineConfigRecord(ctx, ref.ProjectID, ref.DaemonID)
		if err != nil {
			return nil, fmt.Errorf("failed to load machine %s's stored config for project %s: %w", ref.DaemonID, ref.ProjectID, err)
		}
		if synced {
			return record, nil
		}
		logging.WarnContext(ctx, "[config] machine has never synced this project's config; reading the project's record (skills, memories and MCP from every machine's)",
			"projectID", ref.ProjectID, "daemonID", ref.DaemonID)
	}
	return p.store.GetProjectConfigRecord(ctx, ref.ProjectID)
}

// storedRecordBytes sums the record's payload columns.
func storedRecordBytes(record *StoredProjectConfigRecord) int64 {
	var n int64
	for _, s := range []*string{
		record.UserConfigYAML, record.ProjectConfigYAML, record.LocalConfigYAML,
		record.GlobalMemoryMD, record.ProjectMemoryMD, record.MCPConfigs,
		record.ProjectWorkflowsJSON, record.ProjectPresetsJSON, record.ProjectScenariosJSON,
		record.ProjectSkillsJSON, record.RepoMemoriesJSON, record.RuntimeType,
	} {
		if s != nil {
			n += int64(len(*s))
		}
	}
	return n
}

func mergeStoredConfigRecord(record *StoredProjectConfigRecord) (*Config, error) {
	if record == nil {
		return nil, fmt.Errorf("stored project config record is nil")
	}

	cfg := &Config{}

	// A row still stamped SeedDaemonID is CreateProject's placeholder, not a
	// daemon push — every payload column on it is NULL. Anything else means a
	// daemon delivered this content, so an empty catalog is the real answer
	// rather than a not-yet-filled one.
	cfg.SnapshotSynced = strings.TrimSpace(record.DaemonID) != "" &&
		strings.TrimSpace(record.DaemonID) != SeedDaemonID

	// Merge in precedence order: user < project < local.
	for scope, blob := range []*string{record.UserConfigYAML, record.ProjectConfigYAML, record.LocalConfigYAML} {
		if blob == nil || *blob == "" {
			continue
		}
		partial := &Config{}
		if err := yaml.Unmarshal([]byte(*blob), partial); err != nil {
			return nil, fmt.Errorf("failed to parse stored YAML config: %w", err)
		}
		// Only the user (global) scope may set `models`. A repo's checked-in
		// config must not choose a model endpoint for its collaborators'
		// workers; this matches the daemon's own loader (configloader
		// mergeModelsConfig).
		if scope != 0 {
			partial.Models = nil
		}

		mergeConfigInto(cfg, partial)
	}

	if record.GlobalMemoryMD != nil {
		cfg.GlobalMemoryMD = strings.TrimSpace(*record.GlobalMemoryMD)
	}
	if record.ProjectMemoryMD != nil {
		cfg.ProjectMemoryMD = strings.TrimSpace(*record.ProjectMemoryMD)
	}

	if skills, err := ParseStoredSkills(record.ProjectSkillsJSON); err != nil {
		return nil, err
	} else {
		cfg.Skills = skills
	}

	if repoMems, err := ParseRepoMemories(record.RepoMemoriesJSON); err != nil {
		return nil, err
	} else if len(repoMems) > 0 {
		cfg.RepoMemories = repoMems
	}

	if record.RuntimeType != nil {
		cfg.DaemonRuntimeType = strings.TrimSpace(*record.RuntimeType)
	}

	if record.MCPConfigs != nil && *record.MCPConfigs != "" {
		var scopeConfigs map[string]string
		if err := json.Unmarshal([]byte(*record.MCPConfigs), &scopeConfigs); err != nil {
			return nil, fmt.Errorf("failed to parse stored MCP configs JSON: %w", err)
		}

		// Merge in scope precedence: user < project < local.
		for _, scope := range []string{"user", "project", "local"} {
			raw, ok := scopeConfigs[scope]
			if !ok || raw == "" {
				continue
			}
			servers := parseMCPServersFromJSON(raw)
			if len(servers) == 0 {
				continue
			}
			if cfg.MCPServers == nil {
				cfg.MCPServers = map[string]MCPServer{}
			}
			for name, server := range servers {
				cfg.MCPServers[name] = server
			}
		}
	}

	return cfg, nil
}

func mergeConfigInto(dst *Config, src *Config) {
	if dst == nil || src == nil {
		return
	}

	if src.Data.Directory != "" {
		dst.Data = src.Data
	}
	if src.WorkingDir != "" {
		dst.WorkingDir = src.WorkingDir
	}
	if src.WorktreeDir != "" {
		dst.WorktreeDir = src.WorktreeDir
	}
	if src.Models != nil {
		dst.Models = src.Models
	}

	if len(src.MCPServers) > 0 {
		if dst.MCPServers == nil {
			dst.MCPServers = map[string]MCPServer{}
		}
		for name, server := range src.MCPServers {
			dst.MCPServers[name] = server
		}
	}
}

func parseMCPServersFromJSON(raw string) map[string]MCPServer {
	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil
	}
	serversRaw, ok := doc["mcpServers"].(map[string]interface{})
	if !ok {
		return nil
	}
	servers := make(map[string]MCPServer)
	for name, cfgRaw := range serversRaw {
		cfgMap, ok := cfgRaw.(map[string]interface{})
		if !ok {
			continue
		}
		server := MCPServer{Type: MCPStdio, Enabled: true}
		if command, ok := cfgMap["command"].(string); ok {
			server.Command = command
		}
		if args, ok := cfgMap["args"].([]interface{}); ok {
			server.Args = make([]string, 0, len(args))
			for _, arg := range args {
				if s, ok := arg.(string); ok {
					server.Args = append(server.Args, s)
				}
			}
		}
		if env, ok := cfgMap["env"].(map[string]interface{}); ok {
			server.Env = make([]string, 0, len(env))
			for k, v := range env {
				server.Env = append(server.Env, fmt.Sprintf("%s=%v", k, v))
			}
		}
		if url, ok := cfgMap["url"].(string); ok {
			server.URL = url
			if server.Command == "" {
				server.Type = MCPSse
			}
		}
		if headers, ok := cfgMap["headers"].(map[string]interface{}); ok {
			server.Headers = make(map[string]string, len(headers))
			for k, v := range headers {
				server.Headers[k] = fmt.Sprintf("%v", v)
			}
		}
		if enabled, ok := cfgMap["enabled"].(bool); ok {
			server.Enabled = enabled
		}
		// Tree-scoping fields, hand-parsed like everything above: a field added
		// to MCPServer is silently dropped on this path until it appears here.
		if dir, ok := cfgMap["dir"].(string); ok && dir != "" {
			server.Dir = dir
		}
		if dirScoped, ok := cfgMap["dirScoped"].(bool); ok {
			server.DirScoped = dirScoped
		}
		if requires, ok := cfgMap["requiresFiles"].([]interface{}); ok {
			server.RequiresFiles = make([]string, 0, len(requires))
			for _, pattern := range requires {
				if s, ok := pattern.(string); ok && strings.TrimSpace(s) != "" {
					server.RequiresFiles = append(server.RequiresFiles, s)
				}
			}
		}
		servers[name] = server
	}
	if len(servers) == 0 {
		return nil
	}
	return servers
}
