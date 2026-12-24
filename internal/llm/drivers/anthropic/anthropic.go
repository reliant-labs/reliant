// Copyright (c) 2025 Reliant Labs
//
// This package implements the llm.Driver interface declared in
// internal/llm/types.go. Its behavioral contract already exists upstream, and
// the exported methods here are that interface's implementation plus
// provider-specific wire handling. A local contract.go would restate an
// interface this package does not own.
//
//forge:exclude-contract: llm.Driver implementation for Anthropic / Claude Code; its contract is llm.Driver
package anthropic

import (
	"context"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/ratelimit"
	toolsPkg "github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/observability"
)

// AnthropicClient is the driver for the standard Anthropic API (sk-ant-* keys)
type AnthropicClient struct {
	*baseClient

	// sendsEffort puts the request's effort in output_config on
	// adaptive-thinking models. Without it the API runs them at its own
	// default (medium on Claude Opus/Sonnet 5.6), not the effort the tier or
	// the caller chose. False for clients built by NewAnthropicClientWithOptions:
	// GitHub Copilot injects its own output_config (copilot.copilotClaudeEffort).
	sendsEffort bool
}

// Name returns the driver name
func (c *AnthropicClient) Name() string {
	return "anthropic"
}

// NewAnthropicClient creates a new Anthropic API client
func NewAnthropicClient(opts llm.DriverOptions) *AnthropicClient {
	// API-key usage records do not distinguish 5m and 1h cache writes yet.
	// Keep every caller on the 5m rate represented by the usage estimator.
	opts.ExtendedCache = false
	clientOptions := []option.RequestOption{}
	clientOptions = append(clientOptions, option.WithAPIKey(opts.ApiKey),
		option.WithMiddleware(ratelimit.Middleware("anthropic", ratelimit.ParseAnthropic)))
	clientOptions = append(clientOptions, messagesBetaOptions(opts)...)

	return &AnthropicClient{
		baseClient:  newBase(opts, clientOptions),
		sendsEffort: true,
	}
}

// NewAnthropicClientWithOptions builds an Anthropic Messages client with extra
// SDK request options appended after the defaults (x-api-key from opts.ApiKey
// when non-empty; the streaming HTTP client comes from llm.NewAnthropicSDKClient).
//
// It exists so other drivers can reuse the full Anthropic Messages serialization
// (message/tool conversion, streaming, thinking) while pointing the SDK at a
// different host with a different auth scheme. In particular the GitHub Copilot
// driver speaks the Anthropic Messages dialect against api.individual.githubcopilot.com,
// where auth is `authorization: Bearer <gho_>` (supplied via a WithHeader option)
// rather than x-api-key.
//
// Its breakpoints are always bare: a foreign host is not known to accept a
// ttl, and an unaccepted field 400s every request.
func NewAnthropicClientWithOptions(opts llm.DriverOptions, extra ...option.RequestOption) *AnthropicClient {
	opts.ExtendedCache = false
	clientOptions := []option.RequestOption{}
	if opts.ApiKey != "" {
		clientOptions = append(clientOptions, option.WithAPIKey(opts.ApiKey))
	}
	clientOptions = append(clientOptions, messagesBetaOptions(opts)...)
	clientOptions = append(clientOptions, extra...)

	return &AnthropicClient{baseClient: newBase(opts, clientOptions)}
}

// messagesBetaOptions are the anthropic-beta headers the model's request body
// needs: the thinking-binding beta when it carries thinking.block_binding
// (see baseClient.thinkingBlockBinding). The Claude Code driver sends its own
// captured header instead.
func messagesBetaOptions(opts llm.DriverOptions) []option.RequestOption {
	if opts.Model.ThinkingMode != "adaptive" || opts.Model.ThinkingBlockBinding == "" {
		return nil
	}
	return []option.RequestOption{option.WithHeaderAdd("anthropic-beta", thinkingBindingBeta)}
}

func (c *AnthropicClient) preparedMessages(prompts []string, messages []anthropic.MessageParam, tools []anthropic.ToolUnionParam) anthropic.MessageNewParams {
	params := anthropic.MessageNewParams{
		Model:      anthropic.Model(c.options.Model.APIModel),
		MaxTokens:  c.options.MaxTokens,
		Messages:   messages,
		Tools:      tools,
		ToolChoice: c.toolChoice(c.options.ForceToolChoice),
		Thinking:   c.getThinkingConfig(),
		System:     c.prepareSystemPrompts(prompts),
	}
	if c.sendsEffort {
		if oc, ok := c.getOutputConfig(); ok {
			params.OutputConfig = oc
		}
	}
	return params
}

func (c *AnthropicClient) SendMessages(ctx context.Context, prompts []string, messages []message.Message, tools []toolsPkg.Tool) (*llm.DriverResponse, error) {
	start := time.Now()
	preparedMessages := c.preparedMessages(prompts, c.convertMessages(messages), c.convertTools(tools))

	// Log session ID if provided
	logFields := []any{"total_messages", len(messages), "total_tools", len(tools)}
	if c.options.SessionID != nil && *c.options.SessionID != "" {
		logFields = append(logFields, "session_id", *c.options.SessionID)
	}
	logging.DebugContext(ctx, "=== Anthropic: Sending messages ===", logFields...)

	anthropicResponse, err := c.newMessage(ctx, preparedMessages)
	if err != nil {
		logging.ErrorContext(ctx, "Error in Anthropic API call", "error", err)
		observability.LLMRequestsTotal.WithLabelValues("anthropic", "error").Inc()
		observability.LLMRequestDuration.WithLabelValues("anthropic").Observe(time.Since(start).Seconds())
		return nil, err
	}

	content := ""
	for _, block := range anthropicResponse.Content {
		if text, ok := block.AsAny().(anthropic.TextBlock); ok {
			content += text.Text
		}
	}

	logging.DebugContext(ctx, "Anthropic SendMessages: Response details",
		"stop_reason", anthropicResponse.StopReason,
		"stop_sequence", anthropicResponse.StopSequence,
		"content_blocks", len(anthropicResponse.Content))

	finishReason := c.finishReason(string(anthropicResponse.StopReason))
	logging.DebugContext(ctx, "Anthropic SendMessages: Finish reason result", "finish_reason", finishReason)

	toolCalls, err := c.toolCalls(*anthropicResponse)
	if err != nil {
		// MalformedJSONError indicates transient streaming corruption
		logging.WarnContext(ctx, "Anthropic SendMessages: Tool call JSON validation failed (will retry)", "error", err)
		observability.LLMRequestsTotal.WithLabelValues("anthropic", "error").Inc()
		observability.LLMRequestDuration.WithLabelValues("anthropic").Observe(time.Since(start).Seconds())
		return nil, err
	}

	usage := c.usage(*anthropicResponse)

	// Record metrics
	observability.LLMRequestsTotal.WithLabelValues("anthropic", "success").Inc()
	observability.LLMRequestDuration.WithLabelValues("anthropic").Observe(time.Since(start).Seconds())
	if usage.InputTokens > 0 {
		observability.LLMTokensTotal.WithLabelValues("anthropic", "input").Add(float64(usage.InputTokens))
	}
	if usage.OutputTokens > 0 {
		observability.LLMTokensTotal.WithLabelValues("anthropic", "output").Add(float64(usage.OutputTokens))
	}

	return &llm.DriverResponse{
		Content:      content,
		ToolCalls:    toolCalls,
		Usage:        usage,
		FinishReason: finishReason,
	}, nil
}

func (c *AnthropicClient) StreamResponse(ctx context.Context, prompts []string, messages []message.Message, tools []toolsPkg.Tool) <-chan llm.DriverEvent {
	preparedMessages := c.preparedMessages(prompts, c.convertMessages(messages), c.convertTools(tools))

	// Log session ID if provided
	logFields := []any{"total_messages", len(messages), "total_tools", len(tools)}
	if c.options.SessionID != nil && *c.options.SessionID != "" {
		logFields = append(logFields, "session_id", *c.options.SessionID)
	}
	logging.DebugContext(ctx, "=== Anthropic: Streaming messages ===", logFields...)

	return c.streamResponseInternal(ctx, preparedMessages)
}

func (c *AnthropicClient) Model() models.Model {
	return c.options.Model
}

func (c *AnthropicClient) ValidateKey(ctx context.Context) error {
	logging.DebugContext(ctx, "Validating Anthropic API key with Claude 3.5 Haiku model...")
	testMessages := []message.Message{
		{
			Role: message.User,
			Parts: []message.ContentPart{
				message.TextContent{Text: "Say 'test' and nothing else"},
			},
		},
	}

	// Create a temporary client with the small model
	validationOpts := c.options
	registry := models.MustGetRegistry()
	if def, ok := registry.GetDefinition(string(models.Claude45Haiku)); ok {
		validationOpts.Model = def.ToModel()
	}
	validationOpts.MaxTokens = 100

	validationClient := NewAnthropicClient(validationOpts)

	_, err := validationClient.SendMessages(ctx, []string{}, testMessages, []toolsPkg.Tool{})
	return err
}
