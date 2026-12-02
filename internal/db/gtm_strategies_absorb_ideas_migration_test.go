// Copyright (c) 2026 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/reliant-labs/forge/pkg/migratekit"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	forgedb "github.com/reliant-labs/reliant/db"
)

// 20261201230139_gtm_strategies_absorb_ideas (the catalog, with the
// write-through trigger) and 20261201230140_gtm_strategies_absorb_ideas_copy
// (the data) fold GTM ideas into strategies. These tests build the schema as
// it was before (create_gtm and everything up to it), seed the rows prod's
// allowlisted tenant could hold, and run the current binary's migrator over
// them; some stop between the two, as a rollout may.
const (
	absorbIdeasVersion     = 20261201230139
	absorbIdeasCopyVersion = 20261201230140
	absorbIdeasCopyFile    = "20261201230140_gtm_strategies_absorb_ideas_copy.up.sql"
)

// manualCopyBatch is the copy migration's documented manual path, one batch.
var manualCopyBatch = []string{
	"SELECT gtm_copy_idea_to_strategy(i.id) FROM gtm_ideas i",
	"WHERE NOT EXISTS (SELECT 1 FROM gtm_idea_strategy_map m WHERE m.idea_id = i.id)",
	"ORDER BY i.id LIMIT 5000;",
}

// runManualCopyBatch runs manualCopyBatch, with its LIMIT replaced by limit,
// after checking the copy migration documents it word for word.
func runManualCopyBatch(t *testing.T, raw *sql.DB, limit int) {
	t.Helper()
	body, err := fs.ReadFile(forgedb.Source(), path.Join(forgedb.SourceDir, absorbIdeasCopyFile))
	require.NoError(t, err)
	for _, line := range manualCopyBatch {
		require.Contains(t, string(body), "--   "+line, "the copy migration documents the batch")
	}
	q := strings.Replace(strings.Join(manualCopyBatch, "\n"), "LIMIT 5000", fmt.Sprintf("LIMIT %d", limit), 1)
	_, err = raw.Exec(q)
	require.NoError(t, err, q)
}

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

// seededBeforeAbsorb is a database at the previous release's schema, seeded,
// and migrated on up to version (absorbIdeasVersion-1 for none of these).
func seededBeforeAbsorb(t *testing.T, version uint) (string, *sql.DB) {
	t.Helper()
	dsn := newEmptyTestDB(t)
	raw := openTestDSN(t, dsn)
	_, err := migratekit.Apply(context.Background(), raw, embeddedUpTo(t, absorbIdeasVersion-1, nil), forgedb.SourceDir)
	require.NoError(t, err)
	require.Less(t, migrationState(t, raw).Version, uint(absorbIdeasVersion))
	seedBeforeAbsorb(t, raw)
	if version >= absorbIdeasVersion {
		_, err = migratekit.Apply(context.Background(), raw, embeddedUpTo(t, version, nil), forgedb.SourceDir)
		require.NoError(t, err)
		require.Equal(t, version, migrationState(t, raw).Version)
	}
	return dsn, raw
}

func migratedFromBeforeAbsorb(t *testing.T) *sql.DB {
	t.Helper()
	dsn, raw := seededBeforeAbsorb(t, absorbIdeasVersion-1)
	_, err := migrate(dsn)
	require.NoError(t, err, "the current binary migrates the previous release's GTM rows")
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)
	return raw
}

func countAbsorbRows(t *testing.T, raw *sql.DB, q string) int {
	t.Helper()
	var n int
	require.NoError(t, raw.QueryRow(q).Scan(&n), q)
	return n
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

	t.Run("no stored status is rewritten: a DRAFT stays the DRAFT the previous release edits", func(t *testing.T) {
		draft := readStrategy(t, raw, "s-draft")
		assert.Equal(t, "GTM_STRATEGY_STATUS_DRAFT", draft.status)
		assert.Equal(t, 1, draft.revision, "nothing wrote the row")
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
			org: "org-a", name: "Host a meetup", status: "GTM_STRATEGY_STATUS_DRAFT", source: "GTM_STRATEGY_SOURCE_AGENT",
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
		assert.Equal(t, "GTM_STRATEGY_STATUS_DRAFT", def, "the default stays DRAFT, a proposal's stored form")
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

	t.Run("the previous release reads a standalone campaign and edits it, writing '' back, stored as NULL", func(t *testing.T) {
		// The previous release's campaign model and write, as generated at
		// main before this change (internal/store/gtm_campaign_orm_gen.go:
		// StrategyID string `bun:"strategy_id,notnull"`; internal/gtm's
		// campaignUpdateCols names strategy_id on every campaign write), over
		// the same bun.
		type previousCampaign struct {
			bun.BaseModel `bun:"table:gtm_campaigns"`
			ID            string `bun:"id,pk"`
			OrgID         string `bun:"org_id,notnull"`
			Name          string `bun:"name,notnull"`
			Status        string `bun:"status,notnull,nullzero"`
			Revision      int32  `bun:"revision,notnull,nullzero"`
			StrategyID    string `bun:"strategy_id,notnull"`
		}
		ctx := context.Background()
		bdb := bun.NewDB(raw, pgdialect.New())
		var c previousCampaign
		require.NoError(t, bdb.NewSelect().Model(&c).Where("id = ?", "c-alone").Scan(ctx), "bun reads a NULL strategy_id into a string")
		assert.Equal(t, "", c.StrategyID)
		c.Name, c.Revision = "Standalone, renamed on an old pod", c.Revision+1
		_, err := bdb.NewUpdate().Model(&c).Column("name", "status", "revision", "strategy_id").WherePK().Exec(ctx)
		require.NoError(t, err, "the foreign key does not refuse the previous release's ''")
		var name string
		var strategy sql.NullString
		require.NoError(t, raw.QueryRow(`SELECT name, strategy_id FROM gtm_campaigns WHERE id = 'c-alone'`).Scan(&name, &strategy))
		assert.Equal(t, "Standalone, renamed on an old pod", name)
		assert.False(t, strategy.Valid, "'' is stored as NULL")

		_, err = raw.Exec(`INSERT INTO gtm_campaigns (id, org_id, name, strategy_id) VALUES ('c-empty', 'org-a', 'Empty', '')`)
		require.NoError(t, err, "an INSERT of '' is stored as NULL too")
		require.NoError(t, raw.QueryRow(`SELECT strategy_id FROM gtm_campaigns WHERE id = 'c-empty'`).Scan(&strategy))
		assert.False(t, strategy.Valid)
		refused(t, "gtm_campaigns_strategy_same_org_fkey", `UPDATE gtm_campaigns SET strategy_id = 'no-such' WHERE id = 'c-alone'`)
		var linked string
		require.NoError(t, raw.QueryRow(`SELECT strategy_id FROM gtm_campaigns WHERE id = 'c1'`).Scan(&linked))
		assert.Equal(t, "i-proposed", linked, "a set strategy_id is left alone")
	})

	t.Run("re-running the copy (the documented manual batch) is a no-op", func(t *testing.T) {
		s0, m0 := countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_strategies`), countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_idea_strategy_map`)
		runManualCopyBatch(t, raw, 5000)
		assert.Equal(t, s0, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_strategies`))
		assert.Equal(t, m0, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_idea_strategy_map`))
		assert.Equal(t, "GTM_STRATEGY_STATUS_DRAFT", readStrategy(t, raw, "i-proposed").status)
	})

	t.Run("an idea the previous release creates after the copy becomes a strategy", func(t *testing.T) {
		_, err := raw.Exec(`INSERT INTO gtm_ideas (id, org_id, kind, title, body_md, evidence, status, source, source_chat_id, created_by, campaign_id) VALUES
			('i-late', 'org-a', 'GTM_IDEA_KIND_CONTENT', '  Late idea  ', 'After the copy.', '[{"kind":"note","title":"n"}]',
				'GTM_IDEA_STATUS_PROPOSED', 'GTM_IDEA_SOURCE_AGENT', 'chat-9', 'u3', 'c-alone'),
			('s-active', 'org-a', 'GTM_IDEA_KIND_GTM', 'Holds a strategy id', '', '[]', 'GTM_IDEA_STATUS_ACCEPTED', 'GTM_IDEA_SOURCE_HUMAN', '', 'u3', NULL)`)
		require.NoError(t, err)
		late := readStrategy(t, raw, "i-late")
		assert.Equal(t, migratedStrategy{
			org: "org-a", name: "Late idea", status: "GTM_STRATEGY_STATUS_DRAFT", source: "GTM_STRATEGY_SOURCE_AGENT",
			chat: "chat-9", body: "After the copy.", createdBy: "u3",
			evidence: []map[string]any{{"kind": "note", "title": "n"}}, answers: []map[string]any{},
			revision: 1,
		}, late)
		assert.Equal(t, "Active", readStrategy(t, raw, "s-active").name, "the strategy that held the id is untouched")
		assert.Equal(t, "GTM_STRATEGY_STATUS_ACTIVE", readStrategy(t, raw, "idea-s-active").status)
		var strategy, kind, campaign string
		require.NoError(t, raw.QueryRow(`SELECT strategy_id, idea_kind, coalesce(idea_campaign_id, '') FROM gtm_idea_strategy_map WHERE idea_id = 'i-late'`).Scan(&strategy, &kind, &campaign))
		assert.Equal(t, [3]string{"i-late", "GTM_IDEA_KIND_CONTENT", "c-alone"}, [3]string{strategy, kind, campaign})
	})

	t.Run("an edit the previous release makes carries onto the strategy, field by field", func(t *testing.T) {
		// This release edits the strategy first.
		_, err := raw.Exec(`UPDATE gtm_strategies SET body_md = 'Edited here', goal_md = 'A goal', revision = revision + 1 WHERE id = 'i-accepted'`)
		require.NoError(t, err)
		before := readStrategy(t, raw, "i-accepted")

		_, err = raw.Exec(`UPDATE gtm_ideas SET title = 'Dark mode, everywhere', status = 'GTM_IDEA_STATUS_DONE', campaign_id = 'c1', revision = revision + 1, updated_at = '2026-11-30T12:00:00Z' WHERE id = 'i-accepted'`)
		require.NoError(t, err)
		after := readStrategy(t, raw, "i-accepted")
		assert.Equal(t, "Dark mode, everywhere", after.name)
		assert.Equal(t, "GTM_STRATEGY_STATUS_DONE", after.status)
		assert.Equal(t, "Edited here", after.body, "a field the edit left alone keeps what this release wrote")
		var goal string
		require.NoError(t, raw.QueryRow(`SELECT goal_md FROM gtm_strategies WHERE id = 'i-accepted'`).Scan(&goal))
		assert.Equal(t, "A goal", goal)
		assert.Equal(t, before.revision+1, after.revision, "the strategy's revision advances, so a stale editor conflicts")
		var status, campaign string
		require.NoError(t, raw.QueryRow(`SELECT idea_status, coalesce(idea_campaign_id, '') FROM gtm_idea_strategy_map WHERE idea_id = 'i-accepted'`).Scan(&status, &campaign))
		assert.Equal(t, [2]string{"GTM_IDEA_STATUS_DONE", "c1"}, [2]string{status, campaign})

		_, err = raw.Exec(`UPDATE gtm_ideas SET body_md = 'Edited on an old pod', status = 'GTM_IDEA_STATUS_PROPOSED' WHERE id = 'i-accepted'`)
		require.NoError(t, err)
		again := readStrategy(t, raw, "i-accepted")
		assert.Equal(t, "Edited on an old pod", again.body)
		assert.Equal(t, "GTM_STRATEGY_STATUS_DRAFT", again.status, "a proposed idea is a proposal, stored as DRAFT")
		assert.Equal(t, after.revision+1, again.revision)

		_, err = raw.Exec(`UPDATE gtm_ideas SET revision = revision + 1 WHERE id = 'i-accepted'`)
		require.NoError(t, err)
		assert.Equal(t, again.revision, readStrategy(t, raw, "i-accepted").revision, "an edit of no carried field leaves the strategy alone")
	})

	t.Run("an edit of a proposed idea is not carried onto a strategy a person moved on; a status change is", func(t *testing.T) {
		mapRow := func(t *testing.T) (kind, status, campaign string) {
			t.Helper()
			require.NoError(t, raw.QueryRow(`SELECT idea_kind, idea_status, coalesce(idea_campaign_id, '') FROM gtm_idea_strategy_map WHERE idea_id = 'i-proposed'`).Scan(&kind, &status, &campaign))
			return
		}
		// While it is a proposal, an old pod's edit (an agent's, maybe) is carried.
		_, err := raw.Exec(`UPDATE gtm_ideas SET body_md = 'Agent, v2' WHERE id = 'i-proposed'`)
		require.NoError(t, err)
		require.Equal(t, "Agent, v2", readStrategy(t, raw, "i-proposed").body)

		for _, moved := range []string{"ACTIVE", "DONE", "REJECTED", "ARCHIVED"} {
			// A person here moves the strategy on.
			_, err := raw.Exec(`UPDATE gtm_strategies SET status = $1, revision = revision + 1 WHERE id = 'i-proposed'`, "GTM_STRATEGY_STATUS_"+moved)
			require.NoError(t, err)
			before := readStrategy(t, raw, "i-proposed")
			// The idea is still PROPOSED on the previous release, so an agent there may edit it.
			_, err = raw.Exec(`UPDATE gtm_ideas SET title = $1, body_md = $1, kind = 'GTM_IDEA_KIND_CONTENT', campaign_id = NULL, revision = revision + 1 WHERE id = 'i-proposed'`, "Agent edit after "+moved)
			require.NoError(t, err, "the previous release's write itself succeeds")
			assert.Equal(t, before, readStrategy(t, raw, "i-proposed"), "%s: not carried, revision unmoved", moved)
			kind, status, campaign := mapRow(t)
			assert.Equal(t, [3]string{"GTM_IDEA_KIND_CONTENT", "GTM_IDEA_STATUS_PROPOSED", ""}, [3]string{kind, status, campaign}, "%s: the map still records the idea", moved)
			_, err = raw.Exec(`UPDATE gtm_ideas SET kind = 'GTM_IDEA_KIND_GTM', campaign_id = 'c1' WHERE id = 'i-proposed'`)
			require.NoError(t, err)
		}

		// A status change on the previous release is a person's: it is carried.
		before := readStrategy(t, raw, "i-proposed")
		_, err = raw.Exec(`UPDATE gtm_ideas SET status = 'GTM_IDEA_STATUS_REJECTED', revision = revision + 1 WHERE id = 'i-proposed'`)
		require.NoError(t, err)
		rejected := readStrategy(t, raw, "i-proposed")
		assert.Equal(t, "GTM_STRATEGY_STATUS_REJECTED", rejected.status)
		assert.Equal(t, before.body, rejected.body)
		assert.Equal(t, before.revision+1, rejected.revision)
		_, status, _ := mapRow(t)
		assert.Equal(t, "GTM_IDEA_STATUS_REJECTED", status)

		// An edit of an idea that is no longer PROPOSED is a person's: carried.
		_, err = raw.Exec(`UPDATE gtm_ideas SET body_md = 'A person, after the rejection' WHERE id = 'i-proposed'`)
		require.NoError(t, err)
		assert.Equal(t, "A person, after the rejection", readStrategy(t, raw, "i-proposed").body)
	})

	t.Run("re-creating a mapped idea changes no status; its content follows the same rule", func(t *testing.T) {
		// i-done's strategy is DONE; its idea row is deleted and re-created
		// under the same id, as a new PROPOSED idea (an agent's, maybe).
		_, err := raw.Exec(`DELETE FROM gtm_ideas WHERE id = 'i-done'`)
		require.NoError(t, err)
		before := readStrategy(t, raw, "i-done")
		_, err = raw.Exec(`INSERT INTO gtm_ideas (id, org_id, kind, title, status, created_by) VALUES ('i-done', 'org-a', 'GTM_IDEA_KIND_GTM', 'Re-created', 'GTM_IDEA_STATUS_PROPOSED', 'u6')`)
		require.NoError(t, err)
		assert.Equal(t, before, readStrategy(t, raw, "i-done"), "a decided strategy is not moved back to DRAFT, nor its content overwritten")
		var status string
		require.NoError(t, raw.QueryRow(`SELECT idea_status FROM gtm_idea_strategy_map WHERE idea_id = 'i-done'`).Scan(&status))
		assert.Equal(t, "GTM_IDEA_STATUS_PROPOSED", status, "the map records the idea")

		// Re-created as an ACCEPTED idea (only a person's): its content is
		// carried, its status still is not.
		_, err = raw.Exec(`DELETE FROM gtm_ideas WHERE id = 'i-done'`)
		require.NoError(t, err)
		_, err = raw.Exec(`INSERT INTO gtm_ideas (id, org_id, kind, title, status, created_by) VALUES ('i-done', 'org-a', 'GTM_IDEA_KIND_GTM', 'Re-created by a person', 'GTM_IDEA_STATUS_ACCEPTED', 'u6')`)
		require.NoError(t, err)
		after := readStrategy(t, raw, "i-done")
		assert.Equal(t, "Re-created by a person", after.name)
		assert.Equal(t, "GTM_STRATEGY_STATUS_DONE", after.status)
		assert.Equal(t, before.revision+1, after.revision)
	})

	t.Run("a stored PROPOSED (after the cleanup PR's rename) is still a proposal", func(t *testing.T) {
		_, err := raw.Exec(`UPDATE gtm_strategies SET status = 'GTM_STRATEGY_STATUS_PROPOSED' WHERE id = 'i-collide' OR id = 'idea-i-collide'`)
		require.NoError(t, err)
		_, err = raw.Exec(`UPDATE gtm_ideas SET body_md = 'Carried onto PROPOSED' WHERE id = 'i-collide'`)
		require.NoError(t, err)
		assert.Equal(t, "Carried onto PROPOSED", readStrategy(t, raw, "idea-i-collide").body)
	})

	t.Run("carrying an edit does not hold up a campaign linking the strategy", func(t *testing.T) {
		// The trigger locks the strategy FOR NO KEY UPDATE, which the FOR KEY
		// SHARE of gtm_campaigns' foreign-key check does not wait for (FOR
		// UPDATE would block it until the idea's writer commits).
		tx, err := raw.Begin()
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.Exec(`UPDATE gtm_ideas SET body_md = 'Held open' WHERE id = 'i-b'`)
		require.NoError(t, err)
		var held int
		require.NoError(t, tx.QueryRow(`SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation
			WHERE l.pid = pg_backend_pid() AND c.relname = 'gtm_strategies' AND l.mode = 'RowShareLock'`).Scan(&held))
		assert.Equal(t, 1, held, "the trigger row-locked the strategy")

		other, err := raw.Begin()
		require.NoError(t, err)
		defer func() { _ = other.Rollback() }()
		_, err = other.Exec(`SET LOCAL lock_timeout = '2s'`)
		require.NoError(t, err)
		_, err = other.Exec(`INSERT INTO gtm_campaigns (id, org_id, name, strategy_id) VALUES ('c-b', 'org-b', 'B', 'i-b')`)
		require.NoError(t, err, "the campaign's foreign-key check does not wait for the trigger's lock")
	})

	t.Run("the functions pin search_path, so a caller's cannot redirect them", func(t *testing.T) {
		rows, err := raw.Query(`SELECT proname, coalesce(array_to_string(proconfig, ','), '') FROM pg_proc
			WHERE pronamespace = 'public'::regnamespace AND proname IN ('gtm_idea_strategy_status', 'gtm_copy_idea_to_strategy', 'gtm_ideas_write_through', 'gtm_campaigns_no_strategy_is_null') ORDER BY proname`)
		require.NoError(t, err)
		defer rows.Close()
		got := map[string]string{}
		for rows.Next() {
			var name, cfg string
			require.NoError(t, rows.Scan(&name, &cfg))
			got[name] = cfg
		}
		require.NoError(t, rows.Err())
		want := "search_path=public, pg_temp"
		assert.Equal(t, map[string]string{"gtm_campaigns_no_strategy_is_null": want, "gtm_copy_idea_to_strategy": want, "gtm_idea_strategy_status": want, "gtm_ideas_write_through": want}, got)

		tx, err := raw.Begin()
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.Exec(`SET LOCAL search_path = pg_catalog`)
		require.NoError(t, err)
		_, err = tx.Exec(`INSERT INTO public.gtm_ideas (id, org_id, kind, title, status, created_by) VALUES ('i-path', 'org-a', 'GTM_IDEA_KIND_GTM', 'Odd search_path', 'GTM_IDEA_STATUS_PROPOSED', 'u5')`)
		require.NoError(t, err, "the trigger and the copy run under their own search_path")
		var status string
		require.NoError(t, tx.QueryRow(`SELECT status FROM public.gtm_strategies WHERE id = 'i-path'`).Scan(&status))
		assert.Equal(t, "GTM_STRATEGY_STATUS_DRAFT", status)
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

// A rollout runs the catalog migration, then the copy, in separate
// transactions, while the previous release keeps writing gtm_ideas. Its
// writes in between are carried by the trigger and skipped by the copy:
// nothing is lost and nothing is copied twice.
func TestMigrate_GtmStrategiesAbsorbIdeas_WritesBetweenCatalogAndCopy(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration")
	t.Parallel()
	dsn, raw := seededBeforeAbsorb(t, absorbIdeasVersion)
	assert.Zero(t, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_idea_strategy_map`), "the catalog migration copies nothing")

	_, err := raw.Exec(`INSERT INTO gtm_ideas (id, org_id, kind, title, status, created_by) VALUES ('i-new', 'org-a', 'GTM_IDEA_KIND_GTM', 'New on an old pod', 'GTM_IDEA_STATUS_PROPOSED', 'u4')`)
	require.NoError(t, err)
	_, err = raw.Exec(`UPDATE gtm_ideas SET title = 'Host a meetup in Berlin', revision = revision + 1 WHERE id = 'i-proposed'`)
	require.NoError(t, err)
	assert.Equal(t, 2, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_idea_strategy_map`), "each write copied its idea")
	assert.Equal(t, "Host a meetup in Berlin", readStrategy(t, raw, "i-proposed").name, "an edit of an idea not yet copied copies it whole, as edited")

	_, err = migrate(dsn)
	require.NoError(t, err)
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)
	assert.Equal(t, 7, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_idea_strategy_map`), "every idea, once")
	assert.Equal(t, 10, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_strategies`), "3 strategies and 7 ideas")
	p := readStrategy(t, raw, "i-proposed")
	assert.Equal(t, "Host a meetup in Berlin", p.name)
	assert.Equal(t, 1, p.revision, "the copy skipped it")
	assert.Equal(t, "GTM_STRATEGY_STATUS_DRAFT", readStrategy(t, raw, "i-new").status)
}

// The copy refuses to start past its bound, writing nothing; the documented
// manual path (batches, force, redeploy) then completes it.
func TestMigrate_GtmStrategiesAbsorbIdeas_CopyBound(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration")
	t.Parallel()
	dsn, raw := seededBeforeAbsorb(t, absorbIdeasVersion-1)
	var name string
	require.NoError(t, raw.QueryRow(`SELECT current_database()`).Scan(&name))
	// The bound, lowered for the migrator's sessions (as an operator raises
	// it), so six seeded ideas exceed it.
	_, err := raw.Exec(fmt.Sprintf(`ALTER DATABASE %q SET reliant.gtm_absorb_ideas_max_copy = '3'`, name))
	require.NoError(t, err)

	_, err = migrate(dsn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "6 gtm_ideas rows wait to be copied, over this migration's bound of 3")
	state := migrationState(t, raw)
	assert.Equal(t, uint(absorbIdeasCopyVersion), state.Version)
	assert.True(t, state.Dirty, "golang-migrate marks the refused migration dirty")
	assert.Zero(t, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_idea_strategy_map`), "the refusal wrote nothing")
	assert.Equal(t, 3, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_strategies`))

	runManualCopyBatch(t, raw, 3)
	assert.Equal(t, 3, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_idea_strategy_map`))
	require.NoError(t, Force(dsn, absorbIdeasVersion))
	_, err = migrate(dsn)
	require.NoError(t, err, "three left, within the bound")
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)
	assert.Equal(t, 6, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_idea_strategy_map`))
	assert.Equal(t, 9, countAbsorbRows(t, raw, `SELECT count(*) FROM gtm_strategies`))
}
