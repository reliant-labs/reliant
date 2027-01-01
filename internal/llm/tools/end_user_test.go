// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// An end user's run has a closed list of tools: one nobody has classed is
// withheld, and fails here until somebody does.
func TestEveryToolIsDecidedForEndUsers(t *testing.T) {
	t.Parallel()

	registered := map[string]bool{ToolSpawn: true}
	for _, def := range GetToolRegistry() {
		registered[def.Name] = true
	}
	for name := range registered {
		assert.NotEqual(t, endUserUndecided, endUserClass(name), "class %q for end users' runs (end_user.go)", name)
	}
	for name := range endUserToolClasses {
		assert.True(t, registered[name], "end_user.go classes %q, which is not a tool", name)
	}
}

// Every action that writes says which parameters fix where it writes, or is
// listed as having none, or is withheld.
func TestEveryWritingActionIsDecidedForEndUsers(t *testing.T) {
	t.Parallel()

	actions := toolActions()
	require.NotEmpty(t, actions)
	integrations := map[string]bool{}
	for name, action := range actions {
		integrations[action.integration] = true
		if !action.mutates || !endUserIntegrations[action.integration] {
			assert.False(t, endUserNoFixedTarget[name] && !action.mutates, "%q is listed as a write and does not write", name)
			continue
		}
		withheld := endUserWithheldWrites[name] || endUserWithheldWriteIntegrations[action.integration]
		if endUserNoFixedTarget[name] {
			assert.Empty(t, action.targets, "%q has target_params and is listed as having none", name)
			assert.False(t, withheld, "%q is listed both ways", name)
			continue
		}
		assert.True(t, withheld || len(action.targets) > 0,
			"%q writes: give it target_params in its manifest, or list it in end_user.go", name)
	}
	for _, list := range []map[string]bool{endUserNoFixedTarget, endUserWithheldWrites} {
		for name := range list {
			assert.Contains(t, actions, name, "end_user.go lists %q, which is not an action", name)
		}
	}
	for id := range endUserIntegrations {
		assert.True(t, integrations[id], "end_user.go lists the integration %q, which has no action", id)
	}
}

// Every parameter a write's target is said to be, or that only the workflow
// may set, is one the action takes: a misspelled one could never be fixed, or
// would fix nothing.
func TestEndUserTargetsAreParametersOfTheirAction(t *testing.T) {
	t.Parallel()

	cat, err := catalog.Builtin()
	require.NoError(t, err)
	properties := map[string]map[string]*structpb.Value{}
	for _, m := range cat.Manifests() {
		for _, a := range m.GetActions() {
			properties[manifest.ToolName(m, a)] = a.GetParams().GetFields()["properties"].GetStructValue().GetFields()
		}
	}
	has := func(name, param string) {
		// The connection is chosen by a binding, not an argument.
		if param == "connection" {
			return
		}
		assert.Contains(t, properties[name], param, "%s has no parameter %q", name, param)
	}
	for name := range toolActions() {
		for _, target := range endUserTargets(name) {
			has(name, target)
		}
	}
	for _, lists := range []map[string][]string{endUserOnlyBound, endUserStepMustSet} {
		for name, params := range lists {
			require.Contains(t, toolActions(), name)
			for _, param := range params {
				has(name, param)
			}
		}
	}
}

// endUserCaps resolves a node of an end user's run the way call_llm does, with
// the node's lists as written ones.
func endUserCaps(preloaded, loadable []string, written []string, params map[string][]string) *Capabilities {
	mcp := []string{"mcp__s__t"}
	return ResolveCapabilities(CapabilityInputs{
		Access:             ResolveToolAccess(preloaded, loadable, mcp),
		Permission:         PermissionOrchestrator,
		MCPTools:           mcp,
		UsableIntegrations: map[string]bool{"github": true},
		EndUserRun:         true,
		Written:            written,
		WrittenParams:      params,
	})
}

// A tool of the named class is offered only to the node that wrote its name
// and fixed what it writes: a tag, "*" and load_tool never reach it.
func TestResolveCapabilities_EndUserRunHasNamedToolsOnlyByName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{ToolListRuns, ToolNotify, "github__issue_get", "mcp__s__t"} {
		t.Run(name, func(t *testing.T) {
			byName := endUserCaps([]string{name}, nil, []string{name}, nil)
			assert.True(t, byName.Offers(name), "written by name")

			byStar := endUserCaps(nil, []string{LoadableWildcard}, []string{LoadableWildcard}, nil)
			assert.False(t, byStar.CanLoad(name), `"*" does not reach it`)
			assert.NotEmpty(t, byStar.LoadRefusal(name))
			assert.NotContains(t, byStar.Deferred(), name)

			unwritten := endUserCaps([]string{name}, []string{name}, nil, nil)
			assert.False(t, unwritten.Offers(name), "a name the node did not write itself")
			assert.False(t, unwritten.CanLoad(name))
			assert.Contains(t, unwritten.Explain(name), "exact name")

			// The same declarations in a run with no end user are as before.
			own := ResolveCapabilities(CapabilityInputs{
				Access: ResolveToolAccess([]string{name}, nil, []string{"mcp__s__t"}), Permission: PermissionOrchestrator, MCPTools: []string{"mcp__s__t"},
				UsableIntegrations: map[string]bool{"github": true},
			})
			assert.Equal(t, byName.Offers(name), own.Offers(name))
		})
	}
}

// A write that has a target is offered only when the node fixed every part of
// it.
func TestResolveCapabilities_EndUserRunWritesOnlyToAFixedTarget(t *testing.T) {
	t.Parallel()

	const name = "github__issue_create"
	written := []string{name}

	open := endUserCaps(written, nil, written, nil)
	assert.False(t, open.Offers(name))
	assert.Contains(t, open.Explain(name), "owner, repo")

	half := endUserCaps(written, nil, written, map[string][]string{name: {"owner"}})
	assert.False(t, half.Offers(name), "an owner alone does not say where the issue goes")

	fixed := endUserCaps(written, nil, written, map[string][]string{name: {"owner", "repo"}})
	assert.True(t, fixed.Offers(name))
}

// A request with no saved connection is fixed like any other: the agent writes
// an empty one.
func TestResolveCapabilities_EndUserRunHTTPRequestNeedsItsConnectionSaid(t *testing.T) {
	t.Parallel()

	const name = "http__request"
	written := []string{name}
	without := endUserCaps(written, nil, written, map[string][]string{name: {"url", "method"}})
	assert.False(t, without.Offers(name))
	assert.Contains(t, without.Explain(name), `connection: ""`)

	said := endUserCaps(written, nil, written, map[string][]string{name: {"url", "method", "connection"}})
	assert.True(t, said.Offers(name))
}

// Naming a tool no configuration gives does not give it, and is an error to
// report; a tag or "*" that reaches one is not.
func TestEndUserRun_ToolsNoNameGives(t *testing.T) {
	t.Parallel()

	for _, name := range []string{ToolRemember, ToolStartRun, ToolListSecrets, "cogny__call_integration_tool", "cogny__call_integration_write_tool"} {
		t.Run(name, func(t *testing.T) {
			caps := endUserCaps([]string{name}, []string{LoadableWildcard}, []string{name}, nil)
			assert.False(t, caps.Offers(name))
			assert.False(t, caps.CanLoad(name))
			assert.NotEmpty(t, EndUserNamingRefusal([]string{name}))
		})
	}
	assert.Empty(t, EndUserNamingRefusal([]string{ToolFetch, ToolView, ToolNotify, "github__issue_create"}))
	assert.False(t, endUserCaps([]string{ToolView}, nil, []string{ToolView}, nil).Offers(ToolView), "a machine tool")
	assert.True(t, endUserCaps([]string{ToolFetch}, nil, nil, nil).Offers(ToolFetch), "an open tool needs no name")
	assert.True(t, endUserCaps([]string{ToolAskUser}, nil, nil, nil).Offers(ToolWithdrawQuestion))
}

// The set reads back the same on the worker that executes the turn's calls.
func TestCapabilities_EndUserSetSurvivesTheWire(t *testing.T) {
	t.Parallel()

	caps := endUserCaps([]string{ToolNotify, ToolFetch}, nil, []string{ToolNotify}, nil)
	require.True(t, slices.Contains(caps.EndUserNamed, ToolNotify))
	back := CapabilitiesFromProto(caps.Proto())
	require.NotNil(t, back)
	assert.Equal(t, caps, back)
}

// A step may call what the workflow wrote: which tool, and every parameter that
// says where it writes. A parameter it leaves out, the step does not send.
func TestEndUserStepRefusal(t *testing.T) {
	t.Parallel()

	allowed := []struct {
		name      string
		call      bool
		unwritten []string
	}{
		{name: ToolFetch},
		{name: ToolFetch, unwritten: []string{"url"}},
		{name: "github__issue_create", call: true, unwritten: []string{"title", "body"}},
		{name: "linear__comment_create", call: true, unwritten: []string{"issueId", "body"}},
		{name: ToolStartRun, call: true, unwritten: []string{"message", "inputs"}},
	}
	for _, c := range allowed {
		assert.Empty(t, EndUserStepRefusal(c.name, c.call, nil, c.unwritten), "%s %v", c.name, c.unwritten)
	}

	refused := []struct {
		name      string
		call      bool
		unwritten []string
	}{
		{name: "github__issue_create", call: false},
		{name: "github__issue_create", call: true, unwritten: []string{"repo"}},
		{name: "github__issue_get", call: false},
		{name: ToolStartRun, call: false},
		{name: ToolStartRun, call: true, unwritten: []string{"workflow"}},
		{name: ToolStartRun, call: true, unwritten: []string{"project_id"}},
		{name: ToolStartRun, call: true, unwritten: []string{"machine_id"}},
		{name: ToolRemember, call: true},
		{name: ShellToolName, call: true},
		{name: "cogny__call_integration_write_tool", call: true},
		{name: "not_a_tool", call: true},
	}
	for _, c := range refused {
		assert.NotEmpty(t, EndUserStepRefusal(c.name, c.call, nil, c.unwritten), "%s %v", c.name, c.unwritten)
	}
}

// An empty value fixes a parameter only where it says "nobody": a copy or a
// guest list. An empty recipient leaves the vendor to choose.
func TestEndUserRun_AnEmptyValueFixesOnlyWhereItMeansNobody(t *testing.T) {
	t.Parallel()

	offers := func(name string, bound []string, empty ...string) bool {
		return ResolveCapabilities(CapabilityInputs{
			Access:             ResolveToolAccess([]string{name}, nil, nil),
			Permission:         PermissionOrchestrator,
			UsableIntegrations: map[string]bool{"gmail": true, "google_calendar": true},
			EndUserRun:         true,
			Written:            []string{name},
			WrittenParams:      map[string][]string{name: bound},
			EmptyParams:        map[string][]string{name: empty},
		}).Offers(name)
	}
	mail := []string{"to", "cc", "bcc"}
	assert.True(t, offers("gmail__message_send", mail, "cc"), "no copy")
	assert.True(t, offers("gmail__message_send", mail, "bcc"), "no blind copy")
	assert.False(t, offers("gmail__message_send", mail, "to"), "no recipient")
	event := []string{"calendar_id", "send_updates", "attendees"}
	assert.True(t, offers("google_calendar__event_create", event, "attendees"), "no guests")
	assert.False(t, offers("google_calendar__event_create", event, "calendar_id"), "no calendar")

	// The same for a step.
	step := func(name string, params map[string]any) string {
		return EndUserStepRefusal(name, true, params, nil)
	}
	assert.Empty(t, step("gmail__message_send", map[string]any{"to": []any{"a@example.com"}, "cc": []any{}, "bcc": ""}))
	assert.NotEmpty(t, step("gmail__message_send", map[string]any{"to": []any{}}))
	assert.NotEmpty(t, step("gmail__message_send", map[string]any{"to": []any{""}}))
	assert.Empty(t, step("http__request", map[string]any{"url": "https://api.example.com", "connection": ""}))
	assert.NotEmpty(t, step("http__request", map[string]any{"url": ""}))
	assert.Empty(t, step("google_calendar__event_create", map[string]any{"calendar_id": "primary", "attendees": []any{}}))
}

// A parameter only the workflow may set is not asked of it: a call that leaves
// it out runs, one that sets it does not, and a value produced during the run
// takes the tool away.
func TestEndUserRun_ParametersOnlyTheWorkflowSets(t *testing.T) {
	t.Parallel()

	const name = "gmail__reply"
	inputs := CapabilityInputs{
		Access:             ResolveToolAccess([]string{name}, nil, nil),
		Permission:         PermissionOrchestrator,
		UsableIntegrations: map[string]bool{"gmail": true},
		EndUserRun:         true,
		Written:            []string{name},
		WrittenParams:      map[string][]string{name: {"to", "cc", "bcc"}},
	}
	caps := ResolveCapabilities(inputs)
	require.True(t, caps.Offers(name))

	inputs.ProducedParams = map[string][]string{name: {"replyAll"}}
	assert.False(t, ResolveCapabilities(inputs).Offers(name))

	params := map[string]any{"owner": "acme", "repo": "web", "title": "t", "labels": []any{"deploy"}}
	assert.Empty(t, EndUserStepRefusal("github__issue_create", true, params, nil), "written labels")
	assert.Contains(t, EndUserStepRefusal("github__issue_create", true, params, []string{"labels"}), "'labels' is the workflow's to set")

	// Left out, a sheet parses values as formulas, so a step says which.
	sheet := map[string]any{"spreadsheet_id": "s", "range": "A1", "values": []any{}}
	assert.NotEmpty(t, EndUserStepRefusal("google_sheets__values_update", true, sheet, nil))
	sheet["value_input_option"] = "RAW"
	assert.Empty(t, EndUserStepRefusal("google_sheets__values_update", true, sheet, nil))
}

// Writes an end user's run does not have, however named; the integration's
// reads stay.
func TestEndUserRun_WithheldWrites(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"cogny__google_ads_update_campaign_budget", "apollo__people_enrich", "apollo__organizations_search",
		"gmail__trash_message", "gmail__untrash_thread", "gmail__mark_message_spam", "google_tasks__delete_task",
		"google_docs__update_doc", "google_slides__update_presentation", "google_sheets__update_values",
		"google_sheets__append_values", "google_sheets__update_formulas", "google_sheets__update_spreadsheet",
		"google_drive__upload_file_revision",
	} {
		require.Contains(t, toolActions(), name)
		assert.Equal(t, endUserNever, endUserClass(name), name)
		assert.NotEmpty(t, EndUserNamingRefusal([]string{name}), name)
	}
	reads := 0
	for name, action := range toolActions() {
		if action.integration == "cogny" && !action.mutates {
			reads++
			assert.Equal(t, endUserNamed, endUserClass(name), name)
		}
	}
	assert.Positive(t, reads)
}

// A step may leave a target out only where the vendor then reaches nobody,
// changes nothing or fails.
func TestEndUserStepRefusal_ATargetTheVendorWouldChoose(t *testing.T) {
	t.Parallel()

	step := func(name string, params map[string]any) string {
		return EndUserStepRefusal(name, true, params, nil)
	}
	for name, params := range endUserStepMustSet {
		require.Contains(t, toolActions(), name)
		for _, param := range params {
			assert.Contains(t, endUserTargets(name), param, "%s: %s is not a target", name, param)
		}
		assert.NotEmpty(t, step(name, map[string]any{}), "%s with %v left out", name, params)
	}
	// Each of these with every target but the one the vendor would choose.
	chosen := map[string]map[string]any{
		"gmail__create_draft":           {"cc": []any{}, "bcc": []any{}},
		"github__content_put":           {"owner": "acme", "repo": "web", "path": "a.md"},
		"google_drive__create_file":     {"title": "notes"},
		"google_tasks__create_task":     {"title": "call"},
		"google_calendar__delete_event": {"eventId": "e"},
		"google_sheets__values_append":  {"spreadsheet_id": "s"},
	}
	for name, params := range chosen {
		assert.NotEmpty(t, step(name, params), name)
	}
	assert.NotEmpty(t, step("gmail__reply", map[string]any{"messageId": "m", "cc": []any{}}), "the sender of the message would get it")
	assert.Empty(t, step("gmail__reply", map[string]any{"messageId": "m", "to": []any{"a@example.com"}}))
	assert.NotEmpty(t, step("google_calendar__event_create", map[string]any{"attendees": []any{}}), "the account's own calendar")
	assert.Empty(t, step("google_calendar__event_create", map[string]any{"calendar_id": "team@example.com"}), "it invites and emails nobody")
}

// A parameter spelled otherwise than declared is refused in a step too: repair
// or the vendor could read it as the declared one.
func TestEndUserStepRefusal_UndeclaredParameters(t *testing.T) {
	t.Parallel()

	params := map[string]any{"owner": "acme", "repo": "web", "title": "t"}
	require.Empty(t, EndUserStepRefusal("github__issue_create", true, params, nil))
	params["Labels"] = []any{"deploy"}
	assert.Contains(t, EndUserStepRefusal("github__issue_create", true, params, []string{"Labels"}), "'Labels' is not one of its parameters")

	start := map[string]any{"workflow": "triage", "message": "m"}
	require.Empty(t, EndUserStepRefusal(ToolStartRun, true, start, []string{"message"}))
	for _, near := range []string{"Project_ID", "project"} {
		params := maps.Clone(start)
		params[near] = "other"
		assert.NotEmpty(t, EndUserStepRefusal(ToolStartRun, true, params, []string{"message", near}), near)
	}
}

// An integration tool of an end user's run checks what it is about to send,
// however the call was encoded or spelled.
func TestEndUserRun_AToolChecksWhatItWouldSend(t *testing.T) {
	t.Parallel()

	const name = "gmail__reply"
	def, ok := registryIndex()[name]
	require.True(t, ok)
	tool := def.Factory(NewToolsFactory(&ToolsOptions{}))
	caps := &Capabilities{Offered: []string{name}, EndUserRun: true}
	bound := map[string]BoundParam{}
	for param, value := range map[string]any{"to": []any{"a@example.com"}, "cc": []any{}, "bcc": []any{}} {
		bound[param] = BoundParam{Value: LiteralBinding(value)}
	}
	caps.RecordBoundParams(map[string]map[string]BoundParam{name: bound})
	ctx := WithCapabilities(authz.WithRunEndUser(context.Background(), "end-user"), caps)

	run := func(ctx context.Context, input string) string {
		response, err := tool.Run(&rctx.ToolContext{Context: ctx}, ToolCall{ID: "call", Name: name, Input: input})
		require.NoError(t, err)
		return response.Content
	}
	encode := func(s string) string {
		b, err := json.Marshal(s)
		require.NoError(t, err)
		return string(b)
	}
	// The input the executor hands the tool: the bound values merged in.
	const fixed = `"to":["a@example.com"],"cc":[],"bcc":[],"messageId":"m","body":"hi"`
	with := func(extra string) string { return "{" + fixed + "," + extra + "}" }
	const refused = "was not run: in an end user's run"
	for label, input := range map[string]string{
		"as written":       with(`"replyAll":true`),
		"encoded once":     encode(with(`"replyAll":true`)),
		"encoded twice":    encode(encode(with(`"replyAll":true`))),
		"surrounded space": "  \n" + with(`"replyAll":true`) + " \n ",
		"other case":       with(`"ReplyAll":true`),
		"vendor spelling":  with(`"reply_all":true`),
		"another target":   `{"to":["b@example.com"],"cc":[],"bcc":[],"messageId":"m","body":"hi"}`,
		"a target beside":  with(`"To":["b@example.com"]`),
		"a target gone":    `{"cc":[],"bcc":[],"messageId":"m","body":"hi"}`,
	} {
		assert.Contains(t, run(ctx, input), refused, label)
	}
	assert.NotContains(t, run(ctx, "{"+fixed+"}"), refused, "a call as the workflow allows it goes on")
	assert.NotContains(t, run(noLaunch(context.Background()), with(`"replyAll":true`)), "was not run", "a run with no end user")
}

// An end user's turn is not offered the parameters only the workflow may set.
func TestEndUserRun_TheSchemaLeavesOutWhatOnlyTheWorkflowSets(t *testing.T) {
	t.Parallel()

	def, ok := registryIndex()["http__request"]
	require.True(t, ok)
	tool := def.Factory(NewToolsFactory(&ToolsOptions{}))
	has := func(tool Tool, param string) bool {
		_, ok := tool.ParamSchema().Properties.Get(param)
		return ok
	}
	hidden := HideEndUserParams([]Tool{tool})[0]
	assert.False(t, has(hidden, "headers"))
	assert.False(t, has(hidden, "query"))
	assert.True(t, has(hidden, "body"))
	assert.True(t, has(tool, "headers"), "the tool given is not changed")

	bound, err := BindTool(tool, Bindings{"url": LiteralBinding("https://api.example.com")})
	require.NoError(t, err)
	assert.False(t, has(HideEndUserParams([]Tool{bound})[0], "url"), "a bound parameter stays out")
}

// Sheets parses what is written as formulas unless told RAW, so an end user's
// run has its value writes with RAW and nothing else: a step, an agent's
// bindings, and what is about to be sent.
func TestEndUserRun_SheetValuesAreWrittenRaw(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"google_sheets__values_update", "google_sheets__values_append"} {
		step := func(mode any) string {
			params := map[string]any{"spreadsheet_id": "s", "range": "A1", "values": []any{}}
			if mode != nil {
				params["value_input_option"] = mode
			}
			return EndUserStepRefusal(name, true, params, nil)
		}
		assert.Empty(t, step("RAW"), name)
		for _, mode := range []any{"USER_ENTERED", "raw", nil, ""} {
			assert.Contains(t, step(mode), "value_input_option: RAW", "%s %q", name, mode)
		}

		inputs := CapabilityInputs{
			Access: ResolveToolAccess([]string{name}, nil, nil), Permission: PermissionOrchestrator,
			UsableIntegrations: map[string]bool{"google_sheets": true}, EndUserRun: true,
			Written:       []string{name},
			WrittenParams: map[string][]string{name: {"spreadsheet_id", "value_input_option"}},
		}
		caps := ResolveCapabilities(inputs)
		assert.False(t, caps.Offers(name), "bound to some other value")
		assert.Contains(t, caps.Explain(name), "value_input_option: RAW")
		inputs.OnlyValueParams = map[string][]string{name: {"value_input_option"}}
		assert.True(t, ResolveCapabilities(inputs).Offers(name))

		// A global setting's value is not recorded: only the call shows it.
		bound := map[string]BoundParam{
			"spreadsheet_id":     {Value: LiteralBinding("spreadsheet-1")},
			"value_input_option": {Global: true},
		}
		send := toolOfAnEndUsersRun(t, name, bound)
		const call = `{"range":"A1","values":[["=1+1"]],"value_input_option":`
		assert.Contains(t, send(call+`"USER_ENTERED"}`), "write value_input_option: RAW", name)
		assert.Contains(t, send(`{"range":"A1","values":[["=1+1"]]}`), "write value_input_option: RAW", name)
		assert.NotContains(t, send(call+`"RAW"}`), endUserSendRefused, name)
	}
}

// An upload is converted into a Google document, a CSV into a spreadsheet
// that runs its formulas, unless the call says not to.
func TestEndUserRun_ADriveFileWithContentIsNotConverted(t *testing.T) {
	t.Parallel()

	const name = "google_drive__create_file"
	send := toolOfAnEndUsersRun(t, name, map[string]BoundParam{"parentId": {Value: LiteralBinding("folder")}})
	step := func(params map[string]any) string {
		params["parentId"] = "folder"
		return EndUserStepRefusal(name, true, params, nil)
	}
	const csv, sheet = "text/csv", "application/vnd.google-apps.spreadsheet"
	for label, c := range map[string]struct {
		params  map[string]any
		refused bool
	}{
		"converted by default": {map[string]any{"textContent": "=1+1", "contentMimeType": csv}, true},
		"bytes":                {map[string]any{"base64Content": "PTErMQ==", "contentMimeType": csv}, true},
		"the deprecated field": {map[string]any{"content": "PTErMQ==", "contentMimeType": csv}, true},
		"conversion left on":   {map[string]any{"textContent": "=1+1", "contentMimeType": csv, "disableConversionToGoogleType": false}, true},
		"a Google type":        {map[string]any{"textContent": "=1+1", "contentMimeType": " Application/VND.Google-Apps.Spreadsheet ", "disableConversionToGoogleType": true}, true},
		"the deprecated type":  {map[string]any{"textContent": "=1+1", "mimeType": sheet, "disableConversionToGoogleType": true}, true},
		"uploaded as it is":    {map[string]any{"textContent": "=1+1", "contentMimeType": csv, "disableConversionToGoogleType": true}, false},
		"an empty document":    {map[string]any{"contentMimeType": sheet}, false},
		"a folder":             {map[string]any{"contentMimeType": "application/vnd.google-apps.folder"}, false},
	} {
		c.params["title"] = "notes"
		if c.refused {
			assert.Contains(t, step(c.params), "disableConversionToGoogleType", "a step: %s", label)
		} else {
			assert.Empty(t, step(c.params), "a step: %s", label)
		}
		input, err := json.Marshal(c.params)
		require.NoError(t, err)
		if got := send(string(input)); c.refused {
			assert.Contains(t, got, "disableConversionToGoogleType", "an agent: %s", label)
		} else {
			assert.NotContains(t, got, endUserSendRefused, "an agent: %s", label)
		}
	}
}

const endUserSendRefused = "was not run: in an end user's run"

// toolOfAnEndUsersRun runs name's integration tool as an end user's turn that
// recorded bound, the bound values merged into the input as execution does.
func toolOfAnEndUsersRun(t *testing.T, name string, bound map[string]BoundParam) func(input string) string {
	t.Helper()
	def, ok := registryIndex()[name]
	require.True(t, ok)
	tool := def.Factory(NewToolsFactory(&ToolsOptions{}))
	caps := &Capabilities{Offered: []string{name}, EndUserRun: true}
	caps.RecordBoundParams(map[string]map[string]BoundParam{name: bound})
	ctx := WithCapabilities(authz.WithRunEndUser(context.Background(), "end-user"), caps)
	return func(input string) string {
		var params map[string]any
		require.NoError(t, json.Unmarshal([]byte(input), &params))
		for param, value := range bound {
			if !value.Global {
				params[param] = value.Value.Literal
			}
		}
		merged, err := json.Marshal(params)
		require.NoError(t, err)
		response, err := tool.Run(&rctx.ToolContext{Context: ctx}, ToolCall{ID: "call", Name: name, Input: string(merged)})
		require.NoError(t, err)
		return response.Content
	}
}
