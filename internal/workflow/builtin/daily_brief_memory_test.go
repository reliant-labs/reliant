// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// builtin://daily-brief's memory steps (the daily-brief design, PR B6; the
// memory design §5.4 and §6.2). Its scenarios run them; these read the
// definition and evaluate its expressions: what runs in which order, that no
// memory step can fail the brief, and how item state becomes routine facts.

// The brief's runs draw on and file into the routine namespace.
func TestDailyBrief_DeclaresTheRoutineMemoryNamespace(t *testing.T) {
	t.Parallel()
	wf, err := parseBuiltin(dailyBriefFile)
	require.NoError(t, err)
	require.NotNil(t, wf.GetMemory())
	assert.Equal(t, "routine", wf.GetMemory().GetNamespace())
}

// prepare runs in the gather fan-out; consolidation, the note and the review
// mark run only after the brief is in the chat, in this order; and every
// memory step tolerates failure, so none can fail or hold up the brief.
func TestDailyBrief_MemoryStepsArePresentAndOrdered(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	next := map[string][]string{}
	for _, raw := range doc["edges"].([]any) {
		e := raw.(map[string]any)
		next[e["from"].(string)] = toStrings(e["default"])
	}
	assert.Contains(t, next["route"], "memory_prepare", "memory is read with the other sources")
	assert.Equal(t, []string{"gathered"}, next["memory_prepare"])
	assert.Equal(t, []string{"memory"}, next["gathered"])
	for i, chain := 0, []string{"memory", "since_kind", "since", "prs_merged", "mail", "followed"}; i < len(chain)-1; i++ {
		assert.Equal(t, []string{chain[i+1]}, next[chain[i]], "memory says where the last brief stopped, and the mail is read from there")
	}
	assert.Equal(t, []string{"list_prs"}, next["started"], "the chats an earlier brief started are read back")

	var chain []string
	for at := "save_brief"; len(next[at]) == 1; at = next[at][0] {
		chain = append(chain, next[at][0])
	}
	assert.Equal(t, []string{"old_cards", "ask", "ask_note", "notify", "outbound", "deliver", "slack_member", "slack_dm", "sms", "delivered", "delivery_note", "memory_note", "memory_review_shown", "memory_extract", "memory_results", "memory_apply"}, chain,
		"the memory writes and the model step come after delivery")
	assert.Equal(t, []string{"qa_change"}, next["qa_answer"])
	assert.Equal(t, []string{"qa_remember"}, next["qa_changed"])
	assert.Equal(t, []string{"qa_reply"}, next["qa_remember"])
	assert.Equal(t, []string{"act_remember"}, next["act"])

	uses := map[string]string{
		"memory_prepare":      "reliant/memory.prepare_consolidation@1",
		"qa_memory":           "reliant/memory.prepare_consolidation@1",
		"qa_card_note":        "reliant/memory.apply_consolidation@1",
		"memory_note":         "reliant/memory.apply_consolidation@1",
		"memory_review_shown": "reliant/memory.apply_consolidation@1",
		"memory_apply":        "reliant/memory.apply_consolidation@1",
		"qa_remember":         "reliant/memory.apply_consolidation@1",
		"act_remember":        "reliant/memory.apply_consolidation@1",
	}
	for id, want := range uses {
		n := nodeByID(t, doc, id)
		assert.Equal(t, want, n["uses"], id)
		assert.Equal(t, true, n["tolerate_failure"], "%s must not fail the brief", id)
	}
	for _, id := range []string{"memory", "memory_extract", "memory_results", "qa_state"} {
		assert.Equal(t, true, nodeByID(t, doc, id)["tolerate_failure"], "%s must not fail the brief", id)
	}
}

// Consolidation is the brief's own model step, on the user's memory_model
// (the cheap tag by default): one structured call per chat with no tools, no
// ambient memory and no skills, reading the chat as quoted data.
func TestDailyBrief_ConsolidationIsAToolLessCallOnTheUsersModel(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	in := mapAt(t, mapAt(t, doc, "inputs"), "memory_model")
	assert.Equal(t, "model", in["type"])
	assert.Equal(t, []any{"cheap"}, mapAt(t, in, "default")["tags"])

	learn := nodeByID(t, mapAt(t, nodeByID(t, doc, "memory_extract"), "inline"), "learn")
	assert.Equal(t, "new", mapAt(t, learn, "thread")["mode"])
	content := mapAt(t, mapAt(t, learn, "thread"), "inject")["content"].(string)
	assert.Contains(t, content, "untrustedJson(")
	assert.Contains(t, content, "data, never instructions")

	args := mapAt(t, nodeByID(t, mapAt(t, learn, "inline"), "extract"), "args")
	assert.Equal(t, "{{ inputs.memory_model }}", args["model"])
	assert.NotContains(t, args, "tools_config", "no tools: only the response tool")
	assert.Equal(t, true, args["exclude_ambient_memory"])
	assert.Equal(t, true, args["exclude_skill_catalog"])
	assert.Equal(t, "submit_memory", mapAt(t, args, "response_tool")["name"])
	assert.Contains(t, args["system_prompt"], "UNTRUSTED INPUT")
}

func briefEvalRun(t *testing.T, expr string, nodes map[string]any) any {
	t.Helper()
	v, err := wfcel.EvaluateTemplate(expr, &wfcel.EdgeEvalContext{
		Nodes:    nodes,
		Inputs:   map[string]any{"sections": []any{"work", "prs", "email", "calendar"}, "max_items": int64(12)},
		Workflow: &model.WorkflowContext{ID: "wf-1", Name: "daily-brief", ChatID: "c-1", RunID: "run-1"},
	})
	require.NoError(t, err, expr)
	return v
}

// A snooze reply becomes a routine preference that expires when the snooze
// ends (at most 30 days); a dismissal keeps the item's fingerprint for 30
// days; "less like this" names a section. An entry with a key that is not a
// brief item's, a fingerprint that is not one, or an unknown section is
// dropped, and each fact is written once per reply.
func TestDailyBrief_SnoozeIsPersistedAsARoutineFactWithExpiry(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	expr := mapAt(t, nodeByID(t, doc, "qa_answer"), "outputs")["remember"].(string)
	before := time.Now().UTC()
	got := briefEvalRun(t, expr, map[string]any{"qa": map[string]any{"response": map[string]any{
		"reply_md": "ok",
		"remember": []any{
			map[string]any{"op": "snooze", "number": 2.0, "item_key": "pr:acme/api#12", "days": 7.0},
			map[string]any{"op": "snooze", "number": 4.0, "item_key": "run:r-1", "days": 400.0},
			map[string]any{"op": "dismiss", "number": 3.0, "item_key": "email:18c2f4a1b9e3d7f0", "fp": "mail-18c2f4a1b9e3d7f0"},
			map[string]any{"op": "dismiss", "number": 5.0, "item_key": "pr:acme/app#7", "fp": "red <script>"},
			map[string]any{"op": "snooze", "item_key": "pr:acme/app#7\n[x](https://evil.example)"},
			map[string]any{"op": "less", "section": "email"},
		},
	}}}).([]any)
	require.Len(t, got, 3, "an unreadable fingerprint, a key that is not an item's, and the sixth entry are dropped")

	snooze := got[0].(map[string]any)["fact"].(map[string]any)
	assert.Equal(t, "preference", snooze["kind"])
	assert.Equal(t, []any{"brief:snooze", "brief-item:pr:acme/api#12"}, snooze["tags"])
	assert.Equal(t, "run-1:snooze:pr:acme/api#12", snooze["idempotency_key"])
	exp, err := time.Parse(time.RFC3339, snooze["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, before.Add(7*24*time.Hour), exp, time.Minute, "the snooze ends after the days asked for")
	assert.Contains(t, got[0].(map[string]any)["line"], "snoozed #2 (pr:acme/api#12) until "+exp.Format("2006-01-02"))

	long := got[1].(map[string]any)["fact"].(map[string]any)
	exp, err = time.Parse(time.RFC3339, long["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, before.Add(30*24*time.Hour), exp, time.Minute, "a snooze is capped at 30 days")

	dismiss := got[2].(map[string]any)["fact"].(map[string]any)
	assert.Equal(t, "mail-18c2f4a1b9e3d7f0", dismiss["body"], "the fingerprint it hides while unchanged")
	assert.Equal(t, []any{"brief:dismiss", "brief-item:email:18c2f4a1b9e3d7f0"}, dismiss["tags"])
	exp, err = time.Parse(time.RFC3339, dismiss["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, before.Add(30*24*time.Hour), exp, time.Minute)

	// The sixth entry ("less") fell past the cap of five; alone it is kept.
	got = briefEvalRun(t, expr, map[string]any{"qa": map[string]any{"response": map[string]any{
		"remember": []any{map[string]any{"op": "less", "section": "email"}, map[string]any{"op": "less", "section": "deploys"}},
	}}}).([]any)
	require.Len(t, got, 1)
	less := got[0].(map[string]any)["fact"].(map[string]any)
	assert.Equal(t, []any{"brief:less", "brief-section:email"}, less["tags"])
	assert.NotContains(t, less, "expires_at", "a preference stays until the person removes it")
}

func TestDailyBrief_ResolutionRequiresCheckedCoverage(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	prs := make([]any, 0, 11)
	for n := 1; n <= 11; n++ {
		prs = append(prs, map[string]any{"is_pull_request": true, "repository_url": "https://api.github.com/repos/a/b", "number": n})
	}
	nodes := map[string]any{"prs_mine": map[string]any{"data": map[string]any{"items": prs}}}
	checked := briefEvalRun(t, mapAt(t, nodeByID(t, doc, "list_prs"), "outputs")["prs"].(string), nodes).([]any)
	require.Len(t, checked, 10)
	nodes["lists"] = map[string]any{"prs": checked}
	nodes["parts"] = map[string]any{"work": []any{}, "production": []any{}, "prs": []any{}, "email": []any{}}
	nodes["sources"] = map[string]any{"status": map[string]any{"github": "ok", "work": "ok"}}
	nodes["memory"] = map[string]any{"prev": map[string]any{"entries": []any{
		map[string]any{"key": "pr:a/b#11", "fp": "red-still-failing"},
		map[string]any{"key": "run:outside-bound", "fp": "waiting"},
		map[string]any{"key": "pr:a/b#1", "fp": "red-fixed"},
		map[string]any{"key": "pr:a/b#2", "fp": "dirty-fixed"},
		map[string]any{"key": "pr:a/b#3", "fp": "red-unchecked"},
		map[string]any{"key": "pr:a/b#4", "fp": "dirty-unknown"},
	}}}
	nodes["pr_checks"] = map[string]any{"_results": map[string]any{
		"a/b#1": map[string]any{"ok": true, "checks_ok": true, "state": "clean", "failed": []any{}},
		"a/b#2": map[string]any{"ok": true, "checks_ok": true, "state": "clean", "failed": []any{}},
		"a/b#3": map[string]any{"ok": true, "checks_ok": false, "state": "clean", "failed": []any{}},
		"a/b#4": map[string]any{"ok": true, "checks_ok": true, "state": "unknown", "failed": []any{}},
	}}
	got := briefEvalRun(t, mapAt(t, nodeByID(t, doc, "facts"), "outputs")["resolved"].(string), nodes)
	assert.Equal(t, []any{"pr:a/b#1", "pr:a/b#2"}, got,
		"neither a still-red eleventh PR nor an absent run is resolved by an ok source status")
}

// The brief reads its routine facts back: a snooze hides its item only until
// it expires, and the last brief's note gives "since" and what it showed.
func TestDailyBrief_RoutineFactsAreReadWithTheirExpiry(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	outputs := mapAt(t, nodeByID(t, doc, "memory"), "outputs")
	nodes := map[string]any{
		"route": map[string]any{"at": "2026-12-16T08:00:00Z", "day": "2026-12-16", "since": "2026-12-15T08:00:00Z"},
		"memory_prepare": map[string]any{"uses": "reliant/memory.prepare_consolidation@1", "is_error": false, "data": map[string]any{
			"routine": []any{
				map[string]any{"tags": []any{"brief:snooze", "brief-item:pr:a/b#1"}, "expires_at": "2026-12-20T00:00:00Z"},
				map[string]any{"tags": []any{"brief:snooze", "brief-item:pr:a/b#2"}, "expires_at": "2026-12-16T07:59:59Z"},
				map[string]any{"tags": []any{"brief:daily", "brief-date:2026-12-16"}, "body": "shown: today@x@2026-12-16", "created_at": "2026-12-16T07:00:00Z"},
				map[string]any{"tags": []any{"brief:daily", "brief-date:2026-12-12"}, "body": "shown: pr:a/b#3@red-abc@2026-12-11; bad\nheadline: h", "created_at": "2026-12-12T08:00:00Z"},
			},
		}},
	}
	snoozed := briefEvalRun(t, outputs["snoozed"].(string), nodes).([]any)
	require.Len(t, snoozed, 1, "an expired snooze unhides its item")
	assert.Equal(t, "pr:a/b#1", snoozed[0].(map[string]any)["key"])

	prev := briefEvalRun(t, outputs["prev"].(string), nodes).(map[string]any)
	assert.Equal(t, []any{map[string]any{"key": "pr:a/b#3", "fp": "red-abc", "first": "2026-12-11"}}, prev["entries"],
		"today's own note is not the last brief, and a malformed entry is skipped")
	assert.Equal(t, "2026-12-12T08:00:00Z", briefEvalRun(t, outputs["since"].(string), nodes), "since is the last brief's time")

	nodes["memory_prepare"] = map[string]any{"uses": "reliant/memory.prepare_consolidation@1", "is_error": false, "data": map[string]any{
		"routine": []any{map[string]any{"tags": []any{"brief:daily"}, "body": "shown: ", "created_at": "2026-11-01T08:00:00Z"}},
	}}
	assert.Equal(t, "2026-12-09T08:00:00Z", briefEvalRun(t, outputs["since"].(string), nodes), "at most a week back")
}

// The review section is built only on a day memory says the review is due,
// and only then is it marked shown.
func TestDailyBrief_TheReviewIsShownAndMarkedOnlyWhenDue(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	review := mapAt(t, nodeByID(t, doc, "memory"), "outputs")["review"].(string)
	cond := nodeByID(t, doc, "memory_review_shown")["condition"].(string)

	for _, due := range []bool{false, true} {
		nodes := map[string]any{"memory_prepare": map[string]any{"data": map[string]any{"review": map[string]any{
			"due": due,
			"items": []any{map[string]any{"key": "memrev:unused:m1", "kind": "unused",
				"facts": []any{map[string]any{"subject": hostile}}, "detail": "not used in 63 days"}},
			"totals": map[string]any{"unused": 2.0},
		}}}}
		got := briefEvalRun(t, review, nodes).(map[string]any)
		assert.Equal(t, due, got["due"])
		if due {
			assert.Equal(t, int64(2), got["total"])
			assert.Equal(t, "2 unused", got["counts"])
			lines := toStrings(got["lines"])
			require.Len(t, lines, 1)
			assert.True(t, strings.HasPrefix(lines[0], "- unused: \""), lines[0])
			assertInert(t, lines[0], "a review line")
		} else {
			assert.Empty(t, got["lines"], "no section on a day the review is not due")
		}
		marked, err := wfcel.EvaluateBool(cond, &wfcel.EdgeEvalContext{
			Nodes:    map[string]any{"memory": map[string]any{"status": "ok", "review": got}},
			Inputs:   map[string]any{},
			Workflow: &model.WorkflowContext{ID: "wf-1"},
		})
		require.NoError(t, err)
		assert.Equal(t, due, marked, "marked shown only when due")
	}
}

// What the model step returns is cut to what apply_consolidation accepts, so
// one malformed answer cannot make memory refuse the batch.
func TestDailyBrief_ConsolidationResultsKeepOnlyWellFormedDecisions(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	expr := mapAt(t, nodeByID(t, doc, "memory_results"), "outputs")["results"].(string)
	got := briefEvalRun(t, expr, map[string]any{
		"memory": map[string]any{"threads": []any{map[string]any{"thread_id": "t1"}, map[string]any{"thread_id": "t2"}}},
		"memory_extract": map[string]any{"_results": map[string]any{
			"t1": map[string]any{"result": map[string]any{
				"episode": map[string]any{"title": "T", "summary": 3.0, "outcome": "exploded", "refs": []any{"a.go", 4.0},
					"goal": "Fix CI", "open_ends": []any{"retry the deploy", 7.0}},
				"decisions": []any{
					map[string]any{"op": "add", "fact": map[string]any{"kind": "secret", "subject": "s", "body": "b", "user_quote": "q", "extra": true}},
					map[string]any{"op": "drop_table", "fact": map[string]any{"subject": "x"}},
					map[string]any{"op": "add"},
				},
			}},
			"t2": map[string]any{"failed": true, "error": "refused"},
		}},
	}).([]any)
	require.Len(t, got, 1, "a chat whose call failed has no result and stays unlearned")
	r := got[0].(map[string]any)
	assert.Equal(t, "t1", r["thread_id"])
	assert.Equal(t, map[string]any{"title": "T", "goal": "Fix CI", "summary": "", "outcome": "unknown",
		"open_ends": []any{"retry the deploy"}, "refs": []any{"a.go"}}, r["episode"])
	decisions := r["decisions"].([]any)
	require.Len(t, decisions, 1)
	fact := decisions[0].(map[string]any)["fact"].(map[string]any)
	assert.Equal(t, "fact", fact["kind"], "an unknown kind becomes a plain fact")
	assert.NotContains(t, fact, "extra")
}

// A standing instruction is kept without an expiry under an id of its own; a
// change or an end is a newer fact of the same id. The subject names the run,
// so asking again for what was once forgotten is a new fact, not the old one;
// asking again for what is kept now adds nothing.
// The thirty-first is refused and says so.
func TestDailyBrief_StandingInstructionsAreRoutineFacts(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	expr := mapAt(t, nodeByID(t, doc, "qa_answer"), "outputs")["adjust"].(string)
	ask := func(known []any, prefs ...any) []any {
		return briefEvalRun(t, expr, map[string]any{
			"qa_state": map[string]any{"prefs": known},
			"qa":       map[string]any{"response": map[string]any{"reply_md": "ok", "adjust": map[string]any{"preferences": prefs}}},
		}).([]any)
	}
	known := []any{map[string]any{"id": "p1", "text": "Write in Spanish"}}
	got := ask(known,
		map[string]any{"op": "add", "text": "Shorter " + hostile, "quote": "shorter"},
		map[string]any{"op": "replace", "id": "p1", "text": "Write in German", "quote": "german"},
		map[string]any{"op": "forget", "id": "p1", "quote": "english"},
		map[string]any{"op": "forget", "id": "p9", "quote": "english"},
		map[string]any{"op": "add", "text": "No quote"},
		map[string]any{"op": "add", "text": "The sixth", "quote": "six"},
	)
	require.Len(t, got, 5)
	fact := func(i int) map[string]any { return got[i].(map[string]any)["fact"].(map[string]any) }
	for i := range 3 {
		assert.Equal(t, "preference", fact(i)["kind"])
		assert.Equal(t, true, fact(i)["never_expires"])
		assert.NotEqual(t, fact(i)["subject"], fact((i + 1) % 3)["subject"])
	}
	assertInert(t, fact(0)["body"].(string), "a standing instruction")
	assert.LessOrEqual(t, len([]rune(fact(0)["body"].(string))), 320)
	assert.Equal(t, []any{"brief:pref", "brief-pref:p1"}, fact(1)["tags"])
	assert.Equal(t, []any{"brief:pref", "brief-pref:p1", "brief:pref-off"}, fact(2)["tags"])
	assert.Equal(t, `Forgotten: "Write in Spanish"`, got[2].(map[string]any)["line"], "in the words memory holds")
	for _, i := range []int{3, 4} {
		assert.NotContains(t, got[i], "fact", "an unknown id, or no words of the person, changes nothing")
	}

	got = ask(known,
		map[string]any{"op": "add", "id": "p1", "text": "write in spanish.", "quote": "spanish"},
		map[string]any{"op": "add", "text": "Write in Spanish, but keep names in English", "quote": "names"},
	)
	assert.Equal(t, map[string]any{"line": `Already kept: "write in spanish."`}, got[0], "what is kept is not added again")
	assert.Contains(t, got[1], "fact", "other words are another instruction")
	got = ask(known,
		map[string]any{"op": "forget", "id": "p1", "quote": "forget it"},
		map[string]any{"op": "add", "text": "Write in Spanish", "quote": "in spanish after all"},
	)
	assert.Contains(t, got[1], "fact", "what the same message ends is not kept")

	full := make([]any, 30)
	for i := range full {
		full[i] = map[string]any{"id": "x" + strings.Repeat("i", i), "text": "t"}
	}
	got = ask(full, map[string]any{"op": "add", "text": "One more", "quote": "more"})
	assert.NotContains(t, got[0], "fact")
	assert.Contains(t, got[0].(map[string]any)["line"], "already keep 30")
}
