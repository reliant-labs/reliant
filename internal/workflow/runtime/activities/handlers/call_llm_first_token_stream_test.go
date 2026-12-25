// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivers/anthropic"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// These tests join the three parts the first-token rule depends on: the
// transport that reads the wire, the Anthropic driver that turns it into
// events, and the guard. Each was right about the frames its own tests sent,
// and together they cut a block that streams thinking_delta frames with empty
// text: the transport took those for content and the driver dropped them, so
// nothing told the guard the block was alive. 256 Claude 5.6 calls were cut
// with a block open in three days (2026-12-25). The clock is synctest's; no
// test waits.

const (
	wireMessageStart = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n"
	wireThinkingOpen = "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\",\"signature\":\"\"}}\n\n"
	wireEmptyDelta   = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"\",\"estimated_tokens\":50}}\n\n"
	wireThinkingStop = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"c2ln\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"
	wireAnswer = "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"Done.\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":9}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	wirePing = "event: ping\ndata: {\"type\": \"ping\"}\n\n"
)

// wireStep sends frame count times, waiting every before each.
type wireStep struct {
	frame string
	every time.Duration
	count int
}

// scriptedProvider answers a request with steps, then sends nothing more and
// leaves the body open, as a wedged provider does, until the request ends.
type scriptedProvider struct{ steps []wireStep }

func (p scriptedProvider) RoundTrip(req *http.Request) (*http.Response, error) {
	body, provider := io.Pipe()
	go func() {
		for _, step := range p.steps {
			for range step.count {
				select {
				case <-req.Context().Done():
					_ = provider.CloseWithError(req.Context().Err())
					return
				case <-time.After(step.every):
				}
				if _, err := io.WriteString(provider, step.frame); err != nil {
					return
				}
			}
		}
		<-req.Context().Done()
		_ = provider.CloseWithError(req.Context().Err())
	}()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       body,
		Request:    req,
	}, nil
}

// firstTokenResult is how one stream ended.
type firstTokenResult struct {
	text  string
	cut   bool // by the first-token guard
	held  bool
	after time.Duration
}

// streamUnderGuard sends one request through the real driver and transport and
// applies the guard to it the way CallLLM's stream loop does.
func streamUnderGuard(t *testing.T, steps ...wireStep) firstTokenResult {
	t.Helper()
	driver := anthropic.NewAnthropicClientWithOptions(llm.DriverOptions{
		Model:           models.Model{APIModel: "claude-opus-5-6", ThinkingMode: "adaptive", CanReason: true},
		ApiKey:          "k",
		BaseURL:         "http://provider.invalid",
		ReasoningEffort: "high",
		MaxTokens:       128000,
	}, option.WithHTTPClient(&http.Client{Transport: llm.WrapWithIdleTimeout(scriptedProvider{steps})}))

	ctx, cancel := context.WithCancel(t.Context())
	liveness := llm.NewStreamLiveness()
	start := time.Now()
	events := driver.StreamResponse(llm.WithStreamLiveness(ctx, liveness), nil, []message.Message{{
		ID: "u-1", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "hi"}},
	}}, nil)
	defer func() {
		cancel()
		for range events { // the driver's goroutine ends once its channel is read out
		}
	}()

	guard := newFirstTokenGuard(llm.DefaultStreamFirstTokenTimeout, llm.DefaultStreamIdleTimeout, llm.DefaultStreamFirstTokenHoldCap, nil)
	defer guard.stop()
	var text strings.Builder
	result := func(cut bool) firstTokenResult {
		return firstTokenResult{text: text.String(), cut: cut, held: guard.held, after: time.Since(start)}
	}
	for {
		select {
		case <-guard.C():
			if guard.fire(liveness) {
				return result(true)
			}
		case event, ok := <-events:
			if !ok {
				return result(false)
			}
			if guard.admit(event, liveness) {
				return result(true)
			}
			text.WriteString(event.Content)
			if event.Type == llm.EventComplete || event.Type == llm.EventError {
				return result(false)
			}
		}
	}
}

func TestFirstToken_BlockThatStreamsEmptyThinking(t *testing.T) {
	const every = 7 * time.Second
	once := func(frame string) wireStep { return wireStep{frame: frame, count: 1} }
	// emptyThinking opens a block and thinks for at least d, showing nothing.
	emptyThinking := func(d time.Duration) []wireStep {
		return []wireStep{once(wireMessageStart), once(wireThinkingOpen), {wireEmptyDelta, every, int(d/every) + 1}}
	}
	within := func(t *testing.T, want, got time.Duration) {
		t.Helper()
		assert.InDelta(t, want.Seconds(), got.Seconds(), every.Seconds())
	}

	t.Run("its first token after 5 minutes is accepted", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			got := streamUnderGuard(t, append(emptyThinking(5*time.Minute), once(wireThinkingStop), once(wireAnswer))...)
			require.False(t, got.cut, "cut after %s a model that was thinking", got.after)
			assert.Equal(t, "Done.", got.text)
			within(t, 5*time.Minute, got.after)
		})
	})

	t.Run("it is cut at the 10-minute cap", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			got := streamUnderGuard(t, emptyThinking(time.Hour)...)
			assert.True(t, got.cut)
			assert.True(t, got.held)
			assert.Equal(t, llm.DefaultStreamFirstTokenHoldCap, got.after)
		})
	})

	t.Run("it is ended a hold window after its frames stop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// No bytes at all: the transport's idle timeout is due at the
			// same instant as the guard, and either may win.
			got := streamUnderGuard(t, emptyThinking(4*time.Minute)...)
			assert.Empty(t, got.text)
			within(t, 4*time.Minute+llm.DefaultStreamIdleTimeout, got.after)
		})
	})

	t.Run("it is cut a hold window after its block closes on pings", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			got := streamUnderGuard(t, append(emptyThinking(4*time.Minute), once(wireThinkingStop), wireStep{wirePing, every, 600})...)
			assert.True(t, got.cut)
			within(t, 4*time.Minute+llm.DefaultStreamIdleTimeout, got.after)
		})
	})

	t.Run("pings with no block open are still cut at 3 minutes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			got := streamUnderGuard(t, once(wireMessageStart), wireStep{wirePing, every, 600})
			assert.True(t, got.cut)
			assert.False(t, got.held)
			assert.Equal(t, llm.DefaultStreamFirstTokenTimeout, got.after)
		})
	})
}
