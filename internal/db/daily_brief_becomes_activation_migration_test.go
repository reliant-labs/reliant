// Copyright (c) 2026 Reliant Labs
package db

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 20261225070200_daily_brief_becomes_activation turns the schedules the server
// created for the daily brief into activations of the workflow's declared
// trigger, keeps what each person decided, and repoints the old notices.
const beforeDailyBriefBecomesActivation = 20261225070100 // memory_source_workflow, the newest before it

func TestMigrate_DailyBriefBecomesActivation(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration, then migrates it")
	t.Parallel()

	dsn, raw := schemaAt(t, beforeDailyBriefBecomesActivation)
	for _, q := range []string{
		`INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active)
			SELECT u || '-p', u, 'p', '/' || u, now(), now(), now()
			FROM unnest(ARRAY['utc', 'ny', 'paused', 'own', 'off', 'edited', 'fork']) u`,
		`INSERT INTO triggers (id, user_id, project_id, name, kind, enabled, workflow, message, params, config, updated_at)
		 SELECT v.id, v.u, v.u || '-p', CASE v.id WHEN 't-other' THEN 'Nightly' ELSE 'Daily brief' END, 'schedule', v.enabled, v.workflow, v.message, v.params::jsonb, v.config::jsonb, '2026-01-01'
		 FROM (VALUES
			('t-utc', 'utc', true, 'builtin://daily-brief', 'Write my daily brief.', '{"sections":["work"]}', '{"cron":["0 8 * * 1-5"],"timezone":"UTC","overlap":"skip"}'),
			('t-ny', 'ny', true, 'builtin://daily-brief', 'Write my daily brief.', '{"sections":["work"],"cloud_projects":["a"]}', '{"cron":["0 8 * * 1-5"],"timezone":"America/New_York","overlap":"skip"}'),
			('t-paused', 'paused', false, 'builtin://daily-brief', 'Write my daily brief.', '{}', '{"cron":["0 8 * * 1-5"],"timezone":"UTC","overlap":"skip"}'),
			('t-own', 'own', true, 'builtin://daily-brief', 'Write my daily brief.', '{"sections":["work"]}', '{"cron":["0 6 * * *"],"timezone":"Europe/Paris","overlap":"skip"}'),
			('t-edited', 'edited', true, 'builtin://daily-brief', 'Brief me on reliant.', '{}', '{"cron":["0 8 * * 1-5"],"timezone":"UTC","overlap":"skip"}'),
			('t-fork', 'fork', true, 'my-brief', 'Brief me.', '{}', '{"cron":["0 7 * * *"],"timezone":"UTC"}'),
			('t-other', 'utc', true, 'builtin://agent', 'Write my daily brief.', '{"sections":["work"]}', '{"cron":["0 8 * * 1-5"],"timezone":"Asia/Tokyo"}')
		 ) AS v(id, u, enabled, workflow, message, params, config)`,
		// 'own' already has a zone; 'off' said no and has no brief.
		`INSERT INTO settings (id, user_id, project_id, key, value, value_type, created_at, updated_at)
		 SELECT u || '-' || k, u, NULL, k, v, 'string', now(), now() FROM (VALUES
			('utc', 'daily_brief.choice', 'auto'),
			('paused', 'daily_brief.choice', 'off'),
			('off', 'daily_brief.choice', 'off'),
			('gone', 'daily_brief.choice', 'auto'),
			('forked', 'daily_brief.choice', 'kept'),
			('own', 'timezone', 'Asia/Kolkata')
		 ) AS s(u, k, v)`,
		`INSERT INTO inbox_notices (id, user_id, sender_user_id, title, link, expires_at) VALUES
			('n-brief', 'utc', 'utc', 'on', '/settings/daily-brief', now() + interval '1 day'),
			('n-other', 'utc', 'utc', 'other', '/settings/billing', now() + interval '1 day')`,
	} {
		_, err := raw.Exec(q)
		require.NoError(t, err, q)
	}

	_, err := migrate(dsn)
	require.NoError(t, err)
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)

	type row struct {
		Declared, Message, Params, Zone string
		Enabled                         bool
	}
	got := map[string]row{}
	rows, err := raw.Query(`SELECT id, coalesce(workflow_trigger, ''), message, params::text, config ->> 'timezone', enabled FROM triggers`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id string
		var r row
		require.NoError(t, rows.Scan(&id, &r.Declared, &r.Message, &r.Params, &r.Zone, &r.Enabled))
		got[id] = r
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]row{
		"t-utc":    {"daily", "", `{"sections": ["work"]}`, "UTC", true},
		"t-ny":     {"daily", "", `{"sections": ["work"], "cloud_projects": ["a"]}`, "America/New_York", true},
		"t-paused": {"daily", "", `{}`, "UTC", false},
		"t-own":    {"", "Write my daily brief.", `{"sections": ["work"]}`, "Europe/Paris", true},
		"t-edited": {"daily", "Brief me on reliant.", `{}`, "UTC", true},
		"t-other":  {"", "Write my daily brief.", `{"sections": ["work"]}`, "Asia/Tokyo", true},
		"t-fork":   {"", "Brief me.", `{}`, "UTC", true},
	}, got)
	assert.Equal(t, 7, countRows(t, raw, `SELECT count(*) FROM triggers WHERE updated_at = '2026-01-01'`),
		"no person edited them: updated_at is unchanged")

	settings := map[string]string{}
	set, err := raw.Query(`SELECT user_id || ' ' || key, value FROM settings`)
	require.NoError(t, err)
	defer set.Close()
	for set.Next() {
		var k, v string
		require.NoError(t, set.Scan(&k, &v))
		settings[k] = v
	}
	require.NoError(t, set.Err())
	const off = " default_trigger.off:builtin://daily-brief#daily"
	const on = " default_trigger.on:builtin://daily-brief#daily"
	assert.Equal(t, map[string]string{
		"ny timezone":  "America/New_York",
		"own timezone": "Asia/Kolkata", // theirs is kept
		// Those with a trigger of the workflow have it.
		"utc" + on: "true", "ny" + on: "true", "paused" + on: "true", "own" + on: "true", "edited" + on: "true",
		// Those with none and a settled answer are never given one.
		"off" + off:                 "true",
		"forked" + off:              "true",
		"fork" + off:                "true",
		"utc daily_brief.choice":    "kept",
		"gone daily_brief.choice":   "kept",
		"paused daily_brief.choice": "off",
		"off daily_brief.choice":    "off",
		"forked daily_brief.choice": "kept",
	}, settings)

	assert.Equal(t, 1, countRows(t, raw, `SELECT count(*) FROM inbox_notices WHERE id = 'n-brief' AND link = '/workflows/automations'`))
	assert.Equal(t, 1, countRows(t, raw, `SELECT count(*) FROM inbox_notices WHERE id = 'n-other' AND link = '/settings/billing'`))
}
