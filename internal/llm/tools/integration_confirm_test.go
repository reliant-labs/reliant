// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

const confirmManifest = `
id: crm
version: 1
display_name: CRM
connection:
  base_url: https://api.crm.example.com
  auth:
    - api_key: { in: header, name: X-Key }
actions:
  - id: create_note
    display_name: Create note
    placement: server
    mutates: true
    confirm: always
    executor: go:crm.create_note
    tool: { expose: true }
    params:
      type: object
      required: [text]
      properties: { text: { type: string } }
  - id: search
    display_name: Search
    placement: server
    executor: go:crm.search
    tool: { expose: true }
    params:
      type: object
      properties: { q: { type: string } }
`

// confirmFixture is the CRM manifest's tools behind a runner whose executors
// record their calls and the resume their ctx carries.
type confirmFixture struct {
	confirming, plain Tool
	creds             *toolCredSource
	calls             int
	resumeSeen        bool
	result            *httpaction.Result
}

func newConfirmFixture(t *testing.T) *confirmFixture {
	t.Helper()
	m, err := manifest.Parse([]byte(confirmManifest), manifest.TrustCurated)
	require.NoError(t, err)
	require.Equal(t, "always", m.GetActions()[0].GetConfirm())
	f := &confirmFixture{creds: &toolCredSource{}, result: &httpaction.Result{StatusCode: 200, Data: map[string]any{"ok": true}}}
	exec := func(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
		f.calls++
		_, f.resumeSeen = toolinput.ResumeFor(ctx, "tc-1")
		return f.result, nil
	}
	reg := httpaction.NewExecutorRegistry()
	require.NoError(t, reg.Register("crm.create_note", exec))
	require.NoError(t, reg.Register("crm.search", exec))
	t.Cleanup(UseIntegrationRunner(httpaction.NewRunner(netguard.New()).WithExecutors(reg)))
	f.confirming = newIntegrationTool(m, m.GetActions()[0], f.creds, nil, nil)
	f.plain = newIntegrationTool(m, m.GetActions()[1], f.creds, nil, nil)
	return f
}

func (f *confirmFixture) run(t *testing.T, ctx context.Context, tool Tool, input string) ToolResponse {
	t.Helper()
	resp, err := tool.Run(&rctx.ToolContext{Context: noLaunch(ctx), ChatID: "run-7", Thread: "run-7"},
		ToolCall{ID: "tc-1", Name: tool.Name(), Input: input})
	require.NoError(t, err)
	return resp
}

func decodeInputRequired(t *testing.T, resp ToolResponse) (*toolinput.InputRequired, bool) {
	t.Helper()
	if resp.Metadata == "" {
		return nil, false
	}
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	return toolinput.Decode(meta)
}

func reliantResume(state, action, value string) context.Context {
	return toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{"tc-1": {
		Source: toolinput.SourceReliant, RequestState: state, Key: "confirm",
		Decision: toolinput.Decision{Action: action, Value: value}, Round: 1,
	}})
}

const confirmInput = `{"text":"hello"}`

func confirmHash() string {
	return toolinput.ArgsHash("crm__create_note", map[string]any{"text": "hello"})
}

// With no resume, a confirming action does not run: it pauses with a Reliant
// card bound to its arguments, and nothing reaches the credential source or
// the vendor.
func TestConfirmingToolPausesForTheOwnerWithoutAResume(t *testing.T) {
	f := newConfirmFixture(t)
	resp := f.run(t, context.Background(), f.confirming, confirmInput)

	assert.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "waiting for the user to confirm")
	ir, ok := decodeInputRequired(t, resp)
	require.True(t, ok, resp.Metadata)
	assert.Equal(t, toolinput.SourceReliant, ir.Source)
	assert.Equal(t, "crm", ir.Integration)
	assert.Equal(t, "crm__create_note", ir.Tool)
	assert.Equal(t, "confirm", ir.Key)
	assert.Equal(t, "CRM: Create note", ir.Title)
	assert.Equal(t, confirmHash(), ir.RequestState)
	assert.Equal(t, []toolinput.Option{
		{Value: "ALLOW_ONCE", Label: "Allow once"},
		{Value: "DENY_ONCE", Label: "Don't allow", Denies: true},
	}, ir.Options)
	assert.Contains(t, ir.BodyMarkdown, "```json\n{\n  \"text\": \"hello\"\n}\n```")
	assert.Zero(t, f.calls, "the vendor is not called before the owner confirms")
	assert.Empty(t, f.creds.got, "no credential is resolved for a paused call")
}

// ALLOW_ONCE for these exact arguments lets the call through, and the spent
// confirmation is not handed on to the executor as if it were a vendor's.
func TestConfirmingToolProceedsOnAllowOnce(t *testing.T) {
	f := newConfirmFixture(t)
	resp := f.run(t, reliantResume(confirmHash(), toolinput.ActionAccept, "ALLOW_ONCE"), f.confirming, confirmInput)

	assert.False(t, resp.IsError, resp.Content)
	assert.Equal(t, 1, f.calls)
	assert.False(t, f.resumeSeen, "the executor must not see a Reliant resume")
	_, paused := decodeInputRequired(t, resp)
	assert.False(t, paused)
}

// Every answer but ALLOW_ONCE is a tool error that tells the model not to
// retry, and the vendor is never called.
func TestConfirmingToolRefusesADenial(t *testing.T) {
	for name, d := range map[string]toolinput.Decision{
		"deny once": {Action: toolinput.ActionAccept, Value: "DENY_ONCE"},
		"decline":   {Action: toolinput.ActionDecline},
		"unknown":   {Action: toolinput.ActionAccept, Value: "ALLOW_ALWAYS"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newConfirmFixture(t)
			resp := f.run(t, reliantResume(confirmHash(), d.Action, d.Value), f.confirming, confirmInput)
			assert.True(t, resp.IsError)
			assert.Equal(t, "The user declined; do not retry.", resp.Content)
			assert.Zero(t, f.calls)
		})
	}
	t.Run("timeout", func(t *testing.T) {
		f := newConfirmFixture(t)
		resp := f.run(t, reliantResume(confirmHash(), toolinput.ActionCancel, ""), f.confirming, confirmInput)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "do not retry")
		assert.Zero(t, f.calls)
	})
}

// A confirmation is bound to the arguments it showed: a replay with any other
// arguments is refused.
func TestConfirmingToolRefusesAHashMismatch(t *testing.T) {
	f := newConfirmFixture(t)
	resp := f.run(t, reliantResume(confirmHash(), toolinput.ActionAccept, "ALLOW_ONCE"), f.confirming, `{"text":"something else"}`)

	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "confirmed arguments differ")
	assert.Zero(t, f.calls)
}

// A vendor resume on a confirming action is the vendor's own round after an
// earlier ALLOW_ONCE: it reaches the executor without a second card.
func TestConfirmingToolPassesAVendorResumeToTheExecutor(t *testing.T) {
	f := newConfirmFixture(t)
	ctx := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{"tc-1": {
		Source: toolinput.SourceVendor, RequestState: "vendor-state", Key: "approval_choice",
		Decision: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"}, Round: 2,
	}})
	resp := f.run(t, ctx, f.confirming, confirmInput)

	assert.False(t, resp.IsError, resp.Content)
	assert.Equal(t, 1, f.calls)
	assert.True(t, f.resumeSeen, "the executor replays the vendor's pause")
}

// The confirm card is a confirming action's permission prompt, so the generic
// one is not raised as well; a mutating action without the policy still
// raises it.
func TestConfirmingToolDoesNotAlsoRequirePermission(t *testing.T) {
	m, err := manifest.Parse([]byte(confirmManifest), manifest.TrustCurated)
	require.NoError(t, err)
	confirming := m.GetActions()[0]
	require.True(t, confirming.GetMutates())
	needs, err := newIntegrationTool(m, confirming, nil, nil, nil).(*integrationTool).RequiresPermission(nil, ToolCall{})
	require.NoError(t, err)
	assert.False(t, needs, "the confirm card is the permission prompt")

	plain := proto.Clone(confirming).(*reliantv1.ActionSpec)
	plain.Confirm = ""
	needs, err = newIntegrationTool(m, plain, nil, nil, nil).(*integrationTool).RequiresPermission(nil, ToolCall{})
	require.NoError(t, err)
	assert.True(t, needs, "a mutating action without the policy still asks")
}

// A `use` consumer has no auth of its own but still needs a connection (its
// owner's grant), so its tools are gated like any authenticated integration's.
func TestUseConsumerNeedsAConnection(t *testing.T) {
	consumer := &reliantv1.IntegrationManifest{Id: "google_docs", Connection: &reliantv1.ConnectionSpec{
		Use: &reliantv1.ConnectionUse{Integration: "google"},
	}}
	assert.True(t, needsConnection(consumer))

	assert.False(t, needsConnection(&reliantv1.IntegrationManifest{Id: "http", Connection: &reliantv1.ConnectionSpec{}}),
		"no auth and no use: nothing to connect")
	optional := &reliantv1.IntegrationManifest{Id: "opt", Connection: &reliantv1.ConnectionSpec{
		Auth: []*reliantv1.AuthMethod{{}}, AuthOptional: true,
	}}
	assert.False(t, needsConnection(optional), "optional auth stays ungated")
}

// An action without the policy never pauses on Reliant's account.
func TestNonConfirmingToolRunsWithoutACard(t *testing.T) {
	f := newConfirmFixture(t)
	resp := f.run(t, context.Background(), f.plain, `{"q":"x"}`)

	assert.False(t, resp.IsError, resp.Content)
	assert.Equal(t, 1, f.calls)
	_, paused := decodeInputRequired(t, resp)
	assert.False(t, paused)
}

// The executor's pause (Google's input_required) reaches the workflow in the
// tool response metadata, completed with the tool it paused.
func TestVendorInputRequiredPassesThroughToTheMetadata(t *testing.T) {
	f := newConfirmFixture(t)
	vendor := &toolinput.InputRequired{
		Source: toolinput.SourceVendor, Key: "approval_choice",
		Title: "Search: Allow?", BodyMarkdown: "Google asks",
		Options:      toolinput.OptionsFromChoices([]string{"ALLOW_ONCE", "DENY_ONCE"}, []string{"Allow", "Deny"}),
		RequestState: "opaque-vendor-state",
	}
	f.result = &httpaction.Result{Content: "waiting for approval", InputRequired: vendor}
	resp := f.run(t, context.Background(), f.plain, `{"q":"x"}`)

	ir, ok := decodeInputRequired(t, resp)
	require.True(t, ok, resp.Metadata)
	want := *vendor
	want.Integration, want.Tool = "crm", "crm__search"
	assert.Equal(t, &want, ir)
}

func TestRedactInputRequiredBlanksTheRequestState(t *testing.T) {
	meta := WithResponseMetadata(NewTextResponse(""), map[string]any{
		"connection_id": "conn_1",
		toolinput.MetadataKey: toolinput.Encode(&toolinput.InputRequired{
			Source: toolinput.SourceVendor, Key: "approval_choice", RequestState: "secret-state",
		})[toolinput.MetadataKey],
	}).Metadata

	redacted := RedactInputRequired(meta)
	assert.NotContains(t, redacted, "secret-state")
	assert.Contains(t, redacted, "conn_1")
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(redacted), &doc))
	ir, ok := toolinput.Decode(doc)
	require.True(t, ok, "the card survives redaction")
	assert.Equal(t, "approval_choice", ir.Key)

	assert.Equal(t, `{"a":1}`, RedactInputRequired(`{"a":1}`))
	assert.Equal(t, "not json input_required", RedactInputRequired("not json input_required"))
}

// The card's summary is capped, and a fence never closes early on backticks
// inside the arguments.
func TestConfirmBodyIsCappedAndFenced(t *testing.T) {
	body := confirmBody("crm__create_note", map[string]any{"text": strings.Repeat("é", 4000)})
	assert.Less(t, len(body), confirmSummaryMaxBytes+200)
	assert.Contains(t, body, "… (truncated)")
	assert.True(t, strings.HasPrefix(strings.Split(body, "```json")[1], "\n"))

	ticks := confirmBody("crm__create_note", map[string]any{"text": "a ```` b"})
	assert.Contains(t, ticks, "`````json\n")
	assert.True(t, strings.HasSuffix(ticks, "\n`````"))
}

// MCP-backed tools run on the server, so they are offered in runs with no
// machine.
func TestMCPBackedToolsRunWithoutAMachine(t *testing.T) {
	cat, err := catalog.Builtin()
	require.NoError(t, err)
	mcpTools := map[string]bool{}
	for _, m := range cat.Manifests() {
		for _, a := range m.GetActions() {
			if a.GetTool().GetExpose() && (m.GetMcp() != nil || a.GetMcpTool() != "") {
				mcpTools[manifest.ToolName(m, a)] = true
			}
		}
	}
	for _, d := range integrationToolDefinitions() {
		if mcpTools[d.Name] {
			assert.Equal(t, PlacementServer, d.Placement, d.Name)
		}
	}
}
