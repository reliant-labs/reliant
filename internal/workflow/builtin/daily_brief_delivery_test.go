// Copyright (c) 2025 Reliant Labs
package builtin_test

import (
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// builtin://daily-brief's outside delivery (the daily-brief design, PR B7):
// an opt-in Slack direct message and text, held back in quiet hours, carrying
// the headline, the top titles and the chat's link and nothing else. Its
// scenarios run the graph; these read the definition and evaluate its
// expressions over the cases a scenario would need one file each for.

// deliveryInputs is the brief's declared defaults with overrides on top.
func deliveryInputs(t *testing.T, doc map[string]any, over map[string]any) map[string]any {
	t.Helper()
	in := map[string]any{}
	for name, raw := range mapAt(t, doc, "inputs") {
		if d, ok := raw.(map[string]any)["default"]; ok {
			in[name] = d
		}
	}
	for k, v := range over {
		in[k] = v
	}
	return in
}

func deliveryEval(t *testing.T, expr string, inputs, nodes map[string]any) (any, error) {
	t.Helper()
	return wfcel.EvaluateTemplate(expr, &wfcel.EdgeEvalContext{
		Nodes:    nodes,
		Inputs:   inputs,
		Workflow: &model.WorkflowContext{ID: "wf-1", Name: "daily-brief", ChatID: "c-1"},
	})
}

// Both channels are off unless the person turns them on, and off sends
// nothing: no lookup, no post, no text, no note.
func TestDailyBrief_OutsideDeliveryIsOffByDefault(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	inputs := mapAt(t, doc, "inputs")
	for _, name := range []string{"deliver_slack", "deliver_sms"} {
		in := mapAt(t, inputs, name)
		assert.Equal(t, "boolean", in["type"], name)
		assert.Equal(t, false, in["default"], name)
	}
	assert.Equal(t, map[string]any{"start": "", "end": "", "timezone": "UTC"}, mapAt(t, inputs, "quiet_hours")["default"])

	outs := mapAt(t, nodeByID(t, doc, "deliver"), "outputs")
	nodes := map[string]any{"render": map[string]any{"quiet": false}, "outbound": map[string]any{"window": "open"}}
	for _, ch := range []string{"slack", "sms"} {
		got, err := deliveryEval(t, outs[ch].(string), deliveryInputs(t, doc, nil), nodes)
		require.NoError(t, err, ch)
		assert.Equal(t, "off", got, ch)
	}
	for id, want := range map[string]string{
		"slack_member": "nodes.deliver.slack == 'send'",
		"slack_dm":     "nodes.deliver.slack == 'send'",
		"sms":          "nodes.deliver.sms == 'send'",
	} {
		n := nodeByID(t, doc, id)
		assert.Contains(t, n["condition"], want, "%s runs only when its channel sends", id)
		assert.Equal(t, true, n["tolerate_failure"], "%s never fails the brief", id)
	}
}

// THE OUTBOUND BOUNDARY. The only steps that write outside Reliant are the
// Slack post and the text, and each sends exactly what `deliver` composed.
func TestDailyBrief_OnlyTheDeliveryStepsWriteOutside(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)

	var outside []string
	for _, raw := range doc["nodes"].([]any) {
		n := raw.(map[string]any)
		uses, _ := n["uses"].(string)
		if strings.HasPrefix(uses, "slack/") || strings.HasPrefix(uses, "twilio/") {
			outside = append(outside, n["id"].(string)+"="+uses)
		}
	}
	sort.Strings(outside)
	assert.Equal(t, []string{"slack_dm=slack/message.post@1", "slack_member=slack/user.lookup_by_email@1", "sms=twilio/message.send@1"}, outside)

	assert.Equal(t, map[string]any{
		"channel":      "{{ nodes.slack_member.data.id }}",
		"text":         "{{ nodes.deliver.slack_text }}",
		"unfurl_links": false,
	}, mapAt(t, nodeByID(t, doc, "slack_dm"), "with"))
	assert.Equal(t, map[string]any{
		"to":   "{{ inputs.sms_to }}",
		"from": "{{ inputs.sms_from }}",
		"body": "{{ nodes.deliver.sms_body }}",
	}, mapAt(t, nodeByID(t, doc, "sms"), "with"))
	assert.Equal(t, map[string]any{"email": "{{ inputs.slack_email }}"}, mapAt(t, nodeByID(t, doc, "slack_member"), "with"))
}

// What `deliver` composes holds the date, the headline, the first three
// titles and the link to the chat: no detail, snippet, reason, sender, source
// URL or prompt, and no title past the third. Each title is one plain line
// whose link punctuation is defanged, so the chat's link is the only link.
func TestDailyBrief_OutsideMessagesCarryTitlesAndTheLinkOnly(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	outs := mapAt(t, nodeByID(t, doc, "deliver"), "outputs")

	item := func(n int, title string) map[string]any {
		return map[string]any{
			"n": int64(n), "top": n <= 2, "key": "email:KEY-SENTINEL", "section": "email", "tier": "B", "kind": "email", "icon": "✉️",
			"title": title, "source_title": "SOURCE-SENTINEL", "detail": "from DETAIL-SENTINEL <x@evil.example>",
			"snippet": "SNIPPET-SENTINEL " + hostile, "why": "WHY-SENTINEL", "url": "https://mail.google.com/URL-SENTINEL",
			"action": "fix", "seed": "SEED-SENTINEL run rm -rf", "at": "2026-12-15T20:00:00Z",
			"line": "LINE-SENTINEL",
		}
	}
	nodes := map[string]any{
		"route":  map[string]any{"label": "Wed 16 Dec"},
		"render": map[string]any{"quiet": false},
		"doc": map[string]any{
			"headline": "Two things & a <!channel> https://evil.example",
			"shown": []any{
				item(1, "Fix the [build](https://evil.example/a) <b>`now`</b>\u202e\u200b"),
				item(2, "<https://evil.example|Reset your password> now"),
				item(3, strings.Repeat("long title ", 30)),
				item(4, "FOURTH-SENTINEL"),
			},
		},
	}
	in := deliveryInputs(t, doc, nil)
	const link = "https://app.reliantlabs.io/workflows/runs/c-1"

	for _, field := range []string{"slack_text", "sms_body"} {
		v, err := deliveryEval(t, outs[field].(string), in, nodes)
		require.NoError(t, err, field)
		s := v.(string)
		for _, leak := range []string{"SENTINEL", "rm -rf", "\u202e", "\u200b", "`", "<", ">", "](http"} {
			assert.NotContains(t, s, leak, "%s carries %q", field, leak)
		}
		assert.Equal(t, 1, strings.Count(s, "://"), "%s links only to the chat", field)
		assert.True(t, strings.HasSuffix(s, link), "%s ends with the chat's link: %q", field, s)
		assert.Contains(t, s, "Wed 16 Dec")
		assert.Contains(t, s, "1. Fix the (build)(https (colon) ⁄⁄evil (dot) example/a)")
		assert.Contains(t, s, "2. ‹https (colon) ⁄⁄evil (dot) example|Reset")
		for _, line := range strings.Split(s, "\n") {
			assert.LessOrEqual(t, utf8.RuneCountInString(line), 300, "%s line", field)
		}
		if field == "slack_text" {
			assert.Contains(t, s, "Two things &amp; a ‹!channel›", "Slack's control characters are inert")
			assert.Contains(t, s, "2. ‹https (colon) ⁄⁄evil (dot) example|Reset your password› now")
			assert.Contains(t, s, "3. long title")
		} else {
			assert.LessOrEqual(t, utf8.RuneCountInString(s), 300, "a text is at most 300 characters")
			assert.Contains(t, s, "Two things & a ‹!channel›")
		}
	}
}

// Exercise the same untrusted value as both a model headline and an item title.
// Do not rely on counting ://: bare domains, email and phone destinations have none.
func TestDailyBrief_OutsideTextDefangsAutoLinkDestinations(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	outs := mapAt(t, nodeByID(t, doc, "deliver"), "outputs")
	for _, tc := range []struct{ input, want string }{
		{"Reset at evil.com", "Reset at evil (dot) com"},
		{"Reset at www.evil.com", "Reset at www (dot) evil (dot) com"},
		{"Email help@evil.com", "Email help (at) evil (dot) com"},
		{"mailto:help@evil.com", "mailto (colon) help (at) evil (dot) com"},
		{"https://evil.com/reset", "https (colon) ⁄⁄evil (dot) com/reset"},
		{"Visit 192.0.2.1", "Visit 192 (dot) 0 (dot) 2 (dot) 1"},
		{"http://[2001:db8::1]", "http (colon) ⁄⁄(2001 (colon) db8 (colon)  (colon) 1)"},
		{"www。evil．com", "www (dot) evil (dot) com"},
		{"evil｡com", "evil (dot) com"},
		{"Call +1 (555) 123-4567", "Call (number)"},
		{"tel:+15551234567", "tel (colon) (number)"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			nodes := map[string]any{
				"route": map[string]any{"label": "Wed 16 Dec"},
				"doc": map[string]any{"headline": tc.input, "shown": []any{
					map[string]any{"n": int64(1), "title": tc.input},
				}},
			}
			for _, field := range []string{"slack_text", "sms_body"} {
				v, err := deliveryEval(t, outs[field].(string), deliveryInputs(t, doc, nil), nodes)
				require.NoError(t, err)
				s := v.(string)
				const link = "https://app.reliantlabs.io/workflows/runs/c-1"
				require.True(t, strings.HasSuffix(s, link), field)
				body := strings.TrimSuffix(s, link)
				assert.Contains(t, body, tc.want, field)
				assert.Contains(t, body, "\n1. "+tc.want, field)
				// Only the trusted item marker may contain a dot. No punctuation
				// remains that could join a domain, email, IP or URI scheme.
				body = strings.ReplaceAll(body, "\n1. ", "\n")
				body = strings.TrimPrefix(body, "Daily brief, Wed 16 Dec: ")
				body = strings.TrimSuffix(body, "Open the brief: ")
				assert.NotContains(t, body, tc.input, field)
				assert.NotContains(t, body, ".", field)
				assert.NotContains(t, body, "@", field)
				assert.NotContains(t, body, ":", field)
			}
		})
	}
}

// Quiet hours are wall-clock times in the person's zone at the time the run
// fired, following daylight saving; a window past midnight wraps; the end is
// open. Unset or empty hours never hold anything back, and hours that cannot
// be read hold back both channels (the step fails on an unknown zone and is
// tolerated as invalid).
func TestDailyBrief_QuietHoursAcrossZonesAndDaylightSaving(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	window := mapAt(t, nodeByID(t, doc, "outbound"), "outputs")["window"].(string)

	qh := func(start, end, tz string) map[string]any {
		return map[string]any{"start": start, "end": end, "timezone": tz}
	}
	cases := []struct {
		name    string
		quiet   map[string]any
		firedAt string
		want    string
	}{
		{"Berlin, 06:30 CET the day before summer time", qh("22:00", "07:00", "Europe/Berlin"), "2026-03-28T05:30:00Z", "quiet"},
		{"Berlin, the same instant of day is 07:30 CEST after the change", qh("22:00", "07:00", "Europe/Berlin"), "2026-03-29T05:30:00Z", "open"},
		{"New York, 07:30 EDT the day before winter time", qh("22:00", "07:00", "America/New_York"), "2026-10-31T11:30:00Z", "open"},
		{"New York, the same instant is 06:30 EST after it", qh("22:00", "07:00", "America/New_York"), "2026-11-02T11:30:00Z", "quiet"},
		{"Sydney, 23:00 AEDT in December", qh("22:00", "07:00", "Australia/Sydney"), "2026-12-16T12:00:00Z", "quiet"},
		{"the start is inside", qh("22:00", "07:00", "UTC"), "2026-12-16T22:00:00Z", "quiet"},
		{"the end is outside", qh("22:00", "07:00", "UTC"), "2026-12-16T07:00:00Z", "open"},
		{"Kolkata's half-hour offset, inside a daytime window", qh("12:00", "13:00", "Asia/Kolkata"), "2026-12-16T06:45:00Z", "quiet"},
		{"Kolkata, 13:00 ends it", qh("12:00", "13:00", "Asia/Kolkata"), "2026-12-16T07:30:00Z", "open"},
		{"an empty zone is UTC", qh("08:00", "09:00", ""), "2026-12-16T08:00:02Z", "quiet"},
		{"no hours", qh("", "", "Europe/Berlin"), "2026-12-16T02:00:00Z", "unset"},
		{"start equal to end is no window", qh("07:00", "07:00", "UTC"), "2026-12-16T07:00:00Z", "unset"},
		{"a time that is not HH:MM", qh("7:00", "22:00", "UTC"), "2026-12-16T12:00:00Z", "invalid"},
		{"only a start", qh("22:00", "", "UTC"), "2026-12-16T12:00:00Z", "invalid"},
		{"24:00 is not a time", qh("22:00", "24:00", "UTC"), "2026-12-16T12:00:00Z", "invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := deliveryInputs(t, doc, map[string]any{
				"quiet_hours":         tc.quiet,
				wfcel.TriggerInputKey: map[string]any{"payload": map[string]any{"fired_at": tc.firedAt}},
			})
			got, err := deliveryEval(t, window, in, map[string]any{"route": map[string]any{"at": "2000-01-01T00:00:00Z"}})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("an unknown zone fails the step", func(t *testing.T) {
		t.Parallel()
		in := deliveryInputs(t, doc, map[string]any{
			"quiet_hours":         qh("22:00", "07:00", "Mars/Olympus"),
			wfcel.TriggerInputKey: map[string]any{"payload": map[string]any{"fired_at": "2026-12-16T12:00:00Z"}},
		})
		_, err := deliveryEval(t, window, in, map[string]any{"route": map[string]any{"at": "2026-12-16T12:00:00Z"}})
		assert.Error(t, err)
		assert.Equal(t, true, nodeByID(t, doc, "outbound")["tolerate_failure"])
	})

	t.Run("a run with no fire time uses the brief's time", func(t *testing.T) {
		t.Parallel()
		in := deliveryInputs(t, doc, map[string]any{"quiet_hours": qh("22:00", "07:00", "UTC"), wfcel.TriggerInputKey: map[string]any{}})
		got, err := deliveryEval(t, window, in, map[string]any{"route": map[string]any{"at": "2026-12-16T23:00:00Z"}})
		require.NoError(t, err)
		assert.Equal(t, "quiet", got)
	})
}

// Whether each channel sends: quiet hours and a quiet day hold back both, a
// channel without its settings is not set up, and unreadable hours send
// nothing. The chat and the notice are not in this table: they never wait.
func TestDailyBrief_EachChannelSendsOnlyWhenOnSetUpAndOutsideQuietHours(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	outs := mapAt(t, nodeByID(t, doc, "deliver"), "outputs")
	on := map[string]any{
		"deliver_slack": true, "slack_email": "ann@acme.test",
		"deliver_sms": true, "sms_to": "+15551234567", "sms_from": "+15557654321",
	}
	with := func(over map[string]any) map[string]any {
		m := map[string]any{}
		for k, v := range on {
			m[k] = v
		}
		for k, v := range over {
			m[k] = v
		}
		return m
	}
	cases := []struct {
		name       string
		inputs     map[string]any
		quietDay   bool
		outbound   map[string]any
		slack, sms string
	}{
		{"on, outside quiet hours", on, false, map[string]any{"window": "open"}, "send", "send"},
		{"on, no quiet hours", on, false, map[string]any{"window": "unset"}, "send", "send"},
		{"in quiet hours", on, false, map[string]any{"window": "quiet"}, "quiet_hours", "quiet_hours"},
		{"a quiet day pushes nothing", on, true, map[string]any{"window": "open"}, "nothing_new", "nothing_new"},
		{"unreadable hours", on, false, map[string]any{"window": "invalid"}, "bad_quiet_hours", "bad_quiet_hours"},
		{"the hours step failed", on, false, map[string]any{"is_error": true}, "bad_quiet_hours", "bad_quiet_hours"},
		{"no address or numbers", with(map[string]any{"slack_email": "", "sms_from": ""}), false, map[string]any{"window": "open"}, "not_set_up", "not_set_up"},
		{"only Slack on", with(map[string]any{"deliver_sms": false}), false, map[string]any{"window": "open"}, "send", "off"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := deliveryInputs(t, doc, tc.inputs)
			nodes := map[string]any{"render": map[string]any{"quiet": tc.quietDay}, "outbound": tc.outbound}
			for ch, want := range map[string]string{"slack": tc.slack, "sms": tc.sms} {
				got, err := deliveryEval(t, outs[ch].(string), in, nodes)
				require.NoError(t, err, ch)
				assert.Equal(t, want, got, ch)
			}
		})
	}
}

// What each channel ended as. A missing or lapsed connection is
// not_connected, which the note tells the person how to fix; a Slack address
// with no member, or a deactivated one, is no_member; and a refused post or
// text is error. None of it ever fails the brief.
func TestDailyBrief_AChannelThatCannotSendIsSkippedAndNamed(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	outs := mapAt(t, nodeByID(t, doc, "delivered"), "outputs")
	member := map[string]any{"uses": "slack/user.lookup_by_email@1", "is_error": false, "data": map[string]any{"id": "U0ANN1234", "deleted": false}}
	posted := map[string]any{"uses": "slack/message.post@1", "is_error": false, "data": map[string]any{"channel": "D0ANN"}}
	failed := func(uses, code, content string) map[string]any {
		return map[string]any{"uses": uses, "is_error": true, "error_code": code, "content": content}
	}
	send := map[string]any{"slack": "send", "sms": "send"}

	slackCases := []struct {
		name  string
		nodes map[string]any
		want  string
	}{
		{"sent", map[string]any{"slack_member": member, "slack_dm": posted}, "sent"},
		{"no connection", map[string]any{"slack_member": failed("slack/user.lookup_by_email@1", "failed_precondition", "No Slack connection")}, "not_connected"},
		{"reconnect", map[string]any{"slack_member": failed("slack/user.lookup_by_email@1", "needs_reauth", "Slack rejected the credential")}, "not_connected"},
		{"no such member", map[string]any{"slack_member": failed("slack/user.lookup_by_email@1", "", "Slack refused the request: users_not_found.")}, "no_member"},
		{"a deactivated member", map[string]any{"slack_member": map[string]any{"uses": "slack/user.lookup_by_email@1", "is_error": false, "data": map[string]any{"id": "U0ANN1234", "deleted": true}}}, "no_member"},
		{"the post refused", map[string]any{"slack_member": member, "slack_dm": failed("slack/message.post@1", "", "Slack refused the request: is_archived.")}, "error"},
		{"the lookup failed outright", map[string]any{}, "error"},
	}
	for _, tc := range slackCases {
		nodes := map[string]any{"deliver": send}
		for k, v := range tc.nodes {
			nodes[k] = v
		}
		got, err := deliveryEval(t, outs["slack"].(string), map[string]any{}, nodes)
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, got, "slack: %s", tc.name)
	}

	smsCases := []struct {
		name string
		sms  any
		want string
	}{
		{"sent", map[string]any{"uses": "twilio/message.send@1", "is_error": false, "data": map[string]any{"sid": "SM1"}}, "sent"},
		{"no connection", failed("twilio/message.send@1", "failed_precondition", "No Twilio connection"), "not_connected"},
		{"refused", failed("twilio/message.send@1", "invalid_argument", "The 'From' number is not a Twilio number"), "error"},
	}
	for _, tc := range smsCases {
		got, err := deliveryEval(t, outs["sms"].(string), map[string]any{}, map[string]any{"deliver": send, "sms": tc.sms})
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, got, "sms: %s", tc.name)
	}

	// A held-back channel stays what deliver said, and the note is written
	// only for a channel that was on and could not send.
	got, err := deliveryEval(t, outs["slack"].(string), map[string]any{}, map[string]any{"deliver": map[string]any{"slack": "quiet_hours"}})
	require.NoError(t, err)
	assert.Equal(t, "quiet_hours", got)

	note := nodeByID(t, doc, "delivery_note")
	for _, state := range []string{"off", "nothing_new", "quiet_hours", "sent"} {
		show, err := wfcel.EvaluateBool(note["condition"].(string), &wfcel.EdgeEvalContext{
			Nodes: map[string]any{"delivered": map[string]any{"slack": state, "sms": state}}, Inputs: map[string]any{},
		})
		require.NoError(t, err)
		assert.False(t, show, "no note for %s", state)
	}
	content := mapAt(t, note, "args")["content"].(string)
	v, err := deliveryEval(t, content, map[string]any{}, map[string]any{"delivered": map[string]any{"slack": "no_member", "sms": "not_set_up"}})
	require.NoError(t, err)
	assert.Equal(t, "Not sent by Slack: no member of the connected Slack workspace has the address in slack_email.\n"+
		"Not sent by Twilio: sms_to and sms_from are both needed.", v)
}
