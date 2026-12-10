// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/gtm"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"

	// Registers the activity schemas the validator checks nodes against.
	_ "github.com/reliant-labs/reliant/internal/workflow/runtime/activities"
)

// Every seeded workflow template is a valid workflow by the validator a save
// and run start use: what an agent tailors starts from something that runs.
func TestDefaultWorkflowTemplatesValidate(t *testing.T) {
	for _, d := range gtm.DefaultWorkflowTemplates() {
		t.Run(d.Key, func(t *testing.T) {
			result, err := v2.ValidateYAMLResult([]byte(d.Definition), nil)
			require.NoError(t, err)
			for _, e := range result.Errors() {
				t.Errorf("%v: %s", e.Path, e.Message)
			}
		})
	}
}

// The reply watcher's seed runs record_gtm_reply as one invoke_tool node,
// with no model, on the Gmail new-mail trigger, its filter leaving out sent
// mail and promotions.
func TestReplyWatcherTemplate(t *testing.T) {
	var seed gtm.DefaultWorkflowTemplate
	for _, d := range gtm.DefaultWorkflowTemplates() {
		if d.Key == "reply-watcher" {
			seed = d
		}
	}
	require.Equal(t, "reply-watcher", seed.Key)
	assert.False(t, seed.NeedsMachine)
	assert.Equal(t, []string{"record_gtm_reply"}, gtm.RequiredTools(seed.Definition))

	wf, err := wfyaml.ParseWorkflow([]byte(seed.Definition))
	require.NoError(t, err)
	require.Len(t, wf.GetNodes(), 1)
	node := wf.GetNodes()[0]
	assert.Equal(t, model.NodeTypeInvokeTool, node.GetType())
	args := node.GetInvokeTool()
	require.NotNil(t, args)
	assert.Equal(t, "record_gtm_reply", model.CelStringRaw(args.GetTool()))
	assert.Equal(t, "{{ inputs.message_id }}", args.GetParams()["message_id"].GetStringValue())
	assert.Equal(t, "{{ inputs.thread_id }}", args.GetParams()["thread_id"].GetStringValue())
	require.Len(t, wf.GetTriggers(), 1)
	trig := wf.GetTriggers()[0]
	assert.Equal(t, "gmail", trig.GetIntegration().GetIntegration())
	assert.Equal(t, []string{"message.received"}, trig.GetIntegration().GetEvents())
	assert.Contains(t, trig.GetFilter(), "'SENT' in trigger.payload.data.label_ids")
	assert.Contains(t, trig.GetFilter(), "'CATEGORY_PROMOTIONS' in trigger.payload.data.label_ids")
}

// The CRM sync's seed: no model and no machine; the key a declared secret
// of control-plane/prod that appears ONLY as the bearer header of its
// http/request actions; every request to the literal Attio origin plus a
// path GTM rendered, with redirects off; the GTM steps are its tools.
func TestCRMSyncTemplate(t *testing.T) {
	var seed gtm.DefaultWorkflowTemplate
	for _, d := range gtm.DefaultWorkflowTemplates() {
		if d.Key == "crm-sync" {
			seed = d
		}
	}
	require.Equal(t, "crm-sync", seed.Key)
	assert.False(t, seed.NeedsMachine)
	assert.False(t, seed.NeedsMCP)
	assert.Equal(t, []string{"ack_gtm_crm_sync", "list_gtm_crm_outbox", "plan_gtm_crm_setup", "resolve_gtm_crm_stage"}, gtm.RequiredTools(seed.Definition))
	for _, s := range []string{"record_permission:read-write", "object_configuration:read-write", "note:read-write", "user_management:read",
		"reliant forge env secret allow --env prod --workflow gtm-crm-sync --project <Reliant project id> ATTIO_SECRET",
		// The rollout check and the rollback.
		"single test contact", "turn the workflow and the CRM connector off",
		"reliant forge env secret deny --env prod --workflow gtm-crm-sync --project <Reliant project id> ATTIO_SECRET"} {
		assert.Contains(t, seed.DescriptionMD, s)
	}
	// Allowing the secret is a person's act, and only once the org has
	// approved it: an agent tailoring the template must never run it.
	allow := strings.Index(seed.DescriptionMD, "reliant forge env secret allow")
	condition := strings.Index(seed.DescriptionMD, "Only once your organization has approved secret access for this workflow")
	require.GreaterOrEqual(t, condition, 0)
	assert.Less(t, condition, allow, "the condition comes before the command")
	assert.Contains(t, seed.DescriptionMD[allow:], "an agent never runs it")
	assert.Contains(t, seed.Definition, "Only once your organization has approved secret access for this workflow")
	assert.Contains(t, seed.Definition, "an agent never runs it")

	var doc map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(seed.Definition), &doc))
	assert.Equal(t, "gtm-crm-sync", doc["name"])
	assert.Equal(t, map[string]any{"ATTIO_SECRET": map[string]any{"environment": "control-plane/prod"}}, doc["secrets"])
	assert.Contains(t, doc["inputs"], "owner_email")
	assert.NotContains(t, seed.Definition, "builtin://agent", "no model")

	// Every string that names a secret, by where it is.
	var secretUses []string
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				walk(path+"."+k, e)
			}
		case []any:
			for _, e := range x {
				walk(path+"[]", e)
			}
		case string:
			if strings.Contains(x, "secrets.") {
				secretUses = append(secretUses, path+"="+x)
			}
		}
	}
	walk("", doc["nodes"])
	walk("", doc["edges"])
	walk("", doc["inputs"])
	walk("", doc["triggers"])
	require.NotEmpty(t, secretUses)
	for _, use := range secretUses {
		assert.True(t, strings.HasSuffix(use, ".with.headers.Authorization=Bearer {{ secrets.ATTIO_SECRET }}"), "the secret only in the header slot: %s", use)
	}

	// Every request: http/request@1, the literal origin plus a rendered
	// path, no redirect followed, the bearer header.
	actions := 0
	var visit func(nodes []any)
	visit = func(nodes []any) {
		for _, n := range nodes {
			node := n.(map[string]any)
			if inline, ok := node["inline"].(map[string]any); ok {
				visit(inline["nodes"].([]any))
			}
			if node["type"] != "action" {
				continue
			}
			actions++
			id := node["id"]
			assert.Equal(t, "http/request@1", node["uses"], id)
			with := node["with"].(map[string]any)
			url := with["url"].(string)
			assert.True(t, strings.HasPrefix(url, "https://api.attio.com/v2{{ "), "%v: %s", id, url)
			assert.Equal(t, 1, strings.Count(url, "{{"), "%v: one rendered path, after the literal origin", id)
			assert.Equal(t, false, with["follow_redirects"], id)
			// A 2xx that is not JSON fails the step (FAILED, an attempt),
			// never a null answer acknowledged DONE.
			assert.Equal(t, "json", with["response_format"], id)
			assert.Equal(t, map[string]any{"Authorization": "Bearer {{ secrets.ATTIO_SECRET }}"}, with["headers"], id)
		}
	}
	visit(doc["nodes"].([]any))
	assert.Equal(t, 7, actions, "statuses, members, create, statuses again, call, read, write")
}

// seedNodes decodes a seed's top-level nodes by id.
func seedNodes(t *testing.T, key string) (gtm.DefaultWorkflowTemplate, map[string]map[string]any) {
	t.Helper()
	var seed gtm.DefaultWorkflowTemplate
	for _, d := range gtm.DefaultWorkflowTemplates() {
		if d.Key == key {
			seed = d
		}
	}
	require.Equal(t, key, seed.Key)
	var doc struct {
		Nodes []map[string]any `yaml:"nodes"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(seed.Definition), &doc))
	nodes := map[string]map[string]any{}
	for _, n := range doc.Nodes {
		nodes[n["id"].(string)] = n
	}
	return seed, nodes
}

// agentTools is an agent node's tools list, checked to be the restricted
// loop (exactly those tools, nothing loadable).
func agentTools(t *testing.T, node map[string]any) []string {
	t.Helper()
	require.Equal(t, "builtin://autopilot-agent", node["ref"], node["id"])
	args := node["args"].(map[string]any)
	var out []string
	for _, tool := range args["tools"].([]any) {
		out = append(out, tool.(string))
	}
	return out
}

func boundParams(node map[string]any, tool string) map[string]any {
	params, _ := node["args"].(map[string]any)["tool_params"].(map[string]any)
	bound, _ := params[tool].(map[string]any)
	return bound
}

// A person approves every outward action: only the follow-up sender names
// the send tool (behind its approval card), and no seed asks for a
// person's act it cannot take.
func TestDefaultWorkflowTemplatesSendOnlyInFollowUpSender(t *testing.T) {
	for _, d := range gtm.DefaultWorkflowTemplates() {
		if d.Key == "follow-up-sender" {
			continue
		}
		assert.NotContains(t, d.Definition, "send_gtm_email", d.Key)
	}
}

// The founder digest reads GTM with read tools only and posts to Slack only
// the digest, only when a channel is set.
func TestFounderRemindersTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "founder-reminders")
	assert.False(t, seed.NeedsMachine)
	assert.Equal(t, []string{"get_gtm_campaign_brief", "list_gtm_campaigns", "list_gtm_campaign_steps", "list_gtm_calendar", "list_gtm_strategies"}, agentTools(t, nodes["digest"]))
	post := nodes["post"]
	assert.Equal(t, "slack/message.post@1", post["uses"])
	assert.Contains(t, post["condition"], "inputs.slack_channel != ''")
	assert.Contains(t, post["with"].(map[string]any)["text"], "nodes.digest.response.text")
	actions := 0
	for _, n := range nodes {
		if n["type"] == "action" {
			actions++
		}
	}
	assert.Equal(t, 1, actions, "the Slack post is its only action")
	assert.Contains(t, seed.Definition, "Read-only digest: nothing was approved, scheduled, published or sent.")
}

// Drafter v2: the drafting agent cannot save; the workflow checks the drafts
// (em dash, emoji, hashtag, an email's contact and subject, claims) and
// redrafts once; the saving agent can only create items, in REVIEW.
func TestDrafterTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "drafter")
	assert.Equal(t, int32(2), seed.Version, "a SEED row of v1 is refreshed")
	for _, id := range []string{"draft", "redraft"} {
		for _, tool := range agentTools(t, nodes[id]) {
			assert.False(t, strings.HasPrefix(tool, "save_") || strings.HasPrefix(tool, "update_") || strings.HasPrefix(tool, "send_"), "%s may not write: %s", id, tool)
		}
	}
	assert.Equal(t, []string{"save_gtm_item", "update_gtm_campaign_step"}, agentTools(t, nodes["save"]))
	assert.Equal(t, map[string]any{"id": "", "status": "REVIEW"}, boundParams(nodes["save"], "save_gtm_item"))
	checks := nodes["check"]["outputs"].(map[string]any)["results"].(string)
	for _, s := range []string{"'—'", "an emoji", "inputs.hashtag_channels", "'COLD_OUTREACH'", "claims_checked"} {
		assert.Contains(t, checks, s)
	}
	assert.Contains(t, nodes["select"]["outputs"].(map[string]any)["drafts"], "inputs.channel_keys", "the workflow, not the model, keeps the channels asked for")
	assert.Contains(t, nodes["redraft"]["condition"], "size(r.violations) > 0")
	assert.Equal(t, nodes["redraft"]["condition"], nodes["recheck"]["condition"])
}

func TestDrafterRedraftChannelIdentity(t *testing.T) {
	_, nodes := seedNodes(t, "drafter")
	for _, tc := range []struct {
		name, channelKey, channelID string
		allowed                     []string
		want                        int
	}{
		{"same channel", "allowed", "channel-1", []string{"allowed"}, 1},
		{"excluded channel", "excluded", "channel-2", []string{"allowed"}, 0},
		{"changed id", "allowed", "channel-2", []string{"allowed"}, 0},
		{"changed allowed channel", "other", "channel-2", []string{"allowed", "other"}, 0},
		{"unfiltered still preserves identity", "other", "channel-2", []string{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := map[string]any{"key": "draft-1", "channel_key": "allowed", "channel_id": "channel-1", "title": "Title", "body_md": "Bad — body", "claims_checked": true}
			redraft := map[string]any{"key": "draft-1", "channel_key": tc.channelKey, "channel_id": tc.channelID, "title": "Title", "body_md": "Fixed body", "claims_checked": true}
			ctx := &wfcel.NodeResolutionContext{
				Inputs: map[string]any{"channel_keys": tc.allowed, "hashtag_channels": []string{}},
				Nodes:  map[string]any{"select": map[string]any{"drafts": []any{original}}},
			}
			checked, err := wfcel.EvaluateTemplate(nodes["check"]["outputs"].(map[string]any)["results"].(string), ctx)
			require.NoError(t, err)
			ctx.Nodes["check"] = map[string]any{"results": checked}
			ctx.Nodes["redraft"] = map[string]any{"completed": true, "response": map[string]any{"drafts": []any{redraft}}}
			rechecked, err := wfcel.EvaluateTemplate(nodes["recheck"]["outputs"].(map[string]any)["results"].(string), ctx)
			require.NoError(t, err)
			ctx.Nodes["recheck"] = map[string]any{"results": rechecked}
			passed, err := wfcel.EvaluateTemplate(nodes["final"]["outputs"].(map[string]any)["passed"].(string), ctx)
			require.NoError(t, err)
			assert.Len(t, passed, tc.want)
		})
	}
}

func TestVideoShotlistTemplate(t *testing.T) {
	_, nodes := seedNodes(t, "video-shotlist")
	assert.Equal(t, []string{"get_gtm_campaign_brief", "list_gtm_calendar", "get_gtm_drafting_brief", "check_gtm_claims", "save_gtm_item"}, agentTools(t, nodes["agent"]))
	assert.Equal(t, map[string]any{"status": "REVIEW"}, boundParams(nodes["agent"], "save_gtm_item"))
	args := nodes["agent"]["args"].(map[string]any)
	assert.Equal(t, "submit_result", args["response_tool_name"])
	assert.Equal(t, "object", args["response_schema"].(map[string]any)["type"])
	assert.Equal(t, []any{"summary"}, args["response_schema"].(map[string]any)["required"])
}

// Fundraising research: the web step has only websearch and fetch and never
// the private brief; every quote is checked against the page fetched with
// no redirect; records join no campaign.
func TestFundraisingResearchTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "fundraising-research")
	assert.Equal(t, []string{"websearch", "fetch"}, agentTools(t, nodes["research"]))
	research := nodes["research"]["thread"].(map[string]any)["inject"].(map[string]any)["content"].(string)
	assert.NotContains(t, research, "brief")
	assert.Contains(t, research, "exact RAW SOURCE excerpts")
	assert.Equal(t, map[string]any{"format": "html"}, boundParams(nodes["research"], "fetch"))
	verify := nodes["verify"]["inline"].(map[string]any)["nodes"].([]any)
	fetch := verify[0].(map[string]any)
	assert.Equal(t, "http/request@1", fetch["uses"])
	assert.NotContains(t, fetch, "connection")
	assert.Equal(t, false, fetch["with"].(map[string]any)["follow_redirects"])
	assert.Contains(t, verify[1].(map[string]any)["outputs"].(map[string]any)["valid"], "page.contains(quote)")
	assert.Equal(t, []string{"get_gtm_campaign_brief", "list_gtm_prospects", "save_gtm_prospect"}, agentTools(t, nodes["record"]))
	assert.Equal(t, map[string]any{"campaign_id": ""}, boundParams(nodes["record"], "save_gtm_prospect"))
	assert.Contains(t, seed.Definition, "segment fundraising")
	assert.NotContains(t, seed.Definition, "triggers:", "run by hand")
}

func TestFundraisingRawSourceQuoteGate(t *testing.T) {
	_, nodes := seedNodes(t, "fundraising-research")
	verify := nodes["verify"]["inline"].(map[string]any)["nodes"].([]any)
	gate := verify[1].(map[string]any)["outputs"].(map[string]any)["valid"].(string)
	// Research is bound to format html. The source excerpts preserve markup
	// and entities rather than reconstructing visible text from raw HTML.
	page := `<html><body><p>Acme supports <strong>early stage</strong> founders &amp; teams.</p><p>Teams &amp; founders worldwide.</p><p>Apply <em>before June</em>.</p></body></html>`
	for _, tc := range []struct {
		name, quote, eligibility, deadline string
		want                               bool
	}{
		{"inline tags and entities", `Acme supports <strong>early stage</strong> founders &amp; teams.`, "Teams &amp; founders worldwide.", "Apply <em>before June</em>.", true},
		{"fabricated quote", "Acme guarantees funding to all founders.", "unknown", "unknown", false},
		{"fabricated eligibility", `Acme supports <strong>early stage</strong> founders &amp; teams.`, "All teams qualify.", "unknown", false},
		{"fabricated deadline", `Acme supports <strong>early stage</strong> founders &amp; teams.`, "unknown", "Apply tomorrow.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := map[string]any{"name": "Acme", "quote": tc.quote, "eligibility": tc.eligibility, "deadline_wording": tc.deadline}
			// Replace only the loop item reference to use the same dynamic data
			// in a node resolution context; evaluate the gate itself unchanged.
			ctx := &wfcel.NodeResolutionContext{
				Inputs: map[string]any{"candidate": candidate},
				Nodes:  map[string]any{"fetch_source": map[string]any{"is_error": false, "data": map[string]any{"status": 200, "text": page}}},
			}
			valid, err := wfcel.EvaluateTemplate(strings.ReplaceAll(gate, "iter.item", "inputs.candidate"), ctx)
			require.NoError(t, err)
			assert.Equal(t, tc.want, valid)
		})
	}
}

// Fundraising review saves only a DRAFT calendar item of format OTHER, and
// reports nothing from a partial read.
func TestFundraisingReviewTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "fundraising-review")
	assert.Equal(t, []string{"get_gtm_campaign_brief", "list_gtm_prospects", "list_gtm_calendar", "save_gtm_item"}, agentTools(t, nodes["review"]))
	assert.Equal(t, map[string]any{"id": "", "status": "DRAFT", "format": "OTHER"}, boundParams(nodes["review"], "save_gtm_item"))
	assert.Contains(t, seed.Definition, "nodes.review.response.complete == true")
	assert.Contains(t, seed.Definition, "segment fundraising")
}

// Growth review: analytics in, one review item in REVIEW out, the mode asked
// of the founder asynchronously, last week's answer read by its key.
func TestGrowthReviewTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "growth-review")
	assert.Equal(t, []string{"get_gtm_campaign_brief", "read_product_analytics", "list_gtm_calendar", "save_gtm_item"}, agentTools(t, nodes["review"]))
	assert.Equal(t, map[string]any{"id": "", "status": "REVIEW", "format": "OTHER"}, boundParams(nodes["review"], "save_gtm_item"))
	for _, id := range []string{"last_week", "ask"} {
		assert.Equal(t, "ask_question", nodes[id]["type"])
		args := nodes[id]["args"].(map[string]any)
		assert.Equal(t, true, args["async"], id)
		assert.True(t, strings.HasPrefix(args["key"].(string), "gtm-growth-review:{{ inputs.campaign_id }}:"), id)
	}
	assert.Equal(t, "get", nodes["last_week"]["args"].(map[string]any)["mode"])
	for _, s := range []string{"Fix:", "Activation:", "Retention:", "Market:", "Sell:", "Build:", "Small numbers", "Hysteresis"} {
		assert.Contains(t, seed.Definition, s)
	}
}

// The investor update: monthly on the 1st, in the org's timezone; GitHub
// read by one search action per repository and nothing else outward; the
// drafting agents cannot write; the saving agent creates and edits items
// only in REVIEW and in the campaign.
func TestInvestorUpdateTemplate(t *testing.T) {
	seed, nodes := seedNodes(t, "investor-update")
	assert.False(t, seed.NeedsMachine)
	var doc struct {
		Inputs   map[string]map[string]any `yaml:"inputs"`
		Triggers []map[string]any          `yaml:"triggers"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(seed.Definition), &doc))
	require.Len(t, doc.Triggers, 1)
	schedule := doc.Triggers[0]["schedule"].(map[string]any)
	assert.Equal(t, []any{"0 9 1 * *"}, schedule["cron"])
	assert.Equal(t, "America/New_York", schedule["timezone"])
	assert.Equal(t, "America/New_York", doc.Inputs["timezone"]["default"])
	for _, in := range []string{"campaign_id", "email_channel_id", "month", "repos", "recipient_statuses", "signup_event", "activation_event"} {
		assert.Contains(t, doc.Inputs, in)
	}
	assert.Equal(t, []any{}, doc.Inputs["repos"]["default"])

	for _, id := range []string{"draft", "redraft"} {
		assert.Equal(t, []string{"get_gtm_campaign_brief", "read_product_analytics", "list_gtm_campaigns", "list_gtm_prospects", "list_gtm_calendar", "check_gtm_claims"}, agentTools(t, nodes[id]), id)
	}
	assert.Equal(t, []string{"list_gtm_calendar", "save_gtm_item"}, agentTools(t, nodes["save"]))
	assert.Equal(t, map[string]any{"status": "REVIEW", "campaign_id": "{{ inputs.campaign_id }}"}, boundParams(nodes["save"], "save_gtm_item"))

	search := nodes["merged"]["inline"].(map[string]any)["nodes"].([]any)[0].(map[string]any)
	assert.Equal(t, "github/issue.search@1", search["uses"])
	assert.Equal(t, strings.Count(seed.Definition, "uses: "), 1, "the GitHub search is its only action")
	draft := nodes["draft"]["thread"].(map[string]any)["inject"].(map[string]any)["content"].(string)
	for _, s := range []string{"template active_users, period month", "template retention, period month", `"not measured this month"`, "Never estimate"} {
		assert.Contains(t, draft, s)
	}
}

// investorEval evaluates one compute output of the investor update.
func investorEval(t *testing.T, nodes map[string]map[string]any, node, output string, ctx *wfcel.NodeResolutionContext) any {
	t.Helper()
	v, err := wfcel.EvaluateTemplate(nodes[node]["outputs"].(map[string]any)[output].(string), ctx)
	require.NoError(t, err, "%s.%s", node, output)
	return v
}

// The month: the one before the run in the org's timezone, or the one
// asked for, with its window and the GitHub searches over it.
func TestInvestorUpdatePeriod(t *testing.T) {
	_, nodes := seedNodes(t, "investor-update")
	inputs := map[string]any{"campaign_id": "c1", "email_channel_id": "ch1", "month": "", "timezone": "America/New_York", "repos": []any{"acme/app", " acme/app", "bad repo", "acme/site"}}
	ctx := &wfcel.NodeResolutionContext{Inputs: inputs, Nodes: map[string]any{}}
	assert.Regexp(t, `^[0-9]{4}-(0[1-9]|1[0-2])$`, investorEval(t, nodes, "start", "month", ctx))
	assert.Equal(t, true, investorEval(t, nodes, "start", "ok", ctx))
	assert.Equal(t, []any{"acme/app", "acme/site"}, investorEval(t, nodes, "start", "repos", ctx))

	for _, tc := range []struct{ month, label, from, to, last, prev string }{
		{"2026-01", "January 2026", "2026-01-01", "2026-02-01", "2026-01-31", "2025-12-01"},
		{"2026-02", "February 2026", "2026-02-01", "2026-03-01", "2026-02-28", "2026-01-01"},
		{"2026-09", "September 2026", "2026-09-01", "2026-10-01", "2026-09-30", "2026-08-01"},
		{"2026-10", "October 2026", "2026-10-01", "2026-11-01", "2026-10-31", "2026-09-01"},
		{"2026-12", "December 2026", "2026-12-01", "2027-01-01", "2026-12-31", "2026-11-01"},
	} {
		t.Run(tc.month, func(t *testing.T) {
			ctx := &wfcel.NodeResolutionContext{Inputs: inputs, Nodes: map[string]any{"start": map[string]any{"month": tc.month, "repos": []any{"acme/app"}}}}
			assert.Equal(t, tc.label, investorEval(t, nodes, "period", "label", ctx))
			assert.Equal(t, tc.from, investorEval(t, nodes, "period", "from", ctx))
			assert.Equal(t, tc.to, investorEval(t, nodes, "period", "to", ctx))
			assert.Equal(t, tc.last, investorEval(t, nodes, "period", "last_day", ctx))
			assert.Equal(t, tc.prev, investorEval(t, nodes, "period", "prev_from", ctx))
			assert.Equal(t, []any{map[string]any{"repo": "acme/app", "q": "repo:acme/app is:pr is:merged merged:" + tc.from + ".." + tc.last}},
				investorEval(t, nodes, "period", "searches", ctx))
		})
	}

	for name, in := range map[string]map[string]any{
		"no campaign":  {"campaign_id": "", "email_channel_id": "ch1", "month": ""},
		"no channel":   {"campaign_id": "c1", "email_channel_id": " ", "month": ""},
		"a bad month":  {"campaign_id": "c1", "email_channel_id": "ch1", "month": "2026-13"},
		"a bad format": {"campaign_id": "c1", "email_channel_id": "ch1", "month": "Nov 2026"},
	} {
		ctx := &wfcel.NodeResolutionContext{Inputs: in, Nodes: map[string]any{}}
		assert.Equal(t, false, investorEval(t, nodes, "start", "ok", ctx), name)
	}
}

func TestInvestorUpdateAnalyticsWindows(t *testing.T) {
	_, nodes := seedNodes(t, "investor-update")
	for _, tc := range []struct{ month, zone, from, to, prev string }{
		{"2026-11", "America/New_York", "2026-11-01T00:00:00-04:00", "2026-12-01T00:00:00-05:00", "2026-10-01T00:00:00-04:00"},
		{"2026-03", "America/New_York", "2026-03-01T00:00:00-05:00", "2026-04-01T00:00:00-04:00", "2026-02-01T00:00:00-05:00"},
		{"2026-01", "Asia/Kolkata", "2026-01-01T00:00:00+05:30", "2026-02-01T00:00:00+05:30", "2025-12-01T00:00:00+05:30"},
	} {
		t.Run(tc.month+"/"+tc.zone, func(t *testing.T) {
			ctx := &wfcel.NodeResolutionContext{Inputs: map[string]any{"timezone": tc.zone}, Nodes: map[string]any{"start": map[string]any{"month": tc.month}}}
			assert.Equal(t, tc.from, investorEval(t, nodes, "period", "analytics_from", ctx))
			assert.Equal(t, tc.to, investorEval(t, nodes, "period", "analytics_to", ctx))
			assert.Equal(t, tc.prev, investorEval(t, nodes, "period", "analytics_prev_from", ctx))
		})
	}
	draft := nodes["draft"]["thread"].(map[string]any)["inject"].(map[string]any)["content"].(string)
	assert.Contains(t, draft, `from "{{ nodes.period.analytics_from }}" to "{{ nodes.period.analytics_to }}"`)
	assert.Contains(t, draft, `from "{{ nodes.period.analytics_prev_from }}" to "{{ nodes.period.analytics_from }}"`)
}

func investorUpdate() map[string]any {
	metric := func(key, value string, measured bool) map[string]any {
		return map[string]any{"key": key, "name": key, "measured": measured, "this_month": value, "last_month": "", "definition": "d | e", "source": "read_product_analytics " + key}
	}
	return map[string]any{
		"subject":          "Acme: November 2026 update",
		"opening_proposal": "A good month.",
		"highlights_md":    "- 40 active users",
		"metrics": []any{
			metric("mau", "40", true), metric("retention", "not measured this month", false),
			metric("signups", "12", true), metric("activation", "5 of 12", true),
		},
		"shipped_md":     "- Faster saves ([#1](https://github.com/acme/app/pull/1))",
		"gtm_md":         "- Launch campaign: 30 emails sent, 4 replies",
		"claims_checked": true,
		"recipients": []any{
			map[string]any{"contact_id": "p1", "name": "Ann Lee", "email": "ann@example.com", "status": "REPLIED", "suppressed": false, "first_line": "Thanks again for the intro last month."},
			map[string]any{"contact_id": "p2", "name": "Bo", "email": "bo@example.com", "status": "SENT", "suppressed": false, "first_line": "We met 3 times."},
			map[string]any{"contact_id": "p3", "name": "Cy", "email": "cy@example.com", "status": "NOT_A_FIT", "suppressed": false, "first_line": "Hi."},
			map[string]any{"contact_id": "p4", "name": "Di", "email": "di@example.com", "status": "SENT", "suppressed": true, "first_line": "Hi."},
			map[string]any{"contact_id": "p5", "name": "Ed", "email": "", "status": "SENT", "suppressed": false, "first_line": "Hi."},
			map[string]any{"contact_id": "p1", "name": "Ann Lee", "email": "ann@example.com", "status": "REPLIED", "suppressed": false, "first_line": "Repeat."},
		},
	}
}

// The workflow, not the model, checks the update: every metric once with
// its source, "not measured this month" for one not read, the subject's
// month, the claims check, no em dash.
func TestInvestorUpdateChecks(t *testing.T) {
	_, nodes := seedNodes(t, "investor-update")
	period := map[string]any{"label": "November 2026"}
	check := func(u map[string]any) []any {
		ctx := &wfcel.NodeResolutionContext{Inputs: map[string]any{}, Nodes: map[string]any{
			"period": period, "draft": map[string]any{"completed": true, "response": u}}}
		return investorEval(t, nodes, "check", "violations", ctx).([]any)
	}
	assert.Empty(t, check(investorUpdate()))
	for name, tc := range map[string]struct {
		edit func(u map[string]any)
		want string
	}{
		"an invented number": {func(u map[string]any) { u["metrics"].([]any)[1].(map[string]any)["this_month"] = "60%" }, "metric retention not measured"},
		"a missing metric":   {func(u map[string]any) { u["metrics"] = u["metrics"].([]any)[:3] }, "metric activation not given exactly once"},
		"no source":          {func(u map[string]any) { u["metrics"].([]any)[0].(map[string]any)["source"] = " " }, "metric mau with no name or no source"},
		"measured, no value": {func(u map[string]any) { u["metrics"].([]any)[2].(map[string]any)["this_month"] = "" }, "metric signups marked measured with no value"},
		"another month":      {func(u map[string]any) { u["subject"] = "Acme: October 2026 update" }, "a subject that does not name November 2026"},
		"an em dash":         {func(u map[string]any) { u["gtm_md"] = "- Launch — 30 emails" }, "an em dash"},
		"claims not checked": {func(u map[string]any) { u["claims_checked"] = false }, "claims not checked with check_gtm_claims"},
		"no shipped section": {func(u map[string]any) { u["shipped_md"] = "" }, "no Shipped section"},
	} {
		t.Run(name, func(t *testing.T) {
			u := investorUpdate()
			tc.edit(u)
			violations := check(u)
			require.NotEmpty(t, violations)
			assert.Contains(t, strings.Join(func() []string {
				var out []string
				for _, v := range violations {
					out = append(out, v.(string))
				}
				return out
			}(), "; "), tc.want)
		})
	}
}

// One EMAIL draft per eligible contact (status allowed, not suppressed,
// with an address, once), the same body with a personal first line (dropped
// when it holds a number), the founder's placeholders and the sources; and
// the record, titled by the month so a rerun finds it.
func TestInvestorUpdateDrafts(t *testing.T) {
	_, nodes := seedNodes(t, "investor-update")
	inputs := map[string]any{"campaign_id": "c1", "email_channel_id": "ch-investors", "recipient_statuses": []any{"NEW", "RESEARCHED", "DRAFTED", "SENT", "REPLIED", "MEETING"}, "max_recipients": 50}
	ctx := &wfcel.NodeResolutionContext{Inputs: inputs, Nodes: map[string]any{
		"period":  map[string]any{"label": "November 2026", "from": "2026-11-01", "last_day": "2026-11-30"},
		"final":   map[string]any{"ok": true, "update": investorUpdate()},
		"shipped": map[string]any{"repos": []any{map[string]any{"repo": "acme/app", "read": true, "total": 140, "prs": []any{}, "error": ""}, map[string]any{"repo": "acme/site", "read": false, "total": 0, "prs": []any{}, "error": "not_connected"}}},
	}}
	compose := map[string]any{}
	for _, out := range []string{"body", "sources", "eligible", "listed"} {
		compose[out] = investorEval(t, nodes, "compose", out, ctx)
	}
	ctx.Nodes["compose"] = compose
	body := compose["body"].(string)
	for _, s := range []string{"[FOUNDER: the one or two sentences", "Proposed: A good month.", "## Highlights", "| Metric | November 2026 | Month before | Definition |",
		"| mau | 40 | not measured | d / e |", "| retention | not measured this month |", "| Cash in bank / monthly net burn / runway (months) | [FOUNDER] |",
		"## Shipped", "## Go-to-market", "## Lowlights\n\n[FOUNDER:", "## Asks\n\n[FOUNDER:"} {
		assert.Contains(t, body, s)
	}
	sources := compose["sources"].(string)
	for _, s := range []string{"## Sources (delete this section before sending)", "- mau: read_product_analytics mau", "- Shipped, acme/app: 140 pull requests merged 2026-11-01 to 2026-11-30 (GitHub issue search; the first 100 were read)", "- Shipped, acme/site: not read (not_connected)"} {
		assert.Contains(t, sources, s)
	}
	assert.EqualValues(t, 5, compose["listed"])

	record := investorEval(t, nodes, "items", "record", ctx).(map[string]any)
	assert.Equal(t, "LONG_POST", record["format"])
	assert.Equal(t, "Investor update, November 2026", record["title"])
	assert.Contains(t, record["body_md"], body+sources)
	assert.Contains(t, record["body_md"], "Recipients: 2 of 5 contacts")

	emails := investorEval(t, nodes, "items", "emails", ctx).([]any)
	require.Len(t, emails, 2, "Cy is NOT_A_FIT, Di suppressed, Ed has no address, Ann once")
	ann, bo := emails[0].(map[string]any), emails[1].(map[string]any)
	for _, e := range emails {
		e := e.(map[string]any)
		assert.Equal(t, "EMAIL", e["format"])
		assert.Equal(t, "ch-investors", e["channel_id"])
		assert.Equal(t, "Acme: November 2026 update", e["email_subject"])
		assert.Contains(t, e["body_md"], body+sources)
		assert.True(t, strings.HasSuffix(e["body_md"].(string), "<!-- investor-update:c1:2026-11:"+e["contact_id"].(string)+" -->"))
	}
	assert.Equal(t, "p1", ann["contact_id"])
	assert.Equal(t, "Investor update, November 2026: p1", ann["title"])
	compose["eligible"].([]any)[0].(map[string]any)["name"] = "Anne Corrected"
	rerun := investorEval(t, nodes, "items", "emails", ctx).([]any)[0].(map[string]any)
	assert.Equal(t, ann["title"], rerun["title"], "renaming a contact must not change monthly identity")
	assert.Contains(t, rerun["body_md"], "<!-- investor-update:c1:2026-11:p1 -->")
	assert.True(t, strings.HasPrefix(rerun["body_md"].(string), "Hi Anne,"))
	save := nodes["save"]["thread"].(map[string]any)["inject"].(map[string]any)["content"].(string)
	assert.Contains(t, save, "including SENT")
	assert.Contains(t, save, "never create another for this identity")
	assert.Contains(t, save, "regardless of the recipient suffix")
	assert.Contains(t, save, "or its email_subject names")
	assert.True(t, strings.HasPrefix(ann["body_md"].(string), "Hi Ann,\n\nThanks again for the intro last month.\n\n[FOUNDER:"))
	assert.Equal(t, false, bo["personal_line"], "a personal line with a number is dropped")
	assert.True(t, strings.HasPrefix(bo["body_md"].(string), "Hi Bo,\n\n[FOUNDER:"))

	inputs["max_recipients"] = 1
	assert.Len(t, investorEval(t, nodes, "compose", "eligible", ctx), 1)
}
