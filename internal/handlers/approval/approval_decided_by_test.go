package approval_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	approval "github.com/reliant-labs/reliant/internal/handlers/approval"
)

// Every person's decision records who made it: the row's decided_by, and the
// approval's update (and so its approval.decided run event) as {"kind":
// "user", "user_id"}, on each RPC that resolves an approval.
func TestDecisionsRecordWhoDecided(t *testing.T) {
	t.Parallel()
	for _, d := range decisions {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var deciders []string
			var updates []map[string]any
			repo, writes := personRepo(), personWrites()
			writes.DecideApprovalFunc = func(_ context.Context, _ string, _ int32, _, _, _ *string, decidedBy string) error {
				mu.Lock()
				defer mu.Unlock()
				deciders = append(deciders, decidedBy)
				return nil
			}
			repo.CreateChatUpdateFunc = func(_ context.Context, _ string, _ pb.ChatUpdateType, _ string, data string) error {
				var u map[string]any
				require.NoError(t, json.Unmarshal([]byte(data), &u))
				mu.Lock()
				defer mu.Unlock()
				updates = append(updates, u)
				return nil
			}
			svc := approval.NewTestApproval(t, approval.WithApprovalDeps(approval.Deps{
				Logger: slog.Default(), Config: &config.Config{},
				Repo: repo, ApprovalWrites: writes, Deliveries: personDeliveries(), Approvals: personApprovals(), Chats: personChats(),
				Signals: &approval.MockSignaler{SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }}, Connections: &approval.MockProposalConnections{},
			}))

			require.NoError(t, d.call(svc, asCaller(auth.CredentialSession)))

			require.NotEmpty(t, deciders)
			for _, by := range deciders {
				assert.Equal(t, "test-user", by)
			}
			require.Len(t, updates, len(deciders))
			for _, u := range updates {
				assert.Equal(t, map[string]any{"kind": "user", "user_id": "test-user"}, u["decided_by"])
			}
		})
	}
}
