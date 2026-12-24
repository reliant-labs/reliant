// Copyright (c) 2026 Reliant Labs
package db

import (
	"database/sql"
	"io/fs"
	"path"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	forgedb "github.com/reliant-labs/reliant/db"
)

// 20261217015844 (the column), 20261217015845 (the marks) and
// 20261217015846 (the unique index) make a contact's source key unique per
// org. This test builds the schema just before them, plants the duplicates
// the previous release could hold, in two orgs, and runs the current
// binary's migrator over them.
const beforeSourceRefKey = 20261217015843 // gtm_work_attempts, the newest before the column

func TestMigrate_GtmContactsSourceRefKey(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration, then migrates it")
	dsn, raw := schemaAt(t, beforeSourceRefKey)
	for _, q := range []string{
		// org-a: three contacts share ap1 (c-a1 oldest), one holds ap2, one has no key.
		// org-b: its own ap1 twice (c-b1 oldest by id, same created_at), and ap2 once.
		`INSERT INTO gtm_contacts (id, org_id, name, source, source_ref, created_by, updated_by, created_at) VALUES
			('c-a1', 'org-a', 'Ann', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u', '2026-01-01'),
			('c-a2', 'org-a', 'Ann again', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u', '2026-01-02'),
			('c-a0', 'org-a', 'Ann thrice', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u', '2026-01-03'),
			('c-a3', 'org-a', 'Bo', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap2', 'u', 'u', '2026-01-01'),
			('c-a4', 'org-a', 'Cy', 'GTM_PROSPECT_SOURCE_APOLLO', '', 'u', 'u', '2026-01-01'),
			('c-a5', 'org-a', 'Cy again', 'GTM_PROSPECT_SOURCE_APOLLO', '', 'u', 'u', '2026-01-02'),
			('c-b2', 'org-b', 'Ann at B', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u', '2026-01-05'),
			('c-b1', 'org-b', 'Ann at B again', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u', '2026-01-05'),
			('c-b3', 'org-b', 'Bo at B', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap2', 'u', 'u', '2026-01-01')`,
	} {
		_, err := raw.Exec(q)
		require.NoError(t, err, q)
	}

	_, err := migrate(dsn)
	require.NoError(t, err, "the current binary migrates the previous release's duplicate contacts")
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)

	marks := map[string]string{}
	rows, err := raw.Query(`SELECT id, coalesce(source_ref_duplicate_of, '') FROM gtm_contacts`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id, of string
		require.NoError(t, rows.Scan(&id, &of))
		marks[id] = of
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]string{
		"c-a1": "", "c-a2": "c-a1", "c-a0": "c-a1", // oldest by created_at keeps the key
		"c-a3": "", "c-a4": "", "c-a5": "", // a lone key, and no key, are never marked
		"c-b1": "", "c-b2": "c-b1", // a tie on created_at goes to the lower id
		"c-b3": "", // org-b's ap1 and ap2 are its own: org-a's never mark them
	}, marks)

	// The key is now unique per org over the unmarked rows, and each org's own.
	_, err = raw.Exec(`INSERT INTO gtm_contacts (id, org_id, name, source, source_ref, created_by, updated_by)
		VALUES ('c-a6', 'org-a', 'Ann once more', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u')`)
	require.Error(t, err, "org-a already holds ap1")
	_, err = raw.Exec(`INSERT INTO gtm_contacts (id, org_id, name, source, source_ref, created_by, updated_by)
		VALUES ('c-c1', 'org-c', 'Ann at C', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u')`)
	require.NoError(t, err, "another org's ap1 is its own")
}

// The marks migration is the manual re-run step the unique index's notes
// name: run again, it changes nothing.
func TestMigrate_GtmContactsSourceRefMarksAreIdempotent(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration, then migrates it")
	_, raw := schemaAt(t, 20261217015845)
	_, err := raw.Exec(`INSERT INTO gtm_contacts (id, org_id, name, source, source_ref, created_by, updated_by, created_at) VALUES
		('c-1', 'org-a', 'Ann', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u', '2026-01-01'),
		('c-2', 'org-a', 'Ann again', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u', '2026-01-02')`)
	require.NoError(t, err)
	body, err := fs.ReadFile(forgedb.Source(), path.Join(forgedb.SourceDir, "20261217015845_gtm_contacts_source_ref_mark_duplicates.up.sql"))
	require.NoError(t, err)
	// More than two batches, all sharing a key whose oldest row sorts LAST
	// by id: winners must not depend on batch boundaries or prior marks.
	_, err = raw.Exec(`INSERT INTO gtm_contacts (id, org_id, name, source, source_ref, created_by, updated_by, created_at)
		SELECT 'batch-' || lpad(n::text, 4, '0'), 'org-b', 'Batch', 'GTM_PROSPECT_SOURCE_APOLLO', 'shared', 'u', 'u',
			CASE WHEN n = 1101 THEN '2026-01-01'::timestamptz ELSE '2026-01-02'::timestamptz END
		FROM generate_series(1, 1101) n`)
	require.NoError(t, err)
	// Capture the modifying transaction: distinct xids prove commits happened
	// between batches, rather than merely limiting statements within one tx.
	_, err = raw.Exec(`CREATE TABLE backfill_updates (id text, xid bigint);
		CREATE FUNCTION record_backfill_update() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN INSERT INTO backfill_updates VALUES (NEW.id, txid_current()); RETURN NEW; END $$;
		CREATE TRIGGER record_backfill_update AFTER UPDATE ON gtm_contacts
		FOR EACH ROW EXECUTE FUNCTION record_backfill_update()`)
	require.NoError(t, err)
	for range 2 {
		_, err = raw.Exec(string(body)) // top-level, just like the migrator
		require.NoError(t, err)
	}
	var marked, transactions, largestBatch int
	require.NoError(t, raw.QueryRow(`SELECT count(*) FROM gtm_contacts
		WHERE org_id = 'org-b' AND source_ref_duplicate_of = 'batch-1101'`).Scan(&marked))
	assert.Equal(t, 1100, marked)
	require.NoError(t, raw.QueryRow(`SELECT count(*), max(n) FROM
		(SELECT xid, count(*) n FROM backfill_updates GROUP BY xid) batches`).Scan(&transactions, &largestBatch))
	assert.GreaterOrEqual(t, transactions, 3)
	assert.LessOrEqual(t, largestBatch, 500)
	var updates int
	require.NoError(t, raw.QueryRow(`SELECT count(*) FROM backfill_updates`).Scan(&updates))
	assert.Equal(t, 1101, updates, "retry must not update previously marked rows")
	var of sql.NullString
	require.NoError(t, raw.QueryRow(`SELECT source_ref_duplicate_of FROM gtm_contacts WHERE id = 'c-2'`).Scan(&of))
	assert.Equal(t, "c-1", of.String)
	require.NoError(t, raw.QueryRow(`SELECT source_ref_duplicate_of FROM gtm_contacts WHERE id = 'c-1'`).Scan(&of))
	assert.False(t, of.Valid)
}
