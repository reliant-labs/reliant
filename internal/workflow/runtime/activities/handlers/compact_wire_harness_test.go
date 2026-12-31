// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llmusage/llmusagetest"
	"github.com/reliant-labs/reliant/internal/models/message"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// wireThread is a thread whose requests go through the real Claude
// subscription driver to a server standing in for Anthropic, so a test reads
// the bytes a provider would.
type wireThread struct {
	t      *testing.T
	h      *IdempotencyTestHelper
	chat   *db.Chat
	thread string
	model  models.Model
	cfg    *cfgpkg.Config
	router toolexec.DaemonRouter

	ln net.Listener

	mu      sync.Mutex
	bodies  [][]byte
	replies []wireReply
	// onRequest, when set, runs as a request arrives, before its reply.
	onRequest func(n int)
	// onResolve, when set, runs as a request's provider is resolved.
	onResolve func(context.Context)
	// stop, closed, cancels the compaction under way.
	stop chan struct{}
	// recorded replaces the store the thread's turns are recorded in.
	recorded ThreadTurns
}

// wireReply is one scripted answer. The zero value is the text "ok".
type wireReply struct {
	text      string
	thinking  string
	signature string
	calls     []message.ToolCall
	empty     bool // no content at all
	hang      bool // no answer until the client hangs up
	// status and body answer with an HTTP error instead.
	status int
	body   string
}

// wireModel is the production model, whose requests carry adaptive thinking.
func wireModel(t *testing.T, id models.ModelID) models.Model {
	t.Helper()
	def, ok := models.MustGetRegistry().GetDefinition(string(id))
	require.True(t, ok)
	model := def.ToModel()
	for _, p := range def.Providers {
		if p.Driver == "claude" {
			model.APIModel = p.APIModel
		}
	}
	return model
}

// newWireThread is a chat named id with one user message. Its ids and paths
// are fixed, so two runs of one scenario send the same bytes.
func newWireThread(t *testing.T, id string) *wireThread {
	t.Helper()
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	project := h.CreateTestProjectWithPath(ctx, "proj-"+id, "user-"+id, "/work/primary")
	chat := h.CreateTestChat(ctx, "chat-"+id, project.ID, project.UserID)
	w := &wireThread{t: t, h: h, chat: chat, thread: chat.ID, model: wireModel(t, models.Claude56Opus), cfg: &cfgpkg.Config{}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	w.ln = ln
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go w.serve(conn)
		}
	}()
	w.user("start the work")
	return w
}

// serve answers one request. It reads a raw connection rather than using
// httptest because the driver writes an exact-cased "host" header beside Go's
// own Host line, which net/http rejects as a duplicate.
func (w *wireThread) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := textproto.NewReader(bufio.NewReader(conn))
	if _, err := r.ReadLine(); err != nil { // request line
		return
	}
	header, err := r.ReadMIMEHeader()
	if err != nil {
		return
	}
	size, err := strconv.Atoi(header.Get("Content-Length"))
	if err != nil {
		return
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r.R, body); err != nil {
		return
	}
	w.mu.Lock()
	w.bodies = append(w.bodies, body)
	n := len(w.bodies)
	var reply wireReply
	if len(w.replies) > 0 {
		reply, w.replies = w.replies[0], w.replies[1:]
	}
	onRequest := w.onRequest
	w.mu.Unlock()
	if onRequest != nil {
		onRequest(n)
	}
	answer := func(status int, contentType, body string) {
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
			status, http.StatusText(status), contentType, len(body), body)
	}
	if reply.hang {
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	if reply.status != 0 {
		answer(reply.status, "application/json", reply.body)
		return
	}
	if reply.text == "" && len(reply.calls) == 0 && !reply.empty {
		reply.text = "ok"
	}
	var stream strings.Builder
	send := func(event map[string]any) {
		raw, _ := json.Marshal(event)
		_, _ = fmt.Fprintf(&stream, "event: %s\ndata: %s\n\n", event["type"], raw)
	}
	send(map[string]any{"type": "message_start", "message": map[string]any{
		"id": "m", "type": "message", "role": "assistant", "content": []any{}, "model": "x",
		"usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
	}})
	index := 0
	block := func(start map[string]any, deltas ...map[string]any) {
		send(map[string]any{"type": "content_block_start", "index": index, "content_block": start})
		for _, d := range deltas {
			send(map[string]any{"type": "content_block_delta", "index": index, "delta": d})
		}
		send(map[string]any{"type": "content_block_stop", "index": index})
		index++
	}
	if reply.thinking != "" {
		block(map[string]any{"type": "thinking", "thinking": "", "signature": ""},
			map[string]any{"type": "thinking_delta", "thinking": reply.thinking},
			map[string]any{"type": "signature_delta", "signature": reply.signature})
	}
	if reply.text != "" {
		block(map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text_delta", "text": reply.text})
	}
	stop := "end_turn"
	for _, call := range reply.calls {
		stop = "tool_use"
		block(map[string]any{"type": "tool_use", "id": call.ID, "name": "mcp__" + call.Name, "input": map[string]any{}},
			map[string]any{"type": "input_json_delta", "partial_json": call.Input})
	}
	send(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 1}})
	send(map[string]any{"type": "message_stop"})
	answer(http.StatusOK, "text/event-stream", stream.String())
}

// reply queues the answers to the next requests.
func (w *wireThread) reply(replies ...wireReply) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.replies = append(w.replies, replies...)
}

// requests are the bodies received so far.
func (w *wireThread) requests() []wireRequest {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]wireRequest, len(w.bodies))
	for i, b := range w.bodies {
		out[i].raw = wireVolatile.ReplaceAllString(string(b), "$1=X;")
		require.NoError(w.t, json.Unmarshal([]byte(out[i].raw), &out[i].body))
	}
	return out
}

// wireVolatile is what the driver mints per request, in its uncached billing
// header.
var wireVolatile = regexp.MustCompile(`(cch|cc_prompt_id)=[^;]*;`)

type wireRequest struct {
	body map[string]any
	raw  string
}

func (w *wireThread) resolver() drivers.DriverResolver {
	return func(ctx context.Context, userID string, _ models.Preferences, opts ...llm.DriverOption) (llm.Driver, error) {
		if w.onResolve != nil {
			w.onResolve(ctx)
		}
		opts = append([]llm.DriverOption{llm.WithMaxTokens(w.model.DefaultMaxTokens)}, opts...)
		return drivers.GetDriverForModel(w.model, "claude", append(opts,
			llm.WithAPIKey("sk-ant-oat-test"), llm.WithBaseURL("http://"+w.ln.Addr().String()),
			llm.WithAccountMetadata(userID, "account-uuid", "a@example.com", "org-uuid"))...)
	}
}

func (w *wireThread) threads() *threads.Service { return newThreadsFor(w.h) }

func (w *wireThread) turns() ThreadTurns {
	if w.recorded != nil {
		return w.recorded
	}
	return store.NewThreadRequestSnapshotExtStore(w.h.Repo().ORM())
}

// callLLM is a new worker's CallLLM activity over the thread.
func (w *wireThread) callLLM() *CallLLMActivity {
	repo := w.h.Repo()
	a := NewCallLLMActivity(CallLLMDeps{
		Store: catalogpintest.Repo(w.t, repo), Mailbox: store.NewAgentMessageExtStore(repo.ORM()), Threads: w.threads(),
		Spawns: store.NewToolCallExtStore(repo.ORM()), ToolResults: toolCallsOf(repo),
		ToolsFactory:   tools.NewToolsFactory(&tools.ToolsOptions{Repo: repo.ORM()}),
		ConfigProvider: ambientConfigProvider{w.cfg}, DriverResolver: w.resolver(),
		MemoryRepos: store.NewThreadExtStore(repo.ORM()), ThreadCache: store.NewThreadExtStore(repo.ORM()),
		GroupFolders: store.NewStepExecutionExtStore(repo.ORM()), Turns: w.turns(),
		Triggers: NewTriggerReads(repo.ORM()),
	}).WithChatProjects(store.NewChatProjectExtStore(repo.ORM())).WithUsageRecorder(llmusagetest.New(w.t, repo))
	if w.router != nil {
		a = a.WithDaemonRouter(w.router)
	}
	return a
}

// turnInput is a turn as an agent loop runs it: a system prompt, preloaded
// tools and the whole registry loadable.
func (w *wireThread) turnInput(edit ...func(*RuntimeContext, *reliantv1.CallLLMArgs)) ActivityInput {
	args := &reliantv1.CallLLMArgs{
		Model:        &reliantv1.CelModelSelector{Value: &reliantv1.CelModelSelector_Literal{Literal: &reliantv1.ModelSelector{Id: string(w.model.ID)}}},
		SystemPrompt: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "You are an agent."}},
		ToolsConfig: &reliantv1.ToolsConfig{
			PreloadedTools: celStringListLiteral([]string{tools.ToolView, tools.ShellToolName, tools.ToolLoadTool}),
			LoadableTools:  celStringListLiteral([]string{"*"}),
		},
	}
	rtx := RuntimeContext{ChatID: w.chat.ID, Thread: w.thread, WorkflowID: "test-wf", StepID: "call_llm"}
	for _, e := range edit {
		e(&rtx, args)
	}
	return ActivityInput{Runtime: rtx, Node: &reliantv1.Node{Id: "call_llm", Type: "call_llm", Args: &reliantv1.Node_CallLlm{CallLlm: args}}}
}

func (w *wireThread) turn(input ActivityInput) *CallLLMOutput {
	w.t.Helper()
	var out CallLLMOutput
	require.NoError(w.t, w.h.ExecuteActivity(w.callLLM().Execute, input, &out))
	return &out
}

// compact runs a compaction the user asked for, on a new worker.
func (w *wireThread) compact(edit ...func(*RuntimeContext)) (*CompactOutput, error) {
	w.t.Helper()
	return w.compactOver(catalogpintest.Repo(w.t, w.h.Repo()), edit...)
}

// compactOver is compact over a store of the test's own. The activity's context
// ends when w.stop is closed.
func (w *wireThread) compactOver(repo CompactStore, edit ...func(*RuntimeContext)) (*CompactOutput, error) {
	w.t.Helper()
	a := NewCompactActivity(CompactDeps{Store: repo, Threads: w.threads(), Workflows: store.NewWorkflowExtStore(w.h.Repo().ORM()), Requests: w.callLLM()})
	input := CompactInput{ChatID: w.chat.ID, Thread: w.thread}.V3()
	input.Node.GetCompact().Force = &reliantv1.CelBool{Value: &reliantv1.CelBool_Literal{Literal: true}}
	for _, e := range edit {
		e(&input.Runtime)
	}
	var out CompactOutput
	err := w.h.ExecuteActivity(func(ctx context.Context, input ActivityInput) (CompactOutput, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-w.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		return a.Execute(ctx, input)
	}, input, &out)
	return &out, err
}

// windows is how many times the thread was compacted.
func (w *wireThread) windows() int {
	w.t.Helper()
	seq, err := store.GetMaxSequenceForThread(context.Background(), w.h.Repo().ORM(), w.thread)
	require.NoError(w.t, err)
	return seq
}

func (w *wireThread) save(opts threads.SaveMessageOpts) {
	w.t.Helper()
	opts.ChatID, opts.Thread = w.chat.ID, w.thread
	_, err := w.threads().SaveMessage(context.Background(), opts)
	require.NoError(w.t, err)
}

func (w *wireThread) user(text string) {
	w.t.Helper()
	w.save(threads.SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: text})
}

// toolTurn saves an assistant message that thinks and calls the shell, and
// the call's result.
func (w *wireThread) toolTurn(id, output string) {
	w.t.Helper()
	call := message.ToolCall{ID: id, Name: tools.ShellToolName, Input: `{"command":"ls"}`}
	w.save(threads.SaveMessageOpts{
		Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "Looking.",
		Thinking: &threads.ThinkingContent{Content: "think " + id, Signature: "sig-" + id}, ToolCalls: []message.ToolCall{call},
	})
	w.save(threads.SaveMessageOpts{
		Role:        int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
		ToolResults: []message.ToolResult{{ToolCallID: id, Name: call.Name, Content: output}},
	})
}

// threadsSave is the message making call, or carrying its output.
func threadsSave(call message.ToolCall, output string) threads.SaveMessageOpts {
	if output == "" {
		return threads.SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), ToolCalls: []message.ToolCall{call}}
	}
	return threads.SaveMessageOpts{
		Role:        int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
		ToolResults: []message.ToolResult{{ToolCallID: call.ID, Name: call.Name, Content: output}},
	}
}

// withSkillsAndMemory gives the project memories and a skill.
func (w *wireThread) withSkillsAndMemory() {
	w.cfg = &cfgpkg.Config{
		GlobalMemoryMD: "global memory", ProjectMemoryMD: "project memory", SnapshotSynced: true,
		RepoMemories: map[string]string{"api": "api memory", "web": "web memory"},
		Skills: []cfgpkg.StoredSkill{
			{Name: "deploy", SkillPath: "deploy", Description: "How to deploy", Body: "Deploy carefully."},
			{Name: "debug", SkillPath: "debug", Description: "How to debug", Body: "Debug patiently."},
		},
	}
}

// asGroupChat attaches a second project and makes the chat a group's, on a
// machine that answers with the chat's folder.
func (w *wireThread) asGroupChat() *groupFolderRouter {
	w.t.Helper()
	ctx, repo, machine := context.Background(), w.h.Repo(), testMachine
	require.NoError(w.t, store.UpdateChatActiveDaemon(ctx, repo.ORM(), w.chat.ID, &machine))
	api := &db.Project{ID: "api-" + w.chat.ID, UserID: w.chat.UserID, Name: "api", Path: "/work/api"}
	require.NoError(w.t, rowreads.Of(repo).CreateProject(ctx, api))
	installTestCheckout(w.t, repo, api.ID, w.chat.UserID, api.Path)
	require.NoError(w.t, store.AttachChatProject(ctx, repo.ORM(), &core.ChatProject{ChatID: w.chat.ID, ProjectID: api.ID, DaemonID: &machine, CreatedAt: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)}))
	_, err := w.h.DB().ExecContext(ctx, `UPDATE chats SET project_group_id = 'group' WHERE id = $1`, w.chat.ID)
	require.NoError(w.t, err)
	router := &groupFolderRouter{folder: "/home/u/.reliant/group-workspaces/" + w.chat.ID}
	w.router = router
	return router
}

// onSubAgent moves the harness to a new sub-agent thread of the chat.
func (w *wireThread) onSubAgent() {
	w.t.Helper()
	parent := w.chat.ID
	id := "sub-" + w.chat.ID
	_, err := rowreads.Of(w.h.Repo()).CreateThread(context.Background(), &db.Thread{ID: id, ChatID: w.chat.ID, ParentThreadID: &parent, Origin: db.ThreadOriginSpawn})
	require.NoError(w.t, err)
	w.h.CreateTestThreadAndContextWindow(context.Background(), w.chat.ID, id)
	w.thread = id
	w.user("do the sub-task")
}
