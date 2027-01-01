// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// launchEventMarker is in every value a seeded launch event and its check hold
// that a chat's deletion must take.
const launchEventMarker = "text-of-the-chat"

// deletedChatColumn is what deletedChatEventColumns says of a column
// after its chat is deleted on its own: taken, and what is there instead, or
// kept, and why. Only the keys that stay can hold text.
type deletedChatColumn struct {
	taken bool
	why   string
}

func takenText(how string) deletedChatColumn { return deletedChatColumn{taken: true, why: how} }
func keptNoText(why string) deletedChatColumn {
	return deletedChatColumn{why: why}
}

// keptKey is a column that stays as it was recorded, text and all.
func keptKey(why string) deletedChatColumn { return deletedChatColumn{why: why} }

// deletedChatEventColumns is every column of trigger_events and of the tables
// that hang on it, and what becomes of it when the event's chat is deleted on
// its own (singleChatPurgeSteps). A column that stays holds no text of the
// chat, for the reason given; some hold a name a person chose, and say so, and
// the keys can hold what a caller put into them.
var deletedChatEventColumns = map[string]map[string]deletedChatColumn{
	"trigger_events": {
		"id":                           keptNoText("an id"),
		"trigger_id":                   keptNoText("an id"),
		"user_id":                      keptNoText("an id"),
		"kind":                         keptNoText("one of a fixed set"),
		"dedupe_key":                   keptKey("the key a repeat is recognized by: ids and times, or what start_run's caller, a webhook's sender or an integration's source named the event"),
		"delivery_key":                 keptKey("the sender's key for the delivery, as dedupe_key"),
		"occurred_at":                  keptNoText("a time"),
		"created_at":                   keptNoText("a time"),
		"payload":                      takenText("{}, or for a start_run the calling chat's id alone"),
		"outcome":                      keptNoText("one of a fixed set"),
		"outcome_detail":               takenText("a fixed sentence, or which event superseded the run"),
		"chat_id":                      keptNoText("an id, set to NULL"),
		"run_status":                   keptNoText("one of a fixed set"),
		"run_outcome":                  keptNoText("one of a fixed set"),
		"sender":                       takenText("NULL"),
		"origin":                       takenText("NULL"),
		"definition":                   takenText("NULL"),
		"placement_priority":           keptNoText("a number"),
		"placement_min_free_disk":      keptNoText("a number"),
		"placement_disk_per_run":       keptNoText("a number"),
		"capacity_project_id":          keptNoText("an id"),
		"capacity_workflow_ref":        keptNoText("a name a person chose, the workflow's: a held slot is counted under it"),
		"capacity_order":               keptNoText("a number"),
		"capacity_priority":            keptNoText("a number"),
		"capacity_limit":               keptNoText("a number"),
		"capacity_key":                 keptNoText("a SHA-256 digest (triggerspec.RenderConcurrencyKey)"),
		"capacity_running_key":         keptNoText("a SHA-256 digest (triggerspec.RenderConcurrencyKey)"),
		"capacity_workflow_id":         keptNoText("an id"),
		"capacity_first_run_id":        keptNoText("an id"),
		"capacity_released":            keptNoText("true or false"),
		"capacity_release_reason":      keptNoText("why the slot was freed, in Reliant's own words. ReleaseTriggerCapacityByOperator would write a person's note here and has no caller: look at this entry again before adding one"),
		"capacity_redriven_at":         keptNoText("a time"),
		"capacity_checked_at":          keptNoText("a time"),
		"capacity_bound_at":            keptNoText("a time"),
		"capacity_released_at":         keptNoText("a time"),
		"capacity_start_attempt_at":    keptNoText("a time"),
		"capacity_parked_at":           keptNoText("a time"),
		"capacity_resume_requested_at": keptNoText("a time"),
	},
	"workflow_check_runs": {
		"id":                  keptNoText("an id"),
		"trigger_event_id":    keptNoText("an id"),
		"name":                keptNoText("a name a person chose, the check's: it is written to GitHub under it"),
		"user_id":             keptNoText("an id"),
		"org_id":              keptNoText("an id"),
		"acting_identity":     keptNoText("one of a fixed set"),
		"automation":          keptNoText("a name a person chose, the automation's: the check is written on its behalf"),
		"owner":               keptNoText("a name a person chose, the repository owner's: where the check is"),
		"repo":                keptNoText("a name a person chose, the repository's: where the check is"),
		"head_sha":            keptNoText("a commit"),
		"timeout_seconds":     keptNoText("a number"),
		"started_at":          keptNoText("a time"),
		"ended_status":        keptNoText("one of a fixed set"),
		"verdict":             keptNoText("one of a fixed set"),
		"output":              takenText("NULL"),
		"output_error":        takenText("empty"),
		"github_check_run_id": keptNoText("a number"),
		"github_status":       keptNoText("one of a fixed set"),
		"github_conclusion":   keptNoText("one of a fixed set"),
		"annotations_sent":    keptNoText("a number"),
		"github_digest":       keptNoText("a SHA-256 digest"),
		"paused_since":        keptNoText("a time"),
		"next_sync_at":        keptNoText("a time"),
		"claimed_by":          keptNoText("the server that syncs it"),
		"claimed_until":       keptNoText("a time"),
		"lease_generation":    keptNoText("a number"),
		"attempts":            keptNoText("a number"),
		"last_error":          takenText("empty"),
		"finished_at":         keptNoText("a time"),
		"created_at":          keptNoText("a time"),
		"updated_at":          keptNoText("a time"),
	},
	"machine_pool_waiters": {
		"machine_pool_id":  keptNoText("an id"),
		"waiter_key":       keptNoText("an id"),
		"user_id":          keptNoText("an id"),
		"project_id":       keptNoText("an id"),
		"trigger_event_id": keptNoText("an id"),
		"workflow_id":      keptNoText("an id, NULL for an event's waiter"),
		"scope":            keptNoText("empty for an event's waiter"),
		"priority":         keptNoText("a number"),
		"seq":              keptNoText("a number"),
		"enqueued_at":      keptNoText("a time"),
		"last_seen_at":     keptNoText("a time"),
		"min_free_disk":    keptNoText("a number"),
		"disk_per_run":     keptNoText("a number"),
	},
}

// launchEventSeed is one launch event as a test writes it: every column that
// can hold text of the chat holds the marker.
type launchEventSeed struct {
	id, chat string
	kind     core.TriggerEventKind
	trigger  string // "" for no activation
	dedupe   string // "" for the marker's
	slot     bool   // it holds a capacity slot
	check    string // "" for none, "open" or "finished"
}

func seedLaunchEvent(t *testing.T, env *storetest.Env, s launchEventSeed) {
	t.Helper()
	if s.dedupe == "" {
		s.dedupe = s.id + ":" + launchEventMarker
	}
	execOrFatal(t, env, `INSERT INTO trigger_events
		(id, user_id, trigger_id, kind, dedupe_key, delivery_key, occurred_at, payload, outcome, outcome_detail, run_status, run_outcome, sender, origin, definition, chat_id)
		VALUES ($1, 'owner', NULLIF($2, ''), $3::text, $4, $4 || ':delivery', $5,
			jsonb_build_object('parent_chat_id', CASE WHEN $3::text = 'agent.start_run' THEN 'caller' END, 'start', jsonb_build_object('prompt', $6::text)),
			'launched', 'Node a failed: ' || $6, 'failed', 'failed',
			jsonb_build_object('kind', 'email', 'id', $6::text), jsonb_build_object('workflow', $6::text),
			jsonb_build_object('workflow', 'ci', 'error', $6::text), $7)`,
		s.id, s.trigger, string(s.kind), s.dedupe, projectDeleteWriterNow, launchEventMarker, s.chat)
	if s.slot {
		execOrFatal(t, env, `UPDATE trigger_events SET capacity_project_id = 'proj', capacity_workflow_ref = 'project://ci', capacity_order = 1 WHERE id = $1`, s.id)
	}
	if s.check != "" {
		execOrFatal(t, env, `INSERT INTO workflow_check_runs
			(id, trigger_event_id, name, user_id, owner, repo, head_sha, timeout_seconds, next_sync_at, ended_status, output, output_error, last_error, finished_at)
			VALUES ($1 || '-check', $1, 'ci', 'owner', 'o', 'r', 'sha', 60, $2, 'failed',
				jsonb_build_object('title', $3::text), $3, $3, CASE WHEN $4 = 'finished' THEN $2::timestamptz END)`,
			s.id, projectDeleteWriterNow, launchEventMarker, s.check)
	}
}

// rowText is a row as text, "" when there is none.
func rowText(t *testing.T, env *storetest.Env, table, id string) string {
	t.Helper()
	var text string
	if err := env.SQL.QueryRowContext(context.Background(),
		`SELECT COALESCE((SELECT x::text FROM `+table+` x WHERE id = $1), '')`, id).Scan(&text); err != nil {
		t.Fatal(err)
	}
	return text
}

func removeChat(t *testing.T, env *storetest.Env, chat string) {
	t.Helper()
	if err := store.RemoveChat(context.Background(), env.ORM, chat); err != nil {
		t.Fatalf("RemoveChat(%s): %v", chat, err)
	}
}

func seedStoreTrigger(t *testing.T, env *storetest.Env, id, project string) {
	t.Helper()
	execOrFatal(t, env, `INSERT INTO triggers (id, user_id, project_id, name, kind, workflow) VALUES ($1, 'owner', $2, $1, 'webhook', 'agent')`, id, project)
}

// launchEventColumns is the type of every column of trigger_events and of the
// tables that hang on it by foreign keys, by "table.column", as the schema has
// it.
func launchEventColumns(t *testing.T, env *storetest.Env) map[string]string {
	t.Helper()
	rows, err := env.SQL.QueryContext(context.Background(), `
		WITH RECURSIVE hanging(oid) AS (
			SELECT 'trigger_events'::regclass::oid
			UNION SELECT con.conrelid FROM pg_constraint con JOIN hanging h ON con.confrelid = h.oid WHERE con.contype = 'f')
		SELECT c.relname || '.' || a.attname, format_type(a.atttypid, NULL) FROM hanging h
		JOIN pg_class c ON c.oid = h.oid
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns := map[string]string{}
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			t.Fatal(err)
		}
		columns[name] = typ
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return columns
}

// Every column of a launch event, and of what hangs on it, is either taken
// with its chat or named here with why it holds no text of it. A new column,
// or a new table with a foreign key to one of these, is named here first.
func TestEveryColumnOfALaunchEventIsTakenOrHoldsNoText(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seen := launchEventColumns(t, env)
	for name := range seen {
		table, column, _ := strings.Cut(name, ".")
		if deletedChatEventColumns[table][column].why == "" {
			t.Errorf("%s is in no entry of deletedChatEventColumns: empty it in singleChatPurgeSteps, or say why it holds no text of the chat", name)
		}
	}
	for table, columns := range deletedChatEventColumns {
		for column := range columns {
			if seen[table+"."+column] == "" {
				t.Errorf("deletedChatEventColumns names %s.%s, which the schema does not have", table, column)
			}
		}
	}

	// Each column said to be taken held the marker, and no longer does.
	seedProjectWithChat(t, env, "proj", "chat")
	seedStoreTrigger(t, env, "trg", "proj")
	seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: core.TriggerEventKindWebhook, trigger: "trg", check: "finished"})
	holds := func(table, column, id string) bool {
		t.Helper()
		var has bool
		if err := env.SQL.QueryRowContext(ctx, `SELECT COALESCE(position($2 in `+column+`::text) > 0, false) FROM `+table+` WHERE id = $1`, id, launchEventMarker).Scan(&has); err != nil {
			t.Fatal(err)
		}
		return has
	}
	ids := map[string]string{"trigger_events": "ev", "workflow_check_runs": "ev-check"}
	check := func(want bool) {
		t.Helper()
		for table, id := range ids {
			for column, c := range deletedChatEventColumns[table] {
				if c.taken && holds(table, column, id) != want {
					t.Errorf("%s.%s holds the marker: %v, want %v", table, column, !want, want)
				}
			}
		}
	}
	check(true)
	removeChat(t, env, "chat")
	check(false)
}

// fillWithMarker sets every field of v, at every depth, to a value that is not
// its zero: strings to the marker.
func fillWithMarker(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString(launchEventMarker)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int:
		v.SetInt(1)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillWithMarker(t, v.Index(0))
	case reflect.Struct:
		for i := range v.NumField() {
			fillWithMarker(t, v.Field(i))
		}
	default:
		t.Fatalf("fillWithMarker has no case for %s", v.Type())
	}
}

// Every JSON column is emptied whole, never key by key: a key added to one
// later goes with the rest. A new JSON column is named here with what it holds
// and what is left.
func TestEveryJSONColumnOfALaunchEventIsEmptied(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	var (
		sender     core.TriggerSender
		origin     core.TriggerOrigin
		definition core.TriggerEventDefinition
	)
	for _, v := range []any{&sender, &origin, &definition} {
		fillWithMarker(t, reflect.ValueOf(v).Elem())
	}
	text := launchEventMarker
	columns := map[string]struct {
		holds any
		left  string // "" for NULL
	}{
		"trigger_events.payload": {left: "{}", holds: map[string]any{
			"parent_chat_id": text, "workflow_id": text, "seed_fingerprint": text, "client_message_id": text, "delivery_id": text, "event": text,
			"data":  map[string]any{"pull_request": map[string]any{"head": map[string]any{"sha": text}}},
			"start": map[string]any{"workflow": text, "presets": map[string]any{text: text}, "params": map[string]any{text: text}, "prompt": text},
		}},
		"trigger_events.sender":     {holds: sender},
		"trigger_events.origin":     {holds: origin},
		"trigger_events.definition": {holds: definition},
		"workflow_check_runs.output": {holds: map[string]any{"title": text, "summary": text, "text": text,
			"annotations": []any{map[string]any{"path": text, "message": text, "title": text, "raw_details": text}}}},
	}
	for name, typ := range launchEventColumns(t, env) {
		if _, named := columns[name]; !named && (strings.HasPrefix(typ, "json") || strings.HasSuffix(typ, "[]")) {
			t.Errorf("%s is %s and not named in this test", name, typ)
		}
	}

	seedProjectWithChat(t, env, "proj", "chat")
	seedStoreTrigger(t, env, "trg", "proj")
	seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: core.TriggerEventKindIntegration, trigger: "trg", check: "finished"})
	ids := map[string]string{"trigger_events": "ev", "workflow_check_runs": "ev-check"}
	for name, c := range columns {
		table, column, _ := strings.Cut(name, ".")
		value, err := json.Marshal(c.holds)
		if err != nil {
			t.Fatal(err)
		}
		execOrFatal(t, env, `UPDATE `+table+` SET `+column+` = $2::jsonb WHERE id = $1`, ids[table], string(value))
	}
	removeChat(t, env, "chat")
	for name, c := range columns {
		table, column, _ := strings.Cut(name, ".")
		var left sql.NullString
		if err := env.SQL.QueryRowContext(ctx, `SELECT `+column+`::text FROM `+table+` WHERE id = $1`, ids[table]).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left.String != c.left || left.Valid != (c.left != "") {
			t.Errorf("%s = %+v after the deletion, want %q", name, left, c.left)
		}
	}
}

// A run whose chat is deleted holds its slot exactly as before, until the run
// ends: the same rows count against the workflow's cap and its key's.
func TestAHeldSlotCountsTheSameAfterItsChatIsDeleted(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	scope := capacityScope()
	execOrFatal(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active) VALUES ('chat', 'chat', $1, $2, $3, $3, $3)`,
		scope.ProjectID, scope.UserID, projectDeleteWriterNow)
	const key = "pull-request-1"
	for _, id := range []string{"held", "next"} {
		if err := store.EnqueueTriggerCapacity(ctx, env.ORM, capacityEvent(id), scope); err != nil {
			t.Fatal(err)
		}
		execOrFatal(t, env, `UPDATE trigger_events SET capacity_running_key = $2 WHERE id = $1`, id, key)
	}
	if claimed, err := claimCapacity(ctx, env, "held", scope, 1); err != nil || !claimed {
		t.Fatalf("claim: %v, %v", claimed, err)
	}
	if err := store.BindTriggerCapacityExecution(ctx, env.ORM, "held", "chat", "run"); err != nil {
		t.Fatal(err)
	}
	execOrFatal(t, env, `UPDATE trigger_events SET chat_id = 'chat', payload = '{"data":{"pull_request":{"head":{"sha":"abc"}}}}' WHERE id = 'held'`)

	type held struct {
		executions []store.TriggerCapacityExecution
		ofKey      []string
		admitted   map[string]bool
	}
	read := func() held {
		t.Helper()
		out := held{admitted: map[string]bool{}}
		var err error
		if out.executions, err = store.ListTriggerCapacityExecutions(ctx, env.ORM, scope); err != nil {
			t.Fatal(err)
		}
		runs, err := store.ListTriggerCapacityKeyRuns(ctx, env.ORM, scope, key, math.MaxInt64)
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range runs {
			out.ofKey = append(out.ofKey, run.EventID)
		}
		for name, limits := range map[string]store.TriggerCapacityLimits{
			"one run": {MaxRunning: 1}, "two runs": {MaxRunning: 2}, "two runs, one of the key": {MaxRunning: 2, MaxRunningPerKey: 1},
		} {
			next, err := store.NextAdmissibleTriggerCapacityEvent(ctx, env.ORM, scope, limits)
			if err != nil {
				t.Fatal(err)
			}
			out.admitted[name] = next != nil
		}
		return out
	}
	before := read()
	if len(before.executions) != 1 || len(before.ofKey) != 1 || !maps.Equal(before.admitted, map[string]bool{"one run": false, "two runs": true, "two runs, one of the key": false}) {
		t.Fatalf("before the deletion: %+v", before)
	}
	removeChat(t, env, "chat")
	if after := read(); !reflect.DeepEqual(after, before) {
		t.Errorf("after the deletion: %+v, want %+v", after, before)
	}

	// A repeat of the held firing finds it, and enrolls nothing.
	repeat := capacityEvent("held")
	repeat.ID = "held-again"
	if err := store.EnqueueTriggerCapacity(ctx, env.ORM, repeat, scope); err != nil {
		t.Fatalf("enroll the repeat: %v", err)
	}
	if after := read(); !reflect.DeepEqual(after, before) || rowText(t, env, "trigger_events", "held-again") != "" {
		t.Errorf("after the repeat: %+v, want %+v and no row of its own", after, before)
	}
}

// Deleting a chat for good takes the text its launch event holds and keeps the
// event, with the key a repeat is recognized by. The event of an automation
// that has been deleted goes, unless something still reads it.
func TestRemoveChatTakesWhatItsLaunchEventHolds(t *testing.T) {
	t.Parallel()
	const superseded = store.TriggerCapacitySupersededPrefix + "ev-newer"
	for _, tc := range []struct {
		name  string
		seed  launchEventSeed
		sql   string // run after the seed
		stays bool
		want  string // the detail of an event that stays
	}{
		{name: "of an activation", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, trigger: "trg"}, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "of an integration's activation", seed: launchEventSeed{kind: core.TriggerEventKindIntegration, trigger: "trg"}, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "of an activation, its run failed without a detail", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, trigger: "trg"},
			sql: `UPDATE trigger_events SET outcome_detail = '' WHERE id = 'ev'`, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "of an activation, its run succeeded", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, trigger: "trg"},
			sql: `UPDATE trigger_events SET outcome_detail = '', run_status = 'completed', run_outcome = 'succeeded' WHERE id = 'ev'`, stays: true},
		{name: "of an activation, superseded", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, trigger: "trg"},
			sql: `UPDATE trigger_events SET outcome_detail = '` + superseded + `' WHERE id = 'ev'`, stays: true, want: superseded},
		{name: "of a chat a person started", seed: launchEventSeed{kind: core.TriggerEventKindChatStart}, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "of a manual run", seed: launchEventSeed{kind: core.TriggerEventKindManualRun}, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "of an activation deleted since", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, trigger: "trg"}, sql: `DELETE FROM triggers WHERE id = 'trg'`},
		{name: "a schedule's, its activation deleted since", seed: launchEventSeed{kind: core.TriggerEventKindSchedule}},
		{name: "of a start_run call", seed: launchEventSeed{kind: core.TriggerEventKindAgentStartRun}, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "of a run started through the API", seed: launchEventSeed{kind: core.TriggerEventKindAgentStartRun},
			sql: `UPDATE trigger_events SET payload = payload - 'parent_chat_id' WHERE id = 'ev'`, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "holding a capacity slot", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, slot: true}, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "its slot released", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, slot: true},
			sql: `UPDATE trigger_events SET capacity_released = true WHERE id = 'ev'`},
		{name: "its check still open", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, check: "open"}, stays: true, want: store.TriggerEventDetailRemoved},
		{name: "its check finished", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, check: "finished"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			ctx := context.Background()
			seedProjectWithChat(t, env, "proj", "chat")
			seedProjectWithChat(t, env, "proj-kept", "chat-kept")
			seedStoreTrigger(t, env, "trg", "proj")
			tc.seed.id, tc.seed.chat = "ev", "chat"
			seedLaunchEvent(t, env, tc.seed)
			seedLaunchEvent(t, env, launchEventSeed{id: "ev-kept", chat: "chat-kept", kind: core.TriggerEventKindWebhook, check: "finished"})
			if tc.sql != "" {
				execOrFatal(t, env, tc.sql)
			}
			keptEvent, keptCheck := rowText(t, env, "trigger_events", "ev-kept"), rowText(t, env, "workflow_check_runs", "ev-kept-check")

			removeChat(t, env, "chat")

			if rowText(t, env, "trigger_events", "ev-kept") != keptEvent || rowText(t, env, "workflow_check_runs", "ev-kept-check") != keptCheck {
				t.Error("another chat's event or check changed")
			}
			ev, err := store.GetTriggerEventByDedupe(ctx, env.ORM, tc.seed.kind, "ev:"+launchEventMarker)
			withoutKeys := func() string {
				t.Helper()
				text := rowText(t, env, "trigger_events", "ev")
				text = strings.ReplaceAll(text, "ev:"+launchEventMarker+":delivery", "")
				return strings.ReplaceAll(text, "ev:"+launchEventMarker, "")
			}
			if !tc.stays {
				if !errors.Is(err, core.ErrTriggerEventNotFound) || rowText(t, env, "trigger_events", "ev") != "" {
					t.Fatalf("the event stayed: %+v, %v", ev, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("the event went: %v", err)
			}
			if text := withoutKeys(); strings.Contains(text, launchEventMarker) {
				t.Errorf("the event still holds text of the chat: %s", text)
			}
			if ev.DedupeKey != "ev:"+launchEventMarker {
				t.Errorf("the key changed to %q", ev.DedupeKey)
			}
			if parent, _ := ev.Payload["parent_chat_id"].(string); tc.seed.kind == core.TriggerEventKindAgentStartRun && tc.sql == "" && (parent != "caller" || len(ev.Payload) != 1) {
				t.Errorf("payload = %v, want the calling chat's id alone", ev.Payload)
			}
			if ev.OutcomeDetail != tc.want || ev.ChatID != nil {
				t.Errorf("detail %q, chat %v; want detail %q and no chat", ev.OutcomeDetail, ev.ChatID, tc.want)
			}
			if ev.Outcome != core.TriggerEventLaunched || !ev.OccurredAt.Equal(projectDeleteWriterNow) {
				t.Errorf("the event lost its place in the history: %+v", ev)
			}
		})
	}
}

// An event that outlives its chat with no activation outlives the project too,
// and holds no text all along.
func TestALaunchEventThatOutlivesItsChatHoldsNoText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		seed  launchEventSeed
		stays bool
	}{
		{name: "ordinary chat", seed: launchEventSeed{kind: core.TriggerEventKindChatStart}, stays: true},
		{name: "schedule of a deleted automation", seed: launchEventSeed{kind: core.TriggerEventKindSchedule}},
		{name: "start_run", seed: launchEventSeed{kind: core.TriggerEventKindAgentStartRun}, stays: true},
		{name: "held slot", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, slot: true}, stays: true},
		{name: "open check", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, check: "open"}, stays: true},
		{name: "activation deleted after the chat", seed: launchEventSeed{kind: core.TriggerEventKindWebhook, trigger: "trg", check: "open"}, stays: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			ctx := context.Background()
			seedProjectWithChat(t, env, "proj", "chat")
			seedStoreTrigger(t, env, "trg", "proj")
			tc.seed.id, tc.seed.chat = "ev", "chat"
			seedLaunchEvent(t, env, tc.seed)

			removeChat(t, env, "chat")
			if err := store.RemoveTrigger(ctx, env.ORM, "trg"); err != nil {
				t.Fatalf("RemoveTrigger: %v", err)
			}
			if err := store.DeleteUserProject(ctx, env.ORM, "proj", "owner"); err != nil {
				t.Fatalf("DeleteUserProject: %v", err)
			}
			text := rowText(t, env, "trigger_events", "ev")
			if (text != "") != tc.stays {
				t.Fatalf("the event is there: %v, want %v", text != "", tc.stays)
			}
			kept := strings.ReplaceAll(strings.ReplaceAll(text, "ev:"+launchEventMarker+":delivery", ""), "ev:"+launchEventMarker, "")
			if strings.Contains(kept, launchEventMarker) {
				t.Errorf("the event holds text of the chat: %s", text)
			}
			if tc.seed.check == "" {
				return
			}
			// The check still has what GitHub is to be told, and nothing of
			// it once it is finished.
			now := projectDeleteWriterNow.Add(time.Minute)
			claimed, err := store.ClaimWorkflowCheckRuns(ctx, env.ORM, "syncer", now, now.Add(time.Minute), 1)
			if err != nil || len(claimed) != 1 {
				t.Fatalf("claim the check: %d, %v", len(claimed), err)
			}
			if claimed[0].Output["title"] != launchEventMarker {
				t.Errorf("the open check lost its output: %v", claimed[0].Output)
			}
			claimed[0].FinishedAt, claimed[0].UpdatedAt = &now, now
			if err := store.SaveWorkflowCheckRunSync(ctx, env.ORM, claimed[0]); err != nil {
				t.Fatalf("finish the check: %v", err)
			}
			if text := rowText(t, env, "workflow_check_runs", "ev-check"); text == "" || strings.Contains(text, launchEventMarker) {
				t.Errorf("the finished check = %q, want it there without text of the chat", text)
			}
		})
	}
}

// A check that finishes while its run's chat is there keeps its output.
func TestAFinishedCheckOfAChatKeepsItsOutput(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat")
	seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: core.TriggerEventKindWebhook, check: "open"})
	now := projectDeleteWriterNow.Add(time.Minute)
	claimed, err := store.ClaimWorkflowCheckRuns(ctx, env.ORM, "syncer", now, now.Add(time.Minute), 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim the check: %d, %v", len(claimed), err)
	}
	claimed[0].FinishedAt, claimed[0].UpdatedAt = &now, now
	if err := store.SaveWorkflowCheckRunSync(ctx, env.ORM, claimed[0]); err != nil {
		t.Fatal(err)
	}
	if text := rowText(t, env, "workflow_check_runs", "ev-check"); !strings.Contains(text, launchEventMarker) {
		t.Errorf("the check lost its output: %s", text)
	}
}

// lockWaiters counts the sessions of env's database that wait for a lock.
func lockWaiters(t *testing.T, env *storetest.Env) int {
	t.Helper()
	var waiting int
	if err := env.SQL.QueryRowContext(context.Background(),
		`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	return waiting
}

// A check whose finish is not committed yet when its chat's deletion starts is
// waited for, and then keeps nothing of the run either.
func TestACheckFinishingDuringTheChatsDeletionKeepsNoText(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat")
	seedStoreTrigger(t, env, "trg", "proj")
	seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: core.TriggerEventKindWebhook, trigger: "trg", check: "open"})
	now := projectDeleteWriterNow.Add(time.Minute)
	claimed, err := store.ClaimWorkflowCheckRuns(ctx, env.ORM, "syncer", now, now.Add(time.Minute), 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim the check: %d, %v", len(claimed), err)
	}
	claimed[0].FinishedAt, claimed[0].UpdatedAt = &now, now

	deleted := make(chan error, 1)
	if err := env.ORM.RunTx(ctx, orm.ReadCommitted, func(tx context.Context) error {
		if err := store.SaveWorkflowCheckRunSync(tx, env.ORM, claimed[0]); err != nil {
			return err
		}
		// On its own connection, while the finish above is not committed.
		go func() { deleted <- store.RemoveChat(ctx, env.ORM, "chat") }()
		testkit.Eventually(t, "the deletion waits for the check, or ends", func() bool {
			return len(deleted) == 1 || lockWaiters(t, env) == 1
		})
		return nil
	}); err != nil {
		t.Fatalf("finish the check: %v", err)
	}
	if err := testkit.Receive(t, "the deletion", deleted); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	if text := rowText(t, env, "workflow_check_runs", "ev-check"); text == "" || strings.Contains(text, launchEventMarker) {
		t.Errorf("the finished check = %q, want it there without text of the chat", text)
	}
}

// A run's failure reported while its chat is being deleted is not written on
// the event the deletion empties.
func TestAFailureReportedDuringTheChatsDeletionIsNotKept(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat")
	seedStoreTrigger(t, env, "trg", "proj")
	seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: core.TriggerEventKindWebhook, trigger: "trg"})
	// The chat's delete cascades to this row last: held, it stops the deletion
	// with the event already emptied.
	execOrFatal(t, env, `INSERT INTO user_updates (id, user_id, sequence_number, chat_id, update_type, entity_type, entity_id, data)
		VALUES ('upd', 'owner', 1, 'chat', 1, 1, 'chat', '{}')`)
	holder := env.HoldLocks(t, `SELECT id FROM user_updates WHERE id = 'upd' FOR UPDATE`)

	deleted := make(chan error, 1)
	go func() { deleted <- store.RemoveChat(ctx, env.ORM, "chat") }()
	holder.WaitForWaiter()
	reported := make(chan error, 1)
	go func() {
		reported <- store.SetLaunchEventRunFailureDetail(ctx, env.ORM, "chat", "Node b failed: "+launchEventMarker)
	}()
	testkit.Eventually(t, "the deletion and the report wait", func() bool { return lockWaiters(t, env) == 2 })
	holder.Commit()

	if err := testkit.Receive(t, "the deletion", deleted); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	if err := testkit.Receive(t, "the report", reported); err != nil {
		t.Fatalf("SetLaunchEventRunFailureDetail: %v", err)
	}
	ev, err := store.GetTriggerEventByDedupe(ctx, env.ORM, core.TriggerEventKindWebhook, "ev:"+launchEventMarker)
	if err != nil || ev.OutcomeDetail != store.TriggerEventDetailRemoved {
		t.Errorf("the event = %+v, %v; want the detail %q", ev, err, store.TriggerEventDetailRemoved)
	}
}

// Previous-release inserts and delivery lookups must still recognize a retry
// after this release deletes its chat, including after a rollback.
func TestDeletedChatRetainsPreviousReleaseDedupeProtection(t *testing.T) {
	t.Parallel()
	for _, kind := range []core.TriggerEventKind{core.TriggerEventKindAgentStartRun, core.TriggerEventKindWebhook, core.TriggerEventKindIntegration} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			ctx := context.Background()
			seedProjectWithChat(t, env, "proj", "chat")
			seedStoreTrigger(t, env, "trg", "proj")
			const key = "key:caller:retry text"
			seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: kind, trigger: "trg", dedupe: key})
			removeChat(t, env, "chat")
			// Exactly the old insert's conflict target: no digest-aware check.
			res, err := env.SQL.ExecContext(ctx, `INSERT INTO trigger_events
				(id, user_id, kind, dedupe_key, occurred_at, payload, outcome)
				VALUES ('old-retry', 'owner', $1, $2, $3, '{}', 'pending')
				ON CONFLICT (kind, dedupe_key) DO NOTHING`, string(kind), key, projectDeleteWriterNow)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := res.RowsAffected(); err != nil || n != 0 {
				t.Fatalf("old insert created %d rows, %v; must not launch again", n, err)
			}
			var id string
			if err := env.SQL.QueryRowContext(ctx, `SELECT id FROM trigger_events WHERE kind = $1 AND (delivery_key = $2 OR dedupe_key = $2)`, string(kind), key+":delivery").Scan(&id); err != nil || id != "ev" {
				t.Fatalf("old delivery lookup = %q, %v; want ev", id, err)
			}
		})
	}
}

// A repeated delivery is the event already recorded, by either key, after its
// chat is deleted too: the keys are kept as they were recorded.
func TestARepeatedDeliveryAfterItsChatIsDeletedIsTheRecordedEvent(t *testing.T) {
	t.Parallel()
	for _, tc := range repeatedDeliveries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			seedProjectWithChat(t, env, "proj", "chat")
			seedStoreTrigger(t, env, "trg", "proj")
			seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: tc.kind, trigger: "trg", dedupe: tc.key})
			removeChat(t, env, "chat")
			assertRepeatedDeliveryIsRecorded(t, env, tc.kind, tc.key)
			var dedupe, delivery string
			if err := env.SQL.QueryRowContext(context.Background(), `SELECT dedupe_key, delivery_key FROM trigger_events WHERE id = 'ev'`).Scan(&dedupe, &delivery); err != nil {
				t.Fatal(err)
			}
			if dedupe != tc.key || delivery != tc.key+":delivery" {
				t.Errorf("keys %q and %q changed", dedupe, delivery)
			}
		})
	}
}

// An event that holds its keys as digests is found by the keys themselves, by
// every lookup and insert. Nothing writes digests yet: a release that does
// needs every server that is running, or rolled back to, to read them.
func TestAnEventThatHoldsItsKeysAsDigestsIsFoundByThem(t *testing.T) {
	t.Parallel()
	for _, tc := range repeatedDeliveries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			ctx := context.Background()
			seedProjectWithChat(t, env, "proj", "chat")
			seedStoreTrigger(t, env, "trg", "proj")
			seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: tc.kind, trigger: "trg", dedupe: tc.key})
			digest, deliveryDigest := store.DigestEventKey(tc.key), store.DigestEventKey(tc.key+":delivery")
			execOrFatal(t, env, `UPDATE trigger_events SET dedupe_key = $1, delivery_key = $2 WHERE id = 'ev'`, digest, deliveryDigest)

			assertRepeatedDeliveryIsRecorded(t, env, tc.kind, tc.key)

			if ev, err := store.GetTriggerEventByDedupe(ctx, env.ORM, tc.kind, tc.key); err != nil || ev.ID != "ev" {
				t.Errorf("GetTriggerEventByDedupe = %+v, %v; want the recorded event", ev, err)
			}
			created, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, &core.TriggerEvent{ID: "insert", UserID: "owner", Kind: tc.kind, DedupeKey: tc.key,
				OccurredAt: projectDeleteWriterNow, CreatedAt: projectDeleteWriterNow, Outcome: core.TriggerEventPending, Payload: map[string]any{}})
			if err != nil || created || rowText(t, env, "trigger_events", "insert") != "" {
				t.Errorf("a repeated insert: created=%v, %v; want nothing recorded", created, err)
			}
			// A digest is not itself a key a caller can give.
			for _, key := range []string{"trg:" + digest, "key:caller:" + digest} {
				if ev, err := store.GetTriggerEventByDedupe(ctx, env.ORM, tc.kind, key); !errors.Is(err, core.ErrTriggerEventNotFound) {
					t.Errorf("the key %q found %+v, %v", key, ev, err)
				}
			}
		})
	}
}

// Inserts that wait for a rewrite of the key to its digest succeed against the
// constraint once it commits, and are taken back: the check after the insert
// is its own statement, which sees the digest.
func TestRepeatsDuringARewriteOfTheKeyRecordNothing(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const key = "key:caller:nightly"
	seedProjectWithChat(t, env, "proj", "chat")
	seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: core.TriggerEventKindAgentStartRun, dedupe: key})
	holder := env.HoldLocks(t, `UPDATE trigger_events SET dedupe_key = '`+store.DigestEventKey(key)+`' WHERE id = 'ev'`)

	type result struct {
		created bool
		err     error
	}
	results := make(chan result, 2)
	for _, id := range []string{"again-1", "again-2"} {
		go func() {
			created, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, &core.TriggerEvent{ID: id, UserID: "owner", Kind: core.TriggerEventKindAgentStartRun, DedupeKey: key,
				OccurredAt: projectDeleteWriterNow, CreatedAt: projectDeleteWriterNow, Outcome: core.TriggerEventLaunched, Payload: map[string]any{"parent_chat_id": "caller"}})
			results <- result{created, err}
		}()
	}
	testkit.Eventually(t, "both repeats wait", func() bool { return lockWaiters(t, env) == 2 })
	holder.Commit()

	for range 2 {
		if r := testkit.Receive(t, "a repeat", results); r.err != nil || r.created {
			t.Errorf("a repeat: created=%v, %v; want nothing recorded", r.created, r.err)
		}
	}
	var events int
	if err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM trigger_events`).Scan(&events); err != nil || events != 1 {
		t.Errorf("%d events, %v; want the one recorded", events, err)
	}
}

var repeatedDeliveries = []struct {
	name, key string
	kind      core.TriggerEventKind
}{
	{"webhook", "trg:key:call Ada back", core.TriggerEventKindWebhook},
	{"alert", "trg:alert.firing:alert/prod/Ada's checkout is slow/f00d/firing/1700000000", core.TriggerEventKindIntegration},
}

// assertRepeatedDeliveryIsRecorded admits the delivery of event "ev" again, by
// each of its keys, and expects nothing to run.
func assertRepeatedDeliveryIsRecorded(t *testing.T, env *storetest.Env, kind core.TriggerEventKind, key string) {
	t.Helper()
	ctx := context.Background()
	trg := "trg"
	for _, tc := range []struct {
		name, dedupe string
		adm          core.TriggerEventAdmission
	}{
		{"with no admission rules", key, core.TriggerEventAdmission{}},
		{"by its dedupe key", key, core.TriggerEventAdmission{DeliveryKey: "trg:key:other"}},
		{"by its delivery key", "trg:declared", core.TriggerEventAdmission{DeliveryKey: key + ":delivery"}},
	} {
		again := &core.TriggerEvent{ID: "again-" + tc.name, UserID: "owner", TriggerID: &trg, Kind: kind, DedupeKey: tc.dedupe,
			OccurredAt: projectDeleteWriterNow, CreatedAt: projectDeleteWriterNow.Add(time.Minute), Outcome: core.TriggerEventPending, Payload: map[string]any{}}
		stored, created, err := store.AdmitTriggerEvent(ctx, env.ORM, again, tc.adm)
		if err != nil {
			t.Fatalf("%s: AdmitTriggerEvent: %v", tc.name, err)
		}
		// Under a declared key a repeat is recorded as skipped; nothing runs.
		if stored.ID != "ev" && (!created || stored.Outcome != core.TriggerEventSkipped) {
			t.Errorf("%s: created=%v, event %s (%s); want the recorded event, or a skipped one", tc.name, created, stored.ID, stored.Outcome)
		}
	}
}

// Two repeats that reach the insert while the chat is being deleted, having
// found no event before, record nothing: each waits for the deletion and then
// finds the event it left.
func TestRepeatsDuringTheChatsDeletionRecordNothing(t *testing.T) {
	t.Parallel()
	for _, seed := range []launchEventSeed{
		{kind: core.TriggerEventKindAgentStartRun, dedupe: "key:caller:nightly"},
		{kind: core.TriggerEventKindIntegration, trigger: "trg", dedupe: "trg:alert.firing:alert/prod/Ada's checkout is slow/f00d/firing/1700000000"},
	} {
		t.Run(string(seed.kind), func(t *testing.T) {
			t.Parallel()
			assertRepeatsDuringDeletionRecordNothing(t, seed)
		})
	}
}

func assertRepeatsDuringDeletionRecordNothing(t *testing.T, seed launchEventSeed) {
	t.Helper()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat")
	seedStoreTrigger(t, env, "trg", "proj")
	seed.id, seed.chat = "ev", "chat"
	seedLaunchEvent(t, env, seed)
	var trigger *string
	if seed.trigger != "" {
		trigger = &seed.trigger
	}
	// The chat's delete cascades to this row last: held, it stops the deletion
	// with the event already emptied.
	execOrFatal(t, env, `INSERT INTO user_updates (id, user_id, sequence_number, chat_id, update_type, entity_type, entity_id, data)
		VALUES ('upd', 'owner', 1, 'chat', 1, 1, 'chat', '{}')`)
	holder := env.HoldLocks(t, `SELECT id FROM user_updates WHERE id = 'upd' FOR UPDATE`)

	deleted := make(chan error, 1)
	go func() { deleted <- store.RemoveChat(ctx, env.ORM, "chat") }()
	holder.WaitForWaiter()

	type result struct {
		created bool
		err     error
	}
	results := make(chan result, 2)
	for _, id := range []string{"again-1", "again-2"} {
		go func() {
			created, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, &core.TriggerEvent{ID: id, UserID: "owner", TriggerID: trigger, Kind: seed.kind, DedupeKey: seed.dedupe,
				OccurredAt: projectDeleteWriterNow, CreatedAt: projectDeleteWriterNow, Outcome: core.TriggerEventLaunched, Payload: map[string]any{"parent_chat_id": "caller"}})
			results <- result{created, err}
		}()
	}
	testkit.Eventually(t, "the deletion and both repeats wait", func() bool { return lockWaiters(t, env) == 3 })
	holder.Commit()

	if err := testkit.Receive(t, "the deletion", deleted); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	for range 2 {
		if r := testkit.Receive(t, "a repeat", results); r.err != nil || r.created {
			t.Errorf("a repeat: created=%v, %v; want nothing recorded", r.created, r.err)
		}
	}
	var events int
	if err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM trigger_events`).Scan(&events); err != nil || events != 1 {
		t.Errorf("%d events, %v; want the one recorded", events, err)
	}
	ev, err := store.GetTriggerEventByDedupe(ctx, env.ORM, seed.kind, seed.dedupe)
	if err != nil || ev.ID != "ev" || ev.ChatID != nil {
		t.Errorf("the key finds %+v, %v; want the emptied event", ev, err)
	}
}

// A repeat in a SERIALIZABLE transaction whose snapshot is older than a
// deletion of the event's chat, or than a rewrite of its key to the digest,
// does not see what that left: it fails with a serialization error, runs again
// and records nothing.
func TestARepeatWithASnapshotFromBeforeTheChangeRecordsNothing(t *testing.T) {
	t.Parallel()
	const key = "key:caller:nightly"
	for name, change := range map[string]func(ctx context.Context, env *storetest.Env) error{
		"the chat's deletion": func(ctx context.Context, env *storetest.Env) error {
			return store.RemoveChat(ctx, env.ORM, "chat")
		},
		"a rewrite of the key": func(ctx context.Context, env *storetest.Env) error {
			_, err := env.SQL.ExecContext(ctx, `UPDATE trigger_events SET dedupe_key = $1 WHERE id = 'ev'`, store.DigestEventKey(key))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertRepeatWithAnOlderSnapshotRecordsNothing(t, key, change)
		})
	}
}

func assertRepeatWithAnOlderSnapshotRecordsNothing(t *testing.T, key string, change func(ctx context.Context, env *storetest.Env) error) {
	t.Helper()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat")
	seedLaunchEvent(t, env, launchEventSeed{id: "ev", chat: "chat", kind: core.TriggerEventKindAgentStartRun, dedupe: key})

	attempts, created := 0, true
	var firstErr error
	err := env.ORM.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(tx context.Context) error {
		attempts++
		var n int
		if err := env.ORM.Bun().NewRaw(`SELECT count(*) FROM trigger_events`).Scan(tx, &n); err != nil {
			return err
		}
		if attempts == 1 {
			// On its own connection, after the snapshot above.
			if err := change(ctx, env); err != nil {
				return err
			}
		}
		var err error
		created, err = store.InsertTriggerEventIfAbsent(tx, env.ORM, &core.TriggerEvent{ID: "again", UserID: "owner", Kind: core.TriggerEventKindAgentStartRun, DedupeKey: key,
			OccurredAt: projectDeleteWriterNow, CreatedAt: projectDeleteWriterNow, Outcome: core.TriggerEventLaunched, Payload: map[string]any{"parent_chat_id": "caller"}})
		if attempts == 1 {
			firstErr = err
		}
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(firstErr, &pgErr) || pgErr.Code != "40001" {
		t.Errorf("the first attempt's insert: %v, want SQLSTATE 40001", firstErr)
	}
	if err != nil || created || attempts != 2 {
		t.Errorf("created=%v after %d attempts, %v; want nothing recorded, on the second", created, attempts, err)
	}
	if text := rowText(t, env, "trigger_events", "again"); text != "" {
		t.Errorf("the repeat left its row: %s", text)
	}
}

// Each step finds the chat's events, and their checks, by index, also when the
// planner's statistics expect no event without an activation.
func TestRemoveChatFindsItsLaunchEventsByIndex(t *testing.T) {
	t.Parallel()
	for name, trigger := range map[string]string{"events of no activation": "", "every event of an activation": "trg"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertChatPurgeUsesTheChatIndex(t, trigger)
		})
	}
}

// assertChatPurgeUsesTheChatIndex explains each step over 2,000 events of
// trigger ("" for none).
func assertChatPurgeUsesTheChatIndex(t *testing.T, trigger string) {
	t.Helper()
	env := storetest.New(t)
	ctx := context.Background()
	if trigger != "" {
		seedProjectWithChat(t, env, "proj", "chat")
		seedStoreTrigger(t, env, trigger, "proj")
	}
	execOrFatal(t, env, `INSERT INTO trigger_events (id, user_id, trigger_id, kind, dedupe_key, occurred_at, outcome)
		SELECT 'plan-' || n, 'owner', NULLIF($1::text, ''), 'webhook', 'plan-' || n, now(), 'launched' FROM generate_series(1, 2000) n`, trigger)
	execOrFatal(t, env, `ANALYZE trigger_events`)
	for name, step := range store.SingleChatPurgeSQL() {
		var plan []string
		if err := store.ChatIndexTx(ctx, env.ORM, func(ctx context.Context) error {
			return env.ORM.Bun().NewRaw(`EXPLAIN (COSTS OFF) `+step, pgdialect.Array([]string{"chat"})).Scan(ctx, &plan)
		}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text := strings.Join(plan, "\n")
		if !strings.Contains(text, "idx_trigger_events_chat") || strings.Contains(text, "Seq Scan") {
			t.Errorf("%s: want a lookup by idx_trigger_events_chat. Plan:\n%s", name, text)
		}
	}
}
