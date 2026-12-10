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

// The CRM sync's seed: no model and no machine; no secrets block and no
// Authorization header, because every request to the literal Attio origin
// goes through the connection the crm_connection input names; no other step
// names a connection; redirects off; the GTM steps are its tools.
func TestCRMSyncTemplate(t *testing.T) {
	var seed gtm.DefaultWorkflowTemplate
	for _, d := range gtm.DefaultWorkflowTemplates() {
		if d.Key == "crm-sync" {
			seed = d
		}
	}
	require.Equal(t, "crm-sync", seed.Key)
	assert.Equal(t, int32(6), seed.Version)
	assert.False(t, seed.NeedsMachine)
	assert.False(t, seed.NeedsMCP)
	assert.Equal(t, []string{"ack_gtm_crm_sync", "list_gtm_crm_outbox", "plan_gtm_crm_setup", "resolve_gtm_crm_stage"}, gtm.RequiredTools(seed.Definition))
	for _, s := range []string{"record_permission:read-write", "object_configuration:read-write", "note:read-write", "user_management:read",
		"Settings → Connections", "HTTP API key connection", "api.attio.com", "an org owner or admin grants it", "an agent never creates the connection or grants it",
		// The rollout check and the rollback.
		"single test contact", "turn the workflow and the CRM connector off", "revoke the grant"} {
		assert.Contains(t, seed.DescriptionMD, s)
	}
	for _, gone := range []string{"ATTIO_SECRET", "secret allow", "secret deny", "control-plane"} {
		assert.NotContains(t, seed.DescriptionMD, gone)
		assert.NotContains(t, seed.Definition, gone)
	}
	assert.NotContains(t, seed.Definition, "secrets.", "no secret reference")
	assert.NotContains(t, seed.Definition, "Authorization")

	var doc map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(seed.Definition), &doc))
	assert.Equal(t, "gtm-crm-sync", doc["name"])
	assert.NotContains(t, doc, "secrets", "the key lives in the connection, not a hosted secret")
	inputs := doc["inputs"].(map[string]any)
	assert.Contains(t, inputs, "owner_email")
	// A default of '' keeps the cron trigger from warning that it maps no
	// crm_connection.
	assert.Equal(t, map[string]any{
		"type": "string", "default": "",
		"description": "Id of the org's Attio connection (Settings → Connections)",
	}, inputs["crm_connection"])
	assert.NotContains(t, seed.Definition, "builtin://agent", "no model")

	// Every request: http/request@1, the literal origin plus a rendered
	// path, no redirect followed, the connection the input names, no
	// header; and no other node names a connection.
	actions := 0
	var visit func(nodes []any)
	visit = func(nodes []any) {
		for _, n := range nodes {
			node := n.(map[string]any)
			if inline, ok := node["inline"].(map[string]any); ok {
				visit(inline["nodes"].([]any))
			}
			id := node["id"]
			if node["type"] != "action" {
				assert.NotContains(t, node, "connection", "only the Attio requests name a connection: %v", id)
				continue
			}
			actions++
			assert.Equal(t, "http/request@1", node["uses"], id)
			with := node["with"].(map[string]any)
			url := with["url"].(string)
			assert.True(t, strings.HasPrefix(url, "https://api.attio.com/v2{{ "), "%v: %s", id, url)
			assert.Equal(t, 1, strings.Count(url, "{{"), "%v: one rendered path, after the literal origin", id)
			assert.Equal(t, false, with["follow_redirects"], id)
			// A 2xx that is not JSON fails the step (FAILED, an attempt),
			// never a null answer acknowledged DONE.
			assert.Equal(t, "json", with["response_format"], id)
			assert.Equal(t, "{{ inputs.crm_connection }}", node["connection"], id)
			assert.NotContains(t, with, "headers", "the connection supplies the credential: %v", id)
			assert.NotContains(t, with, "connection", "the connection is the node's, not a parameter: %v", id)
		}
	}
	visit(doc["nodes"].([]any))
	assert.Equal(t, 7, actions, "statuses, members, create, statuses again, call, read, write")

	// Every setup call passes the input, so setup can check it.
	for _, n := range doc["nodes"].([]any) {
		node := n.(map[string]any)
		if node["type"] == "invoke_tool" && node["tool"] == "plan_gtm_crm_setup" {
			assert.Equal(t, "{{ inputs.crm_connection }}", node["params"].(map[string]any)["crm_connection"], node["id"])
		}
	}

	// The template stays valid with the connection set to an id.
	withID := strings.Replace(seed.Definition, "    default: ''\n    description: \"Id of the org's Attio", "    default: conn_123\n    description: \"Id of the org's Attio", 1)
	require.NotEqual(t, seed.Definition, withID)
	result, err := v2.ValidateYAMLResult([]byte(withID), nil)
	require.NoError(t, err)
	for _, e := range result.Errors() {
		t.Errorf("%v: %s", e.Path, e.Message)
	}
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
