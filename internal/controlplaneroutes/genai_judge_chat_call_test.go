package controlplaneroutes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const genAIJudgeTestSecret = "internal-shared-test-key"

// countingJudgeStores answers nothing and counts every read, for the checks
// that must refuse before any.
type countingJudgeStores struct{ calls int }

func (s *countingJudgeStores) GetChatRow(context.Context, string) (*core.ChatRow, error) {
	s.calls++
	return nil, core.ErrChatNotFound
}

func (s *countingJudgeStores) GetThread(context.Context, string) (*core.Thread, error) {
	s.calls++
	return nil, nil
}

func (s *countingJudgeStores) FirstAssistantMessageInWindow(context.Context, string, string, string, string, time.Time, time.Time) (*core.Message, error) {
	s.calls++
	return nil, nil
}

func (s *countingJudgeStores) ListRecentTurnsBeforeSeq(context.Context, string, int64, int) ([]*core.Message, error) {
	s.calls++
	return nil, nil
}

func (s *countingJudgeStores) ListContentBlocksForMessages(context.Context, []string) ([]*core.MessageContentBlock, error) {
	s.calls++
	return nil, nil
}

func (s *countingJudgeStores) stores() GenAIJudgeStores {
	return GenAIJudgeStores{Chats: s, Threads: s, Messages: s, Blocks: s}
}

func judgeBody(org, chat, thread, run, node string, started, ended time.Time) string {
	b, _ := json.Marshal(genAIJudgeChatCallRequest{OrgID: org, ChatID: chat, ThreadID: thread, RunID: run, NodeID: node,
		StartedAt: started.Format(time.RFC3339Nano), EndedAt: ended.Format(time.RFC3339Nano)})
	return string(b)
}

func serveJudge(t *testing.T, h http.Handler, method, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, GenAIJudgeChatCallPath, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	return w
}

// Only the internal service reads a chat call, with a well-formed request
// for one bounded window; nothing is read before both hold.
func TestGenAIJudgeChatCallAuthenticationAndValidation(t *testing.T) {
	t.Parallel()
	token, err := auth.SignInternalServiceToken(genAIJudgeTestSecret)
	require.NoError(t, err)
	start := time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC)
	body := judgeBody("org-a", "chat-a", "thread-a", "", "", start, start.Add(time.Second))
	for _, tt := range []struct {
		name, method, token, body string
		status                    int
	}{
		{"missing", http.MethodPost, "", body, 401},
		{"user", http.MethodPost, "ordinary-user-jwt", body, 401},
		{"method", http.MethodGet, token, body, 405},
		{"unknown field", http.MethodPost, token, `{"org_id":"org-a","chat_id":"chat-a","thread_id":"t","user_id":"x"}`, 400},
		{"not json", http.MethodPost, token, `org_id=org-a`, 400},
		{"trailing", http.MethodPost, token, body + ` {}`, 400},
		{"too large", http.MethodPost, token, `{"org_id":"` + strings.Repeat("a", 9<<10) + `"}`, 400},
		{"no org", http.MethodPost, token, judgeBody("", "chat-a", "thread-a", "", "", start, start), 400},
		{"no chat", http.MethodPost, token, judgeBody("org-a", " ", "thread-a", "", "", start, start), 400},
		{"no thread", http.MethodPost, token, judgeBody("org-a", "chat-a", "", "", "", start, start), 400},
		{"no start", http.MethodPost, token, `{"org_id":"org-a","chat_id":"chat-a","thread_id":"t","ended_at":"2026-12-15T05:00:00Z"}`, 400},
		{"bad end", http.MethodPost, token, `{"org_id":"org-a","chat_id":"chat-a","thread_id":"t","started_at":"2026-12-15T05:00:00Z","ended_at":"yesterday"}`, 400},
		{"reversed", http.MethodPost, token, judgeBody("org-a", "chat-a", "thread-a", "", "", start, start.Add(-time.Second)), 400},
		{"over an hour", http.MethodPost, token, judgeBody("org-a", "chat-a", "thread-a", "", "", start, start.Add(time.Hour+time.Second)), 400},
		{"an hour", http.MethodPost, token, judgeBody("org-a", "chat-a", "thread-a", "", "", start, start.Add(time.Hour)), 200},
		{"valid", http.MethodPost, token, body, 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &countingJudgeStores{}
			w := serveJudge(t, NewGenAIJudgeChatCallHandler(s.stores(), oneKey(t, genAIJudgeTestSecret)), tt.method, tt.token, tt.body)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.status != 200 {
				require.Zero(t, s.calls)
				return
			}
			var out genAIJudgeChatCallResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
			require.Equal(t, genAIJudgeChatCallResponse{OrgID: "org-a", ChatID: "chat-a", Reason: genAIJudgeNotFound}, out)
		})
	}
	// No secret configured, or no stores wired: nothing is served, whatever
	// is presented.
	s := &countingJudgeStores{}
	require.Equal(t, 401, serveJudge(t, NewGenAIJudgeChatCallHandler(s.stores(), oneKey(t, "")), http.MethodPost, token, body).Code)
	require.Equal(t, 401, serveJudge(t, NewGenAIJudgeChatCallHandler(GenAIJudgeStores{Chats: s}, oneKey(t, genAIJudgeTestSecret)), http.MethodPost, token, body).Code)
	require.Zero(t, s.calls)
}

// judgeFixture is a Postgres with three chats of the same owner: one shared
// with acme, one of acme kept private, and one shared with globex. Each has
// one main thread with one context window, named after the chat.
type judgeFixture struct {
	env  *storetest.Env
	base time.Time
	seq  map[string]int64
}

func newJudgeFixture(t *testing.T) *judgeFixture {
	t.Helper()
	f := &judgeFixture{env: storetest.New(t), base: time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC), seq: map[string]int64{}}
	ctx := context.Background()
	for _, c := range []struct {
		id, org string
		shared  bool
	}{{"shared", "acme", true}, {"private", "acme", false}, {"globex", "globex", true}, {"long", "acme", true}} {
		org := c.org
		require.NoError(t, store.InsertChat(ctx, f.env.ORM, &core.Chat{
			ID: c.id, Title: c.id, ProjectID: storetest.SeedProjectID, UserID: "bob", OrgID: &org,
			CreatedAt: f.base, UpdatedAt: f.base, LastActive: f.base,
		}))
		_, err := rowreads.Of(f.env.Repo).CreateThread(ctx, &core.Thread{ID: c.id + "-main", ChatID: c.id, Origin: core.ThreadOriginMain, CreatedAt: f.base})
		require.NoError(t, err)
		_, err = store.InsertContextWindow(ctx, f.env.Repo.ORM(), &core.ContextWindow{ID: c.id + "-cw", ThreadID: c.id + "-main", CreatedAt: f.base})
		require.NoError(t, err)
		if c.shared {
			require.NoError(t, f.env.Repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
				changed, err := store.ApplyShareChange(ctx, f.env.ORM, core.ShareChange{Kind: core.ShareKindChat, ResourceID: c.id,
					OrgID: org, OwnerUserID: "bob", ActorUserID: "bob", Action: core.ShareActionShare, At: f.base})
				if err == nil && !changed {
					t.Errorf("sharing %s changed nothing", c.id)
				}
				return err
			}))
		}
	}
	return f
}

type judgeBlock struct {
	kind            reliantv1.ContentBlockType
	content, tool   string
	input, toolCall string
}

func text(s string) judgeBlock {
	return judgeBlock{kind: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, content: s}
}

// msg writes a message of chat's main thread at base+at, next in its seq.
func (f *judgeFixture) msg(t *testing.T, chat, id string, role reliantv1.MessageRole, at time.Duration, mutate func(*core.Message), blocks ...judgeBlock) {
	t.Helper()
	ctx := context.Background()
	f.seq[chat]++
	m := &core.Message{ID: id, ChatID: chat, Ordinal: f.seq[chat], Seq: f.seq[chat], ThreadID: chat + "-main", ContextWindowID: chat + "-cw",
		Role: role, CreatedAt: f.base.Add(at), UpdatedAt: f.base.Add(at)}
	if mutate != nil {
		mutate(m)
	}
	require.NoError(t, messagewrite.Over(f.env.Repo).CreateMessage(ctx, m))
	for i, b := range blocks {
		block := &core.MessageContentBlock{ID: id + "-b" + string(rune('0'+i)), MessageID: id, Position: i, BlockType: b.kind,
			CreatedAt: m.CreatedAt, UpdatedAt: m.CreatedAt}
		if b.content != "" {
			block.Content = &b.content
		}
		if b.tool != "" {
			block.ToolName = &b.tool
		}
		if b.input != "" {
			block.ToolInput = &b.input
		}
		if b.toolCall != "" {
			block.ToolCallID = &b.toolCall
		}
		require.NoError(t, messagewrite.Over(f.env.Repo).CreateContentBlock(ctx, block))
	}
}

func (f *judgeFixture) handler(t *testing.T) http.Handler {
	t.Helper()
	o := f.env.ORM
	return NewGenAIJudgeChatCallHandler(GenAIJudgeStores{
		Chats: store.NewChatExtStore(o), Threads: store.NewThreadExtStore(o),
		Messages: store.NewMessageExtStore(o), Blocks: store.NewMessageContentBlockExtStore(o),
	}, oneKey(t, genAIJudgeTestSecret))
}

// The judge reads one call of a chat shared with the requested org: its
// reply and the conversation before it, in a viewer's shape narrowed to
// text. A private chat, another org's, a missing chat or thread, and a
// window with no reply answer no content.
func TestGenAIJudgeChatCallReadsThroughTheChatsACL(t *testing.T) {
	t.Parallel()
	f := newJudgeFixture(t)
	user, asst := reliantv1.MessageRole_MESSAGE_ROLE_USER, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT
	hidden := func(m *core.Message) { s := reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN; m.DisplayStyle = &s }
	inRun := func(m *core.Message) { run, node := "run-1", "node-1"; m.RunID, m.NodeID = &run, &node }
	thinking := judgeBlock{kind: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_THINKING, content: "THINKING-SECRET"}
	redacted := judgeBlock{kind: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_REDACTED_THINKING, content: "REDACTED-CIPHERTEXT"}
	readFile := judgeBlock{kind: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL, tool: "read_file", input: `{"path":"/ARGUMENT-SECRET"}`, toolCall: "call-1"}
	fileResult := judgeBlock{kind: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, tool: "read_file", content: "TOOL-RESULT-SECRET", toolCall: "call-1"}
	// ask_user's result is one a viewer reads whole; the judge still never does.
	askResult := judgeBlock{kind: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, tool: "ask_user", content: "KEPT-RESULT-SECRET", toolCall: "call-0"}

	f.msg(t, "shared", "m1", reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, 0, nil, text("SYSTEM-PROMPT-SECRET"))
	for i := range 4 {
		f.msg(t, "shared", "old-u"+string(rune('0'+i)), user, time.Second, nil, text("old question"))
		f.msg(t, "shared", "old-a"+string(rune('0'+i)), asst, time.Second, nil, text("old answer"))
	}
	f.msg(t, "shared", "m2", user, 2*time.Second, nil, text("first question"))
	f.msg(t, "shared", "m3", asst, 3*time.Second, nil, thinking, text("first answer"), readFile)
	f.msg(t, "shared", "m4", reliantv1.MessageRole_MESSAGE_ROLE_TOOL, 4*time.Second, nil, fileResult)
	f.msg(t, "shared", "m5", user, 5*time.Second, nil, askResult)
	f.msg(t, "shared", "m6", user, 6*time.Second, hidden, text("HIDDEN-SECRET"))
	f.msg(t, "shared", "m7", user, 7*time.Second, nil, text("second question"))
	// The call: its span ran from 9s to 10s, and its reply is written at 10.5s.
	f.msg(t, "shared", "reply", asst, 10500*time.Millisecond, inRun, thinking, redacted, text("the answer"), readFile)
	f.msg(t, "shared", "later", asst, 12*time.Second, inRun, text("LATER-ANSWER"))
	f.msg(t, "shared", "tool-only", asst, 20*time.Minute, nil, readFile)
	f.msg(t, "private", "p1", asst, 10*time.Second, nil, text("PRIVATE-SECRET"))
	f.msg(t, "globex", "g1", asst, 10*time.Second, nil, text("GLOBEX-SECRET"))
	f.msg(t, "long", "l1", user, 9*time.Second, nil, text(strings.Repeat("q", genAIJudgeMaxRunes)))
	f.msg(t, "long", "l2", asst, 10*time.Second, nil, text(strings.Repeat("é", genAIJudgeMaxRunes+5)))

	token, err := auth.SignInternalServiceToken(genAIJudgeTestSecret)
	require.NoError(t, err)
	start, end := f.base.Add(9*time.Second), f.base.Add(10*time.Second)
	wantInput := strings.Join([]string{
		"user: old question", "assistant: old answer", "user: old question", "assistant: old answer",
		"user: first question", "assistant: first answer\n[tool call: read_file]", "user: second question",
	}, "\n\n")
	wantInput = "assistant: old answer\n\n" + wantInput // the eight newest with text
	for _, tt := range []struct {
		name string
		body string
		want genAIJudgeChatCallResponse
	}{
		{"the call", judgeBody("acme", "shared", "shared-main", "", "", start, end),
			genAIJudgeChatCallResponse{Readable: true, Input: wantInput, Output: "the answer\n[tool call: read_file]"}},
		{"its run and node", judgeBody("acme", "shared", "shared-main", "run-1", "node-1", start, end),
			genAIJudgeChatCallResponse{Readable: true, Input: wantInput, Output: "the answer\n[tool call: read_file]"}},
		{"another run", judgeBody("acme", "shared", "shared-main", "run-2", "", start, end),
			genAIJudgeChatCallResponse{Readable: true, Reason: genAIJudgeNoReply}},
		{"another node", judgeBody("acme", "shared", "shared-main", "", "node-2", start, end),
			genAIJudgeChatCallResponse{Readable: true, Reason: genAIJudgeNoReply}},
		{"no reply in the window", judgeBody("acme", "shared", "shared-main", "", "", f.base.Add(time.Hour), f.base.Add(time.Hour)),
			genAIJudgeChatCallResponse{Readable: true, Reason: genAIJudgeNoReply}},
		{"a reply with no text", judgeBody("acme", "shared", "shared-main", "", "", f.base.Add(20*time.Minute), f.base.Add(20*time.Minute)),
			genAIJudgeChatCallResponse{Readable: true, Reason: genAIJudgeNoReply}},
		{"private", judgeBody("acme", "private", "private-main", "", "", start, end), genAIJudgeChatCallResponse{Reason: genAIJudgePrivate}},
		{"another org's chat", judgeBody("acme", "globex", "globex-main", "", "", start, end), genAIJudgeChatCallResponse{Reason: genAIJudgeOtherOrg}},
		{"asked as another org", judgeBody("globex", "shared", "shared-main", "", "", start, end), genAIJudgeChatCallResponse{Reason: genAIJudgeOtherOrg}},
		{"missing chat", judgeBody("acme", "nope", "shared-main", "", "", start, end), genAIJudgeChatCallResponse{Reason: genAIJudgeNotFound}},
		{"missing thread", judgeBody("acme", "shared", "nope", "", "", start, end), genAIJudgeChatCallResponse{Reason: genAIJudgeNotFound}},
		{"another chat's thread", judgeBody("acme", "shared", "long-main", "", "", start, end), genAIJudgeChatCallResponse{Reason: genAIJudgeNotFound}},
		{"clipped", judgeBody("acme", "long", "long-main", "", "", start, end), genAIJudgeChatCallResponse{Readable: true,
			Input:  clipGenAIJudgeText("user: " + strings.Repeat("q", genAIJudgeMaxRunes)),
			Output: strings.Repeat("é", genAIJudgeMaxRunes) + genAIJudgeTruncated}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := serveJudge(t, f.handler(t), http.MethodPost, token, tt.body)
			require.Equal(t, 200, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), "SECRET")
			var req genAIJudgeChatCallRequest
			require.NoError(t, json.Unmarshal([]byte(tt.body), &req))
			var out genAIJudgeChatCallResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
			tt.want.OrgID, tt.want.ChatID = req.OrgID, req.ChatID
			require.Equal(t, tt.want, out)
		})
	}
}

func TestClipGenAIJudgeText(t *testing.T) {
	t.Parallel()
	require.Equal(t, "short", clipGenAIJudgeText("short"))
	exact := strings.Repeat("ü", genAIJudgeMaxRunes)
	require.Equal(t, exact, clipGenAIJudgeText(exact))
	clipped := clipGenAIJudgeText(exact + "x")
	require.Equal(t, exact+genAIJudgeTruncated, clipped)
	require.True(t, utf8.ValidString(clipped))
}
