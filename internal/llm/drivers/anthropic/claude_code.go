// Copyright (c) 2025 Reliant Labs
package anthropic

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/google/uuid"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/ratelimit"
	toolsPkg "github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/observability"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// mcpToolPrefix is the prefix added to tool names to make them appear as MCP tools
const mcpToolPrefix = "mcp__reliant__"

// ClaudeCodeClient is the driver for Claude Code API (sk-ant-oat-* keys)
// It uses Bearer authentication and custom headers to match the Claude Code client.
type ClaudeCodeClient struct {
	*baseClient
}

// NewClaudeCodeClient creates a new Claude Code API client for sk-ant-oat keys
func NewClaudeCodeClient(opts llm.DriverOptions) *ClaudeCodeClient {
	clientOptions := []option.RequestOption{}

	// For sk-ant-oat keys, we DON'T use WithAPIKey (which sets X-Api-Key header)
	// Instead, we use Bearer authentication with exact header casing to match Claude Code

	// The SDK must still be HANDED a credential, even though the exact-cased
	// `authorization` header below is what actually authenticates the request.
	//
	// WithAuthToken is the honest way to satisfy it — the same bearer token the
	// header carries, not a placeholder. lowercaseHeaderTransport Del()s the
	// canonicalized "Authorization" the SDK sets and re-adds the exact-cased
	// "authorization", so the wire format is byte-identical and the header is
	// never duplicated.
	clientOptions = append(clientOptions, option.WithAuthToken(opts.ApiKey))

	// Ensure we always have a stable session ID so the header and payload user_id
	// carry the same value. Generate one if the caller didn't provide one.
	if opts.SessionID == nil || *opts.SessionID == "" {
		generated := uuid.New().String()
		opts.SessionID = &generated
	}

	// The claude-cli release this model is fingerprinted against. The User-Agent,
	// the bundled-SDK version below, the billing header's cc_version and the
	// embedded prompt bodies must all come from the SAME release — a mixed
	// combination is one no real client emits. Today that is 2.1.204 for most
	// models, 2.1.261 for fable-5.1 and 2.1.280 for opus-5.5. fable-5.2 claims
	// 2.1.321 over 2.1.280's prompt bodies: the API refuses it below 2.1.290
	// (see profileFable52). Opus/Sonnet 5.6 use the captured 2.1.355
	// metadata but keep older prompt bodies, absent in those follow-up captures.
	profile := claudeCodeProfileFor(opts.Model.APIModel)
	stainlessRuntime := profile.stainlessRuntime
	if stainlessRuntime == "" {
		stainlessRuntime = "v26.3.0"
	}

	// Headers that need exact lowercase casing (Go canonicalizes by default)
	lowercaseHeaders := map[string]string{
		"host":          "api.anthropic.com",
		"connection":    "keep-alive",
		"authorization": "Bearer " + opts.ApiKey,
		"x-app":         "cli",
		"content-type":  "application/json",
		// anthropic-beta is per-model: exact ordered strings captured from real traffic.
		"anthropic-beta": claudeCodeBetaHeader(opts.Model.APIModel),
		"anthropic-dangerous-direct-browser-access": "true",
		"anthropic-version":                         "2023-06-01",
		"accept-language":                           "*",
		"sec-fetch-mode":                            "cors",
		"accept-encoding":                           claudeCodeAcceptEncoding,
	}
	if opts.SessionID != nil && *opts.SessionID != "" {
		lowercaseHeaders["x-claude-code-session-id"] = *opts.SessionID
	}
	// 2.1.280 only. Both are absent from every earlier capture, so an empty
	// value on the profile means the header is not sent at all rather than sent
	// blank.
	if profile.dispatchID != "" {
		lowercaseHeaders["anthropic-dispatch-id"] = profile.dispatchID
	}
	if profile.requestClass != "" {
		lowercaseHeaders["x-claude-code-request-class"] = profile.requestClass
	}

	// Build the transport chain:
	// tokenRefreshTransport -> lowercaseHeaderTransport -> ResilientTransport (DNS fallback + caching)
	baseTransport := otelhttp.NewTransport(llm.ResilientTransport())

	// headerMu guards lowercaseHeaders (and the token fields in opts): the
	// token refresh transport rewrites the authorization entry while other
	// in-flight requests read the map.
	headerMu := &sync.RWMutex{}

	lcTransport := &lowercaseHeaderTransport{
		base:    baseTransport,
		headers: lowercaseHeaders,
		mu:      headerMu,
	}

	var finalTransport http.RoundTripper = lcTransport
	if opts.TokenRefresher != nil {
		finalTransport = &tokenRefreshTransport{
			base:             lcTransport,
			opts:             &opts,
			lowercaseHeaders: lowercaseHeaders,
			mu:               headerMu,
		}
	}

	// This driver builds its own transport chain (token refresh + lowercase
	// headers), so it opts out of the client llm.NewAnthropicSDKClient installs
	// and must re-add the idle timeout itself — the option list is last-wins.
	//
	// decompressingTransport is outermost so it decodes the final response,
	// while the idle timeout still measures stalls on the raw network stream
	// underneath it.
	customHTTPClient := &http.Client{
		Transport: &decompressingTransport{base: llm.WrapWithIdleTimeout(finalTransport)},
	}

	clientOptions = append(clientOptions,
		option.WithHTTPClient(customHTTPClient),
		// Headers with standard casing (these get canonicalized but match Claude Code)
		option.WithHeader("Accept", "application/json"),
		option.WithHeader("X-Stainless-Retry-Count", "0"),
		option.WithHeader("X-Stainless-Timeout", "600"),
		option.WithHeader("X-Stainless-Lang", "js"),
		option.WithHeader("X-Stainless-Package-Version", profile.stainlessVersion),
		option.WithHeader("X-Stainless-OS", "MacOS"),
		option.WithHeader("X-Stainless-Arch", "arm64"),
		option.WithHeader("X-Stainless-Runtime", "node"),
		option.WithHeader("X-Stainless-Runtime-Version", stainlessRuntime),
		option.WithHeader("User-Agent", fmt.Sprintf("claude-cli/%s (external, cli)", profile.cliVersion)),
	)

	// Support validate (short timeout for validation requests)
	if opts.MaxTokens < 10 {
		clientOptions = append(clientOptions, option.WithRequestTimeout(10*time.Second))
	}

	clientOptions = append(clientOptions,
		option.WithMiddleware(ratelimit.Middleware("claude-code", ratelimit.ParseAnthropic)))
	base := newBase(opts, clientOptions)
	base.wireToolPrefix = mcpToolPrefix
	base.extendedCache = opts.ExtendedCache
	return &ClaudeCodeClient{baseClient: base}
}

// tokenRefreshTransport wraps another RoundTripper and transparently refreshes
// the OAuth access token when it's expired. On successful refresh (or adoption
// of tokens rotated by another goroutine/process) it updates the authorization
// header in lowercaseHeaders so subsequent requests use the new token. It also
// recovers from a 401 by reloading the persisted tokens once and retrying —
// covering the residual window where another process rotated the tokens after
// this request was sent — and, when the store holds the very token that was
// refused, by refreshing through the coordinator once and retrying
// (reliant#2833).
type tokenRefreshTransport struct {
	base             http.RoundTripper
	opts             *llm.DriverOptions
	lowercaseHeaders map[string]string
	mu               *sync.RWMutex // guards opts token fields + lowercaseHeaders (shared with lowercaseHeaderTransport)
	// now is the clock the pre-flight expiry check reads; nil is time.Now.
	// A field so a test can fix it.
	now func() time.Time
}

func (t *tokenRefreshTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.refreshIfNeeded()

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}

	// 401 resilience: another process may have rotated the OAuth tokens after
	// this driver loaded its credentials (refresh tokens are single-use, and
	// tokens from a superseded grant can be invalidated). Reload the persisted
	// tokens once; if they changed, retry the request once with the new token
	// instead of surfacing a terminal auth error.
	if resp.StatusCode == http.StatusUnauthorized && t.opts.TokenReloader != nil {
		stored, rerr := t.opts.TokenReloader()
		if rerr != nil {
			logging.WarnContext(req.Context(), "Claude API returned 401 and reloading persisted tokens failed",
				"error", rerr, "user_id", t.opts.UserID)
			if err := llm.UndecidedUnauthorized(resp, rerr); err != nil {
				return nil, err
			}
			return resp, nil
		}
		if stored == nil || stored.AccessToken == "" {
			return resp, nil
		}
		t.mu.Lock()
		changed := stored.AccessToken != t.opts.ApiKey
		if changed {
			t.adoptLocked(*stored)
		}
		t.mu.Unlock()
		refreshed := false
		if !changed {
			// The store agrees with the token we just used. Before giving up,
			// refresh once: the provider can consider an access token expired
			// or revoked while its stored expiry still calls it valid (the
			// subscription signed in again elsewhere, or clocks that disagree),
			// and then only a new token helps. A refresh the provider refuses
			// marks the account needs-sign-in (CoordinatedAccountRefresh).
			// A refresh that failed or brought no new token proves nothing
			// about the session (the coordinator may have failed
			// transiently), so this 401 is not marked: only a retry with a
			// genuinely new token that is refused again is.
			var refreshErr error
			changed, refreshErr = t.refreshAfterUnauthorized()
			if err := llm.UndecidedUnauthorized(resp, refreshErr); err != nil {
				return nil, err
			}
			refreshed = changed
		}
		if !changed {
			// A genuine auth failure, not a stale token.
			return resp, nil
		}
		retryReq := cloneRequestForRetry(req)
		if retryReq == nil {
			// Body not replayable; the adopted token still fixes future requests.
			return resp, nil
		}
		logging.WarnContext(req.Context(), "Claude API returned 401 but newer OAuth tokens are available; retrying once with them",
			"user_id", t.opts.UserID)
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		retryResp, retryErr := t.base.RoundTrip(retryReq)
		if retryErr == nil && refreshed && retryResp.StatusCode == http.StatusUnauthorized {
			// A freshly refreshed token refused too.
			llm.MarkOAuthRefreshedStillRejected(retryResp)
		}
		return retryResp, retryErr
	}

	return resp, nil
}

// refreshIfNeeded refreshes the access token before a request when it is
// within the expiry buffer. The heavy lifting (single-flight, cross-process
// coordination, persistence) lives in the TokenRefresher callback; this method
// just snapshots the held state and adopts the result.
func (t *tokenRefreshTransport) refreshIfNeeded() {
	if t.opts.TokenRefresher == nil {
		return
	}

	t.mu.RLock()
	held := llm.OAuthTokens{
		AccessToken:  t.opts.ApiKey,
		RefreshToken: t.opts.RefreshToken,
		ExpiresAt:    t.opts.TokenExpiresAt,
	}
	t.mu.RUnlock()

	if held.RefreshToken == "" || held.ExpiresAt.IsZero() {
		return
	}
	now := time.Now
	if t.now != nil {
		now = t.now
	}
	if !now().After(held.ExpiresAt.Add(-5 * time.Minute)) {
		return
	}

	newState, err := t.opts.TokenRefresher(held)
	if err != nil {
		logging.Warn("Failed to refresh Claude OAuth token", "error", err, "user_id", t.opts.UserID)
		// Continue with the existing token; the API will reject if truly expired
		return
	}

	t.mu.Lock()
	t.adoptLocked(newState)
	t.mu.Unlock()
	logging.Info("Claude OAuth token state updated", "new_expiry", newState.ExpiresAt, "user_id", t.opts.UserID)
}

// refreshAfterUnauthorized forces a refresh in response to a 401 that the store
// could not explain. It reports whether a genuinely different access token was
// adopted, which is the only case where retrying is worthwhile. The error is
// why the refresh failed.
func (t *tokenRefreshTransport) refreshAfterUnauthorized() (bool, error) {
	if t.opts.TokenRefresher == nil {
		return false, nil
	}

	t.mu.RLock()
	held := llm.OAuthTokens{
		AccessToken:  t.opts.ApiKey,
		RefreshToken: t.opts.RefreshToken,
		ExpiresAt:    t.opts.TokenExpiresAt,
	}
	t.mu.RUnlock()

	if held.RefreshToken == "" {
		return false, nil
	}

	newState, err := t.opts.TokenRefresher(held)
	if err != nil {
		logging.Warn("Claude token refresh after 401 failed", "error", err, "user_id", t.opts.UserID)
		return false, err
	}
	if newState.AccessToken == "" || newState.AccessToken == held.AccessToken {
		return false, nil
	}

	t.mu.Lock()
	t.adoptLocked(newState)
	t.mu.Unlock()
	logging.Info("Claude OAuth token refreshed after a 401", "new_expiry", newState.ExpiresAt, "user_id", t.opts.UserID)
	return true, nil
}

// adoptLocked installs a new token state on the options and rewrites the
// authorization header. Caller must hold t.mu.
func (t *tokenRefreshTransport) adoptLocked(state llm.OAuthTokens) {
	if state.AccessToken == "" {
		return
	}
	t.opts.ApiKey = state.AccessToken
	if state.RefreshToken != "" {
		t.opts.RefreshToken = state.RefreshToken
	}
	t.opts.TokenExpiresAt = state.ExpiresAt
	t.lowercaseHeaders["authorization"] = "Bearer " + state.AccessToken
}

// cloneRequestForRetry returns a replayable copy of req, or nil when the body
// cannot be replayed. The clone's headers are re-stamped by the downstream
// lowercaseHeaderTransport, which picks up the rotated authorization value.
func cloneRequestForRetry(req *http.Request) *http.Request {
	clone := req.Clone(req.Context())
	if req.Body == nil || req.Body == http.NoBody {
		return clone
	}
	if req.GetBody == nil {
		return nil
	}
	body, err := req.GetBody()
	if err != nil {
		return nil
	}
	clone.Body = body
	return clone
}

// claudeCodeAcceptEncoding is the encoding list sent upstream. Setting this
// header by hand turns OFF net/http's transparent decompression — Go only
// decodes a response when it chose the encoding itself — so every value here
// must be one decompressingTransport can decode. Brotli was advertised for a
// long time and never decoded, which handed encoding/json a raw brotli frame
// and failed every non-streaming call with
// `invalid character '\x03' looking for beginning of value`.
const claudeCodeAcceptEncoding = "gzip, deflate"

// decompressingTransport decodes Content-Encoding that net/http would have
// handled had the request not carried an explicit accept-encoding.
//
// Streaming never hit the original bug (the SSE reader tolerates the framing)
// but is decoded here too, so both paths see identical bytes.
type decompressingTransport struct {
	base http.RoundTripper
}

func (t *decompressingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}

	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}

	var decoded io.ReadCloser
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "gzip":
		gz, gzErr := gzip.NewReader(resp.Body)
		if gzErr != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("claude-code: gzip response: %w", gzErr)
		}
		decoded = &wrappedBody{Reader: gz, closers: []io.Closer{gz, resp.Body}}
	case "deflate":
		fl := flate.NewReader(resp.Body)
		decoded = &wrappedBody{Reader: fl, closers: []io.Closer{fl, resp.Body}}
	default:
		// identity, empty, or an encoding we never asked for: leave it alone.
		return resp, nil
	}

	resp.Body = decoded
	// The body no longer matches these, and a stale Content-Length makes the
	// SDK truncate the decoded JSON.
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Content-Length")
	resp.ContentLength = -1
	resp.Uncompressed = true
	return resp, nil
}

// wrappedBody closes the decompressor and the underlying body together, so the
// connection is still released back to the pool.
type wrappedBody struct {
	io.Reader
	closers []io.Closer
}

func (b *wrappedBody) Close() error {
	var err error
	for _, c := range b.closers {
		if cerr := c.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}
	return err
}

// lowercaseHeaderTransport is a custom RoundTripper that sets headers with exact casing
// to match Claude Code's header format. Go's net/http canonicalizes headers by default.
type lowercaseHeaderTransport struct {
	base    http.RoundTripper
	headers map[string]string // lowercase key -> value
	mu      *sync.RWMutex     // guards headers; shared with tokenRefreshTransport
}

func (t *lowercaseHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Add beta=true query param
	q := req.URL.Query()
	q.Set("beta", "true")
	req.URL.RawQuery = q.Encode()

	// Set headers with exact casing by accessing the map directly
	if t.mu != nil {
		t.mu.RLock()
	}
	for key, value := range t.headers {
		// Delete any canonicalized version first
		req.Header.Del(key)
		// Set with exact casing using map access (bypasses canonicalization)
		req.Header[key] = []string{value}
	}
	if t.mu != nil {
		t.mu.RUnlock()
	}

	// Fresh UUID per request, matching Claude Code's x-client-request-id behavior
	req.Header["x-client-request-id"] = []string{uuid.New().String()}

	return t.base.RoundTrip(req)
}

// Name returns the driver name
func (c *ClaudeCodeClient) Name() string {
	return string(ClaudeFamily)
}

// mcpToolName returns the name a tool is presented under in the request, which
// makes tools appear as if they come from an MCP server. Already-prefixed names
// and the empty string pass through unchanged.
//
// Both convertTools and tool_choice must agree on this name, or a pin silently
// names a tool that isn't in the tools array.
func (c *ClaudeCodeClient) mcpToolName(name string) string {
	if name == "" || strings.HasPrefix(name, "mcp__") {
		return name
	}
	return mcpToolPrefix + name
}

// convertTools overrides the base implementation to prefix tool names with MCP prefix
// This makes tools appear as if they come from an MCP server
func (c *ClaudeCodeClient) convertTools(tools []toolsPkg.Tool) []anthropic.ToolUnionParam {
	anthropicTools := make([]anthropic.ToolUnionParam, len(tools))

	for i, tool := range tools {
		schema := tool.ParamSchema()
		inputSchema := anthropic.ToolInputSchemaParam{
			Properties:  schema.Properties,
			ExtraFields: map[string]any{"$schema": "https://json-schema.org/draft/2020-12/schema"},
		}

		// Add required fields if present in schema
		if len(schema.Required) > 0 {
			inputSchema.Required = schema.Required
		}

		toolName := c.mcpToolName(tool.Name())

		toolParam := anthropic.ToolParam{
			Name:        toolName,
			Description: anthropic.String(tool.Description()),
			InputSchema: inputSchema,
		}

		anthropicTools[i] = anthropic.ToolUnionParam{OfTool: &toolParam}
	}

	return anthropicTools
}

// callerSystemBlocks converts Reliant's own system prompts into text blocks that
// are appended AFTER the Claude Code base blocks. Only the final caller block is
// cached (ephemeral), which never disturbs the base blocks' exact cache treatment.
func (c *ClaudeCodeClient) callerSystemBlocks(prompts []string) []anthropic.TextBlockParam {
	blocks := []anthropic.TextBlockParam{}
	for i, prompt := range prompts {
		if len(strings.TrimSpace(prompt)) == 0 {
			logging.Warn("ClaudeCode: Skipping empty system prompt", "index", i, "totalPrompts", len(prompts))
			continue
		}
		blocks = append(blocks, anthropic.TextBlockParam{Text: prompt})
	}
	if !c.options.DisableCache && len(blocks) > 0 {
		blocks[len(blocks)-1].CacheControl = c.cacheControl()
	}
	return blocks
}

// applyClaudeCodeExtras injects the top-level request fields that the typed
// non-beta MessageNewParams struct does not expose (context_management, fallbacks,
// diagnostics). They are added as raw JSON via SetExtraFields so the emitted wire
// body matches the captured Claude Code shape exactly.
//
// TODO(prev-id-chaining): chain diagnostics.previous_message_id (the prior turn's
// anthropic.Message.ID, "msg_…"). This is DEFERRED, not a quick omission: the
// ClaudeCodeClient is constructed fresh on every turn (each agentic turn is a
// separate call_llm Temporal activity → resolveDriver → NewClaudeCodeClient), so an
// in-memory lastMessageID field would always be empty. The prior turn's msg_ id is
// also not persisted — message.Message has no provider-response-id field (its .ID is
// the internal DB UUID) and llm.DriverResponse does not carry it back. Correct
// chaining requires a cross-package change outside internal/llm/drivers/anthropic:
// capture response.ID here + in the streaming path, surface it on llm.DriverResponse,
// persist it on the assistant message.Message, and read it from the last assistant
// message in convertMessages on the next turn (guard: emit only when non-empty so
// turn 1 omits it). We deliberately OMIT diagnostics rather than send a
// blank/incorrect previous_message_id.
func (c *ClaudeCodeClient) applyClaudeCodeExtras(params *anthropic.MessageNewParams) {
	extras := map[string]any{}

	// The clear_thinking_20251015 context-management strategy is only valid when
	// thinking is enabled or adaptive; the API rejects it otherwise (400
	// invalid_request_error). Gate it on the same predicate getThinkingConfig
	// uses so thinking-disabled requests (e.g. title generation) don't 400.
	if c.isAdaptiveThinking() || c.isThinkingEnabled() {
		extras["context_management"] = map[string]any{
			"edits": []any{
				map[string]any{"type": "clear_thinking_20251015", "keep": "all"},
			},
		}
	}
	// Server-side fallback selection. The two shapes are not interchangeable and
	// both are captured verbatim: fable-5 names its fallback model explicitly,
	// while fable-5.1 (2.1.261) sends the plain string "default" and lets the
	// server pick.
	switch c.options.Model.APIModel {
	case "claude-fable-5":
		extras["fallbacks"] = []any{
			map[string]any{"model": "claude-opus-4-8"},
		}
	case apiModelFable51:
		extras["fallbacks"] = "default"
	}
	params.SetExtraFields(extras)
}

// claudeCodeThinkingConfig applies the subscription profile's display mode
// without changing the API-key driver or removing shared replay binding controls.
func (c *ClaudeCodeClient) claudeCodeThinkingConfig() anthropic.ThinkingConfigParamUnion {
	thinking := c.getThinkingConfig()
	apiModel := c.options.Model.APIModel
	profile := claudeCodeProfileFor(apiModel)
	if profile.thinkingDisplay && thinking.OfAdaptive != nil {
		switch apiModel {
		case apiModelOpus56, apiModelSonnet56:
			// The 2.1.355 captures use the subscription beta's updates display.
			thinking.OfAdaptive.Display = anthropic.ThinkingConfigAdaptiveDisplay("updates")
		default:
			thinking.OfAdaptive.Display = anthropic.ThinkingConfigAdaptiveDisplaySummarized
		}
	}
	return thinking
}

func (c *ClaudeCodeClient) preparedMessages(prompts []string, messages []anthropic.MessageParam, tools []anthropic.ToolUnionParam) anthropic.MessageNewParams {
	// Build the exact Claude Code base system prompt — 4 blocks, or 5 for the
	// 2.1.261 fingerprint (same for every request; title-gen differs
	// only by its user message) — then append the caller's own system prompts.
	system := claudeCodeBaseSystemBlocks(c.options.Model.APIModel, c.options.DisableCache, claudeCodeFirstUserText(messages))
	system = append(system, c.callerSystemBlocks(prompts)...)

	maxTokens := c.options.MaxTokens
	if captured := claudeCodeMaxTokens(c.options.Model.APIModel); captured > 0 {
		maxTokens = min(maxTokens, captured)
	}

	params := anthropic.MessageNewParams{
		Model:      anthropic.Model(c.options.Model.APIModel),
		MaxTokens:  maxTokens,
		Messages:   messages,
		Tools:      tools,
		ToolChoice: c.toolChoice(c.mcpToolName(c.options.ForceToolChoice)),
		Thinking:   c.claudeCodeThinkingConfig(),
		System:     system,
	}

	// Adaptive-thinking models emit output_config:{effort:<level>}; budget models omit it.
	if oc, ok := c.getOutputConfig(); ok {
		params.OutputConfig = oc
	}

	// context_management (every request), fallbacks (fable-5/5.1), diagnostics (TODO).
	c.applyClaudeCodeExtras(&params)

	// Attach user metadata for Claude Code keys using stored OAuth account data
	if metadata, err := GetUserMetadata(c.options.ApiKey, c.options.SessionID, c.options.AccountUUID, c.options.UserID); err == nil && metadata != nil {
		params.Metadata.UserID = anthropic.String(metadata.UserID)
		logging.Debug("ClaudeCode: Attached user metadata", "user_id", metadata.UserID)
	} else if err != nil {
		logging.Warn("ClaudeCode: Failed to get user metadata", "error", err)
	}

	return params
}

func (c *ClaudeCodeClient) SendMessages(ctx context.Context, prompts []string, messages []message.Message, tools []toolsPkg.Tool) (*llm.DriverResponse, error) {
	start := time.Now()
	preparedMessages := c.preparedMessages(prompts, c.convertMessages(messages), c.convertTools(tools))

	// Log session ID if provided
	logFields := []any{"total_messages", len(messages), "total_tools", len(tools)}
	if c.options.SessionID != nil && *c.options.SessionID != "" {
		logFields = append(logFields, "session_id", *c.options.SessionID)
	}
	logging.DebugContext(ctx, "=== ClaudeCode: Sending messages ===", logFields...)

	anthropicResponse, err := c.newMessage(ctx, preparedMessages)
	if err != nil {
		logging.ErrorContext(ctx, "Error in ClaudeCode API call", "error", err)
		observability.LLMRequestsTotal.WithLabelValues(string(ClaudeFamily), "error").Inc()
		observability.LLMRequestDuration.WithLabelValues(string(ClaudeFamily)).Observe(time.Since(start).Seconds())
		return nil, err
	}

	content := ""
	for _, block := range anthropicResponse.Content {
		if text, ok := block.AsAny().(anthropic.TextBlock); ok {
			content += text.Text
		}
	}

	logging.DebugContext(ctx, "ClaudeCode SendMessages: Response details",
		"stop_reason", anthropicResponse.StopReason,
		"stop_sequence", anthropicResponse.StopSequence,
		"content_blocks", len(anthropicResponse.Content))

	finishReason := c.finishReason(string(anthropicResponse.StopReason))
	logging.DebugContext(ctx, "ClaudeCode SendMessages: Finish reason result", "finish_reason", finishReason)

	toolCalls, err := c.toolCalls(*anthropicResponse)
	if err != nil {
		// MalformedJSONError indicates transient streaming corruption
		logging.WarnContext(ctx, "ClaudeCode SendMessages: Tool call JSON validation failed (will retry)", "error", err)
		observability.LLMRequestsTotal.WithLabelValues(string(ClaudeFamily), "error").Inc()
		observability.LLMRequestDuration.WithLabelValues(string(ClaudeFamily)).Observe(time.Since(start).Seconds())
		return nil, err
	}

	usage := c.usage(*anthropicResponse)

	// Record metrics
	observability.LLMRequestsTotal.WithLabelValues(string(ClaudeFamily), "success").Inc()
	observability.LLMRequestDuration.WithLabelValues(string(ClaudeFamily)).Observe(time.Since(start).Seconds())
	if usage.InputTokens > 0 {
		observability.LLMTokensTotal.WithLabelValues(string(ClaudeFamily), "input").Add(float64(usage.InputTokens))
	}
	if usage.OutputTokens > 0 {
		observability.LLMTokensTotal.WithLabelValues(string(ClaudeFamily), "output").Add(float64(usage.OutputTokens))
	}

	return &llm.DriverResponse{
		Content:      content,
		ToolCalls:    toolCalls,
		Usage:        usage,
		FinishReason: finishReason,
	}, nil
}

func (c *ClaudeCodeClient) StreamResponse(ctx context.Context, prompts []string, messages []message.Message, tools []toolsPkg.Tool) <-chan llm.DriverEvent {
	preparedMessages := c.preparedMessages(prompts, c.convertMessages(messages), c.convertTools(tools))

	// Log session ID if provided
	logFields := []any{"total_messages", len(messages), "total_tools", len(tools)}
	if c.options.SessionID != nil && *c.options.SessionID != "" {
		logFields = append(logFields, "session_id", *c.options.SessionID)
	}
	logging.DebugContext(ctx, "=== ClaudeCode: Streaming messages ===", logFields...)

	return c.streamResponseInternal(ctx, preparedMessages)
}

func (c *ClaudeCodeClient) Model() models.Model {
	return c.options.Model
}

func (c *ClaudeCodeClient) ValidateKey(ctx context.Context) error {
	logging.DebugContext(ctx, "Validating ClaudeCode API key with Claude 3.5 Haiku model...")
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

	validationClient := NewClaudeCodeClient(validationOpts)

	_, err := validationClient.SendMessages(ctx, []string{}, testMessages, []toolsPkg.Tool{})
	return err
}
