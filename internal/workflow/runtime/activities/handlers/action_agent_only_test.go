// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/toolinput"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A Google Drive-style mcp manifest: search_files is derived from its
// snapshot, so it is an agent tool only (manifest.AgentOnly).
const agentOnlyDriveManifest = `
id: google_drive
version: 1
display_name: Google Drive
connection:
  base_url: https://drivemcp.example.com
  auth:
    - mcp_oauth:
        authorization_server: https://auth.example.com
        scopes: [openid]
  probe: { mcp_tool: search_files, external_id: response.id }
mcp:
  url: https://drivemcp.example.com/mcp/v1
  include: ["*"]
  snapshot: { $ref: mcp_tools.yaml }
`

const agentOnlyDriveSnapshot = `
- name: search_files
  title: Search files
  description: Search the files.
  input_schema: { type: object, properties: { query: { type: string } } }
  annotations: { read_only_hint: true }
`

func agentOnlyDriveCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	ms, err := manifest.LoadFS(fstest.MapFS{
		"google_drive/manifest.yaml":  {Data: []byte(agentOnlyDriveManifest)},
		"google_drive/mcp_tools.yaml": {Data: []byte(agentOnlyDriveSnapshot)},
	}, manifest.TrustCurated)
	require.NoError(t, err)
	return catalog.New(ms)
}

func requireAgentOnlyRefusal(t *testing.T, err error, want string) {
	t.Helper()
	require.Error(t, err)
	var appErr *temporal.ApplicationError
	require.True(t, errors.As(err, &appErr), "want a temporal application error, got %T: %v", err, err)
	assert.Equal(t, activitytypes.StepConfigFailedErrType, appErr.Type())
	assert.True(t, appErr.NonRetryable(), "no retry can make an agent tool a step")
	assert.Equal(t, temporal.ApplicationErrorCategoryBenign, appErr.Category())
	assert.Contains(t, appErr.Message(), want)
}

// The action activity is the backstop for a workflow validation never saw
// (saved before its integration moved to MCP): it refuses an agent-only action
// before resolving a credential or calling anything.
func TestActionNodeRefusesAgentOnlyAction(t *testing.T) {
	t.Parallel()

	a := NewActionActivityWith(agentOnlyDriveCatalog(t), httpaction.NewRunner(netguard.New()), staticCred{id: "conn", secret: "s"})
	_, err := a.Execute(context.Background(), activitytypes.ActivityInput{
		Runtime: activitytypes.RuntimeContext{WorkflowID: "run-1", StepID: "find"},
		Node: &reliantv1.Node{Id: "find", Type: "action", Args: &reliantv1.Node_Action{Action: &reliantv1.ActionArgs{
			Uses: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "google_drive/search_files@1"}},
		}}},
	})
	requireAgentOnlyRefusal(t, err, "action node find: google_drive/search_files@1 is an agent tool from Google Drive's MCP server and can't be used as a workflow step; give an agent node the google_drive__search_files tool instead")
}

// A tool node naming an agent-only integration tool is refused with the same
// message, ahead of the generic opt-in refusal.
func TestInvokeToolRefusesAgentOnlyTool(t *testing.T) {
	t.Parallel()

	activity := &InvokeToolActivity{catalog: agentOnlyDriveCatalog(t)}
	_, err := activity.Execute(context.Background(), activitytypes.ActivityInput{
		Runtime: activitytypes.RuntimeContext{StepID: "find"},
		Node: &reliantv1.Node{Id: "find", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
			Tool: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "google_drive__search_files"}},
		}}},
	})
	requireAgentOnlyRefusal(t, err, "invoke_tool node find: google_drive__search_files is an agent tool from Google Drive's MCP server and can't be used as a workflow step")
}

// A paused call's input_required (and the request_state inside it) never
// reaches nodes.<id>.data; the rest of the metadata does.
func TestStructuredToolDataStripsInputRequired(t *testing.T) {
	t.Parallel()

	metadata := `{"file_id":"f1","` + toolinput.MetadataKey + `":{"request_state":"mcp1.abc.vendor","key":"approval_choice"}}`
	data := structuredToolData(metadata)
	require.NotNil(t, data)
	_, leaked := data.GetFields()[toolinput.MetadataKey]
	assert.False(t, leaked, "input_required must be stripped from node output")
	assert.Equal(t, "f1", data.GetFields()["file_id"].GetStringValue())
}
