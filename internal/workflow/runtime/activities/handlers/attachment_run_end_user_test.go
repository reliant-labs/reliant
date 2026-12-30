// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	wfruntime "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// endUserToolChat is a chat of one end user's, started as Reliant Engine
// starts one, whose run's activities are the worker's: registered through the
// activity wrapper.
type endUserToolChat struct {
	*multiProjectChat
	endUser string
}

func newEndUserToolChat(t *testing.T) *endUserToolChat {
	t.Helper()
	f := &endUserToolChat{multiProjectChat: newMultiProjectChat(t), endUser: uuid.NewString()}
	ctx := context.Background()
	orm := f.h.Repo().ORM()
	_, err := orm.Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, 'org', ?)`,
		f.endUser, f.endUser).Exec(ctx)
	require.NoError(t, err)
	_, err = orm.Bun().NewRaw(`UPDATE chats SET end_user_id = ? WHERE id = ?`, f.endUser, f.chat).Exec(ctx)
	require.NoError(t, err)
	require.NoError(t, rowreads.WorkflowsOf(f.h.Repo()).CreateWorkflow(ctx, &db.Workflow{ID: f.chat, ChatID: f.chat,
		Thread: f.chat, WorkflowName: "test-workflow", CreatedAt: time.Now().UTC()}))
	require.NoError(t, store.RecordEngineRun(ctx, orm, store.EngineRun{RunID: f.chat, UserID: f.user,
		OrgID: "org", Workflow: "test-workflow", EndUser: f.endUser}))
	return f
}

func (f *endUserToolChat) deleteEndUser(t *testing.T) {
	t.Helper()
	deleted, err := store.DeleteEngineEndUserInOrg(context.Background(), f.h.Repo().ORM(), "org", f.endUser)
	require.NoError(t, err)
	require.True(t, deleted)
}

// runtime is the chat's run as the workflow hands it to an activity.
func (f *endUserToolChat) runtime(attribution *types.RunAttribution) RuntimeContext {
	return RuntimeContext{ChatID: f.chat, Thread: f.chat, WorkflowID: f.chat, StepID: "step",
		ProjectPath: f.primaryDir, Attribution: attribution}
}

// execute runs the worker's wrapped activity and returns what it answered.
func execute[O any](t *testing.T, f *endUserToolChat, name string, activity func(context.Context, ActivityInput) (O, error), input ActivityInput) O {
	t.Helper()
	wrapper := wfruntime.NewActivityWrapper(name, activity, rowreads.WithRepo(f.h.Repo()))
	var out O
	require.NoError(t, f.h.ExecuteActivity(wrapper.Execute, input, &out))
	return out
}

// storedFor is the end user of every stored file, "" for none.
func (f *endUserToolChat) storedFor(t *testing.T) []string {
	t.Helper()
	var got []string
	require.NoError(t, f.h.Repo().ORM().Bun().NewRaw(`SELECT COALESCE(end_user_id, '') FROM attachments`).
		Scan(context.Background(), &got))
	return got
}

// picturingExecutor answers every call with a picture, once meanwhile ran.
type picturingExecutor struct{ meanwhile func() }

func (e picturingExecutor) ExecuteTool(context.Context, *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	e.meanwhile()
	return &toolexec.ToolResult{Success: true, Content: "a picture",
		BinaryParts: []message.BinaryContent{{Path: "shot.png", MIMEType: "image/png", Data: testPNG}}}, nil
}

func (picturingExecutor) Close() error { return nil }

var testPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")

func (f *endUserToolChat) view(t *testing.T, attribution *types.RunAttribution, meanwhile func()) {
	t.Helper()
	act := NewExecuteToolsActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()),
		picturingExecutor{meanwhile: meanwhile})
	execute(t, f, "ExecuteTools", act.Execute, ActivityInput{Runtime: f.runtime(attribution), Node: &reliantv1.Node{
		Type: "execute_tools", Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
			ResolvedToolCalls: []*reliantv1.ToolCallMsg{{Id: "toolu_" + uuid.NewString(), Name: tools.ViewToolName, Input: `{"file_path":"shot.png"}`}},
		}},
	}})
}

// integrationStep runs an action step whose executor stores a file, once
// meanwhile ran.
func (f *endUserToolChat) integrationStep(t *testing.T, attribution *types.RunAttribution, meanwhile func()) {
	t.Helper()
	m, err := manifest.Parse([]byte(signManifest), manifest.TrustCurated)
	require.NoError(t, err)
	reg := httpaction.NewExecutorRegistry()
	require.NoError(t, reg.Register("signer.sign", func(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
		meanwhile()
		// A refused store is the executor's to report.
		_, _ = call.Site.Attachments.Save(ctx, httpaction.AttachmentFile{Filename: "a.txt", Content: []byte("a")})
		return &httpaction.Result{StatusCode: 200, Data: map[string]any{"signature": "s"}}, nil
	}))
	act := NewActionActivityWith(catalog.New([]*reliantv1.IntegrationManifest{m}),
		httpaction.NewRunner(netguard.New()).WithExecutors(reg), staticCred{id: "conn_s", secret: "k"}).
		WithAttachments(rowreads.WithRepo(f.h.Repo()))
	out := execute(t, f, "Action", act.Execute, ActivityInput{Runtime: f.runtime(attribution), Node: &reliantv1.Node{
		Id: "sign", Type: "action", Args: &reliantv1.Node_Action{Action: &reliantv1.ActionArgs{
			Uses: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "signer/sign@1"}},
			With: map[string]*structpb.Value{"text": structpb.NewStringValue("hello")},
		}},
	}})
	require.False(t, out.GetIsError(), out.GetContent())
}

func (f *endUserToolChat) saveInjectedFile(t *testing.T, attribution *types.RunAttribution) {
	t.Helper()
	act := NewSaveMessageActivity(SaveMessageDeps{Store: rowreads.WithRepo(f.h.Repo()), Threads: newThreadsFor(f.h)})
	execute(t, f, "SaveMessage", act.Execute, ActivityInput{Runtime: f.runtime(attribution), Node: &reliantv1.Node{
		Type: "save_message", Args: &reliantv1.Node_SaveMessageNode{SaveMessageNode: &reliantv1.SaveMessageNodeArgs{
			ResolvedRole: "user", ResolvedContent: "look",
			ResolvedInjectFiles: []*reliantv1.InjectFileMsg{{Filename: "shot.png", MimeType: "image/png", Data: testPNG}},
		}},
	}})
}

// A file a run's activity stores is its end user's or is not stored: what the
// run was started for is on its input, so it holds though the end user is
// deleted before or during the work.
func TestRunAttachmentsAreTheEndUsersOrNotStored(t *testing.T) {
	t.Parallel()
	attributed := func(f *endUserToolChat) *types.RunAttribution {
		return &types.RunAttribution{OrgID: "org", RunID: f.chat, EndUserID: f.endUser}
	}
	// theirsOrNone is for a call the chat was read before: what it stores may
	// be kept for the end user, or be refused.
	const theirs, theirsOrNone, none = "theirs", "theirs or none", "none"
	for name, tc := range map[string]struct {
		run  func(t *testing.T, f *endUserToolChat)
		want string
	}{
		"a tool's picture": {want: theirs, run: func(t *testing.T, f *endUserToolChat) {
			f.view(t, attributed(f), func() {})
		}},
		"a tool's picture, the run not attributed": {want: theirs, run: func(t *testing.T, f *endUserToolChat) {
			f.view(t, nil, func() {})
		}},
		"a tool's picture, deleted during the call": {want: theirsOrNone, run: func(t *testing.T, f *endUserToolChat) {
			f.view(t, attributed(f), func() { f.deleteEndUser(t) })
		}},
		"a tool's picture, deleted during the call, the run not attributed": {want: theirsOrNone, run: func(t *testing.T, f *endUserToolChat) {
			f.view(t, nil, func() { f.deleteEndUser(t) })
		}},
		"a tool's picture, deleted before the step": {want: none, run: func(t *testing.T, f *endUserToolChat) {
			before := attributed(f)
			f.deleteEndUser(t)
			f.view(t, before, func() {})
		}},
		"a tool's picture, deleted before the run loaded again": {want: none, run: func(t *testing.T, f *endUserToolChat) {
			f.deleteEndUser(t)
			f.view(t, &types.RunAttribution{OrgID: "org", RunID: f.chat}, func() {})
		}},
		"an integration step's file": {want: theirs, run: func(t *testing.T, f *endUserToolChat) {
			f.integrationStep(t, attributed(f), func() {})
		}},
		"an integration step's file, the run not attributed": {want: theirs, run: func(t *testing.T, f *endUserToolChat) {
			f.integrationStep(t, nil, func() {})
		}},
		"an integration step's file, deleted during the call": {want: theirsOrNone, run: func(t *testing.T, f *endUserToolChat) {
			f.integrationStep(t, attributed(f), func() { f.deleteEndUser(t) })
		}},
		"an integration step's file, deleted during the call, the run not attributed": {want: theirsOrNone, run: func(t *testing.T, f *endUserToolChat) {
			f.integrationStep(t, nil, func() { f.deleteEndUser(t) })
		}},
		"an injected file": {want: theirs, run: func(t *testing.T, f *endUserToolChat) {
			f.saveInjectedFile(t, attributed(f))
		}},
		"an injected file, deleted before the save": {want: none, run: func(t *testing.T, f *endUserToolChat) {
			before := attributed(f)
			f.deleteEndUser(t)
			f.saveInjectedFile(t, before)
		}},
		"an injected file, deleted before the run loaded again": {want: none, run: func(t *testing.T, f *endUserToolChat) {
			f.deleteEndUser(t)
			f.saveInjectedFile(t, &types.RunAttribution{OrgID: "org", RunID: f.chat})
		}},
		"an injected file, the run naming another": {want: none, run: func(t *testing.T, f *endUserToolChat) {
			f.saveInjectedFile(t, &types.RunAttribution{OrgID: "org", RunID: f.chat, EndUserID: uuid.NewString()})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEndUserToolChat(t)
			tc.run(t, f)
			switch stored := f.storedFor(t); tc.want {
			case theirs:
				assert.Equal(t, []string{f.endUser}, stored)
			case theirsOrNone:
				for _, got := range stored {
					assert.Equal(t, f.endUser, got)
				}
			default:
				assert.Empty(t, stored)
			}
		})
	}
}
