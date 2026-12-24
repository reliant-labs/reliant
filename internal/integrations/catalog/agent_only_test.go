package catalog

import (
	"errors"
	"strconv"
	"testing"
	"testing/fstest"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// agentOnlyManifest is a Drive-style mcp manifest: search_files is derived
// from the snapshot (agent-only); files.read is a hand-written go:mcp action,
// which a workflow step may use.
const agentOnlyManifest = `
id: drive_fixture
version: 1
display_name: Drive Fixture
connection:
  base_url: https://mcp.example.com
  auth:
    - mcp_oauth:
        authorization_server: https://auth.example.com
        scopes: [openid]
  probe: { mcp_tool: read_file, external_id: response.id }
actions:
  - id: files.read
    display_name: Read a file
    summary: Read a file.
    placement: server
    executor: go:mcp
    mcp_tool: read_file
    params: { type: object, properties: { id: { type: string } } }
mcp:
  url: https://mcp.example.com/mcp
  include: [search_files]
  snapshot: { $ref: mcp_tools.yaml }
`

const agentOnlySnapshot = `
- name: search_files
  title: Search files
  description: Search the files.
  input_schema: { type: object, properties: { query: { type: string } } }
  annotations: { read_only_hint: true }
- name: read_file
  title: Read file
  description: Read a file.
  input_schema: { type: object, properties: { id: { type: string } } }
  annotations: { read_only_hint: true }
`

func agentOnlyCatalog(t *testing.T) *Catalog {
	t.Helper()
	ms, err := manifest.LoadFS(fstest.MapFS{
		"drive_fixture/manifest.yaml":  {Data: []byte(agentOnlyManifest)},
		"drive_fixture/mcp_tools.yaml": {Data: []byte(agentOnlySnapshot)},
	}, manifest.TrustCurated)
	if err != nil {
		t.Fatalf("LoadFS: %v", err)
	}
	return New(ms)
}

func TestResolveStepRefusesAgentOnlyAction(t *testing.T) {
	c := agentOnlyCatalog(t)

	// Resolve still finds it: the agent tool layer and the executor need it.
	if _, err := c.Resolve("drive_fixture/search_files@1"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	_, err := c.ResolveStep("drive_fixture/search_files@1")
	var agentOnly *AgentOnlyError
	if !errors.As(err, &agentOnly) {
		t.Fatalf("ResolveStep error = %v, want *AgentOnlyError", err)
	}
	want := "drive_fixture/search_files@1 is an agent tool from Drive Fixture's MCP server and can't be used as a workflow step; give an agent node the drive_fixture__search_files tool instead"
	if err.Error() != want {
		t.Errorf("message:\n got %q\nwant %q", err.Error(), want)
	}

	// A hand-written go:mcp action is a step like any other.
	if _, err := c.ResolveStep("drive_fixture/files.read@1"); err != nil {
		t.Errorf("hand-written action refused: %v", err)
	}
	// Ordinary resolution errors pass through unchanged.
	if _, err := c.ResolveStep("drive_fixture/nope@1"); err == nil || errors.As(err, &agentOnly) {
		t.Errorf("unknown action: err = %v", err)
	}
}

func TestAgentOnlyToolByName(t *testing.T) {
	c := agentOnlyCatalog(t)

	refusal, ok := c.AgentOnlyTool("drive_fixture__search_files")
	if !ok {
		t.Fatal("drive_fixture__search_files not reported agent-only")
	}
	want := "drive_fixture__search_files is an agent tool from Drive Fixture's MCP server and can't be used as a workflow step; give it to an agent node's tools instead"
	if refusal.Error() != want {
		t.Errorf("message:\n got %q\nwant %q", refusal.Error(), want)
	}
	for _, name := range []string{"drive_fixture__files_read", "generate_image"} {
		if _, ok := c.AgentOnlyTool(name); ok {
			t.Errorf("%s reported agent-only", name)
		}
	}
}

// scanAgentOnlyTool is AgentOnlyTool's rule, read off the manifests: the first
// agent-only action, in catalog order, whose agent tool has the name.
func scanAgentOnlyTool(c *Catalog, tool string) (*reliantv1.IntegrationManifest, *reliantv1.ActionSpec) {
	for _, m := range c.Manifests() {
		for _, a := range m.GetActions() {
			if manifest.AgentOnly(m, a) && manifest.ToolName(m, a) == tool {
				return m, a
			}
		}
	}
	return nil, nil
}

// The index answers as a scan of the manifests does, for every action's tool
// name in the builtin catalog and for names no action has.
func TestAgentOnlyToolMatchesManifestScan(t *testing.T) {
	c := MustBuiltin()
	names := map[string]bool{"": true, "shell": true, "google_drive__no_such_tool": true}
	for _, m := range c.Manifests() {
		for _, a := range m.GetActions() {
			names[manifest.ToolName(m, a)] = true
		}
	}
	refused := 0
	for name := range names {
		m, a := scanAgentOnlyTool(c, name)
		refusal, ok := c.AgentOnlyTool(name)
		if ok != (a != nil) {
			t.Errorf("AgentOnlyTool(%q) = %v, the scan says %v", name, ok, a != nil)
			continue
		}
		if !ok {
			continue
		}
		refused++
		if refusal.Ref != name || refusal.Action.Manifest != m || refusal.Action.Spec != a {
			t.Errorf("AgentOnlyTool(%q) = %s/%s for ref %q, the scan found %s/%s", name,
				refusal.Action.Manifest.GetId(), refusal.Action.Spec.GetId(), refusal.Ref, m.GetId(), a.GetId())
		}
	}
	if refused == 0 || refused == len(names) {
		t.Errorf("%d of %d names refused; the comparison needs both kinds", refused, len(names))
	}
}

// Two integrations whose agent tools share a name: the first one keeps it.
func TestAgentOnlyToolFirstActionKeepsName(t *testing.T) {
	first := agentOnlyCatalog(t).Manifests()
	second := agentOnlyCatalog(t).Manifests()
	second[0].DisplayName = "Second Fixture"
	c := New(append(append([]*reliantv1.IntegrationManifest{}, first...), second...))

	refusal, ok := c.AgentOnlyTool("drive_fixture__search_files")
	if !ok {
		t.Fatal("drive_fixture__search_files not reported agent-only")
	}
	if refusal.Action.Manifest != first[0] {
		t.Errorf("refusal is from %q, want the first manifest", refusal.Action.Manifest.GetDisplayName())
	}
}

// One lookup of a name that is not agent-only, as validation makes for most
// tool nodes.
func BenchmarkAgentOnlyTool(b *testing.B) {
	c := MustBuiltin()
	b.ReportAllocs()
	for b.Loop() {
		c.AgentOnlyTool("generate_image")
	}
}

// Every tool of the Google products on Google's MCP servers is an agent tool
// only, refused by name as a workflow step with the product's display name.
func TestBuiltinGoogleMcpProductsAreAgentOnly(t *testing.T) {
	c := MustBuiltin()
	for _, id := range []string{"google_drive", "google_docs", "google_slides", "google_tasks", "google_chat"} {
		m, err := c.Manifest(id, 1)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if len(m.GetActions()) == 0 {
			t.Errorf("%s has no actions", id)
		}
		for _, a := range m.GetActions() {
			name := manifest.ToolName(m, a)
			refusal, ok := c.AgentOnlyTool(name)
			if !ok {
				t.Errorf("%s not reported agent-only", name)
				continue
			}
			want := name + " is an agent tool from " + m.GetDisplayName() + "'s MCP server and can't be used as a workflow step; give it to an agent node's tools instead"
			if refusal.Error() != want {
				t.Errorf("message:\n got %q\nwant %q", refusal.Error(), want)
			}
		}
	}
}

// No embedded workflow-usable action becomes agent-only by accident: every
// agent-only action in the builtin catalog is MCP-derived by definition, and
// ResolveStep accepts every other one.
func TestBuiltinResolveStepAcceptsNonAgentOnly(t *testing.T) {
	c := MustBuiltin()
	for _, m := range c.Manifests() {
		for _, a := range m.GetActions() {
			uses := m.GetId() + "/" + a.GetId() + "@" + strconv.Itoa(int(m.GetVersion()))
			_, err := c.ResolveStep(uses)
			if manifest.AgentOnly(m, a) {
				if err == nil {
					t.Errorf("%s: agent-only action accepted as a step", uses)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: %v", uses, err)
			}
		}
	}
}
