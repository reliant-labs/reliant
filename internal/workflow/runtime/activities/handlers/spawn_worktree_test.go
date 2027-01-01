// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

type spawnWorktreeFixture struct {
	*activityPlacementFixture
	chatID   string
	activity *CreateWorkflowWithThreadActivity
}

func newSpawnWorktreeFixture(t *testing.T) *spawnWorktreeFixture {
	t.Helper()
	f := newActivityPlacementFixture(t)
	return &spawnWorktreeFixture{
		activityPlacementFixture: f,
		chatID:                   f.chat(t, ""),
		activity:                 NewCreateWorkflowWithThreadActivity(threads.New(threads.Deps{Repo: rowreads.WithRepo(f.repo), Messages: store.NewMessageExtStore(f.repo.ORM()), Senders: store.NewThreadExtStore(f.repo.ORM())}), rowreads.WithRepo(f.repo), workflowRunsOf(f.repo)),
	}
}

func (f *spawnWorktreeFixture) spawn(t *testing.T, worktree, threadID string) CreateWorkflowWithThreadOutput {
	t.Helper()
	if threadID == "" {
		threadID = uuid.NewString()
	}
	origin := db.ThreadOriginSpawn
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(f.activity.Execute)
	val, err := env.ExecuteActivity(f.activity.Execute, CreateWorkflowWithThreadInput{
		WorkflowID:   uuid.NewString(),
		WorkflowName: "builtin://agent",
		ChatID:       f.chatID,
		ThreadID:     threadID,
		Origin:       &origin,
		Worktree:     worktree,
	})
	require.NoError(t, err)
	var out CreateWorkflowWithThreadOutput
	require.NoError(t, val.Get(&out))
	if out.Refusal == "" {
		out.ThreadID = threadID
	}
	return out
}

func TestSpawnWorktree_BindsThreadByNameAndByID(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	wtID := f.worktree(t, "feature-x", "daemon-b")

	for _, ref := range []string{"feature-x", wtID} {
		out := f.spawn(t, ref, "")
		require.Empty(t, out.Refusal, ref)
		th, err := store.GetThread(context.Background(), f.repo.ORM(), out.ThreadID)
		require.NoError(t, err)
		require.NotNil(t, th.WorktreeID, ref)
		assert.Equal(t, wtID, *th.WorktreeID)
	}
}

func TestSpawnWorktree_OmittedLeavesThreadUnbound(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	f.worktree(t, "feature-x", "daemon-b")
	out := f.spawn(t, "", "")
	require.Empty(t, out.Refusal)
	th, err := store.GetThread(context.Background(), f.repo.ORM(), out.ThreadID)
	require.NoError(t, err)
	assert.Nil(t, th.WorktreeID, "no worktree param keeps the inherit-the-chat default")
}

func TestSpawnWorktree_Refusals(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	ctx := context.Background()
	f.worktree(t, "good", "daemon-b")

	creating := f.worktree(t, "creating", "daemon-b")
	failed := f.worktree(t, "failed", "daemon-b")
	archived := f.worktree(t, "archived", "daemon-b")
	for id, st := range map[string]reliantv1.WorktreeStatus{
		creating: reliantv1.WorktreeStatus_WORKTREE_STATUS_CREATING,
		failed:   reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED,
	} {
		w, err := store.GetWorktree(ctx, f.repo.ORM(), id)
		require.NoError(t, err)
		w.Status = int32(st)
		require.NoError(t, rowreads.Of(f.repo).UpdateWorktree(ctx, w))
	}
	require.NoError(t, rowreads.Of(f.repo).ArchiveWorktree(ctx, archived))

	// A worktree of another project.
	otherProject := uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(f.repo).CreateProject(ctx, &db.Project{ID: otherProject, Name: "O", Path: "/o", UserID: f.userID, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	foreign := &core.Worktree{ID: uuid.NewString(), Name: "foreign", Path: "/o/wt", Branch: "foreign", ProjectID: otherProject, Status: 1, CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(f.repo).CreateWorktree(ctx, foreign))

	cases := map[string]string{
		"nope":     "does not exist",
		"creating": "still being created",
		"failed":   "failed to be created",
		"archived": "is archived",
		foreign.ID: "different project",
		"foreign":  "does not exist",
	}
	for ref, want := range cases {
		out := f.spawn(t, ref, "")
		assert.Contains(t, out.Refusal, want, ref)
		assert.Contains(t, out.Refusal, `"good"`, "refusal must list the usable worktrees: %s", ref)
		list := out.Refusal[strings.Index(out.Refusal, "Active worktrees"):]
		assert.NotContains(t, list, `"creating"`, "only ACTIVE worktrees are listed")
		assert.NotContains(t, list, `"archived"`, "only ACTIVE worktrees are listed")
	}
}

func TestSpawnWorktree_ResumeMustMatchBinding(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	f.worktree(t, "a", "daemon-b")
	f.worktree(t, "b", "daemon-b")

	first := f.spawn(t, "a", "")
	require.Empty(t, first.Refusal)

	// Same workspace: fine, and still bound.
	again := f.spawn(t, "a", first.ThreadID)
	require.Empty(t, again.Refusal)

	// Different workspace: refused, binding untouched.
	moved := f.spawn(t, "b", first.ThreadID)
	assert.Contains(t, moved.Refusal, "already bound")
	th, err := store.GetThread(context.Background(), f.repo.ORM(), first.ThreadID)
	require.NoError(t, err)
	assert.Equal(t, "a", mustWorktree(t, f, *th.WorktreeID).Name)

	// An unbound conversation (chat's own workspace) is not silently rebound.
	plain := f.spawn(t, "", "")
	require.Empty(t, plain.Refusal)
	rebound := f.spawn(t, "a", plain.ThreadID)
	assert.Contains(t, rebound.Refusal, "already bound")
	assert.Contains(t, rebound.Refusal, "this chat's own workspace")
}

func mustWorktree(t *testing.T, f *spawnWorktreeFixture, id string) *core.Worktree {
	t.Helper()
	w, err := store.GetWorktree(context.Background(), f.repo.ORM(), id)
	require.NoError(t, err)
	return w
}

func TestEffectiveWorktreeID_ThreadBeatsChat(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	ctx := context.Background()
	chatWT := f.worktree(t, "chat-wt", "daemon-a")
	threadWT := f.worktree(t, "thread-wt", "daemon-b")
	chatID := f.chat(t, chatWT)
	chat, err := store.GetChat(ctx, f.repo.ORM(), chatID)
	require.NoError(t, err)

	// Unbound thread and unknown thread both fall back to the chat's.
	f.chatID = chatID
	plain := f.spawn(t, "", "")
	got, bound, err := effectiveWorktreeID(ctx, rowreads.WithRepo(f.repo), chat, plain.ThreadID)
	require.NoError(t, err)
	assert.False(t, bound)
	assert.Equal(t, chatWT, *got)
	got, bound, err = effectiveWorktreeID(ctx, rowreads.WithRepo(f.repo), chat, "no-such-thread")
	require.NoError(t, err)
	assert.False(t, bound)
	assert.Equal(t, chatWT, *got)

	// A bound thread wins, so tools route to ITS worktree's daemon.
	spawned := f.spawn(t, "thread-wt", "")
	require.Empty(t, spawned.Refusal)
	got, bound, err = effectiveWorktreeID(ctx, rowreads.WithRepo(f.repo), chat, spawned.ThreadID)
	require.NoError(t, err)
	assert.True(t, bound)
	assert.Equal(t, threadWT, *got)
}

func TestLoadWorktreeInfo_ThreadBoundRoutesToWorktreeOwner(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	ctx := context.Background()
	wtID := f.worktree(t, "feature-x", "daemon-b")
	chat, err := store.GetChat(ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	project, err := store.GetProject(ctx, f.repo.ORM(), f.projectID)
	require.NoError(t, err)
	a := &ExecuteToolsActivity{repo: rowreads.WithRepo(f.repo), rows: workspaceRowsOf(f.repo)}

	spawned := f.spawn(t, "feature-x", "")
	info, _, err := a.loadWorktreeInfo(ctx, chat, project, spawned.ThreadID)
	require.NoError(t, err)
	assert.Equal(t, wtID, info.ID)
	assert.Equal(t, "daemon-b", info.DaemonID)
	assert.Contains(t, info.Path, "feature-x")

	// The parent thread (no binding) stays on the main checkout, which is
	// resolved on the call's machine (buildToolRequest), never projects.path.
	info, _, err = a.loadWorktreeInfo(ctx, chat, project, "main-thread")
	require.NoError(t, err)
	assert.Empty(t, info.ID)
	assert.Empty(t, info.Path)

	// A bound thread whose workspace was archived fails loudly instead of
	// running in the project checkout.
	require.NoError(t, rowreads.Of(f.repo).ArchiveWorktree(ctx, wtID))
	_, _, err = a.loadWorktreeInfo(ctx, chat, project, spawned.ThreadID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "archived")

	// That refusal is for machine tools. A tool that never touches the
	// machine still runs, so an agent resumed after its workspace was
	// archived can report and message its parent (obs 7d1425f4, c405d76f).
	_, errMsg := a.loadToolExecutionContext(ctx, f.chatID, spawned.ThreadID, "shell", "{}", "call-1", "")
	assert.Contains(t, errMsg, "archived", "a machine tool is still refused")
	for _, name := range []string{"spawn_send", "report_bug", "load_tool"} {
		tec, errMsg := a.loadToolExecutionContext(ctx, f.chatID, spawned.ThreadID, name, "{}", "call-1", "")
		require.Empty(t, errMsg, name)
		assert.Empty(t, tec.worktree.Path, "%s runs without the archived workspace", name)
		assert.False(t, tec.worktreeThreadBound, name)
	}
}

// obs 0cea454a: a parent archived its idle sub-agent's worktree with the
// worktree tool's delete, then resumed the sub-agent, and every machine tool
// refused ("archived with preserved work ... recovery UI"), so the sub-agent
// could not continue. The resumed sub-agent's first batch now takes the
// worktree back while its directory is in place: the row is live, the daemon
// retires the archive's fence, and the model is told. A hand-made archive
// whose work was saved is still refused, with the way out for a sub-agent.
func TestEnsureBatchWorkspace_ResumedSubAgentGetsItsHandArchivedWorktreeBack(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	ctx := context.Background()
	wtID := f.worktree(t, "feature-x", "daemon-b")
	spawned := f.spawn(t, "feature-x", "")
	require.Empty(t, spawned.Refusal)
	require.NoError(t, rowreads.Of(f.repo).ArchiveWorktree(ctx, wtID))
	archived := mustWorktree(t, f, wtID)
	require.NotNil(t, archived.DeletedAt)

	executor := &daemonLikeExecutor{}
	executor.ensure = func(req toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
		return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspacePresent, Path: req.Path}, nil
	}
	a := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.repo), Rows: workspaceRowsOf(f.repo), ToolCalls: toolCallsOf(f.repo), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.repo.ORM())}).
		WithWorktreeReviver(store.NewWorktreeExtStore(f.repo.ORM()))
	rtx := &types.RuntimeContext{ChatID: f.chatID, Thread: spawned.ThreadID, ProjectPath: "/home/u/projects/p"}
	calls := []message.ToolCall{bashCall("git status")}
	runsAll := func(message.ToolCall) bool { return false }

	got := a.ensureBatchWorkspace(ctx, rtx, calls, runsAll, "")
	require.Empty(t, got.blocked)
	require.Equal(t, 1, executor.ensureCount())
	req := executor.ensures[0]
	assert.Equal(t, archived.Path, req.Path)
	assert.Equal(t, strconv.FormatInt(archived.DeletedAt.UnixNano(), 10), req.Retire, "the daemon retires the archive's fence first")
	assert.Contains(t, got.note, "[Workspace restored]")
	assert.Contains(t, got.note, "archived by hand")
	wt := mustWorktree(t, f, wtID)
	assert.Nil(t, wt.DeletedAt, "the worktree is live again")

	// The calls after it load the workspace as live.
	_, errMsg := a.loadToolExecutionContext(ctx, f.chatID, spawned.ThreadID, "shell", "{}", "call-1", "")
	assert.Empty(t, errMsg)

	// Saved work is never revived from the branch: refused, naming the way out.
	require.NoError(t, rowreads.Of(f.repo).ArchiveWorktree(ctx, wtID))
	require.NoError(t, rowreads.Of(f.repo).MergeWorktreeCleanupMetadata(ctx, wtID, func(m *db.CleanupMetadata, _ bool) bool {
		m.SnapshotRefs = []string{"refs/reliant/wip/" + wtID + "/root/1"}
		return true
	}))
	got = a.ensureBatchWorkspace(ctx, rtx, calls, runsAll, "")
	assert.Contains(t, got.blocked, "preserved work")
	assert.Contains(t, got.blocked, `spawn_send to "parent"`)
	assert.Contains(t, got.blocked, "branch `feature-x`")
	assert.Equal(t, 1, executor.ensureCount(), "nothing is sent to the machine")
	assert.NotNil(t, mustWorktree(t, f, wtID).DeletedAt)
}

// capturingExecutor records the ToolRequest it is handed.
type capturingExecutor struct {
	mockToolExecutor
	got *toolexec.ToolRequest
}

func (c *capturingExecutor) ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	c.got = req
	return &toolexec.ToolResult{Success: true, Content: "ok"}, nil
}

// The production shape: the launcher always injects project_path (the chat's
// checkout), a spawned child inherits it as the tools' projectPathOverride,
// and the parent may carry an explicit daemon selector. A child spawned with a
// worktree must still run in THAT checkout on THAT owner.
func TestSpawnWorktree_ChildToolsRunInWorktreeDespiteInheritedOverrides(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	wtID := f.worktree(t, "feature-x", "daemon-b")
	spawned := f.spawn(t, "feature-x", "")
	require.Empty(t, spawned.Refusal)
	wt := mustWorktree(t, f, wtID)

	run := func(thread string, override string, sel *types.DaemonSelector) *toolexec.ToolRequest {
		exec := &capturingExecutor{mockToolExecutor: *newMockToolExecutor()}
		act := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.repo), Rows: workspaceRowsOf(f.repo), ToolCalls: toolCallsOf(f.repo), ToolExecutor: exec, Preemption: store.NewAgentMessageExtStore(f.repo.ORM())})
		fn := func(ctx context.Context) (message.ToolResult, error) {
			return act.executeSingleTool(ctx, nil, f.chatID, thread, "shell", `{"command":"pwd"}`,
				"tc-"+uuid.NewString(), "act", "run", 1, override, sel), nil
		}
		env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
		env.RegisterActivity(fn)
		_, err := env.ExecuteActivity(fn)
		require.NoError(t, err)
		require.NotNil(t, exec.got)
		return exec.got
	}

	mainCheckout := "/home/u/projects/p"
	parentSel := &types.DaemonSelector{ID: "daemon-parent"}
	f.installOn(t, "daemon-parent", mainCheckout)

	child := run(spawned.ThreadID, mainCheckout, parentSel)
	assert.Equal(t, wt.Path, child.WorktreePath, "thread-bound worktree beats the inherited project_path")
	assert.Equal(t, wtID, child.WorktreeID)
	require.NotNil(t, child.DaemonSelector)
	assert.Equal(t, "daemon-b", child.DaemonSelector.ID, "worktree owner beats the inherited selector")

	// Unchanged for the parent thread: the override and selector still win.
	parent := run("parent-thread", mainCheckout, parentSel)
	assert.Equal(t, mainCheckout, parent.WorktreePath)
	require.NotNil(t, parent.DaemonSelector)
	assert.Equal(t, "daemon-parent", parent.DaemonSelector.ID)
}

// The CreateWorkflowWithThread activity hands the worktree's checkout path
// back so the spawn can make it the child's working directory; a resumed
// thread that was bound reports it too, and an unbound one reports none.
func TestSpawnWorktree_ActivityReturnsWorktreePath(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	wtID := f.worktree(t, "feature-x", "daemon-b")
	wt := mustWorktree(t, f, wtID)

	first := f.spawn(t, "feature-x", "")
	assert.Equal(t, wt.Path, first.WorktreePath)
	resumed := f.spawn(t, "feature-x", first.ThreadID)
	assert.Equal(t, wt.Path, resumed.WorktreePath)
	assert.Empty(t, f.spawn(t, "", "").WorktreePath)
}

func TestThreadBoundExplicit(t *testing.T) {
	t.Parallel()

	sel := &types.DaemonSelector{ID: "x"}
	assert.Nil(t, threadBoundExplicit(true, "owner", sel), "system-prompt/MCP routing follows the thread's worktree owner")
	assert.Equal(t, sel, threadBoundExplicit(false, "owner", sel))
	assert.Equal(t, sel, threadBoundExplicit(true, "", sel))
}

// The prompt's "Your working directory" line takes the worktree path
// streamLLMResponse resolves for the thread, never the inherited project path.
func TestSystemPromptWorkingDirectory_IsTheThreadWorktree(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}
	prompts := activity.getSystemPrompts(nil, "/main/checkout", "/wt/feature-x", nil, nil, nil, true)
	joined := strings.Join(prompts, "\n")
	assert.Contains(t, joined, "/wt/feature-x")
	assert.NotContains(t, joined, "/main/checkout")
}

// The "create a worktree with the worktree tool" line is emitted only when the
// step can reach that tool, so it never points at a tool load_tool refuses.
func TestSystemPrompt_WorktreeLineFollowsReachability(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}
	const line = "create a worktree with the worktree tool"
	// The line steers; it does not forbid, and the user's own memory wins.
	steer := strings.Join(activity.getSystemPrompts(nil, "/p", "", nil, nil, nil, true), "\n")
	assert.Contains(t, steer, "prefer to "+line)
	assert.Contains(t, steer, "memory says where worktrees go, follow that instead")
	assert.NotContains(t, steer, "never `git worktree add`")
	with := strings.Join(activity.getSystemPrompts(nil, "/p", "", nil, nil, nil, true), "\n")
	without := strings.Join(activity.getSystemPrompts(nil, "/p", "", nil, nil, nil, false), "\n")
	assert.Contains(t, with, line)
	assert.NotContains(t, without, line)
}

// Archiving releases a name, so an archived row and a live one can share it.
// A spawn by that name binds the live row, and with only archived rows left
// it is refused as archived.
func TestSpawnWorktree_ResolvesTheLiveRowOfAReusedName(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	ctx := context.Background()

	oldID := f.worktree(t, "feat", "daemon-b")
	require.NoError(t, rowreads.Of(f.repo).ArchiveWorktree(ctx, oldID))
	liveID := f.worktree(t, "feat", "daemon-b")

	out := f.spawn(t, "feat", "")
	require.Empty(t, out.Refusal)
	th, err := store.GetThread(ctx, f.repo.ORM(), out.ThreadID)
	require.NoError(t, err)
	require.NotNil(t, th.WorktreeID)
	assert.Equal(t, liveID, *th.WorktreeID)

	require.NoError(t, rowreads.Of(f.repo).ArchiveWorktree(ctx, liveID))
	out = f.spawn(t, "feat", "")
	assert.Contains(t, out.Refusal, "is archived")
}

// A sub-agent spawned into a worktree has its batch's directory checked — and
// recovered — at that worktree's path on that worktree's owner, whatever the
// run inherited from its parent: the same directory and daemon its calls run
// on. When the worktree cannot be recreated, the batch is not moved to the
// main checkout (it would write to the wrong branch); the sub-agent is told
// its workspace is gone instead.
func TestEnsureBatchWorkspace_ThreadBoundWorktree(t *testing.T) {
	t.Parallel()

	f := newSpawnWorktreeFixture(t)
	ctx := context.Background()
	wtID := f.worktree(t, "feature-x", "daemon-b")
	spawned := f.spawn(t, "feature-x", "")
	require.Empty(t, spawned.Refusal)
	wt := mustWorktree(t, f, wtID)

	executor := &daemonLikeExecutor{}
	a := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.repo), Rows: workspaceRowsOf(f.repo), ToolCalls: toolCallsOf(f.repo), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.repo.ORM())})
	rtx := &types.RuntimeContext{
		ChatID: f.chatID, Thread: spawned.ThreadID,
		ProjectPath:    "/home/u/projects/p",
		DaemonSelector: &types.DaemonSelector{ID: "daemon-parent"},
	}
	calls := []message.ToolCall{bashCall("git status")}
	runsAll := func(message.ToolCall) bool { return false }

	got := a.ensureBatchWorkspace(ctx, rtx, calls, runsAll, "")
	require.Equal(t, 1, executor.ensureCount())
	req := executor.ensures[0]
	assert.Equal(t, wt.Path, req.Path, "the thread's worktree, not the inherited project path")
	assert.True(t, req.Repair, "the thread's worktree is recreatable from its branch")
	assert.Equal(t, wtID, req.WorktreeID)
	assert.Equal(t, "feature-x", req.Branch)
	assert.Empty(t, req.FallbackPath, "a thread-bound workspace never falls back to the main checkout")
	assert.Equal(t, spawned.ThreadID, req.Audience)
	require.NotNil(t, executor.selectors[0])
	assert.Equal(t, "daemon-b", executor.selectors[0].ID, "checked on the worktree's owner, not the parent's pin")
	assert.Empty(t, got.path)
	assert.Empty(t, got.note)

	executor.ensure = func(req toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
		return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceFallback, Path: "/home/u", Detail: "branch 'feature-x' no longer exists"}, nil
	}
	got = a.ensureBatchWorkspace(ctx, rtx, calls, runsAll, "")
	assert.Empty(t, got.path, "the batch is not moved off the thread's workspace")
	assert.Empty(t, got.note)
	// Refused, not run into the missing directory: a write would create it.
	refusal := got.refusalFor(calls[0])
	assert.Contains(t, refusal, "Nothing ran")
	assert.Contains(t, refusal, `"feature-x"`)
	assert.Contains(t, refusal, "no longer exists")
	assert.Contains(t, refusal, "the agent that spawned you")

	// Its directory is there but lost its git repository: refused as well.
	executor.ensure = unlinkedEnsure(wt.Path)
	refusal = a.ensureBatchWorkspace(ctx, rtx, calls, runsAll, "").refusalFor(calls[0])
	assert.Contains(t, refusal, `Nothing ran: the workspace "feature-x"`)
	assert.Contains(t, refusal, "has no record of it")
	assert.Contains(t, refusal, "the agent that spawned you")
	assert.NotContains(t, refusal, moveToMainMenuLabel, "the chat's menu moves its own workspace only")
}
