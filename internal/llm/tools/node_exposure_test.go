// Copyright (c) 2025 Reliant Labs
package tools

import (
	"sort"
	"testing"

	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// TestNodeExposureIsOptIn pins the property the whole mechanism exists for:
// exposure is DECLARED, not derived from the tool registry. If someone ever
// "helpfully" exposes every registered tool, this fails.
func TestNodeExposureIsOptIn(t *testing.T) {
	if !IsNodeExposedTool(ToolGenerateImage) {
		t.Fatalf("generate_image should be node-exposed")
	}

	// Conversational affordances. Each answers a question an agent asks
	// itself mid-turn; none is a step a human would draw on a graph.
	conversationalOnly := []string{ToolShellOutput, ToolSpawnStatus, ToolLoadTool}
	for _, name := range conversationalOnly {
		if IsNodeExposedTool(name) {
			t.Errorf("%s must NOT be node-exposed: it is a conversational affordance, and a node palette full of them is worse than none", name)
		}
	}

	// The opt-in set must stay far smaller than the registry. A palette that
	// approaches the registry's size has stopped being curated.
	registrySize := len(GetToolRegistry())
	exposedSize := len(NodeExposedTools())
	if exposedSize >= registrySize {
		t.Fatalf("node-exposed tools (%d) should be a small subset of the registry (%d)", exposedSize, registrySize)
	}
}

// TestNodeOutputSchemaReflectsToolOutput verifies the typing substrate: a
// node-exposed tool's structured output fields are recoverable as a JSON
// schema, which is what makes nodes.<id>.data.<field> checkable without
// declaring a proto message per tool.
func TestNodeOutputSchemaReflectsToolOutput(t *testing.T) {
	schema := NodeOutputSchema(ToolGenerateImage)
	if schema == nil {
		t.Fatal("expected an output schema for generate_image")
	}
	if schema.Properties == nil {
		t.Fatal("expected reflected properties on generate_image's output schema")
	}

	// These are GenerateImageOutput's json tags. They are what a downstream
	// node references.
	for _, field := range []string{"attachment_id", "filename", "mime_type", "size", "model", "saved_to", "revised_prompt"} {
		if _, ok := schema.Properties.Get(field); !ok {
			t.Errorf("output schema missing field %q", field)
		}
	}

	// A field the tool does not produce must NOT be present — a schema that
	// admitted anything would type-check typos as valid.
	if _, ok := schema.Properties.Get("attachment_ids"); ok {
		t.Error("output schema should not contain 'attachment_ids'; the tool returns a single attachment_id")
	}
}

// TestRunToolsAreNodeExposed pins the run steps an automation draws: list the
// owner's runs, read one's state, message it, and (behind an approval node)
// start a new one. Their structured output is what the next node routes on
// (runs[].state, waiting; delivered; the started run's id).
func TestRunToolsAreNodeExposed(t *testing.T) {
	for tool, fields := range map[string][]string{
		ToolListRuns:  {"runs"},
		ToolListInbox: {"items", "total"},
		ToolGetRun:    {"run_id", "state", "waiting", "last_active_at", "working_threads"},
		ToolSendToRun: {"run_id", "delivered", "state", "message_id"},
		ToolStartRun:  {"run_id", "chat_id", "temporal_run_id", "already_started"},
	} {
		if !IsNodeExposedTool(tool) {
			t.Fatalf("%s should be node-exposed", tool)
		}
		schema := NodeOutputSchema(tool)
		if schema == nil || schema.Properties == nil {
			t.Fatalf("expected an output schema for %s", tool)
		}
		for _, field := range fields {
			if _, ok := schema.Properties.Get(field); !ok {
				t.Errorf("%s output schema missing field %q", tool, field)
			}
		}
	}
	// list_runs' entries carry what a digest routes on.
	runs, ok := NodeOutputSchema(ToolListRuns).Properties.Get("runs")
	if !ok || runs.Items == nil || runs.Items.Properties == nil {
		t.Fatalf("list_runs' output schema must type its runs, got %+v", runs)
	}
	for _, field := range []string{"run_id", "title", "workflow", "state", "waiting", "last_active_at",
		"created_at", "ended_at", "failure", "trigger_id", "trigger_name"} {
		if _, ok := runs.Items.Properties.Get(field); !ok {
			t.Errorf("list_runs output schema missing runs[].%s", field)
		}
	}
	// list_inbox's items carry what the digest says about each.
	items, ok := NodeOutputSchema(ToolListInbox).Properties.Get("items")
	if !ok || items.Items == nil || items.Items.Properties == nil {
		t.Fatalf("list_inbox's output schema must type its items, got %+v", items)
	}
	for _, field := range []string{"item_id", "kind", "chat_id", "chat_title", "project_id", "project_name", "trigger_name",
		"waiting_since", "title", "options", "recommended", "task", "blocking"} {
		if _, ok := items.Items.Properties.Get(field); !ok {
			t.Errorf("list_inbox output schema missing items[].%s", field)
		}
	}
	// control_run stops or resumes the owner's work; it stays agent-only.
	for _, tool := range []string{ToolControlRun} {
		if IsNodeExposedTool(tool) {
			t.Errorf("%s must not be node-exposed", tool)
		}
	}
}

// TestNodeOutputSchemaAbsentForUnexposedTool ensures the schema lookup follows
// the opt-in rather than the registry.
func TestNodeOutputSchemaAbsentForUnexposedTool(t *testing.T) {
	if schema := NodeOutputSchema(ToolShellOutput); schema != nil {
		t.Fatalf("expected no output schema for the unexposed tool shell_output, got %+v", schema)
	}
	if schema := NodeOutputSchema("no_such_tool"); schema != nil {
		t.Fatalf("expected no output schema for an unknown tool, got %+v", schema)
	}
}

// TestNodeExposedToolsAreRegisteredTools guards against an entry that names a
// tool nobody can run — an opt-in for a tool that does not exist would produce
// a palette entry that always fails at execution.
func TestNodeExposedToolsAreRegisteredTools(t *testing.T) {
	registered := make(map[string]bool)
	for _, def := range GetToolRegistry() {
		registered[def.Name] = true
	}
	for _, exposure := range NodeExposedTools() {
		if !registered[exposure.Tool] {
			t.Errorf("node-exposed tool %q is not in the tool registry", exposure.Tool)
		}
		if exposure.OutputType == nil {
			t.Errorf("node-exposed tool %q declares no output type, so its fields cannot be type-checked", exposure.Tool)
		}
	}
}

// TestNodeExposedToolNamesMatchTable holds the workflow validator's copy of
// the opt-in (names.NodeExposedToolNames) equal to the table here. A tool in
// one and not the other is either rejected at save time and runnable, or
// accepted at save time and refused on every attempt.
func TestNodeExposedToolNamesMatchTable(t *testing.T) {
	var table []string
	for _, exposure := range NodeExposedTools() {
		table = append(table, exposure.Tool)
	}
	mirror := append([]string(nil), names.NodeExposedToolNames...)
	sort.Strings(mirror)
	if len(table) != len(mirror) {
		t.Fatalf("names.NodeExposedToolNames = %v, node_exposure.go exposes %v", mirror, table)
	}
	for i := range table {
		if table[i] != mirror[i] {
			t.Fatalf("names.NodeExposedToolNames = %v, node_exposure.go exposes %v", mirror, table)
		}
	}
}

// TestReportBugIsNodeExposed pins report_bug as a step an automation may draw
// (control-plane main-red-fix's infra_bug node), with the report id its
// output carries.
func TestReportBugIsNodeExposed(t *testing.T) {
	if !IsNodeExposedTool(ToolReportBug) {
		t.Fatalf("%s should be node-exposed", ToolReportBug)
	}
	schema := NodeOutputSchema(ToolReportBug)
	if schema == nil || schema.Properties == nil {
		t.Fatalf("expected an output schema for %s", ToolReportBug)
	}
	for _, field := range []string{"report_id", "duplicate", "rate_limited"} {
		if _, ok := schema.Properties.Get(field); !ok {
			t.Errorf("%s output schema missing field %q", ToolReportBug, field)
		}
	}
}
