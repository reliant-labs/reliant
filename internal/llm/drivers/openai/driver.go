// Copyright (c) 2025 Reliant Labs
//
// This package implements the llm.Driver interface declared in
// internal/llm/types.go. Its behavioral contract already exists upstream, and
// the exported methods here are that interface's implementation plus
// provider-specific wire handling. A local contract.go would restate an
// interface this package does not own.
//
//forge:exclude-contract: llm.Driver implementation for OpenAI; its contract is llm.Driver
package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/cache"
	"github.com/reliant-labs/reliant/internal/llm/drivers/responseswire"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/ratelimit"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// Debug switches for the Responses API payloads: the server role's LLM config
// (RELIANT_DEBUG_OPENAI_RESPONSES_INPUT, RELIANT_DEBUG_OPENAI_TOOL_SCHEMAS).
var debugResponsesInput, debugToolSchemas atomic.Bool

// ConfigureDebug sets the debug switches. A server role calls it once at boot,
// from its config: responsesInput logs each Responses input item,
// toolSchemas logs each function tool's schema as sent.
func ConfigureDebug(responsesInput, toolSchemas bool) {
	debugResponsesInput.Store(responsesInput)
	debugToolSchemas.Store(toolSchemas)
}

type OpenaiClient struct {
	Options llm.DriverOptions
	Client  openai.Client

	// ladder overrides the retry ladder's defaults; tests inject the clock.
	ladder ratelimit.Retryer

	// RetryProvider names the provider in retry logs and UsageLimitError
	// when this client serves another host (OpenRouter, Copilot); empty
	// means OpenAI.
	RetryProvider string
	// DescribeFailure, when set, adds a host's own reading of a refused
	// request (an upstream's daily limit wrapped in OpenRouter's envelope,
	// say) to the Failure the ladder classifies.
	DescribeFailure func(f *ratelimit.Failure, apiErr *openai.Error)

	// MintToolCallIDs gives every tool call an id of ours (llm.NewToolCallID)
	// instead of the one the server returned. Set by drivers that relay
	// another host's ids through this client (OpenRouter): those ids can be
	// missing or repeat across responses. OpenAI's own ids are unique, and
	// left as sent.
	MintToolCallIDs bool
}

// toolCallID is the id a tool call the server returned as providerID gets.
func (o *OpenaiClient) toolCallID(providerID string) string {
	if o.MintToolCallIDs || providerID == "" {
		return llm.NewToolCallID()
	}
	return providerID
}

// Name returns the name of the driver
func (c *OpenaiClient) Name() string {
	return "openai"
}

func NewClient(opts llm.DriverOptions) *OpenaiClient {
	// Default to medium reasoning effort if not set or disabled
	if opts.ReasoningEffort == "" {
		opts.ReasoningEffort = "medium"
	}
	// Note: "disabled" is a valid value that means no reasoning - don't override it
	// Retries are the shared ladder's (see retryer), never the SDK's: its two
	// silent retries per attempt would multiply the ladder's and honor any
	// Retry-After with no cap. Every request also passes WithMaxRetries(0).
	openaiClientOptions := []option.RequestOption{
		option.WithMiddleware(ratelimit.Middleware("openai", ratelimit.ParseOpenAI)),
		option.WithMaxRetries(0),
	}
	if opts.ApiKey != "" {
		openaiClientOptions = append(openaiClientOptions, option.WithAPIKey(opts.ApiKey))
	}
	if opts.BaseURL != "" {
		openaiClientOptions = append(openaiClientOptions, option.WithBaseURL(opts.BaseURL))
	}

	if opts.ExtraHeaders != nil {
		for key, value := range opts.ExtraHeaders {
			openaiClientOptions = append(openaiClientOptions, option.WithHeader(key, value))
		}
	}

	client := llm.NewOpenAISDKClient(openaiClientOptions...)
	return &OpenaiClient{
		Options: opts,
		Client:  client,
	}
}

// ConvertMessages converts internal messages to OpenAI format (exported for OpenRouter)
func (o *OpenaiClient) ConvertMessages(prompts []string, messages []message.Message) (openaiMessages []openai.ChatCompletionMessageParamUnion) {
	for _, prompt := range AppendOpenAIFamilyGuidance(prompts, o.Options.Model) {
		if strings.TrimSpace(prompt) != "" {
			openaiMessages = append(openaiMessages, openai.SystemMessage(prompt))
		}
	}

	for _, msg := range messages {
		switch msg.Role {
		case message.User:
			var content []openai.ChatCompletionContentPartUnionParam
			textContents := msg.TextContents()
			combinedText := make([]string, 0, len(textContents))
			for _, tc := range textContents {
				if tc.Text != "" {
					combinedText = append(combinedText, tc.Text)
				}
			}
			for _, text := range combinedText {
				textBlock := openai.ChatCompletionContentPartTextParam{Text: text}
				content = append(content, openai.ChatCompletionContentPartUnionParam{OfText: &textBlock})
			}
			for _, binaryContent := range msg.BinaryContent() {
				// Only process image files as image_url, skip non-image files like PDFs
				if isImageMimeType(binaryContent.MIMEType) {
					imageURL := openai.ChatCompletionContentPartImageImageURLParam{URL: binaryContent.String(Family)}
					imageBlock := openai.ChatCompletionContentPartImageParam{ImageURL: imageURL}
					content = append(content, openai.ChatCompletionContentPartUnionParam{OfImageURL: &imageBlock})
				} else {
					fileData := "data:" + binaryContent.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(binaryContent.Data)
					filename := filepath.Base(binaryContent.Path)
					if filename == "" || filename == "." {
						filename = "file"
					}
					filePart := openai.FileContentPart(openai.ChatCompletionContentPartFileFileParam{
						FileData: param.NewOpt(fileData),
						Filename: param.NewOpt(filename),
					})
					content = append(content, filePart)
				}
			}

			if len(content) == 0 {
				fallbackText := strings.Join(combinedText, "\n\n")
				openaiMessages = append(openaiMessages, openai.UserMessage(fallbackText))
			} else {
				openaiMessages = append(openaiMessages, openai.UserMessage(content))
			}

		case message.Assistant:
			assistantMsg := openai.ChatCompletionAssistantMessageParam{
				Role: "assistant",
			}

			// Always set content, even if empty (OpenAI API requires it)
			assistantMsg.Content = openai.ChatCompletionAssistantMessageParamContentUnion{
				OfString: openai.String(msg.Content().String()),
			}

			if len(msg.ToolCalls()) > 0 {
				assistantMsg.ToolCalls = make([]openai.ChatCompletionMessageToolCallUnionParam, len(msg.ToolCalls()))
				for i, call := range msg.ToolCalls() {
					functionCall := openai.ChatCompletionMessageFunctionToolCallParam{
						ID:   call.ID,
						Type: "function",
						Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
							Name:      call.Name,
							Arguments: call.Input,
						},
					}
					assistantMsg.ToolCalls[i] = openai.ChatCompletionMessageToolCallUnionParam{
						OfFunction: &functionCall,
					}
				}
			}

			openaiMessages = append(openaiMessages, openai.ChatCompletionMessageParamUnion{
				OfAssistant: &assistantMsg,
			})

		case message.System:
			// A System message in HISTORY is content (compaction summary,
			// branch note, mailbox envelope), not an instruction, so it goes
			// in as a user turn wrapped in <system> tags rather than as a
			// system-role message that would compete with the real prompts.
			if systemText := strings.TrimSpace(msg.Content().String()); systemText != "" {
				openaiMessages = append(openaiMessages,
					openai.UserMessage(fmt.Sprintf("<system>\n%s\n</system>", systemText)),
				)
			}

		case message.Tool:
			// OpenAI doesn't support images in tool messages, so they follow
			// as ONE user message after the last tool message of the turn. A
			// user message between two tool messages ends the run of results
			// answering the assistant's tool_calls, and the API rejects the
			// request: this used to emit one after each result.
			var contentParts []openai.ChatCompletionContentPartUnionParam
			for _, result := range msg.ToolResults() {
				openaiMessages = append(openaiMessages,
					openai.ToolMessage(result.Content, result.ToolCallID),
				)
				if len(result.BinaryParts) > 0 {
					if len(contentParts) == 0 {
						contentParts = append(contentParts, openai.ChatCompletionContentPartUnionParam{
							OfText: &openai.ChatCompletionContentPartTextParam{Text: "Tool result attachments:"},
						})
					}
					contentParts = append(contentParts, openai.ChatCompletionContentPartUnionParam{
						OfText: &openai.ChatCompletionContentPartTextParam{Text: fmt.Sprintf("From tool call %s:", result.ToolCallID)},
					})
					for _, bp := range result.BinaryParts {
						if isImageMimeType(bp.MIMEType) {
							imageURL := openai.ChatCompletionContentPartImageImageURLParam{
								URL: bp.String(Family),
							}
							contentParts = append(contentParts, openai.ChatCompletionContentPartUnionParam{
								OfImageURL: &openai.ChatCompletionContentPartImageParam{ImageURL: imageURL},
							})
						} else {
							fileData := "data:" + bp.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(bp.Data)
							filename := filepath.Base(bp.Path)
							if filename == "" || filename == "." {
								filename = "file"
							}
							filePart := openai.FileContentPart(openai.ChatCompletionContentPartFileFileParam{
								FileData: param.NewOpt(fileData),
								Filename: param.NewOpt(filename),
							})
							contentParts = append(contentParts, filePart)
						}
					}
				}
			}
			if len(contentParts) > 0 {
				openaiMessages = append(openaiMessages, openai.UserMessage(contentParts))
			}
		}
	}

	return
}

// ConvertTools converts internal tools to OpenAI format (exported for OpenRouter)
func (o *OpenaiClient) ConvertTools(tools []tools.Tool) []openai.ChatCompletionToolUnionParam {
	openaiTools := make([]openai.ChatCompletionToolUnionParam, len(tools))

	for i, tool := range tools {
		schema := tool.ParamSchema()

		// Ensure required is always an array (even if empty) for OpenAI compatibility
		required := schema.Required
		if required == nil {
			required = []string{}
		}

		// Convert properties from OrderedMap to regular map for OpenAI
		properties := make(map[string]interface{})
		if schema.Properties != nil {
			for pair := schema.Properties.Oldest(); pair != nil; pair = pair.Next() {
				properties[pair.Key] = pair.Value
			}
		}

		openaiTools[i] = openai.ChatCompletionFunctionTool(
			openai.FunctionDefinitionParam{
				Name:        tool.Name(),
				Description: openai.String(tool.Description()),
				Parameters: openai.FunctionParameters{
					"type":       "object",
					"properties": properties,
					"required":   required,
				},
			},
		)
	}

	return openaiTools
}

// toolListHasFunction reports whether name is present in an already-converted
// Chat Completions tool list. tool_choice naming an absent tool is a provider
// 400, so callers must check this before pinning.
func toolListHasFunction(tools []openai.ChatCompletionToolUnionParam, name string) bool {
	for _, tool := range tools {
		if fn := tool.GetFunction(); fn != nil && fn.Name == name {
			return true
		}
	}
	return false
}

// responsesToolListHasFunction is the Responses-API analog of toolListHasFunction.
func responsesToolListHasFunction(tools []responses.ToolUnionParam, name string) bool {
	for _, tool := range tools {
		if n := tool.GetName(); n != nil && *n == name {
			return true
		}
	}
	return false
}

func (o *OpenaiClient) finishReason(reason string) message.FinishReason {
	switch reason {
	case "stop":
		return message.FinishReasonEndTurn
	case "length":
		return message.FinishReasonMaxTokens
	case "tool_calls":
		return message.FinishReasonToolUse
	case "content_filter":
		// The OpenAI-shaped spelling of a provider refusal. Like Anthropic's
		// "refusal" it can arrive with no content at all.
		return message.FinishReasonRefusal
	default:
		return message.FinishReasonUnknown
	}
}

// wantsExtendedPromptCacheRetention reports whether this request should carry
// prompt_cache_retention:"24h".
//
// A non-empty BaseURL means this client was pointed at a host that is not the
// OpenAI platform. OpenaiClient is reused by other drivers for their
// OpenAI-compatible endpoints — Copilot (api.individual.githubcopilot.com) and
// OpenRouter both set BaseURL — and retention is undocumented for those hosts,
// so the field is withheld rather than guessed at. Plain OpenAI (and Azure,
// which documents the same models) leaves BaseURL empty.
func (o *OpenaiClient) wantsExtendedPromptCacheRetention() bool {
	if o.Options.DisableCache || o.Options.BaseURL != "" {
		return false
	}
	return cache.SupportsOpenAIExtendedRetention(o.Options.Model.APIModel)
}

func (o *OpenaiClient) preparedParams(messages []openai.ChatCompletionMessageParamUnion, tools []openai.ChatCompletionToolUnionParam) openai.ChatCompletionNewParams {
	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel(o.Options.Model.APIModel),
		Messages: messages,
	}

	if o.wantsExtendedPromptCacheRetention() {
		params.PromptCacheRetention = openai.ChatCompletionNewParamsPromptCacheRetention24h
	}

	// Only set tools if there are any
	if len(tools) > 0 {
		params.Tools = tools
		// A tool_choice naming a tool absent from Tools is a provider 400, so
		// only pin when the named tool is actually in this request's list.
		if o.Options.ForceToolChoice != "" && toolListHasFunction(tools, o.Options.ForceToolChoice) {
			params.ToolChoice = openai.ToolChoiceOptionFunctionToolChoice(
				openai.ChatCompletionNamedToolChoiceFunctionParam{Name: o.Options.ForceToolChoice},
			)
		}
	}

	// Add temperature if specified in options
	if o.Options.Temperature != nil {
		params.Temperature = openai.Float(*o.Options.Temperature)
	}

	if o.Options.Model.CanReason || o.Options.Model.UseMaxCompletionTokens {
		params.MaxCompletionTokens = openai.Int(o.Options.MaxTokens)
		// Only set reasoning effort if model can reason AND reasoning is not disabled
		if o.Options.Model.CanReason && o.Options.ReasoningEffort != "disabled" && o.Options.ReasoningEffort != "none" {
			params.ReasoningEffort = reasoningEffort(o.Options.ReasoningEffort)
		}
	} else {
		params.MaxTokens = openai.Int(o.Options.MaxTokens)
	}

	return params
}

func (o *OpenaiClient) SendMessages(ctx context.Context, prompts []string, messages []message.Message, tools []tools.Tool) (response *llm.DriverResponse, err error) {
	if o.Options.Model.PreferredEndpoint == "responses" {
		return o.sendResponses(ctx, prompts, messages, tools)
	}

	params := o.preparedParams(o.ConvertMessages(prompts, messages), o.ConvertTools(tools))
	var (
		rawResp        *http.Response
		openaiResponse *openai.ChatCompletion
	)
	if err := o.retryer().Run(ctx, func(int) (ratelimit.Failure, bool) {
		var callErr error
		openaiResponse, callErr = o.Client.Chat.Completions.New(
			ctx,
			params,
			option.WithResponseInto(&rawResp),
			option.WithMaxRetries(0),
		)
		if callErr != nil {
			return o.failure(callErr), false
		}
		return ratelimit.Failure{}, true
	}, nil); err != nil {
		return nil, err
	}

	content := ""
	if openaiResponse.Choices[0].Message.Content != "" {
		content = openaiResponse.Choices[0].Message.Content
	}

	toolCalls := o.toolCalls(*openaiResponse)
	finishReason := o.finishReason(string(openaiResponse.Choices[0].FinishReason))

	if len(toolCalls) > 0 {
		finishReason = message.FinishReasonToolUse
	}

	upstreamRequestID, upstreamProxymanID := extractUpstreamCorrelationHeaders(rawResp)

	return &llm.DriverResponse{
		Content:            content,
		ToolCalls:          toolCalls,
		Usage:              o.usage(*openaiResponse),
		FinishReason:       finishReason,
		UpstreamRequestID:  upstreamRequestID,
		UpstreamProxymanID: upstreamProxymanID,
	}, nil
}

func (o *OpenaiClient) StreamResponse(ctx context.Context, prompts []string, messages []message.Message, tools []tools.Tool) <-chan llm.DriverEvent {
	if o.Options.Model.PreferredEndpoint == "responses" {
		return o.streamResponses(ctx, prompts, messages, tools)
	}

	params := o.preparedParams(o.ConvertMessages(prompts, messages), o.ConvertTools(tools))
	params.StreamOptions = openai.ChatCompletionStreamOptionsParam{
		IncludeUsage: openai.Bool(true),
	}

	eventChan := make(chan llm.DriverEvent)

	go func() {
		// The request retries through the shared ladder until the stream
		// yields its first chunk (a refusal surfaces from that first Next),
		// and each wait is published before it is slept.
		var (
			streamResp   *http.Response
			openaiStream *ssestream.Stream[openai.ChatCompletionChunk]
			hasNext      bool
		)
		emitCancelled := false
		openErr := o.retryer().Run(ctx, func(int) (ratelimit.Failure, bool) {
			streamResp = nil
			openaiStream = o.Client.Chat.Completions.NewStreaming(
				ctx,
				params,
				option.WithResponseInto(&streamResp),
				option.WithMaxRetries(0),
			)
			if hasNext = openaiStream.Next(); hasNext {
				return ratelimit.Failure{}, true
			}
			return o.failure(openaiStream.Err()), false
		}, func(wait llm.RetryWait) error {
			_ = openaiStream.Close()
			select {
			case eventChan <- llm.DriverEvent{Type: llm.EventRetryWait, Retry: &wait}:
				return nil
			case <-ctx.Done():
				emitCancelled = true
				return ctx.Err()
			}
		})
		if openErr != nil {
			if !emitCancelled {
				eventChan <- llm.DriverEvent{Type: llm.EventError, Error: openErr}
			}
			close(eventChan)
			return
		}

		acc := openai.ChatCompletionAccumulator{}
		currentContent := ""
		toolCalls := make([]message.ToolCall, 0)

		for ok := hasNext; ok; ok = openaiStream.Next() {
			chunk := openaiStream.Current()
			acc.AddChunk(chunk)

			for _, choice := range chunk.Choices {
				if choice.Delta.Content != "" {
					eventChan <- llm.DriverEvent{
						Type:    llm.EventContentDelta,
						Content: choice.Delta.Content,
					}
					currentContent += choice.Delta.Content
				}
			}
		}

		err := WithAPIErrorDetail(openaiStream.Err())
		if err == nil || errors.Is(err, io.EOF) {
			// Stream completed successfully
			var finishReason message.FinishReason

			// Check if we have choices data before accessing
			if len(acc.Choices) > 0 {
				finishReason = o.finishReason(string(acc.ChatCompletion.Choices[0].FinishReason))
				if len(acc.Choices[0].Message.ToolCalls) > 0 {
					toolCalls = append(toolCalls, o.toolCalls(acc.ChatCompletion)...)
				}
			} else if currentContent != "" {
				// Stream ended without proper completion data but we have content
				// This can happen with OpenRouter when the stream is interrupted
				logging.WarnContext(ctx, "Stream ended without completion choices but has content - treating as interrupted stream", "content_length", len(currentContent))
				// Send an error event to trigger retry
				llm.EndStreamWithError(eventChan, fmt.Errorf("stream interrupted: incomplete response from OpenRouter"), o.usage(acc.ChatCompletion))
				return
			} else {
				// No content and no choices - completely empty response
				logging.ErrorContext(ctx, "Stream ended with no content and no completion data")
				llm.EndStreamWithError(eventChan, fmt.Errorf("empty response from OpenRouter"), o.usage(acc.ChatCompletion))
				return
			}

			if len(toolCalls) > 0 {
				finishReason = message.FinishReasonToolUse
			}

			upstreamRequestID, upstreamProxymanID := extractUpstreamCorrelationHeaders(streamResp)

			eventChan <- llm.DriverEvent{
				Type: llm.EventComplete,
				Response: &llm.DriverResponse{
					Content:            currentContent,
					ToolCalls:          toolCalls,
					Usage:              o.usage(acc.ChatCompletion),
					FinishReason:       finishReason,
					UpstreamRequestID:  upstreamRequestID,
					UpstreamProxymanID: upstreamProxymanID,
				},
			}
			close(eventChan)
			return
		}

		// A failure once the stream is open is not retried here: its events
		// already reached the consumer, and a second attempt would replay
		// them. CallLLM's own retry owns it. What this request billed goes out
		// after the error, or the ledger loses it.
		llm.EndStreamWithError(eventChan, err, o.usage(acc.ChatCompletion))
	}()

	return eventChan
}

// retryer is the shared ladder (ratelimit.Retryer) every request of this
// client opens through: a Retry-After capped at five minutes (a longer one
// becomes a ratelimit.UsageLimitError carrying the KindProviderUsageLimit
// marker), its HTTP-date and millisecond forms honored, and on the streaming
// paths each wait published as EventRetryWait so CallLLM records
// provider_backoff.
func (o *OpenaiClient) retryer() ratelimit.Retryer {
	r := o.ladder
	if r.Provider == "" {
		r.Provider = "OpenAI"
		if o.RetryProvider != "" {
			r.Provider = o.RetryProvider
		}
		r.Log = r.Provider + " request"
	}
	return r
}

// retryDecision is the ladder's verdict on failed attempt n.
func (o *OpenaiClient) retryDecision(attempt int, err error) (llm.RetryWait, bool, error) {
	return o.retryer().Decide(attempt, o.failure(err))
}

// failure describes a failed attempt to the shared ladder, then lets
// DescribeFailure add the host's own reading.
func (o *OpenaiClient) failure(err error) ratelimit.Failure {
	f := Failure(err)
	var apiErr *openai.Error
	if o.DescribeFailure != nil && errors.As(err, &apiErr) {
		o.DescribeFailure(&f, apiErr)
	}
	return f
}

// Failure describes a failed openai-go call to the shared ladder, for every
// driver that speaks the OpenAI wire through openai-go. insufficient_quota is a
// 429 that no wait fixes; it is returned unchanged for
// drivererrors.IsProviderCreditExhaustion to classify downstream. An error the
// server sent in-band on the stream ({"error":...} as an SSE event) has no
// status to judge it by and is final here; CallLLM's own classification takes
// it from there. Any other status-less error is a request that got no answer,
// retried as one. The error keeps the provider's body in its text
// (WithAPIErrorDetail).
func Failure(err error) ratelimit.Failure {
	err = WithAPIErrorDetail(err)
	f := ratelimit.Failure{Err: err}
	var streamErr *ssestream.StreamError
	if errors.As(err, &streamErr) {
		f.Fatal = true
		return f
	}
	var apiErr *openai.Error
	if !errors.As(err, &apiErr) {
		return f
	}
	f.Status = apiErr.StatusCode
	if apiErr.Response != nil {
		f.Header = apiErr.Response.Header
		f.ResetHint = ratelimit.ResetHint(apiErr.Response.Header, time.Now())
	}
	f.Fatal = f.Status == 0 || apiErr.Code == "insufficient_quota" || apiErr.Type == "insufficient_quota"
	return f
}

func (o *OpenaiClient) toolCalls(completion openai.ChatCompletion) []message.ToolCall {
	var toolCalls []message.ToolCall

	if len(completion.Choices) > 0 && len(completion.Choices[0].Message.ToolCalls) > 0 {
		// This Chat Completions path also serves OpenRouter's upstreams, whose
		// ids get minted (see MintToolCallIDs). Deltas were accumulated by
		// index, so nothing here needs the server's id.
		for _, call := range completion.Choices[0].Message.ToolCalls {
			// Skip tool calls that name no tool
			if call.Function.Name == "" {
				logging.Warn("Skipping tool call with no tool name",
					"id", call.ID)
				continue
			}

			toolCall := message.ToolCall{
				ID:       o.toolCallID(call.ID),
				Name:     call.Function.Name,
				Input:    call.Function.Arguments,
				Type:     "function",
				Finished: true,
			}
			toolCalls = append(toolCalls, toolCall)
		}
	}

	return toolCalls
}

// usage carries token counts only. Cost stays zero: the OpenAI API reports no
// cost for a request, and reliant holds no price table to derive one from.
func (o *OpenaiClient) usage(completion openai.ChatCompletion) llm.TokenUsage {
	return llm.TokenUsage{
		TokenCount:      completion.Usage.PromptTokens,
		InputTokens:     completion.Usage.PromptTokens,
		OutputTokens:    completion.Usage.CompletionTokens,
		ReasoningTokens: completion.Usage.CompletionTokensDetails.ReasoningTokens,
	}
}

func (o *OpenaiClient) Model() models.Model {
	return o.Options.Model
}

func (o *OpenaiClient) ValidateKey(ctx context.Context) error {
	// Use GPT-5.4 Mini for validation (small, fast model)
	testMessages := []message.Message{
		{
			Role: message.User,
			Parts: []message.ContentPart{
				message.TextContent{Text: "Say 'test' and nothing else"},
			},
		},
	}

	// Create a temporary client with the small model
	validationOpts := o.Options
	registry := models.MustGetRegistry()
	if def, ok := registry.GetDefinition(string(models.GPT54Mini)); ok {
		validationOpts.Model = def.ToModel()
	}
	// OpenAI Responses API enforces max_output_tokens >= 16.
	// Keep this small (validation request), but above the minimum.
	validationOpts.MaxTokens = 16

	validationClient := NewClient(validationOpts)

	_, err := validationClient.SendMessages(ctx, []string{}, testMessages, []tools.Tool{})
	return err
}

// isImageMimeType checks if a MIME type represents an image
func isImageMimeType(mimeType string) bool {
	switch mimeType {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/bmp", "image/svg+xml":
		return true
	default:
		return false
	}
}

func (o *OpenaiClient) responsesInstructions(prompts []string) string {
	var sb strings.Builder
	for _, p := range AppendOpenAIFamilyGuidance(prompts, o.Options.Model) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(p)
	}
	return sb.String()
}

func (o *OpenaiClient) convertMessagesToResponsesInput(prompts []string, messages []message.Message) responses.ResponseInputParam {
	items := make([]responses.ResponseInputItemUnionParam, 0, len(messages)+len(prompts))

	truncate64 := func(s string) string {
		if len(s) > 64 {
			return s[:64]
		}
		return s
	}

	// Represent system prompts and shared OpenAI-family guidance as a developer message input item.
	if inst := o.responsesInstructions(prompts); inst != "" {
		items = append(items, responses.ResponseInputItemParamOfMessage(inst, responses.EasyInputMessageRoleDeveloper))
	}

	for _, msg := range messages {
		switch msg.Role {
		case message.User:
			textParts := make([]string, 0)
			for _, tc := range msg.TextContents() {
				if tc.Text != "" {
					textParts = append(textParts, tc.Text)
				}
			}
			text := strings.Join(textParts, "\n\n")
			var images responses.ResponseInputMessageContentListParam
			for _, binaryContent := range msg.BinaryContent() {
				if responseswire.IsImageMIMEType(binaryContent.MIMEType) {
					image := responses.ResponseInputImageParam{
						Detail:   responses.ResponseInputImageDetailAuto,
						ImageURL: param.NewOpt(binaryContent.String(Family)),
					}
					images = append(images, responses.ResponseInputContentUnionParam{OfInputImage: &image})
				}
			}
			if len(images) == 0 {
				items = append(items, responses.ResponseInputItemParamOfMessage(text, responses.EasyInputMessageRoleUser))
			} else {
				content := make(responses.ResponseInputMessageContentListParam, 0, len(images)+1)
				if text != "" {
					content = append(content, responses.ResponseInputContentParamOfInputText(text))
				}
				content = append(content, images...)
				items = append(items, responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleUser))
			}

		case message.Assistant:
			// Preserve assistant tool calls for Responses so that subsequent
			// function_call_output items can reference the call_id.
			//
			// IMPORTANT: Responses function_call 'arguments' must be the JSON arguments string,
			// and 'name' must be the tool name (max length 64). Our internal ToolCall has:
			//   - ID: call_id
			//   - Name: tool name
			//   - Input: JSON arguments
			// Assistant text replays with role assistant and its captured
			// phase — see responseswire.AssistantHistoryItem. This used to
			// send role "user" for the model's own history.
			if item, ok := responseswire.AssistantHistoryItem(&msg); ok {
				items = append(items, item)
			}
			for _, tc := range msg.ToolCalls() {
				// openai-go signature is (arguments, callID, name)
				items = append(items, responses.ResponseInputItemParamOfFunctionCall(tc.Input, tc.ID, truncate64(tc.Name)))
			}

		case message.System:
			// See ConvertMessages: history System messages are content, and a
			// dropped one is invisible on this provider family only.
			if systemText := strings.TrimSpace(msg.Content().String()); systemText != "" {
				items = append(items, responses.ResponseInputItemParamOfMessage(
					fmt.Sprintf("<system>\n%s\n</system>", systemText),
					responses.EasyInputMessageRoleUser,
				))
			}

		case message.Tool:
			for _, result := range msg.ToolResults() {
				items = append(items, responseswire.FunctionCallOutputItem(result))
			}
		}
	}

	// Debug: help identify which function_call item is violating name length constraints.
	if debugResponsesInput.Load() {
		for i, it := range items {
			// ResponseInputItemUnionParam is a union; easiest is to JSON marshal and check for a name field.
			if b, err := json.Marshal(it); err == nil {
				var m map[string]any
				if json.Unmarshal(b, &m) == nil {
					if name, ok := m["name"].(string); ok && len(name) > 64 {
						logging.Warn("[OpenAI Responses] input item has long name", "index", i, "len", len(name), "name", name)
					}
				}
			}
		}
	}

	return responses.ResponseInputParam(items)
}

func (o *OpenaiClient) convertToolsToResponsesTools(toolList []tools.Tool) []responses.ToolUnionParam {
	result := make([]responses.ToolUnionParam, 0, len(toolList))
	for _, tool := range toolList {
		// Build strict JSON Schema the way openai-go recommends for Structured Outputs:
		// - AllowAdditionalProperties=false
		// - DoNotReference=true
		var params map[string]any
		// Prefer raw schema map when available (preserves nested structure for schema-only tools).
		type schemaMapProvider interface{ ParamSchemaMap() map[string]any }
		if p, ok := tool.(schemaMapProvider); ok {
			params = p.ParamSchemaMap()
		} else {
			schema := tool.ParamSchema()
			b, _ := json.Marshal(schema)
			_ = json.Unmarshal(b, &params) //nolint:errcheck
		}
		// Ensure root is always a strict object schema for OpenAI function tools.
		// Some upstream MCP schemas are malformed/underspecified after parsing (e.g. missing type),
		// but OpenAI Responses requires root parameters to be a closed object.
		if params == nil {
			params = map[string]any{}
		}
		params["type"] = "object"
		NormalizeResponsesToolSchema(params)
		params["additionalProperties"] = false
		if params["properties"] == nil {
			params["properties"] = map[string]any{}
		}
		if params["required"] == nil {
			params["required"] = []any{}
		}

		d := tool.Description()
		ft := &responses.FunctionToolParam{
			Name:       tool.Name(),
			Parameters: params,
			// NOTE: Keep strict=false for function tools. OpenAI's strict=true path
			// enforces a narrow JSON-schema subset and has proven brittle with
			// third-party MCP-emitted schemas. We still validate/coerce tool inputs
			// on execution, so correctness is preserved without request-level hard fails.
			Strict:      openai.Bool(false),
			Description: openai.String(d),
		}

		// Final safety check: if the schema is still not acceptable to OpenAI after
		// normalization, fall back to a safe empty object schema rather than
		// hard-failing the entire request.
		if err := ValidateResponsesToolSchema(params); err != nil {
			logging.Warn("[OpenAI Responses] Invalid tool schema after normalization; applying safe fallback",
				"tool", tool.Name(),
				"error", err,
			)
			params = map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           map[string]any{},
				"required":             []any{},
			}
			ft.Parameters = params
		}

		// Debug log the schema we actually send to OpenAI Responses when requested.
		// This is critical because OpenAI validates the *schema*, not our tool types.
		if debugToolSchemas.Load() {
			if b, err := json.MarshalIndent(ft, "", "  "); err == nil {
				logging.Info("[OpenAI Responses] function tool", "tool", tool.Name(), "payload", string(b))
			}
		}
		if d == "" {
			ft.Description = openai.String("")
		}
		result = append(result, responses.ToolUnionParam{OfFunction: ft})
	}
	return result
}

// responsesParams builds the parts of a Responses request that the blocking and
// streaming paths share. Tools and reasoning stay at the call sites, which
// configure them differently.
func (o *OpenaiClient) responsesParams(prompts []string, messages []message.Message) responses.ResponseNewParams {
	params := responses.ResponseNewParams{
		Model:             shared.ResponsesModel(o.Options.Model.APIModel),
		Input:             responses.ResponseNewParamsInputUnion{OfInputItemList: o.convertMessagesToResponsesInput(prompts, messages)},
		ParallelToolCalls: openai.Bool(true),
		MaxOutputTokens:   openai.Int(o.Options.MaxTokens),
	}

	if o.wantsExtendedPromptCacheRetention() {
		params.PromptCacheRetention = responses.ResponseNewParamsPromptCacheRetention24h
	}

	if o.Options.Temperature != nil {
		params.Temperature = openai.Float(*o.Options.Temperature)
	}

	return params
}

func (o *OpenaiClient) sendResponses(ctx context.Context, prompts []string, messages []message.Message, toolList []tools.Tool) (*llm.DriverResponse, error) {
	params := o.responsesParams(prompts, messages)

	// NOTE: Function-call name truncation is handled in convertMessagesToResponsesInput.

	if len(toolList) > 0 {
		convertedTools := o.convertToolsToResponsesTools(toolList)
		params.Tools = convertedTools
		// A tool_choice naming a tool absent from Tools is a provider 400, so
		// only pin when the named tool is actually in this request's list.
		if o.Options.ForceToolChoice != "" && responsesToolListHasFunction(convertedTools, o.Options.ForceToolChoice) {
			params.ToolChoice = responses.ResponseNewParamsToolChoiceUnion{
				OfFunctionTool: &responses.ToolChoiceFunctionParam{Name: o.Options.ForceToolChoice},
			}
		}
	}

	if o.Options.Model.CanReason && o.Options.ReasoningEffort != "disabled" && o.Options.ReasoningEffort != "none" {
		params.Reasoning = shared.ReasoningParam{Effort: reasoningEffort(o.Options.ReasoningEffort)}
	}

	var (
		rawResp *http.Response
		resp    *responses.Response
	)
	if err := o.retryer().Run(ctx, func(int) (ratelimit.Failure, bool) {
		var callErr error
		resp, callErr = o.Client.Responses.New(ctx, params, option.WithResponseInto(&rawResp), option.WithMaxRetries(0))
		if callErr != nil {
			return o.failure(callErr), false
		}
		return ratelimit.Failure{}, true
	}, nil); err != nil {
		return nil, err
	}
	if resp.Error.Message != "" {
		return nil, fmt.Errorf("openai responses error: %s", resp.Error.Message)
	}

	content := resp.OutputText()
	toolCalls := make([]message.ToolCall, 0)
	gate := responseswire.GateToolCalls(resp)
	dropped := 0
	for _, out := range resp.Output {
		if fc := out.AsFunctionCall(); fc.Type == "function_call" && fc.CallID != "" {
			if !gate.Allows(responseswire.FunctionCallKey(fc)) {
				dropped++
				continue
			}
			toolCalls = append(toolCalls, message.ToolCall{
				ID:       o.toolCallID(fc.CallID),
				Name:     fc.Name,
				Input:    fc.Arguments,
				Type:     "function",
				Finished: true,
			})
		}
	}

	if dropped > 0 {
		logDroppedToolCalls(ctx, resp, dropped, len(toolCalls))
	}

	finishReason := responseswire.FinishReason(resp, len(toolCalls))

	usage := responseswire.TokenUsage(resp.Usage)

	upstreamRequestID, upstreamProxymanID := extractUpstreamCorrelationHeaders(rawResp)

	return &llm.DriverResponse{
		Content:            content,
		ToolCalls:          toolCalls,
		Usage:              usage,
		FinishReason:       finishReason,
		Phase:              responseswire.AssistantPhase(resp),
		PrematureStop:      responseswire.PrematureStop(resp, nil, len(toolCalls), content),
		UpstreamRequestID:  upstreamRequestID,
		UpstreamProxymanID: upstreamProxymanID,
	}, nil
}

// logDroppedToolCalls records the tool calls of an unfinished response that
// responseswire.ToolCallGate kept from running.
func logDroppedToolCalls(ctx context.Context, resp *responses.Response, dropped, kept int) {
	logging.WarnContext(ctx, "[OpenAI Responses] Dropped tool calls of an unfinished response",
		"dropped", dropped,
		"kept", kept,
		"status", resp.Status,
		"incompleteReason", resp.IncompleteDetails.Reason,
		"responseID", resp.ID)
}

func extractUpstreamCorrelationHeaders(resp *http.Response) (requestID string, proxymanID string) {
	if resp == nil {
		return "", ""
	}
	return strings.TrimSpace(resp.Header.Get("x-oai-request-id")), strings.TrimSpace(resp.Header.Get("x-proxyman-id"))
}

func (o *OpenaiClient) streamResponses(ctx context.Context, prompts []string, messages []message.Message, toolList []tools.Tool) <-chan llm.DriverEvent {
	eventChan := make(chan llm.DriverEvent)

	go func() {
		defer close(eventChan)

		params := o.responsesParams(prompts, messages)
		if len(toolList) > 0 {
			params.Tools = o.convertToolsToResponsesTools(toolList)
		}
		if o.Options.Model.CanReason && o.Options.ReasoningEffort != "disabled" && o.Options.ReasoningEffort != "none" {
			// Enable reasoning summary streaming so we get events during thinking
			// Some models (e.g., gpt-5.2-codex) only support 'detailed' summary mode
			summaryMode := shared.ReasoningSummaryConcise
			if o.Options.Model.ReasoningSummaryMode == models.ReasoningSummaryDetailedOnly {
				summaryMode = shared.ReasoningSummaryDetailed
			}
			params.Reasoning = shared.ReasoningParam{
				Effort:  reasoningEffort(o.Options.ReasoningEffort),
				Summary: summaryMode,
			}
		}

		var (
			streamResp *http.Response
			stream     *ssestream.Stream[responses.ResponseStreamEventUnion]
			hasNext    bool
		)
		defer func() {
			if stream != nil {
				_ = stream.Close()
			}
		}()
		emitCancelled := false
		openErr := o.retryer().Run(ctx, func(int) (ratelimit.Failure, bool) {
			streamResp = nil
			stream = o.Client.Responses.NewStreaming(ctx, params, option.WithResponseInto(&streamResp), option.WithMaxRetries(0))
			if hasNext = stream.Next(); hasNext {
				return ratelimit.Failure{}, true
			}
			return o.failure(stream.Err()), false
		}, func(wait llm.RetryWait) error {
			_ = stream.Close()
			select {
			case eventChan <- llm.DriverEvent{Type: llm.EventRetryWait, Retry: &wait}:
				return nil
			case <-ctx.Done():
				emitCancelled = true
				return ctx.Err()
			}
		})
		if openErr != nil {
			if openErr == ctx.Err() {
				if !emitCancelled {
					eventChan <- llm.DriverEvent{Type: llm.EventError, Error: ctx.Err()}
				}
				return
			}
			eventChan <- llm.DriverEvent{Type: llm.EventError, Error: openErr}
			return
		}

		currentContent := ""
		toolCallsByID := make(map[string]*message.ToolCall)
		// Tool names by item id, from output_item.added: the arguments-done
		// event carries no name (see responseswire.FunctionCallNames).
		toolNames := make(responseswire.FunctionCallNames)
		var finalResp *responses.Response
		// Assistant messages as output_item.done delivered them, for
		// responseswire.PrematureStop when the terminal output is empty.
		var streamedMessages []responses.ResponseOutputMessage

		for ; hasNext; hasNext = stream.Next() {
			ev := stream.Current()

			switch v := ev.AsAny().(type) {
			case responses.ResponseTextDeltaEvent:
				if v.Delta != "" {
					currentContent += v.Delta
					eventChan <- llm.DriverEvent{Type: llm.EventContentDelta, Content: v.Delta}
				}
			case responses.ResponseOutputItemAddedEvent:
				// Detect when reasoning item is added - signals start of thinking
				if reasoning := v.Item.AsReasoning(); reasoning.Type == "reasoning" {
					eventChan <- llm.DriverEvent{Type: llm.EventThinkingStart}
				}
				toolNames.Observe(v.Item)
			case responses.ResponseOutputItemDoneEvent:
				// Detect when reasoning item completes
				if reasoning := v.Item.AsReasoning(); reasoning.Type == "reasoning" {
					eventChan <- llm.DriverEvent{Type: llm.EventThinkingStop}
				}
				if msg := v.Item.AsMessage(); msg.Type == "message" {
					streamedMessages = append(streamedMessages, msg)
				}
			case responses.ResponseReasoningSummaryPartAddedEvent:
				// Streaming reasoning summary delta
				if v.Part.Text != "" {
					eventChan <- llm.DriverEvent{Type: llm.EventThinkingDelta, Thinking: v.Part.Text}
				}
			case responses.ResponseReasoningSummaryTextDeltaEvent:
				if v.Delta != "" {
					eventChan <- llm.DriverEvent{Type: llm.EventThinkingDelta, Thinking: v.Delta}
				}

			case responses.ResponseReasoningSummaryPartDoneEvent:
				// Reasoning summary part complete - no action needed
			case responses.ResponseFunctionCallArgumentsDeltaEvent:
				// This delta references the output item, not the call_id directly.
				// We'll stitch call_id/name from the final response.
				if v.Delta == "" {
					continue
				}
				itemID := v.ItemID
				if itemID == "" {
					continue
				}
				tc := toolCallsByID[itemID]
				if tc == nil {
					tc = &message.ToolCall{ID: itemID, Type: "function"}
					toolCallsByID[itemID] = tc
					// A copy: tc.ID becomes the call_id later, and the card is
					// keyed by the item id it opened under (see DroppedToolCalls).
					eventChan <- llm.DriverEvent{Type: llm.EventToolUseStart, ToolCall: &message.ToolCall{ID: itemID, Type: "function"}}
				}
				tc.Input += v.Delta
				eventChan <- llm.DriverEvent{Type: llm.EventToolUseDelta, ToolCall: &message.ToolCall{ID: itemID, Input: v.Delta}}
			case responses.ResponseFunctionCallArgumentsDoneEvent:
				itemID := v.ItemID
				if itemID == "" {
					continue
				}
				tc := toolCallsByID[itemID]
				if tc == nil {
					tc = &message.ToolCall{ID: itemID, Type: "function"}
					toolCallsByID[itemID] = tc
					// A copy: tc.ID becomes the call_id later, and the card is
					// keyed by the item id it opened under (see DroppedToolCalls).
					eventChan <- llm.DriverEvent{Type: llm.EventToolUseStart, ToolCall: &message.ToolCall{ID: itemID, Type: "function"}}
				}
				// Done event contains the full args; prefer them.
				if name := toolNames.ArgumentsDoneName(v); name != "" {
					tc.Name = name
				}
				tc.Input = v.Arguments
			case responses.ResponseCompletedEvent:
				finalResp = &v.Response
			case responses.ResponseIncompleteEvent:
				// Terminal, like response.completed. Previously it fell to
				// default, leaving finalResp nil so a truncated or interrupted
				// turn was reported as a clean end.
				finalResp = &v.Response
			case responses.ResponseFailedEvent:
				// A context-window refusal delivered in the stream is an error,
				// so call_llm can shrink the request (see ContextOverflowFailure).
				if err := responseswire.ContextOverflowFailure(&v.Response); err != nil {
					logging.WarnContext(ctx, "[OpenAI Responses] Response failed: prompt exceeds the context window", "error", err)
					eventChan <- llm.DriverEvent{Type: llm.EventError, Error: err}
					return
				}
				finalResp = &v.Response
			default:
				// Unhandled event type - ignore
			}
		}

		if err := WithAPIErrorDetail(stream.Err()); err != nil {
			// WARN, not ERROR: one attempt's failure is not the call's. call_llm
			// retries and fails over, and a call that fails for good reaches the
			// user as the run's error. Matches the Anthropic and Codex drivers.
			logging.WarnContext(ctx, "[OpenAI Responses] Stream error", "error", err)
			eventChan <- llm.DriverEvent{Type: llm.EventError, Error: err}
			return
		}

		// A clean EOF with no terminal event is a response cut short, not a
		// finished one: retry it. Matches the Codex driver; see
		// responseswire.ErrStreamEndedWithoutTerminalEvent.
		if finalResp == nil {
			logging.WarnContext(ctx, "[OpenAI Responses] Stream error",
				"error", responseswire.ErrStreamEndedWithoutTerminalEvent,
				"streamedChars", len(currentContent),
				"streamedToolCalls", len(toolCallsByID))
			eventChan <- llm.DriverEvent{Type: llm.EventError, Error: responseswire.ErrStreamEndedWithoutTerminalEvent}
			return
		}

		// Map the terminal response's function_call output items into tool calls.
		for _, out := range finalResp.Output {
			if fc := out.AsFunctionCall(); fc.Type == "function_call" && fc.CallID != "" {
				itemID := responseswire.FunctionCallKey(fc)
				tc := toolCallsByID[itemID]
				if tc == nil {
					tc = &message.ToolCall{ID: itemID, Type: "function"}
					toolCallsByID[itemID] = tc
				}
				// Ensure the ID we expose to our system matches the tool_call_id used for tool outputs.
				// That must be call_id -- or ours, when this client mints
				// (the input we send back pairs function_call and
				// function_call_output by whichever id the transcript has;
				// no previous_response_id or stored reasoning item refers
				// to the server's). The item id above only keyed the
				// argument deltas of this stream.
				tc.ID = o.toolCallID(fc.CallID)
				tc.Name = fc.Name
				if tc.Input == "" {
					tc.Input = fc.Arguments
				}
			}
		}

		// A call of a response that did not complete runs only if the
		// response confirms it finished; see responseswire.ToolCallGate.
		gate := responseswire.GateToolCalls(finalResp)
		finalToolCalls := make([]message.ToolCall, 0, len(toolCallsByID))
		// Calls that will not run, under the key their EventToolUseStart
		// carried, so call_llm can close the cards it opened for them.
		var droppedToolCalls []message.ToolCall
		dropped := 0
		for key, tc := range toolCallsByID {
			// Drop incomplete ones without a call_id.
			if tc.ID == "" || tc.Name == "" {
				droppedToolCalls = append(droppedToolCalls, message.ToolCall{ID: key, Name: tc.Name, Type: "function"})
				continue
			}
			if !gate.Allows(key) {
				droppedToolCalls = append(droppedToolCalls, message.ToolCall{ID: key, Name: tc.Name, Type: "function"})
				dropped++
				continue
			}
			tc.Finished = true
			finalToolCalls = append(finalToolCalls, *tc)
			eventChan <- llm.DriverEvent{Type: llm.EventToolUseStop, ToolCall: tc}
		}
		if dropped > 0 {
			logDroppedToolCalls(ctx, finalResp, dropped, len(finalToolCalls))
		}

		finishReason := responseswire.FinishReason(finalResp, len(finalToolCalls))
		usage := responseswire.TokenUsage(finalResp.Usage)

		upstreamRequestID, upstreamProxymanID := extractUpstreamCorrelationHeaders(streamResp)

		eventChan <- llm.DriverEvent{
			Type: llm.EventComplete,
			Response: &llm.DriverResponse{
				Content:            currentContent,
				ToolCalls:          finalToolCalls,
				DroppedToolCalls:   droppedToolCalls,
				Usage:              usage,
				FinishReason:       finishReason,
				Phase:              responseswire.AssistantPhase(finalResp),
				PrematureStop:      responseswire.PrematureStop(finalResp, streamedMessages, len(finalToolCalls), currentContent),
				UpstreamRequestID:  upstreamRequestID,
				UpstreamProxymanID: upstreamProxymanID,
			},
		}
	}()

	return eventChan
}
