package mcp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A machine's sync that commits while an MCP change is being stored keeps
// what it wrote: the project's other content, and the MCP servers of a scope
// the change is not about. For the global scope that holds in every project
// the change reaches.
func TestMCPService_SetServerEnabled_KeepsWhatAConcurrentSyncWrote(t *testing.T) {
	const (
		projectScope = `{"project":"{\"mcpServers\":{\"toggle-server\":{\"command\":\"go\",\"args\":[\"version\"],\"enabled\":true}}}"}`
		globalScope  = `{"user":"{\"mcpServers\":{\"toggle-server\":{\"command\":\"go\",\"args\":[\"version\"],\"enabled\":true}}}"}`
		// localServer is what the sync adds to either.
		localServer = `"local":"{\"mcpServers\":{\"synced-server\":{\"command\":\"go\"}}}"`
	)
	for _, tc := range []struct {
		name, stored string
		// synced is the project whose machine syncs: the one the change is
		// made in, or another one the global scope reaches.
		syncedOther bool
	}{
		{name: "project scope", stored: projectScope},
		{name: "global scope, another project", stored: globalScope, syncedOther: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			projectconfig.UseUserConfigDirForTest(t, filepath.Join(t.TempDir(), "user-config"))
			ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")

			seeded := time.Now().UTC().Add(-time.Minute)
			oldSkills, newSkills := `[{"name":"old"}]`, `[{"name":"new"}]`
			projects := []string{uuid.NewString(), uuid.NewString()}
			for _, id := range projects {
				path := filepath.Join(t.TempDir(), id)
				require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
					ID: id, UserID: "test-user", Name: id, Path: path, CreatedAt: seeded, UpdatedAt: seeded, LastActive: seeded,
				}))
				installOnTestDaemon(t, repo, id, path)
				require.NoError(t, store.UpsertProjectConfigRecord(ctx, repo.ORM(), &db.ProjectConfigRecord{
					ProjectID: id, DaemonID: mcpTestDaemon, MCPConfigs: &tc.stored, ProjectSkillsJSON: &oldSkills, PushedAt: seeded,
				}))
			}
			changed, synced := projects[0], projects[0]
			if tc.syncedOther {
				synced = projects[1]
			}
			syncedMCP := strings.TrimSuffix(tc.stored, "}") + "," + localServer + "}"
			svc := newMCPService(t, rowreads.WithRepo(repo), newFakeMCPDaemonRouter(newFakeMCPManagerRuntime()))

			// The sync holds the project's lock with its write not committed
			// until the MCP change waits for it.
			wrote, commit, syncDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			go func() {
				syncDone <- repo.ORM().RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
					if err := store.LockProjectCatalog(txCtx, repo.ORM(), synced); err != nil {
						return err
					}
					if err := store.UpsertProjectConfigRecord(txCtx, repo.ORM(), &db.ProjectConfigRecord{
						ProjectID: synced, DaemonID: mcpTestDaemon, MCPConfigs: &syncedMCP, ProjectSkillsJSON: &newSkills, PushedAt: seeded.Add(time.Second),
					}); err != nil {
						return err
					}
					close(wrote)
					<-commit
					return nil
				})
			}()
			testkit.Receive(t, "the sync's uncommitted write", wrote)

			toggled := make(chan error, 1)
			go func() {
				_, err := svc.SetServerEnabled(ctx, connect.NewRequest(&reliantv1.SetServerEnabledRequest{ProjectId: changed, Name: "toggle-server", Enabled: false}))
				toggled <- err
			}()
			testkit.Eventually(t, "the MCP change waits for the sync", func() bool {
				var waiting int
				err := repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(ctx, &waiting)
				return err == nil && waiting > 0
			})
			close(commit)
			require.NoError(t, testkit.Receive(t, "the sync", syncDone))
			require.NoError(t, testkit.Receive(t, "the MCP change", toggled))

			record, err := store.GetProjectConfigRecord(ctx, repo.ORM(), synced)
			require.NoError(t, err)
			require.NotNil(t, record.ProjectSkillsJSON)
			require.Equal(t, newSkills, *record.ProjectSkillsJSON, "the sync's skills were overwritten with the ones read before it")
			servers := readMergedScopedServersFromStoredRecord(record)
			require.Contains(t, servers, "synced-server", "the sync's MCP server was overwritten with the servers read before it")
			require.False(t, servers["toggle-server"].Config.IsEnabled(), "the MCP change is stored")
		})
	}
}
