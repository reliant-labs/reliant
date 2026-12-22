// Copyright (c) 2025 Reliant Labs
//
// This package implements the llm.Driver interface declared in
// internal/llm/types.go. Its behavioral contract already exists upstream, and
// the exported methods here are that interface's implementation plus
// provider-specific wire handling. A local contract.go would restate an
// interface this package does not own.
//
//forge:lint-disable-next-line forge-exclude-contract-outbound-io: a provider driver IS an outbound adapter behind llm.Driver (the contract lives in internal/llm); a per-driver contract.go would duplicate it; tracked in H-RELIANT-CI-lint follow-ups
//forge:exclude-contract: llm.Driver implementation for Vertex AI; its contract is llm.Driver
package vertexai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/cache"
	"github.com/reliant-labs/reliant/internal/llm/drivers/anthropicwire"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// Claude API structures for Vertex AI
type claudeMessage struct {
	Role    string               `json:"role"`
	Content []claudeContentBlock `json:"content"`
}

type claudeContentBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text,omitempty"`
	Source       *claudeImageSource     `json:"source,omitempty"`
	ToolUseID    string                 `json:"tool_use_id,omitempty"`
	Content      interface{}            `json:"content,omitempty"`
	ID           string                 `json:"id,omitempty"`
	Name         string                 `json:"name,omitempty"`
	Input        map[string]interface{} `json:"input,omitempty"`
	IsError      bool                   `json:"is_error,omitempty"`
	CacheControl *claudeCacheControl    `json:"cache_control,omitempty"`
	Thinking     string                 `json:"thinking,omitempty"`
	Signature    string                 `json:"signature,omitempty"`
	Data         string                 `json:"data,omitempty"`
}

// claudeToolResultContent is a tool_result's content: the plain string, or —
// when the tool returned images or PDFs — a block list carrying them inside the
// result, which the Messages API accepts (the direct Anthropic driver sends
// the same shape). Sending only the text left the model with the tool's
// caption and never the image.
func claudeToolResultContent(result message.ToolResult) interface{} {
	if len(result.BinaryParts) == 0 {
		return result.Content
	}
	blocks := make([]claudeContentBlock, 0, len(result.BinaryParts)+1)
	if result.Content != "" {
		blocks = append(blocks, claudeContentBlock{Type: "text", Text: result.Content})
	}
	for _, bp := range result.BinaryParts {
		blockType := "image"
		if bp.MIMEType == "application/pdf" {
			blockType = "document"
		}
		blocks = append(blocks, claudeContentBlock{
			Type: blockType,
			Source: &claudeImageSource{
				Type:      "base64",
				MediaType: bp.MIMEType,
				Data:      bp.String("anthropic"),
			},
		})
	}
	return blocks
}

type claudeImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type claudeCacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

// ephemeralCacheControl is the only cache_control this driver emits: a bare
// {type:"ephemeral"} (the API's 5m default, no ttl).
func ephemeralCacheControl() *claudeCacheControl {
	return &claudeCacheControl{Type: "ephemeral"}
}

type claudeSystemPrompt struct {
	Type         string              `json:"type"`
	Text         string              `json:"text"`
	CacheControl *claudeCacheControl `json:"cache_control,omitempty"`
}

type claudeTool struct {
	Name         string                 `json:"name"`
	Description  string                 `json:"description,omitempty"`
	InputSchema  map[string]interface{} `json:"input_schema"`
	CacheControl *claudeCacheControl    `json:"cache_control,omitempty"`
}

// claudeToolChoice pins the request to a single named tool. Mirrors the
// Anthropic Messages API tool_choice shape used by the direct Anthropic
// driver (see anthropic/base.go toolChoice).
type claudeToolChoice struct {
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
}

type claudeThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
	// Display and BlockBinding are the catalog's thinking_display and
	// thinking_block_binding, sent on adaptive requests only.
	Display      string                      `json:"display,omitempty"`
	BlockBinding *claudeThinkingBlockBinding `json:"block_binding,omitempty"`
}

type claudeThinkingBlockBinding struct {
	PrefixMismatchBehavior string `json:"prefix_mismatch_behavior"`
}

type claudeOutputConfig struct {
	Effort string `json:"effort"`
}

type claudeRequest struct {
	AnthropicVersion string `json:"anthropic_version"`
	// AnthropicBeta is Vertex's spelling of the anthropic-beta header: Vertex
	// takes betas in the body.
	AnthropicBeta []string             `json:"anthropic_beta,omitempty"`
	Messages      []claudeMessage      `json:"messages"`
	MaxTokens     int                  `json:"max_tokens"`
	System        []claudeSystemPrompt `json:"system,omitempty"`
	Tools         []claudeTool         `json:"tools,omitempty"`
	ToolChoice    *claudeToolChoice    `json:"tool_choice,omitempty"`
	Temperature   *float64             `json:"temperature,omitempty"`
	Thinking      *claudeThinking      `json:"thinking,omitempty"`
	OutputConfig  *claudeOutputConfig  `json:"output_config,omitempty"`
	Stream        bool                 `json:"stream,omitempty"`
}

type claudeResponse struct {
	ID           string               `json:"id"`
	Type         string               `json:"type"`
	Role         string               `json:"role"`
	Content      []claudeContentBlock `json:"content"`
	Model        string               `json:"model"`
	StopReason   string               `json:"stop_reason"`
	StopSequence string               `json:"stop_sequence,omitempty"`
	Usage        claudeUsage          `json:"usage"`
}

type claudeUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens,omitempty"`
}

type claudeStreamEvent struct {
	Type         string              `json:"type"`
	Message      *claudeResponse     `json:"message,omitempty"`
	Index        int                 `json:"index,omitempty"`
	ContentBlock *claudeContentBlock `json:"content_block,omitempty"`
	Delta        *claudeStreamDelta  `json:"delta,omitempty"`
	Usage        *claudeUsage        `json:"usage,omitempty"`
}

type claudeStreamDelta struct {
	Type         string `json:"type"`
	Text         string `json:"text,omitempty"`
	Thinking     string `json:"thinking,omitempty"`
	Signature    string `json:"signature,omitempty"`
	PartialJSON  string `json:"partial_json,omitempty"`
	StopReason   string `json:"stop_reason,omitempty"`
	StopSequence string `json:"stop_sequence,omitempty"`
}

// sendMessagesClaude sends messages using the Claude provider via Vertex AI
func (c *VertexAIClient) sendMessagesClaude(ctx context.Context, prompts []string, messages []message.Message, toolsList []tools.Tool) (*llm.DriverResponse, error) {
	// Build the request
	req := c.buildClaudeRequest(prompts, messages, toolsList, false)

	// Get access token
	token, err := c.getAccessToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get access token: %w", err)
	}

	// Make the API request
	endpoint := c.getClaudeEndpoint(false)
	logging.DebugContext(ctx, "Vertex AI Claude: Sending request", "endpoint", endpoint, "model", c.options.Model.APIModel)

	respBody, err := c.makeClaudeRequest(ctx, endpoint, req, token)
	if err != nil {
		return nil, err
	}

	// Parse response
	var claudeResp claudeResponse
	if err := json.Unmarshal(respBody, &claudeResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	return c.convertClaudeResponse(&claudeResp), nil
}

// streamResponseClaude streams responses using the Claude provider via Vertex AI
func (c *VertexAIClient) streamResponseClaude(ctx context.Context, prompts []string, messages []message.Message, toolsList []tools.Tool) <-chan llm.DriverEvent {
	eventChan := make(chan llm.DriverEvent)

	go func() {
		defer close(eventChan)

		// Build the streaming request
		req := c.buildClaudeRequest(prompts, messages, toolsList, true)

		// Get access token
		token, err := c.getAccessToken(ctx)
		if err != nil {
			eventChan <- llm.DriverEvent{Type: llm.EventError, Error: fmt.Errorf("failed to get access token: %w", err)}
			return
		}

		// Make the streaming API request
		endpoint := c.getClaudeEndpoint(true)
		logging.DebugContext(ctx, "Vertex AI Claude: Starting stream", "endpoint", endpoint, "model", c.options.Model.APIModel)

		emitCancelled := false
		resp, err := c.makeClaudeStreamRequest(ctx, endpoint, req, token, func(wait llm.RetryWait) error {
			select {
			case eventChan <- llm.DriverEvent{Type: llm.EventRetryWait, Retry: &wait}:
				return nil
			case <-ctx.Done():
				emitCancelled = true
				return ctx.Err()
			}
		})
		if err != nil {
			if !emitCancelled {
				eventChan <- llm.DriverEvent{Type: llm.EventError, Error: err}
			}
			return
		}
		defer resp.Body.Close()

		// Monitor context cancellation and close resp.Body to unblock decoder
		go func() {
			<-ctx.Done()
			resp.Body.Close()
		}()

		// Process SSE stream
		c.processClaudeStream(ctx, resp.Body, eventChan)
	}()

	return eventChan
}

// isAdaptiveThinking reports whether the model takes thinking:{type:"adaptive"}
// plus output_config.effort instead of a budget.
func (c *VertexAIClient) isAdaptiveThinking() bool {
	return c.options.Model.ThinkingMode == "adaptive"
}

// thinkingRequested reports whether this request asks for extended thinking.
// It also gates replaying history thinking blocks: they must be sent exactly
// when the request enables thinking, and never otherwise.
func (c *VertexAIClient) thinkingRequested() bool {
	thinking, _ := c.claudeThinkingConfig()
	return thinking != nil
}

// claudeThinkingConfig maps ReasoningEffort onto the Messages API thinking
// fields. Vertex rawPredict/streamRawPredict take the Anthropic Messages body
// (anthropic_version "vertex-2023-10-16" in the body), so these fields are the
// same as the direct API. Source of truth for the policy:
// drivers/anthropic/base.go getThinkingConfig / getOutputConfig.
//
//   - adaptive models: thinking:{type:"adaptive"} + output_config.effort
//     (default high; xhigh/max pass through); "disabled" sends neither.
//   - budget models: thinking:{type:"enabled",budget_tokens:N}, no
//     output_config; N is clamped below max_tokens.
func (c *VertexAIClient) claudeThinkingConfig() (*claudeThinking, *claudeOutputConfig) {
	effort := c.options.ReasoningEffort
	if effort == "disabled" {
		return nil, nil
	}

	if c.isAdaptiveThinking() {
		level := "high"
		switch effort {
		case "low", "medium", "high", "xhigh", "max":
			level = effort
		}
		thinking := &claudeThinking{Type: "adaptive", Display: c.options.Model.ThinkingDisplay}
		if binding := c.options.Model.ThinkingBlockBinding; binding != "" {
			thinking.BlockBinding = &claudeThinkingBlockBinding{PrefixMismatchBehavior: binding}
		}
		return thinking, &claudeOutputConfig{Effort: level}
	}

	if !c.options.Model.CanReason || effort == "" || c.options.MaxTokens <= 1024 {
		return nil, nil
	}
	budget := int64(16000)
	switch effort {
	case "low":
		budget = 1024
	case "high":
		budget = 31999
	}
	if budget >= c.options.MaxTokens {
		budget = c.options.MaxTokens - 1
	}
	return &claudeThinking{Type: "enabled", BudgetTokens: int(budget)}, nil
}

// buildClaudeRequest builds a Claude API request with caching
func (c *VertexAIClient) buildClaudeRequest(prompts []string, messages []message.Message, toolsList []tools.Tool, stream bool) *claudeRequest {
	req := &claudeRequest{
		AnthropicVersion: "vertex-2023-10-16",
		MaxTokens:        int(c.options.MaxTokens),
		Stream:           stream,
	}

	req.Thinking, req.OutputConfig = c.claudeThinkingConfig()
	if req.Thinking != nil && req.Thinking.BlockBinding != nil {
		req.AnthropicBeta = append(req.AnthropicBeta, thinkingBindingBeta)
	}

	// Temperature is only sent when it cannot break the request: adaptive
	// models reject it outright, and extended thinking requires it unset (1).
	if c.options.Temperature != nil && req.Thinking == nil && !c.isAdaptiveThinking() {
		req.Temperature = c.options.Temperature
	}

	// Convert system prompts with caching (last 2 prompts)
	if len(prompts) > 0 {
		req.System = make([]claudeSystemPrompt, 0, len(prompts))
		for i, prompt := range prompts {
			if strings.TrimSpace(prompt) == "" {
				continue // Skip empty prompts
			}

			sysPrompt := claudeSystemPrompt{
				Type: "text",
				Text: prompt,
			}

			// Apply caching to last 2 system prompts
			if cache.ShouldCacheSystemPrompt(i, len(prompts), c.options.DisableCache) {
				sysPrompt.CacheControl = ephemeralCacheControl()
				logging.Debug("Vertex AI Claude: Caching system prompt", "index", i)
			}

			req.System = append(req.System, sysPrompt)
		}
	}

	// Convert messages
	req.Messages = c.convertMessagesToClaude(messages)

	// Convert tools with caching (last tool only)
	if len(toolsList) > 0 {
		req.Tools = c.convertToolsToClaude(toolsList)
	}

	// A pin naming a tool absent from toolsList is a provider error, so it is
	// only honored when the named tool is actually present.
	if c.options.ForceToolChoice != "" {
		for _, tool := range toolsList {
			if tool.Name() == c.options.ForceToolChoice {
				req.ToolChoice = &claudeToolChoice{Type: "tool", Name: c.options.ForceToolChoice}
				logging.Debug("Vertex AI Claude: Pinned tool choice", "tool", c.options.ForceToolChoice)
				break
			}
		}
	}

	return req
}

// convertMessagesToClaude converts internal messages to Claude format with caching
func (c *VertexAIClient) convertMessagesToClaude(messages []message.Message) []claudeMessage {
	var claudeMessages []claudeMessage

	for _, msg := range messages {
		switch msg.Role {
		case message.User:
			var content []claudeContentBlock

			// Thinking / redacted_thinking must lead the turn, and are only
			// replayed when this request itself enables thinking.
			if c.thinkingRequested() {
				if r := msg.ReasoningContent(); r.Thinking != "" && r.Signature != "" {
					content = append(content, claudeContentBlock{Type: "thinking", Thinking: r.Thinking, Signature: r.Signature})
				}
				for _, redacted := range msg.RedactedReasoningContent() {
					if redacted.Data != "" {
						content = append(content, claudeContentBlock{Type: "redacted_thinking", Data: redacted.Data})
					}
				}
			}

			if textContent := msg.Content().String(); textContent != "" {
				content = append(content, claudeContentBlock{
					Type: "text",
					Text: textContent,
				})
			}

			// Add binary content (images and documents)
			for _, binaryContent := range msg.BinaryContent() {
				blockType := "image"
				if binaryContent.MIMEType == "application/pdf" {
					blockType = "document"
				}
				content = append(content, claudeContentBlock{
					Type: blockType,
					Source: &claudeImageSource{
						Type:      "base64",
						MediaType: binaryContent.MIMEType,
						Data:      binaryContent.String("anthropic"),
					},
				})
			}

			claudeMessages = append(claudeMessages, claudeMessage{
				Role:    "user",
				Content: content,
			})

		case message.System:
			// History System messages are content (compaction summary, branch
			// note, mailbox envelope), delivered as a user turn wrapped in
			// <system> tags — the same shape the direct Anthropic driver uses.
			// Without this case they fall through the switch and are dropped.
			if systemText := strings.TrimSpace(msg.Content().String()); systemText != "" {
				claudeMessages = append(claudeMessages, claudeMessage{
					Role: "user",
					Content: []claudeContentBlock{{
						Type: "text",
						Text: fmt.Sprintf("<system>\n%s\n</system>", systemText),
					}},
				})
			}

		case message.Assistant:
			var content []claudeContentBlock

			// Thinking / redacted_thinking must lead the turn, and are only
			// replayed when this request itself enables thinking.
			if c.thinkingRequested() {
				if r := msg.ReasoningContent(); r.Thinking != "" && r.Signature != "" {
					content = append(content, claudeContentBlock{Type: "thinking", Thinking: r.Thinking, Signature: r.Signature})
				}
				for _, redacted := range msg.RedactedReasoningContent() {
					if redacted.Data != "" {
						content = append(content, claudeContentBlock{Type: "redacted_thinking", Data: redacted.Data})
					}
				}
			}

			if textContent := msg.Content().String(); textContent != "" {
				content = append(content, claudeContentBlock{
					Type: "text",
					Text: textContent,
				})
			}

			// Add tool calls
			for _, toolCall := range msg.ToolCalls() {
				var input map[string]interface{}
				if toolCall.Input != "" {
					_ = json.Unmarshal([]byte(toolCall.Input), &input) //nolint:errcheck // Parsing stored JSON, empty map on failure is acceptable
				}

				content = append(content, claudeContentBlock{
					Type:  "tool_use",
					ID:    toolCall.ID,
					Name:  toolCall.Name,
					Input: input,
				})
			}

			if len(content) > 0 {
				claudeMessages = append(claudeMessages, claudeMessage{
					Role:    "assistant",
					Content: content,
				})
			}

		case message.Tool:
			// Add tool results
			var content []claudeContentBlock
			for _, result := range msg.ToolResults() {
				content = append(content, claudeContentBlock{
					Type:      "tool_result",
					ToolUseID: result.ToolCallID,
					Content:   claudeToolResultContent(result),
					IsError:   result.IsError,
				})
			}

			if len(content) > 0 {
				claudeMessages = append(claudeMessages, claudeMessage{
					Role:    "user",
					Content: content,
				})
			}
		}
	}

	// Apply cache control to the last message (last content block)
	if len(claudeMessages) > 0 && !c.options.DisableCache {
		lastMsg := &claudeMessages[len(claudeMessages)-1]
		if len(lastMsg.Content) > 0 {
			lastBlock := &lastMsg.Content[len(lastMsg.Content)-1]
			// Only cache text and tool_result blocks
			if lastBlock.Type == "text" || lastBlock.Type == "tool_result" {
				lastBlock.CacheControl = ephemeralCacheControl()
				logging.Debug("Vertex AI Claude: Caching last message block")
			}
		}
	}

	return claudeMessages
}

// convertToolsToClaude converts tools to Claude format with caching
func (c *VertexAIClient) convertToolsToClaude(toolsList []tools.Tool) []claudeTool {
	claudeTools := make([]claudeTool, len(toolsList))

	for i, tool := range toolsList {
		schema := tool.ParamSchema()

		// Convert schema properties
		properties := make(map[string]interface{})
		for pair := schema.Properties.Oldest(); pair != nil; pair = pair.Next() {
			properties[pair.Key] = c.convertSchemaToMap(pair.Value)
		}

		inputSchema := map[string]interface{}{
			"type":       "object",
			"properties": properties,
		}

		if len(schema.Required) > 0 {
			inputSchema["required"] = schema.Required
		}

		claudeTools[i] = claudeTool{
			Name:        tool.Name(),
			Description: tool.Description(),
			InputSchema: inputSchema,
		}

		// Cache only the last tool
		if cache.ShouldCacheTool(i, len(toolsList), 0, 0, c.options.DisableCache) {
			claudeTools[i].CacheControl = ephemeralCacheControl()
			logging.Debug("Vertex AI Claude: Caching last tool", "name", tool.Name())
		}
	}

	return claudeTools
}

// convertSchemaToMap converts a jsonschema.Schema to a map
func (c *VertexAIClient) convertSchemaToMap(schema interface{}) map[string]interface{} {
	result := make(map[string]interface{})

	// This is a simplified conversion - expand as needed
	if schemaMap, ok := schema.(map[string]interface{}); ok {
		for k, v := range schemaMap {
			result[k] = v
		}
	}

	return result
}

// thinkingBindingBeta is the beta that admits thinking.block_binding.
const thinkingBindingBeta = "thinking-binding-controls-2026-08-01"

// globalLocation is Vertex AI's global endpoint, served from
// aiplatform.googleapis.com rather than a <region>-aiplatform host.
const globalLocation = "global"

// getClaudeEndpoint returns the Vertex AI Claude API endpoint: the model's own
// vertex_location when the catalog sets one (such as Claude Opus/Sonnet 5.6, which no
// regional endpoint serves), else the configured location.
func (c *VertexAIClient) getClaudeEndpoint(stream bool) string {
	project, location := targetProject(c.account), vertexLocation()
	if l := c.options.Model.VertexLocation; l != "" {
		location = l
	}

	action := "rawPredict"
	if stream {
		action = "streamRawPredict"
	}

	host := location + "-aiplatform.googleapis.com"
	if location == globalLocation {
		host = "aiplatform.googleapis.com"
	}
	return fmt.Sprintf("https://%s/v1/projects/%s/locations/%s/publishers/anthropic/models/%s:%s",
		host, project, location, c.options.Model.APIModel, action)
}

// getAccessToken gets an access token for the connected account's
// service-account key.
func (c *VertexAIClient) getAccessToken(ctx context.Context) (string, error) {
	token, err := c.account.creds.Token(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get token: %w", err)
	}
	return token.Value, nil
}

// makeClaudeRequest makes an HTTP request to the Claude API
func (c *VertexAIClient) makeClaudeRequest(ctx context.Context, endpoint string, req *claudeRequest, token string) ([]byte, error) {
	resp, err := c.openClaude(ctx, llm.ResilientHTTPClient(), endpoint, req, token, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	return body, nil
}

// makeClaudeStreamRequest makes a streaming HTTP request. emit receives each
// retry wait before it is slept.
func (c *VertexAIClient) makeClaudeStreamRequest(ctx context.Context, endpoint string, req *claudeRequest, token string, emit func(llm.RetryWait) error) (*http.Response, error) {
	// Use streaming HTTP client for streaming responses — includes idle timeout
	// to detect silent hangs during SSE streaming.
	return c.openClaude(ctx, llm.StreamingHTTPClient(), endpoint, req, token, emit)
}

// openClaude POSTs req through the retry ladder and returns the 2xx response
// with its body unread.
func (c *VertexAIClient) openClaude(ctx context.Context, client *http.Client, endpoint string, req *claudeRequest, token string, emit func(llm.RetryWait) error) (*http.Response, error) {
	reqBody, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}
	return c.retryer().OpenHTTP(ctx, client.Do, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(reqBody))
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}
		httpReq.Header.Set("Authorization", "Bearer "+token)
		httpReq.Header.Set("Content-Type", "application/json")
		return httpReq, nil
	}, claudeFailure, emit)
}

// processClaudeStream processes the SSE stream from Claude API
func (c *VertexAIClient) processClaudeStream(ctx context.Context, body io.Reader, eventChan chan<- llm.DriverEvent) {
	decoder := json.NewDecoder(body)
	accumulated := &llm.DriverResponse{
		Content:   "",
		ToolCalls: []message.ToolCall{},
	}

	currentToolCall := &message.ToolCall{}
	inThinkingBlock := false

	for {
		// Check for context cancellation before each decode
		select {
		case <-ctx.Done():
			logging.DebugContext(ctx, "VertexAI Claude stream cancelled", "ctxErr", ctx.Err())
			return
		default:
			// Not cancelled, continue
		}

		var event claudeStreamEvent
		if err := decoder.Decode(&event); err != nil {
			if err != io.EOF {
				// Don't warn if context was cancelled - that's expected
				if ctx.Err() == nil {
					logging.WarnContext(ctx, "Stream decode error", "error", err)
				}
			}
			break
		}

		switch event.Type {
		case "message_start":
			if event.Message != nil {
				logging.DebugContext(ctx, "Stream started", "model", event.Message.Model)
			}

		case "content_block_start":
			if event.ContentBlock != nil {
				inThinkingBlock = false
				switch event.ContentBlock.Type {
				case "thinking":
					inThinkingBlock = true
				case "redacted_thinking":
					inThinkingBlock = true
					accumulated.RedactedThinking += event.ContentBlock.Data
				case "text":
					eventChan <- llm.DriverEvent{Type: llm.EventContentStart}
				case "tool_use":
					currentToolCall = &message.ToolCall{
						ID:       event.ContentBlock.ID,
						Name:     event.ContentBlock.Name,
						Input:    "",
						Finished: false,
					}
					eventChan <- llm.DriverEvent{
						Type:     llm.EventToolUseStart,
						ToolCall: currentToolCall,
					}
				}
			}

		case "content_block_delta":
			if event.Delta != nil {
				if event.Delta.Type == "text_delta" && event.Delta.Text != "" {
					accumulated.Content += event.Delta.Text
					eventChan <- llm.DriverEvent{
						Type:    llm.EventContentDelta,
						Content: event.Delta.Text,
					}
				} else if event.Delta.Type == "thinking_delta" && event.Delta.Thinking != "" {
					accumulated.Thinking += event.Delta.Thinking
					eventChan <- llm.DriverEvent{Type: llm.EventThinkingDelta, Thinking: event.Delta.Thinking}
				} else if event.Delta.Type == "signature_delta" && event.Delta.Signature != "" {
					accumulated.ThinkingSignature += event.Delta.Signature
				} else if event.Delta.Type == "input_json_delta" && event.Delta.PartialJSON != "" {
					currentToolCall.Input += event.Delta.PartialJSON
					eventChan <- llm.DriverEvent{
						Type: llm.EventToolUseDelta,
						ToolCall: &message.ToolCall{
							ID:    currentToolCall.ID,
							Name:  currentToolCall.Name,
							Input: event.Delta.PartialJSON,
						},
					}
				}
			}

		case "content_block_stop":
			if currentToolCall.ID != "" {
				currentToolCall.Finished = true
				accumulated.ToolCalls = append(accumulated.ToolCalls, *currentToolCall)
				eventChan <- llm.DriverEvent{
					Type:     llm.EventToolUseStop,
					ToolCall: currentToolCall,
				}
				currentToolCall = &message.ToolCall{}
			} else if inThinkingBlock {
				inThinkingBlock = false
			} else {
				eventChan <- llm.DriverEvent{Type: llm.EventContentStop}
			}

		case "message_delta":
			if event.Delta != nil && event.Delta.StopReason != "" {
				accumulated.FinishReason = c.convertClaudeFinishReason(event.Delta.StopReason)
			}
			if event.Usage != nil {
				// TokenCount = sum of all token usage
				total := int64(event.Usage.InputTokens) + int64(event.Usage.OutputTokens) +
					int64(event.Usage.CacheCreationInputTokens) + int64(event.Usage.CacheReadInputTokens)
				accumulated.Usage = llm.TokenUsage{
					TokenCount:               total,
					InputTokens:              int64(event.Usage.InputTokens),
					OutputTokens:             int64(event.Usage.OutputTokens),
					CacheReadInputTokens:     int64(event.Usage.CacheReadInputTokens),
					CacheCreationInputTokens: int64(event.Usage.CacheCreationInputTokens),
				}
			}

		case "message_stop":
			eventChan <- llm.DriverEvent{
				Type:     llm.EventComplete,
				Response: accumulated,
			}
			return
		}
	}

	// Send complete event if we didn't get message_stop
	eventChan <- llm.DriverEvent{
		Type:     llm.EventComplete,
		Response: accumulated,
	}
}

// convertClaudeResponse converts Claude response to internal format
func (c *VertexAIClient) convertClaudeResponse(resp *claudeResponse) *llm.DriverResponse {
	// TokenCount = sum of all token usage
	total := int64(resp.Usage.InputTokens) + int64(resp.Usage.OutputTokens) +
		int64(resp.Usage.CacheCreationInputTokens) + int64(resp.Usage.CacheReadInputTokens)
	response := &llm.DriverResponse{
		Content:      "",
		ToolCalls:    []message.ToolCall{},
		Usage:        llm.TokenUsage{TokenCount: total},
		FinishReason: c.convertClaudeFinishReason(resp.StopReason),
	}

	for _, block := range resp.Content {
		switch block.Type {
		case "text":
			response.Content += block.Text
		case "thinking":
			response.Thinking += block.Thinking
			if block.Signature != "" {
				response.ThinkingSignature = block.Signature
			}
		case "redacted_thinking":
			response.RedactedThinking += block.Data
		case "tool_use":
			inputJSON, _ := json.Marshal(block.Input)
			response.ToolCalls = append(response.ToolCalls, message.ToolCall{
				ID:       block.ID,
				Name:     block.Name,
				Input:    string(inputJSON),
				Finished: true,
			})
		}
	}

	return response
}

// convertClaudeFinishReason converts Claude finish reason to internal format.
//
// Claude on Vertex is the same model behind the same Anthropic message API, so
// it emits the same stop_reason vocabulary as the direct Anthropic driver.
// Keeping a second copy of that table here is what let the two diverge —
// "stop_sequence" was mapped in anthropic/base.go and missing here, so an
// identical wire value produced EndTurn on one path and Unknown on the other.
// There is now one table, in anthropicwire, and both drivers call it.
func (c *VertexAIClient) convertClaudeFinishReason(reason string) message.FinishReason {
	return anthropicwire.FinishReason(anthropicwire.SourceVertexAI, reason)
}

// validateClaudeKey validates Claude configuration via Vertex AI
func (c *VertexAIClient) validateClaudeKey(ctx context.Context) error {
	// Try a minimal request
	testMessages := []message.Message{
		{
			Role: message.User,
			Parts: []message.ContentPart{
				message.TextContent{Text: "Say 'test' and nothing else"},
			},
		},
	}

	_, err := c.sendMessagesClaude(ctx, []string{}, testMessages, nil)
	return err
}
