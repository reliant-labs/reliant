package projectconfig

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/stretchr/testify/require"
)

type staticStore struct {
	record *StoredProjectConfigRecord
	err    error
}

func (s *staticStore) GetProjectConfigRecord(ctx context.Context, projectID string) (*StoredProjectConfigRecord, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.record, nil
}

func TestStoredConfigProvider_MergesMemoryAndMCPConfigs(t *testing.T) {
	userYAML := "mcpServers:\n  userServer:\n    command: user-cmd\n"
	projectYAML := "mcpServers:\n  projectServer:\n    command: project-cmd\n"
	localYAML := "mcpServers:\n  localServer:\n    command: local-cmd\n"
	globalMemory := "  global rules  "
	projectMemory := "\nproject context\n"
	mcpConfigs := `{"user":"{\"mcpServers\":{\"u\":{\"command\":\"cu\"}}}","project":"{\"mcpServers\":{\"p\":{\"command\":\"cp\"}}}","local":"{\"mcpServers\":{\"l\":{\"command\":\"cl\"}}}"}`

	provider := NewStoredConfigProvider(&staticStore{record: &StoredProjectConfigRecord{
		ProjectID:         "p1",
		UserConfigYAML:    &userYAML,
		ProjectConfigYAML: &projectYAML,
		LocalConfigYAML:   &localYAML,
		GlobalMemoryMD:    &globalMemory,
		ProjectMemoryMD:   &projectMemory,
		MCPConfigs:        &mcpConfigs,
	}})

	cfg, err := provider.GetProjectConfig(context.Background(), ProjectRef{ProjectID: "p1"})
	require.NoError(t, err)
	require.Equal(t, "global rules", cfg.GlobalMemoryMD)
	require.Equal(t, "project context", cfg.ProjectMemoryMD)
	require.Empty(t, cfg.WorkingDir)

	require.Contains(t, cfg.MCPServers, "u")
	require.Contains(t, cfg.MCPServers, "p")
	require.Contains(t, cfg.MCPServers, "l")
}

func TestStoredConfigProvider_ParsesRepoMemories(t *testing.T) {
	repoMem := `{"api":"api context","forge":"forge context"}`
	provider := NewStoredConfigProvider(&staticStore{record: &StoredProjectConfigRecord{
		ProjectID:        "p1",
		RepoMemoriesJSON: &repoMem,
	}})

	cfg, err := provider.GetProjectConfig(context.Background(), ProjectRef{ProjectID: "p1"})
	require.NoError(t, err)
	require.Len(t, cfg.RepoMemories, 2)
	require.Equal(t, "api context", cfg.RepoMemories["api"])
	require.Equal(t, "forge context", cfg.RepoMemories["forge"])
}

func TestStoredConfigProvider_NilRepoMemories(t *testing.T) {
	provider := NewStoredConfigProvider(&staticStore{record: &StoredProjectConfigRecord{
		ProjectID: "p1",
	}})

	cfg, err := provider.GetProjectConfig(context.Background(), ProjectRef{ProjectID: "p1"})
	require.NoError(t, err)
	require.Nil(t, cfg.RepoMemories)
}

func TestParseRepoMemories(t *testing.T) {
	t.Run("nil", func(t *testing.T) {
		result, err := ParseRepoMemories(nil)
		require.NoError(t, err)
		require.Nil(t, result)
	})

	t.Run("empty string", func(t *testing.T) {
		s := ""
		result, err := ParseRepoMemories(&s)
		require.NoError(t, err)
		require.Nil(t, result)
	})

	t.Run("valid", func(t *testing.T) {
		s := `{"api":"api rules","web":"web rules"}`
		result, err := ParseRepoMemories(&s)
		require.NoError(t, err)
		require.Equal(t, map[string]string{"api": "api rules", "web": "web rules"}, result)
	})

	t.Run("invalid json", func(t *testing.T) {
		s := "not json"
		_, err := ParseRepoMemories(&s)
		require.Error(t, err)
	})
}

func TestStoredConfigProvider_MissingStoredRecordReturnsDefaultConfig(t *testing.T) {
	provider := NewStoredConfigProvider(&staticStore{err: svcerr.NotFound("project config")})
	cfg, err := provider.GetProjectConfig(context.Background(), ProjectRef{ProjectID: "missing"})
	require.NoError(t, err)
	require.NotNil(t, cfg)
	// Should return an empty default config, not an error
	require.Empty(t, cfg.WorkingDir)
	require.Nil(t, cfg.MCPServers)
	require.Empty(t, cfg.GlobalMemoryMD)
	require.Empty(t, cfg.ProjectMemoryMD)
}

// The provider path re-implements mcp.json parsing by hand, so it drops any
// field it was not taught. dirScoped and dir were both declared, documented and
// never read here; requiresFiles must not repeat that.
func TestParseMCPServersFromJSON_ParsesTreeScopingFields(t *testing.T) {
	raw := `{
  "mcpServers": {
    "gopls": {
      "command": "gopls",
      "args": ["mcp"],
      "dir": "/srv/monorepo",
      "dirScoped": true,
      "requiresFiles": ["go.mod", ""]
    },
    "plain": { "command": "some-tool" }
  }
}`

	servers := parseMCPServersFromJSON(raw)
	gopls, ok := servers["gopls"]
	if !ok {
		t.Fatalf("expected gopls server, got %#v", servers)
	}
	if !gopls.DirScoped {
		t.Error("dirScoped was dropped: every project would share one index")
	}
	if gopls.Dir != "/srv/monorepo" {
		t.Errorf("dir was dropped: got %q", gopls.Dir)
	}
	if len(gopls.RequiresFiles) != 1 || gopls.RequiresFiles[0] != "go.mod" {
		t.Errorf("requiresFiles not parsed (blanks dropped): %#v", gopls.RequiresFiles)
	}

	plain := servers["plain"]
	if plain.DirScoped || plain.Dir != "" || len(plain.RequiresFiles) != 0 {
		t.Errorf("a server declaring none of these must get none of them: %#v", plain)
	}
}
