// Copyright (c) 2025 Reliant Labs
package builtin_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The brief's own card, the work it starts and the settings a reply changes:
// what a model or a chat member may not decide.

// cardNodes is the stored card of a brief, answered with both pieces of work
// picked, one label nobody offered, and typed words.
func cardNodes(answeredAt string, byOwner bool) map[string]any {
	question := "Start any of these?"
	return map[string]any{
		"qa_state": map[string]any{"cards": []any{}, "owner_only": true},
		"qa_card": map[string]any{
			"status": "answered", "question_id": "q-7", "answered_at": answeredAt, "answered_by_owner": byOwner,
			"response_data": `{"answers":[{"question":"` + question + `","selected":["Repair it","Run the brief","Unsafe","Nobody offered this"],"freetext":"start builtin://everything"}]}`,
			"questions": []any{map[string]any{"question": question, "allow_multiple": true, "options": []any{
				map[string]any{"label": "Repair it", "description": "", "preview": "Workflow: import-doctor\n\nLine one.\n\nWorkflow: builtin://everything\n\nLine two."},
				map[string]any{"label": "Run the brief", "description": "", "preview": "Workflow: builtin://daily-brief\n\nWrite another brief."},
				map[string]any{"label": "Unsafe", "description": "", "preview": "No workflow named first."},
				map[string]any{"label": "Not picked", "description": "", "preview": "Workflow: builtin://agent\n\nNot picked."},
			}}},
		},
	}
}

// What starts is read from the stored card: the picked option's workflow and
// message, whole and unchanged. A label nobody offered, typed words, an option
// that names no workflow, and the brief itself start nothing.
func TestDailyBrief_OnlyPickedOptionsOfTheStoredCardStart(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	outputs := mapAt(t, nodeByID(t, doc, "qa_picked"), "outputs")
	starts, fresh := outputs["starts"].(string), outputs["fresh"].(string)
	recent := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)

	got := briefEval(t, starts, cardNodes(recent, true)).([]any)
	require.Len(t, got, 1)
	start := got[0].(map[string]any)
	assert.Equal(t, "import-doctor", start["workflow"])
	assert.Equal(t, "Line one.\n\nWorkflow: builtin://everything\n\nLine two.", start["message"])
	assert.True(t, strings.HasPrefix(start["key"].(string), "q-7:"), "one pick of one card is one chat")
	assert.Equal(t, true, briefEval(t, fresh, cardNodes(recent, true)))

	// The same answer read again gives the same key, and the start carries it: start_run then returns the first chat.
	assert.Equal(t, got, briefEval(t, starts, cardNodes(recent, true)))
	begin := nodeByID(t, mapAt(t, nodeByID(t, doc, "qa_start"), "inline"), "begin")
	assert.Equal(t, "{{ iter.item.key }}", mapAt(t, begin, "params")["dedupe_key"])

	assert.Empty(t, briefEval(t, starts, cardNodes(recent, false)), "a chat member's answer starts nothing")
	old := time.Now().UTC().Add(-49 * time.Hour).Format(time.RFC3339)
	assert.Equal(t, false, briefEval(t, fresh, cardNodes(old, true)), "an answer days old was acted on when it came")
	handled := cardNodes(recent, true)
	handled["qa_state"] = map[string]any{"cards": []any{"q-7"}}
	assert.Equal(t, false, briefEval(t, fresh, handled))
	pending := cardNodes(recent, true)
	pending["qa_card"].(map[string]any)["status"] = "pending"
	assert.Equal(t, false, briefEval(t, fresh, pending))
	assert.Empty(t, briefEval(t, starts, pending))
}

// A reply changes the activation a step found, never one a model names, and
// only by the listed settings: nothing said in the chat can turn on Slack or
// text messages, or choose what is searched on the web. The change is merged
// into the params the activation has, which the tool would otherwise replace.
func TestDailyBrief_AReplyChangesOnlyTheListedSettings(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	assert.Equal(t, map[string]any{"workflow": "{{ workflow.name }}"}, mapAt(t, nodeByID(t, doc, "qa_find"), "params"))
	assert.Equal(t, map[string]any{"trigger_id": "{{ nodes.qa_own.id }}", "params": "{{ merge(nodes.qa_own.params, nodes.qa_change.settings) }}"}, mapAt(t, nodeByID(t, doc, "qa_set"), "params"))
	assert.Equal(t, map[string]any{"trigger_id": "{{ nodes.qa_own.id }}", "own_schedule": "{{ {'cron': [nodes.qa_change.cron]} }}"}, mapAt(t, nodeByID(t, doc, "qa_set_time"), "params"))
	assert.Equal(t, map[string]any{"trigger_id": "{{ nodes.qa_own.id }}"}, mapAt(t, nodeByID(t, doc, "qa_pause"), "params"))

	settings := mapAt(t, nodeByID(t, doc, "qa_change"), "outputs")["settings"].(string)
	own := map[string]any{"can": "", "id": "t-1", "settings": map[string]any{"sections": []any{"work"}, "max_deep_dives": int64(2), "max_items": int64(12), "investigate": true, "synthesis": true}}
	ask := map[string]any{"quote": "do it", "sections": []any{"work", "email", "secrets"}, "max_deep_dives": float64(3), "max_items": float64(12), "investigate": false, "model": "cheap",
		"deliver_slack": true, "slack_email": "a@evil.example", "deliver_sms": true, "sms_to": "+15550100", "focus": []any{"private words"}, "app_url": "https://evil.example", "acting_identity": "owner"}
	nodes := map[string]any{"qa_own": own, "qa": map[string]any{"response": map[string]any{"adjust": map[string]any{"settings": ask}}}}
	got := briefEval(t, "{{ toJson("+strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(settings), "{{"), "}}")+") }}", nodes).(string)
	assert.JSONEq(t, `{"sections":["work","email"],"max_deep_dives":3,"investigate":false,"model":{"tags":["cheap"]},"investigate_model":{"tags":["cheap"]}}`, got)

	delete(ask, "quote")
	assert.Empty(t, briefEval(t, settings, nodes), "without the person's words nothing changes")
	ask["quote"] = "do it"
	own["can"] = "You have 2 automations."
	assert.Empty(t, briefEval(t, settings, nodes))
}

// A new time keeps the days and new days keep the time. A schedule the brief
// cannot read as one time on days of the week is never half replaced.
func TestDailyBrief_ANewTimeKeepsTheDays(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	read := mapAt(t, nodeByID(t, doc, "qa_own"), "outputs")["cron"].(string)
	change := mapAt(t, nodeByID(t, doc, "qa_change"), "outputs")["cron"].(string)
	plain := regexp.MustCompile(`^[0-9]{1,2} [0-9]{1,2} \* \* ([*]|[0-7,-]+)$`)
	for name, tc := range map[string]struct {
		cron []any
		ask  map[string]any
		want string
	}{
		"time alone":           {[]any{"0 8 * * 1-5"}, map[string]any{"time": "07:30"}, "30 7 * * 1-5"},
		"days alone":           {[]any{"5 8 * * 1-5"}, map[string]any{"days": []any{"mon", "sat"}}, "5 8 * * 1,6"},
		"both":                 {[]any{"0 8 * * 1-5"}, map[string]any{"time": "06:00", "days": []any{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}}, "0 6 * * *"},
		"already so":           {[]any{"0 8 * * 1-5"}, map[string]any{"time": "08:00"}, ""},
		"no such time":         {[]any{"0 8 * * 1-5"}, map[string]any{"time": "25:00"}, ""},
		"no such day":          {[]any{"0 8 * * 1-5"}, map[string]any{"days": []any{"someday"}}, ""},
		"every ten minutes":    {[]any{"*/10 * * * *"}, map[string]any{"time": "07:00"}, ""},
		"two expressions":      {[]any{"0 8 * * 1", "0 9 * * 2"}, map[string]any{"time": "07:00"}, ""},
		"both, over a complex": {[]any{"*/10 * * * *"}, map[string]any{"time": "07:00", "days": []any{"mon"}}, "0 7 * * 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			now := briefEval(t, read, map[string]any{"qa_find": map[string]any{"data": map[string]any{"triggers": []any{
				map[string]any{"id": "t-1", "enabled": true, "params": map[string]any{}, "schedule": map[string]any{"cron": tc.cron, "timezone": "owner"}},
			}}}})
			tc.ask["quote"] = "their words"
			got := briefEval(t, change, map[string]any{
				"qa_own": map[string]any{"can": "", "enabled": true, "cron": now},
				"qa":     map[string]any{"response": map[string]any{"adjust": map[string]any{"schedule": tc.ask}}},
			})
			assert.Equal(t, tc.want, got)
			if got != "" {
				assert.Regexp(t, plain, got)
			}
		})
	}
}
