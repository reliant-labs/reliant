package controlplaneroutes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/messageproto"
)

// GenAIJudgeChatCallPath is control-plane's read of one LLM call's text from
// a Reliant chat, for its LLM-as-judge worker
// (control-plane internal/workers/genai_judge, ChatSamples).
const GenAIJudgeChatCallPath = "/internal/genai-judge/chat-call"

const (
	// genAIJudgeMaxBody bounds the request: a handful of ids and two times.
	genAIJudgeMaxBody = 8 << 10
	// genAIJudgeMaxWindow bounds one call's span.
	genAIJudgeMaxWindow = time.Hour
	// genAIJudgeBefore and genAIJudgeAfter widen the span's window to find
	// the reply it produced: the message row is written around the span's
	// end, and a clock between the two processes may lead or lag.
	genAIJudgeBefore = 2 * time.Second
	genAIJudgeAfter  = 60 * time.Second
	// genAIJudgeInputTurns is how many messages before the reply the input
	// holds, and genAIJudgeInputScan how many are read to find them (a
	// message with no text a viewer sees is skipped).
	genAIJudgeInputTurns = 8
	genAIJudgeInputScan  = 32
	// genAIJudgeMaxRunes clips each of input and output.
	genAIJudgeMaxRunes  = 24000
	genAIJudgeTruncated = " …[truncated]"
)

// The reasons a chat call is not read (genAIJudgeChatCallResponse.Reason).
const (
	genAIJudgeNotFound = "not_found"
	genAIJudgeOtherOrg = "other_org"
	genAIJudgePrivate  = "private"
	genAIJudgeNoReply  = "no_reply"
)

// GenAIJudgeStores is what the judge's read touches: a chat's own row, the
// thread, the reply and the turns before it, and their blocks.
// store.ChatExtStore, store.ThreadExtStore, store.MessageExtStore and
// store.MessageContentBlockExtStore are each one.
type GenAIJudgeStores struct {
	Chats interface {
		GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
	}
	Threads interface {
		GetThread(ctx context.Context, id string) (*core.Thread, error)
	}
	Messages interface {
		FirstAssistantMessageInWindow(ctx context.Context, chatID, threadID, runID, nodeID string, from, to time.Time) (*core.Message, error)
		ListRecentTurnsBeforeSeq(ctx context.Context, threadID string, beforeSeq int64, limit int) ([]*core.Message, error)
	}
	Blocks interface {
		ListContentBlocksForMessages(ctx context.Context, messageIDs []string) ([]*core.MessageContentBlock, error)
	}
}

func (s GenAIJudgeStores) complete() bool {
	return s.Chats != nil && s.Threads != nil && s.Messages != nil && s.Blocks != nil
}

type genAIJudgeChatCallRequest struct {
	OrgID     string `json:"org_id"`
	ChatID    string `json:"chat_id"`
	ThreadID  string `json:"thread_id"`
	RunID     string `json:"run_id"`
	NodeID    string `json:"node_id"`
	StartedAt string `json:"started_at"`
	EndedAt   string `json:"ended_at"`
}

type genAIJudgeChatCallResponse struct {
	OrgID    string `json:"org_id"`
	ChatID   string `json:"chat_id"`
	Readable bool   `json:"readable"`
	Reason   string `json:"reason"`
	Input    string `json:"input"`
	Output   string `json:"output"`
}

// NewGenAIJudgeChatCallHandler is control-plane's internal-service route
// onto the text of one LLM call in a Reliant chat: the reply the call
// produced (output) and the conversation before it (input), for the
// LLM-as-judge worker judging Reliant's own runs in-product (forge
// docs/proposals/llm-agent-observability.md §17: content is read through the
// chat's ACL, never captured on the staff copy).
//
// It reads as an ORG READER (authz.OrgReaderChatAccess): only a chat of the
// requested org that its owner shared with that org, and only what a viewer
// of it sees (messageproto.ElideForViewer, no HIDDEN message), narrowed
// further to text: a message's TEXT blocks and a one-line marker naming each
// tool it called. Never a tool's arguments or result, thinking, a system
// message, an image or a file. A private chat, a chat of another org and a
// missing one answer readable=false with no content.
//
// It accepts only the short-lived internal-service JWT (the one
// /internal/hosted-http/redeem accepts), never a user's credential. It logs
// ids and the reason, never content.
func NewGenAIJudgeChatCallHandler(stores GenAIJudgeStores, keys *auth.InternalServiceKeys) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !stores.complete() || !keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, genAIJudgeMaxBody)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var req genAIJudgeChatCallRequest
		if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		started, errStarted := time.Parse(time.RFC3339Nano, req.StartedAt)
		ended, errEnded := time.Parse(time.RFC3339Nano, req.EndedAt)
		if strings.TrimSpace(req.OrgID) == "" || strings.TrimSpace(req.ChatID) == "" || strings.TrimSpace(req.ThreadID) == "" ||
			errStarted != nil || errEnded != nil || ended.Before(started) || ended.Sub(started) > genAIJudgeMaxWindow {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		out, err := readGenAIJudgeChatCall(r.Context(), stores, req, started, ended)
		if err != nil {
			logging.WarnContext(r.Context(), "[genai-judge] reading a chat call failed",
				"org_id", req.OrgID, "chat_id", req.ChatID, "thread_id", req.ThreadID, "error", err)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		logging.InfoContext(r.Context(), "[genai-judge] read a chat call",
			"org_id", req.OrgID, "chat_id", req.ChatID, "thread_id", req.ThreadID, "readable", out.Readable, "reason", out.Reason)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

// readGenAIJudgeChatCall decides the chat once, as an org reader, then reads
// the call's text in the viewer's shape. An error is an outage, never a
// refusal.
func readGenAIJudgeChatCall(ctx context.Context, stores GenAIJudgeStores, req genAIJudgeChatCallRequest, started, ended time.Time) (genAIJudgeChatCallResponse, error) {
	out := genAIJudgeChatCallResponse{OrgID: req.OrgID, ChatID: req.ChatID}
	refuse := func(reason string) (genAIJudgeChatCallResponse, error) {
		out.Reason = reason
		return out, nil
	}
	chat, err := stores.Chats.GetChatRow(ctx, req.ChatID)
	if errors.Is(err, core.ErrChatNotFound) {
		return refuse(genAIJudgeNotFound)
	}
	if err != nil {
		return out, err
	}
	access, verdict := authz.OrgReaderChatAccess(chat, req.OrgID)
	switch verdict {
	case authz.OrgReaderAllowed:
	case authz.OrgReaderOtherOrg:
		return refuse(genAIJudgeOtherOrg)
	case authz.OrgReaderPrivate:
		return refuse(genAIJudgePrivate)
	default:
		return refuse(genAIJudgeNotFound)
	}
	if !access.Viewer() {
		// An org reader is only ever a viewer; anything else is a rule
		// this read was never shaped for.
		return refuse(genAIJudgeNotFound)
	}
	thread, err := stores.Threads.GetThread(ctx, req.ThreadID)
	if errors.Is(err, sql.ErrNoRows) || svcerr.IsNotFound(err) || (err == nil && (thread == nil || thread.ChatID != chat.ID)) {
		return refuse(genAIJudgeNotFound)
	}
	if err != nil {
		return out, err
	}
	out.Readable = true

	reply, err := stores.Messages.FirstAssistantMessageInWindow(ctx, chat.ID, thread.ID, req.RunID, req.NodeID,
		started.Add(-genAIJudgeBefore), ended.Add(genAIJudgeAfter))
	if err != nil {
		return out, err
	}
	if reply == nil || messageproto.IsHidden(reply) {
		return refuse(genAIJudgeNoReply)
	}
	turns, err := stores.Messages.ListRecentTurnsBeforeSeq(ctx, thread.ID, reply.Seq, genAIJudgeInputScan)
	if err != nil {
		return out, err
	}
	msgs := append([]*core.Message{reply}, turns...)
	ids := make([]string, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	blocks, err := stores.Blocks.ListContentBlocksForMessages(ctx, ids)
	if err != nil {
		return out, err
	}
	texts := genAIJudgeViewerTexts(msgs, blocks)
	if !texts[0].hasText {
		return refuse(genAIJudgeNoReply)
	}
	out.Output = clipGenAIJudgeText(texts[0].text)

	// turns are newest first: keep the newest that have text, then put
	// them oldest first.
	var input []string
	for i := 1; i < len(texts) && len(input) < genAIJudgeInputTurns; i++ {
		if texts[i].text != "" {
			input = append(input, genAIJudgeRole(msgs[i].Role)+": "+texts[i].text)
		}
	}
	for i, j := 0, len(input)-1; i < j; i, j = i+1, j-1 {
		input[i], input[j] = input[j], input[i]
	}
	out.Input = clipGenAIJudgeText(strings.Join(input, "\n\n"))
	return out, nil
}

// genAIJudgeText is one message as the judge reads it: text is its viewer
// text (TEXT blocks and tool-call markers); hasText is whether any TEXT
// block had some.
type genAIJudgeText struct {
	text    string
	hasText bool
}

// genAIJudgeViewerTexts renders msgs in the viewer's shape: each converted
// to the wire form and elided as every viewer read elides it
// (messageproto.ElideForViewer), then narrowed to TEXT blocks and a
// "[tool call: <name>]" marker per TOOL_CALL block, with no arguments. Every
// other block (a tool result, kept for a viewer or not; thinking, redacted
// or not; an image, a document, a file) is left out. One entry per message,
// in msgs' order.
func genAIJudgeViewerTexts(msgs []*core.Message, blocks []*core.MessageContentBlock) []genAIJudgeText {
	byMessage := make(map[string][]*db.MessageContentBlock, len(msgs))
	for _, b := range blocks {
		byMessage[b.MessageID] = append(byMessage[b.MessageID], b)
	}
	protos := make([]*reliantv1.Message, len(msgs))
	for i, m := range msgs {
		protos[i] = messageproto.FromDB(m, byMessage[m.ID], nil, nil)
	}
	messageproto.ElideForViewer(protos)
	out := make([]genAIJudgeText, len(protos))
	for i, m := range protos {
		var parts []string
		for _, b := range m.GetContentBlocks() {
			switch b.GetType() {
			case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT:
				if text := strings.TrimSpace(b.GetContent()); text != "" {
					parts = append(parts, text)
					out[i].hasText = true
				}
			case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL:
				if name := strings.TrimSpace(b.GetToolName()); name != "" {
					parts = append(parts, "[tool call: "+name+"]")
				}
			}
		}
		out[i].text = strings.Join(parts, "\n")
	}
	return out
}

func genAIJudgeRole(role reliantv1.MessageRole) string {
	if role == reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT {
		return "assistant"
	}
	return "user"
}

// clipGenAIJudgeText is s cut to genAIJudgeMaxRunes runes, marked when cut.
func clipGenAIJudgeText(s string) string {
	if utf8.RuneCountInString(s) <= genAIJudgeMaxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:genAIJudgeMaxRunes]) + genAIJudgeTruncated
}
