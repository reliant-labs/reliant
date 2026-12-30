// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/llm/cache"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A compaction must read the prompt cache its thread's last turn wrote, and a
// provider's cache is a prefix of the exact request. These tests compare the
// bytes the real Claude driver sends.

// withoutCacheControl is v with every cache breakpoint removed: where they are
// moves with the end of the conversation and is not part of the cached prefix.
func withoutCacheControl(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			if k != "cache_control" {
				out[k] = withoutCacheControl(e)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = withoutCacheControl(e)
		}
		return out
	}
	return v
}

func (r wireRequest) messages() []any {
	return withoutCacheControl(r.body["messages"]).([]any)
}

// requireExtends checks that next is prev with messages added at the end and
// nothing else changed, and returns the added ones.
func requireExtends(t *testing.T, prev, next wireRequest) []any {
	t.Helper()
	keys := map[string]bool{}
	for k := range prev.body {
		keys[k] = true
	}
	for k := range next.body {
		keys[k] = true
	}
	delete(keys, "messages")
	for k := range keys {
		require.Equal(t, prev.body[k], next.body[k], "%s must be the previous request's", k)
	}
	before, after := prev.messages(), next.messages()
	require.Greater(t, len(after), len(before))
	require.Equal(t, before, after[:len(before)], "the previous request's messages must be a prefix")
	return after[len(before):]
}

// cacheTTLs are the TTLs of the cache breakpoints in v, part of a request.
func cacheTTLs(v any) map[string]bool {
	out := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if c, ok := v["cache_control"].(map[string]any); ok {
				ttl, _ := c["ttl"].(string)
				out[ttl] = true
			}
			for _, e := range v {
				walk(e)
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

func endingText(msgs []any) string {
	blocks := msgs[len(msgs)-1].(map[string]any)["content"].([]any)
	text, _ := blocks[len(blocks)-1].(map[string]any)["text"].(string)
	return text
}

func TestCompaction_RepeatsTheTurnsRequest(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(*wireThread)
		turn  func(*RuntimeContext, *reliantv1.CallLLMArgs)
		// since is what happened between the turn and its compaction.
		since func(*wireThread)
		live  func(*RuntimeContext)
		check func(t *testing.T, w *wireThread, turn, compaction wireRequest)
	}{
		"plain": {check: func(t *testing.T, _ *wireThread, turn, _ wireRequest) {
			assert.NotEmpty(t, turn.body["tools"])
			assert.NotContains(t, cacheTTLs(turn.body["messages"]), cache.TTL1h)
		}},
		"sampling": {turn: func(_ *RuntimeContext, a *reliantv1.CallLLMArgs) {
			a.ThinkingLevel = &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "high"}}
			a.MaxTokens = &reliantv1.CelInt{Value: &reliantv1.CelInt_Literal{Literal: 12345}}
		}, check: func(t *testing.T, _ *wireThread, turn, _ wireRequest) {
			assert.EqualValues(t, 12345, turn.body["max_tokens"])
			assert.NotNil(t, turn.body["thinking"])
		}},
		"on the 1-hour cache": {setup: func(w *wireThread) {
			require.NoError(w.t, store.MarkThreadExtendedCache(context.Background(), w.h.Repo().ORM(), w.chat.ID, w.thread, time.Now()))
		}, check: func(t *testing.T, _ *wireThread, turn, compaction wireRequest) {
			assert.Contains(t, cacheTTLs(turn.body["messages"]), cache.TTL1h)
			assert.Equal(t, cacheTTLs(turn.body["messages"]), cacheTTLs(compaction.body["messages"]))
		}},
		// A turn after this gap would move the thread to the 1-hour cache.
		"idle since the turn": {since: func(w *wireThread) {
			// The worker's run scope names the thread, which no test
			// environment has.
			moved, err := w.h.DB().Exec(`UPDATE llm_call_usage SET created_at = created_at - interval '20 minutes', thread_id = $1 WHERE provider = 'claude'`, w.thread)
			require.NoError(w.t, err)
			n, err := moved.RowsAffected()
			require.NoError(w.t, err)
			require.EqualValues(w.t, 1, n)
		}, check: func(t *testing.T, w *wireThread, turn, compaction wireRequest) {
			assert.Equal(t, cacheTTLs(turn.body["messages"]), cacheTTLs(compaction.body["messages"]))
			state, err := store.GetThreadCacheState(context.Background(), w.h.Repo().ORM(), w.chat.ID, w.thread, extendedCacheProviders, time.Now().Add(-time.Hour))
			require.NoError(t, err)
			assert.Nil(t, state.ExtendedSince, "a compaction never moves its thread")
		}},
		"skills and memory": {
			setup: (*wireThread).withSkillsAndMemory,
			turn: func(_ *RuntimeContext, a *reliantv1.CallLLMArgs) {
				a.Skills = celStringListLiteral([]string{"deploy"})
			},
			check: func(t *testing.T, _ *wireThread, _, compaction wireRequest) {
				assert.Contains(t, compaction.raw, "project memory")
				assert.Contains(t, compaction.raw, "Deploy carefully.")
			},
		},
		// Repo memories are indexed at this size, and the repos the thread
		// works in are sent in full: the call since the turn names another.
		"another repo worked in since": {setup: func(w *wireThread) {
			w.withSkillsAndMemory()
			w.cfg.RepoMemories = map[string]string{"api": strings.Repeat("api memory ", 2000), "web": strings.Repeat("web memory ", 2000)}
		}, since: func(w *wireThread) {
			call := message.ToolCall{ID: "toolu_web", Name: tools.ToolView, Input: `{"file_path":"web/main.ts","repo":"web"}`}
			w.save(threadsSave(call, ""))
			w.save(threadsSave(call, "x"))
		}},
		// The turn had a tool by name alone, which the compaction's own run
		// does not write.
		"an end user's run": {
			setup: func(w *wireThread) {
				_, err := w.h.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu-wire', 'o1', 'eu-wire')`)
				require.NoError(w.t, err)
				_, err = w.h.DB().Exec(`UPDATE chats SET end_user_id = 'eu-wire' WHERE id = $1`, w.chat.ID)
				require.NoError(w.t, err)
			},
			turn: func(r *RuntimeContext, a *reliantv1.CallLLMArgs) {
				r.EndUserRun, r.Written = true, &activitytypes.WrittenConfig{Tools: []string{tools.ToolListRuns}}
				a.ToolsConfig.PreloadedTools = celStringListLiteral([]string{tools.ToolListRuns, tools.ToolLoadTool})
			},
			check: func(t *testing.T, _ *wireThread, turn, compaction wireRequest) {
				assert.Contains(t, turn.raw, `"mcp__reliant__`+tools.ToolListRuns+`"`)
				assert.Contains(t, compaction.raw, `"mcp__reliant__`+tools.ToolListRuns+`"`)
			},
		},
		"a sub-agent": {
			setup: (*wireThread).onSubAgent,
			turn:  func(r *RuntimeContext, _ *reliantv1.CallLLMArgs) { r.SpawnDepth = 1 },
			live:  func(r *RuntimeContext) { r.Descendant = true },
		},
		// spawn_status enters the tool list once the thread has sub-agents.
		"its first sub-agent since": {
			since: func(w *wireThread) { seedSpawnedChild(w.t, w.h.Repo(), w.chat.ID, w.thread) },
			check: func(t *testing.T, _ *wireThread, _, compaction wireRequest) {
				assert.NotContains(t, compaction.raw, `"mcp__reliant__`+tools.ToolSpawnStatus+`"`)
			},
		},
		"several projects, the folder gone since": {
			setup: func(w *wireThread) { w.asGroupChat() },
			since: func(w *wireThread) {
				w.router.(*groupFolderRouter).respond = func(groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
					return nil, errors.New("the machine is away")
				}
			},
			check: func(t *testing.T, w *wireThread, turn, _ wireRequest) {
				router := w.router.(*groupFolderRouter)
				assert.Contains(t, turn.raw, router.folder)
				assert.Len(t, router.ensures, 1, "a compaction reaches for no machine")
			},
		},
		"a loaded tool": {
			turn: func(r *RuntimeContext, _ *reliantv1.CallLLMArgs) { r.ToolGrants = []string{tools.ToolCreatePlan} },
			check: func(t *testing.T, _ *wireThread, turn, _ wireRequest) {
				assert.Contains(t, turn.raw, `"mcp__reliant__`+tools.ToolCreatePlan+`"`)
			},
		},
		// load_tool's grant enters the tool list on the next turn.
		"a tool loaded since": {
			live: func(r *RuntimeContext) { r.ToolGrants = []string{tools.ToolCreatePlan} },
			check: func(t *testing.T, _ *wireThread, _, compaction wireRequest) {
				assert.NotContains(t, compaction.raw, `"mcp__reliant__`+tools.ToolCreatePlan+`"`)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWireThread(t, "wire-"+strings.NewReplacer(" ", "-", ",", "").Replace(name))
			if tc.setup != nil {
				tc.setup(w)
			}
			w.toolTurn("toolu_1", "file-a\nfile-b")
			w.reply(wireReply{text: "turn"}, wireReply{text: "the handoff"})
			if tc.turn != nil {
				w.turn(w.turnInput(tc.turn))
			} else {
				w.turn(w.turnInput())
			}
			w.toolTurn("toolu_2", "file-c")
			if tc.since != nil {
				tc.since(w)
			}
			live := tc.live
			if live == nil {
				live = func(*RuntimeContext) {}
			}
			out, err := w.compact(live)
			require.NoError(t, err)
			require.Empty(t, out.GetSkippedReason())
			assert.Contains(t, out.GetMessage().GetText(), "the handoff")
			assert.Equal(t, 1, w.windows())

			reqs := w.requests()
			require.Len(t, reqs, 2)
			added := requireExtends(t, reqs[0], reqs[1])
			assert.Equal(t, strings.TrimSpace(compactionMsg), strings.TrimSpace(endingText(added)), "the instruction ends the request")
			assert.Contains(t, fmt.Sprint(added), "toolu_2", "the history since the turn is in the request")
			if tc.check != nil {
				tc.check(t, w, reqs[0], reqs[1])
			}
		})
	}
}

// A compaction whose reply calls tools runs none: it answers them as
// unavailable and asks again over the same prefix.
func TestCompaction_RefusesToolCalls(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "refuses")
	w.turn(w.turnInput())
	w.toolTurn("toolu_1", "file-a")
	call := message.ToolCall{ID: "toolu_stray", Name: tools.ShellToolName, Input: `{"command":"rm -rf build"}`}
	w.reply(wireReply{thinking: "keep going", signature: "sig-stray", text: "Carrying on.", calls: []message.ToolCall{call}}, wireReply{text: "the handoff"})

	out, err := w.compact()
	require.NoError(t, err)
	assert.Contains(t, out.GetMessage().GetText(), "the handoff")
	assert.NotContains(t, out.GetMessage().GetText(), "Carrying on.")

	reqs := w.requests()
	require.Len(t, reqs, 3)
	added := requireExtends(t, reqs[1], reqs[2])
	require.Len(t, added, 2)
	said := added[0].(map[string]any)["content"].([]any)
	require.Len(t, said, 3)
	assert.Equal(t, map[string]any{"type": "thinking", "thinking": "keep going", "signature": "sig-stray"}, said[0])
	assert.Equal(t, "tool_use", said[2].(map[string]any)["type"])
	result := added[1].(map[string]any)["content"].([]any)[0].(map[string]any)
	assert.Equal(t, "toolu_stray", result["tool_use_id"])
	assert.Equal(t, true, result["is_error"])

	var rows int
	require.NoError(t, w.h.DB().QueryRow(`SELECT (SELECT count(*) FROM tool_calls WHERE id = 'toolu_stray') + (SELECT count(*) FROM tool_call_results WHERE tool_call_id = 'toolu_stray')`).Scan(&rows))
	assert.Zero(t, rows, "the refused call is recorded nowhere")
}

func TestCompaction_GivesUpOnRepeatedToolCalls(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "gives-up")
	w.turn(w.turnInput())
	w.toolTurn("toolu_1", "file-a")
	for i := range 5 {
		w.reply(wireReply{calls: []message.ToolCall{{ID: fmt.Sprintf("toolu_stray_%d", i), Name: tools.ShellToolName, Input: `{"command":"ls"}`}}})
	}
	_, err := w.compact()
	require.ErrorContains(t, err, "called tools instead of writing the summary")
	assert.Len(t, w.requests(), 1+1+compactionToolReplies)
	assert.Zero(t, w.windows(), "the thread keeps its context")
}

func TestCompaction_EmptySummaryIsAnError(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "empty")
	w.turn(w.turnInput())
	w.toolTurn("toolu_1", "file-a")
	w.reply(wireReply{empty: true})
	_, err := w.compact()
	require.Error(t, err)
	assert.Zero(t, w.windows())
}

var wireOverflow = wireReply{status: http.StatusBadRequest, body: `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`}

func TestCompaction_RetainsUnabridgedToolResults(t *testing.T) {
	t.Parallel()
	for _, initialFit := range []bool{true, false} {
		t.Run(fmt.Sprintf("initial-fit-%t", initialFit), func(t *testing.T) {
			t.Parallel()
			w := newWireThread(t, fmt.Sprintf("retains-%t", initialFit))
			w.turn(w.turnInput())
			const fact = "Required deployment region: antarctica-7"
			padding := strings.Repeat("log line\n", 20_000)
			if initialFit {
				padding = strings.Repeat("log line\n", 200_000)
			}
			original := padding + fact + "\n" + padding
			w.toolTurn("toolu_essential", original)
			if !initialFit {
				w.reply(wireOverflow, wireReply{text: "an incomplete handoff"})
			}
			out, err := w.compact()
			require.NoError(t, err)
			assert.Contains(t, out.GetSkippedReason(), "original context retained")
			assert.Nil(t, out.GetMessage())
			assert.Zero(t, w.windows())
			if initialFit {
				assert.Len(t, w.requests(), 1, "do not send initially truncated history")
			} else {
				require.Len(t, w.requests(), 2, "do not resend truncated history after overflow")
				assert.Contains(t, w.requests()[1].raw, fact)
			}
			// Reload through a new worker's normal history path after compaction.
			history, err := w.callLLM().loadConversationHistory(context.Background(), RuntimeContext{ChatID: w.chat.ID}, w.thread)
			require.NoError(t, err)
			var result string
			for _, msg := range history {
				for _, part := range msg.Parts {
					if tool, ok := part.(message.ToolResult); ok && tool.ToolCallID == "toolu_essential" {
						result = tool.Content
					}
				}
			}
			assert.Equal(t, original, result, "the required fact and all surrounding output survive save/reload")
		})
	}
}

func TestCompaction_SkipsAThreadThatNeverFits(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "never-fits")
	w.toolTurn("toolu_1", strings.Repeat("log line\n", 40_000))
	w.turn(w.turnInput())
	w.reply(wireOverflow, wireOverflow, wireOverflow, wireOverflow, wireOverflow, wireOverflow)
	out, err := w.compact()
	require.NoError(t, err, "a thread that cannot be compacted must still take its next turn")
	assert.Contains(t, out.GetSkippedReason(), "original context retained")
	assert.Zero(t, w.windows())
	assert.LessOrEqual(t, len(w.requests()), 1+1+len(contextOverflowShrink))
}

func TestCompaction_SkipsAThreadWithNoRecordedTurn(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "no-turn")
	w.toolTurn("toolu_1", "file-a")
	out, err := w.compact()
	require.NoError(t, err)
	assert.Equal(t, noTurnToRepeat, out.GetSkippedReason())
	assert.Empty(t, w.requests())
	assert.Zero(t, w.windows())
}

func TestCompaction_SkipsAnUnreadableTurn(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "unreadable")
	w.toolTurn("toolu_1", "file-a")
	require.NoError(t, store.PutThreadRequestSnapshot(context.Background(), w.h.Repo().ORM(), w.thread, "{", time.Now()))
	out, err := w.compact()
	require.NoError(t, err)
	assert.Equal(t, noTurnToRepeat, out.GetSkippedReason())
}
