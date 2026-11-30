// Copyright (c) 2026 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/reliant-labs/forge/pkg/migratekit"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	forgedb "github.com/reliant-labs/reliant/db"
)

// 20261130194918_gtm_strategies_absorb_ideas folds GTM ideas into strategies.
// These tests build the schema as it was before (create_gtm and everything
// up to it), seed the rows prod's allowlisted tenant could hold, and run the
// current binary's migrator over them.
const (
	absorbIdeasVersion = 20261130194918
	absorbIdeasFile    = "20261130194918_gtm_strategies_absorb_ideas.up.sql"
)

// seedBeforeAbsorb seeds org-a as the previous release left it: a DRAFT and
// an ACTIVE strategy, a campaign, an idea in each status (one from the
// library with tailor answers, evidence and a suggested workflow, by an
// agent, linked to the campaign), an idea whose id a strategy already holds,
// an item carrying out an idea, and org-b's own idea.
func seedBeforeAbsorb(t *testing.T, raw *sql.DB) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO gtm_strategies (id, org_id, name, status, created_by, updated_by) VALUES
			('s-draft', 'org-a', 'Draft', 'GTM_STRATEGY_STATUS_DRAFT', 'u1', 'u1'),
			('s-active', 'org-a', 'Active', 'GTM_STRATEGY_STATUS_ACTIVE', 'u1', 'u1'),
			('i-collide', 'org-a', 'Holds an idea id', 'GTM_STRATEGY_STATUS_DONE', 'u1', 'u1')`,
		`INSERT INTO gtm_campaigns (id, org_id, name, strategy_id) VALUES ('c1', 'org-a', 'Launch', 's-active')`,
		`INSERT INTO gtm_ideas (id, org_id, kind, title, body_md, evidence, status, source, source_chat_id, created_by, campaign_id, library_key, tailor_answers, suggested_workflow_md) VALUES
			('i-proposed', 'org-a', 'GTM_IDEA_KIND_GTM', 'Host a meetup', 'Why now.', '[{"kind":"analytics","title":"runs up"}]',
				'GTM_IDEA_STATUS_PROPOSED', 'GTM_IDEA_SOURCE_AGENT', 'chat-1', 'u1', 'c1', 'local-meetup',
				'[{"question":"Where?","answer":"Berlin"}]', 'Weekly: list events.')`,
		`INSERT INTO gtm_ideas (id, org_id, kind, title, status, created_by) VALUES
			('i-accepted', 'org-a', 'GTM_IDEA_KIND_PRODUCT', 'Dark mode', 'GTM_IDEA_STATUS_ACCEPTED', 'u2'),
			('i-done', 'org-a', 'GTM_IDEA_KIND_CONTENT', 'Docs tour', 'GTM_IDEA_STATUS_DONE', 'u2'),
			('i-rejected', 'org-a', 'GTM_IDEA_KIND_GTM', 'Billboards', 'GTM_IDEA_STATUS_REJECTED', 'u2'),
			('i-collide', 'org-a', 'GTM_IDEA_KIND_GTM', 'Same id as a strategy', 'GTM_IDEA_STATUS_PROPOSED', 'u2'),
			('i-b', 'org-b', 'GTM_IDEA_KIND_GTM', 'Org B''s', 'GTM_IDEA_STATUS_PROPOSED', 'u9')`,
		`INSERT INTO gtm_items (id, org_id, title, campaign_id, idea_id) VALUES ('t1', 'org-a', 'Post', 'c1', 'i-proposed')`,
	} {
		_, err := raw.Exec(q)
		require.NoError(t, err, q)
	}
}

func migratedFromBeforeAbsorb(t *testing.T) *sql.DB {
	t.Helper()
	dsn := newEmptyTestDB(t)
	raw := openTestDSN(t, dsn)
	_, err := migratekit.Apply(context.Background(), raw, embeddedUpTo(t, absorbIdeasVersion-1, nil), forgedb.SourceDir)
	require.NoError(t, err)
	require.Less(t, migrationState(t, raw).Version, uint(absorbIdeasVersion))
	seedBeforeAbsorb(t, raw)
	_, err = migrate(dsn)
	require.NoError(t, err, "the current binary migrates the previous release's GTM rows")
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)
	return raw
}

type migratedStrategy struct {
	org, name, status, source, chat, body, workflow, createdBy string
	library                                                    sql.NullString
	evidence, answers                                          []map[string]any
	revision                                                   int
}

func readStrategy(t *testing.T, raw *sql.DB, id string) migratedStrategy {
	t.Helper()
	var s migratedStrategy
	var ev, ans []byte
	require.NoError(t, raw.QueryRow(`SELECT org_id, name, status, source, source_chat_id, body_md, suggested_workflow_md, created_by, library_key, evidence, tailor_answers, revision
		FROM gtm_strategies WHERE id = $1`, id).Scan(&s.org, &s.name, &s.status, &s.source, &s.chat, &s.body, &s.workflow, &s.createdBy, &s.library, &ev, &ans, &s.revision), id)
	require.NoError(t, json.Unmarshal(ev, &s.evidence))
	require.NoError(t, json.Unmarshal(ans, &s.answers))
	return s
}

func TestMigrate_GtmStrategiesAbsorbIdeas(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration, twice")
	t.Parallel()
	raw := migratedFromBeforeAbsorb(t)

	t.Run("strategy statuses map: DRAFT is PROPOSED, the rest unchanged", func(t *testing.T) {
		draft := readStrategy(t, raw, "s-draft")
		assert.Equal(t, "GTM_STRATEGY_STATUS_PROPOSED", draft.status)
		assert.Equal(t, 2, draft.revision, "the status change advances the revision")
		assert.Equal(t, "GTM_STRATEGY_SOURCE_HUMAN", draft.source, "rows from before are a person's")
		assert.Empty(t, draft.evidence)
		assert.Empty(t, draft.answers)
		active := readStrategy(t, raw, "s-active")
		assert.Equal(t, "GTM_STRATEGY_STATUS_ACTIVE", active.status)
		assert.Equal(t, 1, active.revision)
	})

	t.Run("every idea is a strategy of its org, its fields carried and its status mapped", func(t *testing.T) {
		p := readStrategy(t, raw, "i-proposed")
		assert.Equal(t, migratedStrategy{
			org: "org-a", name: "Host a meetup", status: "GTM_STRATEGY_STATUS_PROPOSED", source: "GTM_STRATEGY_SOURCE_AGENT",
			chat: "chat-1", body: "Why now.", workflow: "Weekly: list events.", createdBy: "u1",
			library:  sql.NullString{String: "local-meetup", Valid: true},
			evidence: []map[string]any{{"kind": "analytics", "title": "runs up"}},
			answers:  []map[string]any{{"question": "Where?", "answer": "Berlin"}},
			revision: 1,
		}, p)
		for id, want := range map[string]string{
			"i-accepted": "GTM_STRATEGY_STATUS_ACTIVE",
			"i-done":     "GTM_STRATEGY_STATUS_DONE",
			"i-rejected": "GTM_STRATEGY_STATUS_REJECTED",
		} {
			s := readStrategy(t, raw, id)
			assert.Equal(t, want, s.status, id)
			assert.Equal(t, "GTM_STRATEGY_SOURCE_HUMAN", s.source, id)
			assert.Equal(t, "u2", s.createdBy, id)
		}
		assert.Equal(t, "org-b", readStrategy(t, raw, "i-b").org)
	})

	t.Run("an id a strategy already holds is kept off it, and the map says where the idea went", func(t *testing.T) {
		held := readStrategy(t, raw, "i-collide")
		assert.Equal(t, "Holds an idea id", held.name, "the strategy that held the id is untouched")
		moved := readStrategy(t, raw, "idea-i-collide")
		assert.Equal(t, "Same id as a strategy", moved.name)

		rows, err := raw.Query(`SELECT idea_id, org_id, strategy_id, idea_kind, idea_status, coalesce(idea_campaign_id, '') FROM gtm_idea_strategy_map ORDER BY idea_id`)
		require.NoError(t, err)
		defer rows.Close()
		got := map[string][5]string{}
		for rows.Next() {
			var idea string
			var v [5]string
			require.NoError(t, rows.Scan(&idea, &v[0], &v[1], &v[2], &v[3], &v[4]))
			got[idea] = v
		}
		require.NoError(t, rows.Err())
		assert.Equal(t, map[string][5]string{
			"i-accepted": {"org-a", "i-accepted", "GTM_IDEA_KIND_PRODUCT", "GTM_IDEA_STATUS_ACCEPTED", ""},
			"i-b":        {"org-b", "i-b", "GTM_IDEA_KIND_GTM", "GTM_IDEA_STATUS_PROPOSED", ""},
			"i-collide":  {"org-a", "idea-i-collide", "GTM_IDEA_KIND_GTM", "GTM_IDEA_STATUS_PROPOSED", ""},
			"i-done":     {"org-a", "i-done", "GTM_IDEA_KIND_CONTENT", "GTM_IDEA_STATUS_DONE", ""},
			"i-proposed": {"org-a", "i-proposed", "GTM_IDEA_KIND_GTM", "GTM_IDEA_STATUS_PROPOSED", "c1"},
			"i-rejected": {"org-a", "i-rejected", "GTM_IDEA_KIND_GTM", "GTM_IDEA_STATUS_REJECTED", ""},
		}, got)
	})

	t.Run("gtm_ideas and the item's idea link stay, unchanged, for the rollout", func(t *testing.T) {
		var ideas int
		require.NoError(t, raw.QueryRow(`SELECT count(*) FROM gtm_ideas`).Scan(&ideas))
		assert.Equal(t, 6, ideas)
		var idea sql.NullString
		require.NoError(t, raw.QueryRow(`SELECT idea_id FROM gtm_items WHERE id = 't1'`).Scan(&idea))
		assert.Equal(t, "i-proposed", idea.String)
		var comment sql.NullString
		require.NoError(t, raw.QueryRow(`SELECT obj_description('public.gtm_ideas'::regclass)`).Scan(&comment))
		assert.Contains(t, comment.String, "Deprecated")
	})

	refused := func(t *testing.T, constraint, q string) {
		t.Helper()
		_, err := raw.Exec(q)
		var pg *pgconn.PgError
		require.True(t, errors.As(err, &pg), "want a postgres error on %s, got %v", constraint, err)
		require.Equal(t, constraint, pg.ConstraintName, "%s", pg.Message)
	}

	t.Run("the new columns hold their CHECKs, validated", func(t *testing.T) {
		refused(t, "gtm_strategies_status_check", `UPDATE gtm_strategies SET status = 'GTM_STRATEGY_STATUS_UNSPECIFIED' WHERE id = 's-active'`)
		refused(t, "gtm_strategies_source_known", `UPDATE gtm_strategies SET source = 'GTM_STRATEGY_SOURCE_SEED' WHERE id = 's-active'`)
		refused(t, "gtm_strategies_evidence_array", `UPDATE gtm_strategies SET evidence = '{}' WHERE id = 's-active'`)
		refused(t, "gtm_strategies_tailor_answers_shape", `UPDATE gtm_strategies SET tailor_answers = '[{"question":1,"answer":"a"}]' WHERE id = 's-active'`)
		refused(t, "gtm_strategies_tailor_answers_array", `UPDATE gtm_strategies SET tailor_answers = (SELECT jsonb_agg(jsonb_build_object('question', 'q', 'answer', 'a')) FROM generate_series(1, 21)) WHERE id = 's-active'`)
		for _, st := range []string{"PROPOSED", "ACTIVE", "DONE", "REJECTED", "ARCHIVED", "DRAFT"} {
			_, err := raw.Exec(`UPDATE gtm_strategies SET status = $1 WHERE id = 's-active'`, "GTM_STRATEGY_STATUS_"+st)
			require.NoError(t, err, "%s is admitted (DRAFT for the rollout)", st)
		}
		var unvalidated int
		require.NoError(t, raw.QueryRow(`SELECT count(*) FROM pg_constraint WHERE conrelid = 'public.gtm_strategies'::regclass AND NOT convalidated`).Scan(&unvalidated))
		assert.Zero(t, unvalidated, "the _validate migration validated every CHECK")
		var def string
		require.NoError(t, raw.QueryRow(`INSERT INTO gtm_strategies (id, org_id, name, created_by, updated_by) VALUES ('s-new', 'org-a', 'New', 'u1', 'u1') RETURNING status`).Scan(&def))
		assert.Equal(t, "GTM_STRATEGY_STATUS_PROPOSED", def, "the default is PROPOSED")
	})

	t.Run("a campaign may have no strategy; a set one is still its own org's", func(t *testing.T) {
		_, err := raw.Exec(`INSERT INTO gtm_campaigns (id, org_id, name) VALUES ('c-alone', 'org-a', 'Standalone')`)
		require.NoError(t, err)
		_, err = raw.Exec(`UPDATE gtm_campaigns SET strategy_id = NULL WHERE id = 'c1'`)
		require.NoError(t, err)
		refused(t, "gtm_campaigns_strategy_same_org_fkey", `UPDATE gtm_campaigns SET strategy_id = 'i-b' WHERE id = 'c1'`)
		_, err = raw.Exec(`UPDATE gtm_campaigns SET strategy_id = 'i-proposed' WHERE id = 'c1'`)
		require.NoError(t, err, "a campaign may move under a strategy that was an idea")
	})

	t.Run("re-running the copy (the INSERT alone, as the cleanup will) is a no-op", func(t *testing.T) {
		count := func() (strategies, mapped int) {
			require.NoError(t, raw.QueryRow(`SELECT (SELECT count(*) FROM gtm_strategies), (SELECT count(*) FROM gtm_idea_strategy_map)`).Scan(&strategies, &mapped))
			return
		}
		s0, m0 := count()
		body, err := fs.ReadFile(forgedb.Source(), path.Join(forgedb.SourceDir, absorbIdeasFile))
		require.NoError(t, err)
		start := strings.Index(string(body), "WITH pending AS (")
		require.GreaterOrEqual(t, start, 0)
		end := strings.Index(string(body)[start:], ";")
		require.Greater(t, end, 0)
		_, err = raw.Exec(string(body)[start : start+end+1])
		require.NoError(t, err, "the copy runs again")
		s1, m1 := count()
		assert.Equal(t, s0, s1)
		assert.Equal(t, m0, m1)
		assert.Equal(t, "GTM_STRATEGY_STATUS_PROPOSED", readStrategy(t, raw, "i-proposed").status)
	})

	t.Run("a map row names a strategy of its own org, and goes with it", func(t *testing.T) {
		refused(t, "gtm_idea_strategy_map_strategy_same_org_fkey", `INSERT INTO gtm_idea_strategy_map (idea_id, org_id, strategy_id, idea_kind, idea_status) VALUES ('i-x', 'org-b', 'i-done', 'k', 's')`)
		refused(t, "gtm_idea_strategy_map_org_id_check", `INSERT INTO gtm_idea_strategy_map (idea_id, org_id, strategy_id, idea_kind, idea_status) VALUES ('i-y', '', 'i-done', 'k', 's')`)
		_, err := raw.Exec(`DELETE FROM gtm_strategies WHERE id = 'i-rejected'`)
		require.NoError(t, err)
		var n int
		require.NoError(t, raw.QueryRow(`SELECT count(*) FROM gtm_idea_strategy_map WHERE idea_id = 'i-rejected'`).Scan(&n))
		assert.Zero(t, n, "the map row went with its strategy")
	})

}
