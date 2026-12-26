// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// userUpdateReads records the statements on user_updates a pool sends, with
// their arguments.
type userUpdateReads struct {
	mu   sync.Mutex
	sent []pgx.TraceQueryStartData
}

func (r *userUpdateReads) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "user_updates") {
		r.mu.Lock()
		r.sent = append(r.sent, data)
		r.mu.Unlock()
	}
	return ctx
}

func (r *userUpdateReads) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A user's ledger is read by (user_id, sequence_number), which the unique
// constraint already indexes. idx_user_updates_poll was a second copy of it and
// idx_user_updates_entity had no reader, 504MB in prod together, written on
// every update. With both gone, the unique index must answer each read by user
// as an index condition: a replay that only filtered on sequence_number would
// read the user's whole ledger (2.6 million rows for the largest).
//
// The statements are the ones the store sends, recorded on the way out, and
// asserted under the generic plan a prepared statement settles on, with seq and
// bitmap scans off so an empty table cannot make any plan acceptable.
func TestUserUpdateReadsUseTheUniqueIndex(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	var dropped, invalid int
	require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT
		count(*) FILTER (WHERE c.relname IN ('idx_user_updates_poll', 'idx_user_updates_entity')),
		count(*) FILTER (WHERE NOT i.indisvalid)
		FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE i.indrelid = 'user_updates'::regclass`).Scan(&dropped, &invalid))
	require.Zero(t, dropped, "the two redundant indexes are back")
	require.Zero(t, invalid, "user_updates has an invalid index")

	cfg, err := pgx.ParseConfig(env.DSN)
	require.NoError(t, err)
	reads := &userUpdateReads{}
	cfg.Tracer = reads
	orm := db.TestDBOver(t, db.OpenWaitingTestPool(t, cfg)).ORM()
	_, err = store.LatestUserUpdateSequence(ctx, orm, storetest.SeedUserID)
	require.NoError(t, err)
	_, err = store.UserUpdatesSince(ctx, orm, storetest.SeedUserID, 7, 100)
	require.NoError(t, err)
	require.Len(t, reads.sent, 2, "one statement each")

	conn, err := env.SQL.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	for _, stmt := range []string{
		`SET plan_cache_mode = force_generic_plan`,
		`SET enable_seqscan = off`,
		`SET enable_bitmapscan = off`,
	} {
		_, err := conn.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}

	for i, read := range []struct {
		name string
		sent pgx.TraceQueryStartData
		cond []string
	}{
		{"latest sequence", reads.sent[0], []string{"user_id = "}},
		{"replay", reads.sent[1], []string{"user_id = ", "sequence_number > "}},
		// accountpurge's step.
		{"account purge", pgx.TraceQueryStartData{SQL: `DELETE FROM user_updates WHERE user_id = $1`, Args: []any{storetest.SeedUserID}}, []string{"user_id = "}},
	} {
		var args []string
		for _, arg := range read.sent.Args {
			// database/sql's driver puts its result formats before the arguments.
			if _, option := arg.(pgx.QueryResultFormatsByOID); option {
				continue
			}
			args = append(args, fmt.Sprintf("'%v'", arg))
		}
		_, err := conn.ExecContext(ctx, fmt.Sprintf(`PREPARE user_read_%d AS %s`, i, read.sent.SQL))
		require.NoError(t, err, read.name)
		plan := planLines(t, ctx, conn, fmt.Sprintf(`EXPLAIN EXECUTE user_read_%d(%s)`, i, strings.Join(args, ", ")))

		text, cond := strings.Join(plan, "\n"), ""
		for _, line := range plan {
			if strings.Contains(line, "Index Cond: ") {
				cond = line
			}
		}
		require.Contains(t, text, " using user_updates_user_id_sequence_number_key on user_updates", "%s. Plan:\n%s", read.name, text)
		for _, want := range read.cond {
			require.Contains(t, cond, want, "%s: the index must seek to it, not filter by it. Plan:\n%s", read.name, text)
		}
	}
}
