// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
