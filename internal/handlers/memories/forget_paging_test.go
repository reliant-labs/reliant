package memories_test

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/viewertest"
	"github.com/stretchr/testify/require"
)

func TestForgetChatPagesPastRetiredAndKeptFacts(t *testing.T) {
	testkit.Slow(t, "retires more than 500 facts through individual transactional writes")
	for _, kept := range []bool{false, true} {
		name := "retired"
		if kept {
			name = "kept"
		}
		t.Run(name, func(t *testing.T) {
			f, _ := newWorld(t)
			ctx := f.Viewer
			// Equal creation times exercise the ID tie-breaker. The first page is
			// either all our own facts or org facts the member cannot change.
			scope, owner := "user", f.ViewerID
			var org any
			var approved any
			if kept {
				scope, owner, org, approved = "org", f.OwnerID, viewertest.OrgID, f.OwnerID
			}
			_, err := f.Repo.ORM().Bun().NewRaw(`INSERT INTO memory_items
    (id, scope, owner_user_id, org_id, kind, subject, body, author_kind, content_hash, approved_by, approved_at, created_at)
    SELECT 'page-' || lpad(i::text, 4, '0'), ?, ?, ?, 'fact', 'Fact ' || i, 'Body ' || i, 'user', i::text,
     ?, CASE WHEN ?::text IS NOT NULL THEN '2026-01-01'::timestamptz END, '2026-01-01'::timestamptz
    FROM generate_series(1, 500) i`, scope, owner, org, approved, approved).Exec(ctx)
			require.NoError(t, err)
			_, err = f.Repo.ORM().Bun().NewRaw(`INSERT INTO memory_items
    (id, scope, owner_user_id, org_id, kind, subject, body, author_kind, content_hash, created_at)
    VALUES ('page-0501', 'user', ?, ?, 'fact', 'Last fact', 'Last body', 'user', 'last', '2026-01-01'::timestamptz)`, f.ViewerID, viewertest.OrgID).Exec(ctx)
			require.NoError(t, err)
			_, err = f.Repo.ORM().Bun().NewRaw(`INSERT INTO memory_sources (id, memory_id, source_kind, chat_id)
    SELECT id, id, 'chat', ? FROM memory_items WHERE id LIKE 'page-%'`, f.ChatID).Exec(ctx)
			require.NoError(t, err)
			svc, err := memory.New(memory.Deps{DB: f.Repo.ORM()})
			require.NoError(t, err)
			result, err := svc.ForgetChat(ctx, memory.ForgetChatRequest{ActorUserID: f.ViewerID, ChatID: f.ChatID, ByPerson: true})
			require.NoError(t, err)
			if kept {
				require.Equal(t, 500, result.Kept)
				require.Equal(t, []string{"page-0501"}, result.Retired)
			} else {
				require.Zero(t, result.Kept)
				require.Len(t, result.Retired, 501)
				require.Contains(t, result.Retired, "page-0501")
			}
			var live int
			require.NoError(t, f.Repo.ORM().Bun().NewRaw(`SELECT count(*) FROM memory_items WHERE owner_user_id = ? AND status IN ('active', 'candidate')`, f.ViewerID).Scan(ctx, &live))
			require.Zero(t, live)
		})
	}
}
