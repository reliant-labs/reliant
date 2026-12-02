package validation

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	structpb "google.golang.org/protobuf/types/known/structpb"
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

// withAgentOnlyCatalog makes validation resolve uses against the builtin
// catalog plus the Drive fixture for the rest of the test.
func withAgentOnlyCatalog(t *testing.T) {
	t.Helper()
	ms, err := manifest.LoadFS(fstest.MapFS{
		"google_drive/manifest.yaml":  {Data: []byte(agentOnlyDriveManifest)},
		"google_drive/mcp_tools.yaml": {Data: []byte(agentOnlyDriveSnapshot)},
	}, manifest.TrustCurated)
	if err != nil {
		t.Fatalf("LoadFS: %v", err)
	}
	c := catalog.New(append(append(ms[:0:0], catalog.MustBuiltin().Manifests()...), ms...))
	prev := integrationCatalog
	integrationCatalog = func() *catalog.Catalog { return c }
	t.Cleanup(func() { integrationCatalog = prev })
}

func TestActionNodeRefusesAgentOnlyAction(t *testing.T) {
	withAgentOnlyCatalog(t)
	r := StaticAnalysis(actionWorkflow("google_drive/search_files@1", map[string]*structpb.Value{"query": structpb.NewStringValue("q")}), nil)
	want := "google_drive/search_files@1 is an agent tool from Google Drive's MCP server and can't be used as a workflow step; give an agent node the google_drive__search_files tool instead"
	if !strings.Contains(errorsText(r), want) {
		t.Fatalf("want the agent-only refusal, got: %s", errorsText(r))
	}
	// Other actions still validate beside it.
	if r := StaticAnalysis(actionWorkflow("http/request@1", map[string]*structpb.Value{"url": structpb.NewStringValue("https://example.com")}), nil); r.HasErrors() {
		t.Fatalf("valid action node rejected: %s", errorsText(r))
	}
}

func TestInvokeToolNodeRefusesAgentOnlyTool(t *testing.T) {
	withAgentOnlyCatalog(t)
	errs := computeFindings(t, invokeToolWorkflow("google_drive__search_files"))
	if !hasFinding(errs, "google_drive__search_files is an agent tool from Google Drive's MCP server and can't be used as a workflow step") {
		t.Fatalf("want the agent-only refusal: %v", messages(errs))
	}
	if hasFinding(errs, "cannot run as an invoke_tool node") {
		t.Errorf("the generic opt-in refusal should give way to the agent-only one: %v", messages(errs))
	}
}
