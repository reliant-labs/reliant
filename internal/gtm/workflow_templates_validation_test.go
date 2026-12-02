// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/gtm"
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
		"dedicated test org and CRM workspace", "one scheduled run (15 minutes)",
		"intended active CRM member", "all mapped deal stages exist", "activity and deal stage in CRM",
		"each canary outbox row is DONE", "credential non-disclosure", "cancel active runs",
		"revoke the workflow's ATTIO_SECRET access", "Reconcile CRM against the recorded baseline",
		"Do not blindly replay DONE rows"} {
		assert.Contains(t, seed.DescriptionMD, s)
	}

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
