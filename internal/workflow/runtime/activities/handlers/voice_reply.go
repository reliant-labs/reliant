// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatselection"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/modelprefs"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A live voice call runs in control-plane, and the accounts its replies should
// run on are here. VoiceReplier makes one reply for it: the provider, account,
// funding and limit rules are resolveLLMCall's, the ones a chat turn gets, and
// the request is recorded through usageMeter. Credits are never spent from
// here: a caller credits are right for is told so, and control-plane streams
// that reply through its own gateway, gated and billed as before.

const (
	// voiceReplyTag is the tier that speaks.
	voiceReplyTag = "moderate"
	// voiceReplyThinking overrides the tier's own effort: every thought before
	// the first word is silence on the line.
	voiceReplyThinking = "low"
	// voiceReplyMaxTokens bounds a reply, thinking included: an adaptive model
	// cannot be told not to think, and what it thinks counts here.
	voiceReplyMaxTokens = int64(4096)
	// voiceMaxAccountSwitches bounds the accounts one reply tries, as the
	// workflow bounds a turn's.
	voiceMaxAccountSwitches = 6

	managedDriver = "reliant"
)

// voiceFirstOutput is how long a reply may go without any output, the
// driver's own retries included, before it fails.
var voiceFirstOutput = 20 * time.Second

// Why a reply was not made (VoiceReplyEvent.Code). None of them is a reason to
// spend credits.
const (
	VoiceFailLimited     = "limited"       // every account is limited, and the caller's policy is to wait
	VoiceFailSignedOut   = "signed_out"    // the provider rejected the account's sign-in or key
	VoiceFailConsent     = "needs_consent" // only the caller's own account could serve in place of the org's
	VoiceFailOrgPolicy   = "org_policy"    // the org's policy forbids it
	VoiceFailNoProvider  = "no_provider"   // nothing connected can serve: a chat would not run either
	VoiceFailUnavailable = "unavailable"   // anything else, with nothing of the reply sent
	VoiceFailInterrupted = "interrupted"   // anything else, after part of the reply was sent
)

// VoiceReplyRequest is one reply of a call. UserID is the person on the call
// and OrgID the org the call bills; the route has checked that the one is a
// member of the other.
type VoiceReplyRequest struct {
	UserID    string `json:"user_id"`
	OrgID     string `json:"org_id"`
	SessionID string `json:"session_id"`
	// ReplyID identifies the request in the usage ledger: a repeat of it is
	// not counted twice.
	ReplyID  string         `json:"reply_id"`
	Messages []VoiceMessage `json:"messages"`
	Tools    []VoiceTool    `json:"tools,omitempty"`
	// PreferredAccount is the account per driver that served the call so far
	// (VoiceReplyEvent.AccountID), so the call keeps one prompt cache. It only
	// ranks accounts the caller may already use.
	PreferredAccount map[string]string `json:"preferred_account,omitempty"`
	// CreditsOnly is a caller who may use Reliant credits and none of the
	// person's own accounts (an `rlat_` token).
	CreditsOnly bool `json:"credits_only,omitempty"`
}

// VoiceMessage is one OpenAI-style message of the call.
type VoiceMessage struct {
	Role       string          `json:"role"`
	Content    string          `json:"content"`
	ToolCalls  []VoiceToolCall `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

// VoiceToolCall is a tool call the model made. Signature is the provider's
// (Gemini's), handed back with the call on the next request.
type VoiceToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Signature string `json:"signature,omitempty"`
}

// VoiceTool is a tool the model may call; the browser runs it.
type VoiceTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// VoiceReplyEvent is one event of a reply's stream. The last is a "credits",
// a "done" or an "error".
type VoiceReplyEvent struct {
	// Type is "start" (an account was picked), "text", "done", "credits" or
	// "error".
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// On start: what serves the reply. On credits, Model is the gateway's name
	// of the model to stream it from, at Thinking.
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
	Thinking  string `json:"thinking,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	Funding   string `json:"funding,omitempty"`
	// On done.
	ToolCalls []VoiceToolCall `json:"tool_calls,omitempty"`
	// On error: a VoiceFail code, and the provider's display name.
	Code         string `json:"code,omitempty"`
	ProviderName string `json:"provider_name,omitempty"`
}

// VoiceReplier makes the replies of voice calls.
type VoiceReplier struct {
	routing *AccountRouting
	usage   LLMUsageRecorder
	prefs   modelprefs.SettingsReader
	// providers is where a call reads accounts; the zero value is the
	// process's (tests set it).
	providers providerSource
}

// NewVoiceReplier returns a VoiceReplier. Every argument is required: a reply
// is never made unrouted or unrecorded.
func NewVoiceReplier(routing *AccountRouting, usage LLMUsageRecorder, prefs modelprefs.SettingsReader) (*VoiceReplier, error) {
	if !routing.active() || routing.Settings == nil || usage == nil || prefs == nil {
		return nil, errors.New("voice replies need account routing, the usage ledger and the settings")
	}
	return &VoiceReplier{routing: routing, usage: usage, prefs: prefs}, nil
}

// Reply streams one reply to emit, which is called from this goroutine and
// ends with a credits, done or error event; nothing is emitted once ctx ends
// (the person talked over the reply).
func (v *VoiceReplier) Reply(ctx context.Context, req VoiceReplyRequest, emit func(VoiceReplyEvent)) {
	// The caller's own accounts, for the drivers that load keys by context.
	ctx = context.WithValue(ctx, auth.UserIDContextKey, req.UserID)
	ev := v.reply(ctx, req, emit)
	if ctx.Err() == nil {
		emit(ev)
	}
}

func (v *VoiceReplier) reply(ctx context.Context, req VoiceReplyRequest, emit func(VoiceReplyEvent)) VoiceReplyEvent {
	spec := v.spec(req)
	meter := newUsageMeter(v.usage, req.UserID, "", store.LLMPurposeVoice)
	meter.outside = &usageRequester{WorkflowID: "voice-session:" + req.SessionID, RequestID: req.ReplyID}

	fellBack := false
	for switches := 0; ; {
		resolved, err := resolveLLMCall(ctx, nil, spec)
		spoke := false
		if err == nil {
			if resolved.ProviderDriver == managedDriver {
				return VoiceReplyEvent{Type: "credits", Model: managedAPIModel(resolved.Definition), Thinking: resolved.ThinkingLevel}
			}
			if req.CreditsOnly {
				return VoiceReplyEvent{Type: "error", Code: VoiceFailNoProvider}
			}
			var done VoiceReplyEvent
			if done, spoke, err = v.stream(ctx, meter, resolved, req, emit); err == nil {
				return done
			}
			if ctx.Err() != nil {
				return VoiceReplyEvent{}
			}
			err = v.routing.providerFailure(ctx, err, usageLimitContext{
				Scope: spec.scope(), Driver: models.DriverID(resolved.ProviderDriver),
				ModelID: definitionID(resolved.Definition), Account: resolved.Account, Plan: resolved.plan,
			})
		}

		var limit *types.UsageLimitFailure
		switch limited := errors.As(err, &limit); {
		case limited && spoke:
			// This reply ends here, and the fallback serves the next one:
			// voiceFailure reads it to tell a call that goes on from one that
			// cannot.
			limit.Facts.FallbackModel = v.fallbackModel(ctx, spec, limit.Facts)
		case limited:
			// What a chat does on a limit: another account of the provider,
			// else the person's fallback, else wait.
			if limit.Facts.AlternativeAccount && switches < voiceMaxAccountSwitches {
				switches++
				continue
			}
			if fallback := v.fallbackModel(ctx, spec, limit.Facts); fallback != "" && !fellBack {
				fellBack = true
				spec.Selector, spec.TagPrefsReader = models.ModelSelector{ID: fallback}, nil
				continue
			}
		}
		logging.InfoContext(ctx, "[VoiceReply] The reply was not made", "userID", req.UserID, "orgID", req.OrgID,
			"sessionID", req.SessionID, "spoke", spoke, "error", err)
		return voiceFailure(err, spoke)
	}
}

// spec is the call's request to resolution. It belongs to no chat, so the
// person's per-org setting is all the consent there is to spend their own
// account in place of the org's (llmCallSpec.Background).
func (v *VoiceReplier) spec(req VoiceReplyRequest) llmCallSpec {
	maxTokens := voiceReplyMaxTokens
	var exclude []string
	if req.CreditsOnly {
		for _, def := range models.MustGetRegistry().ListAll() {
			for _, p := range def.Providers {
				if p.Driver != managedDriver && !slices.Contains(exclude, p.Driver) {
					exclude = append(exclude, p.Driver)
				}
			}
		}
	}
	return llmCallSpec{
		ExcludeProviders: exclude,
		UserID:           req.UserID, OrgID: req.OrgID, Attended: true, Background: true,
		SessionID:      req.SessionID,
		Selector:       models.ModelSelector{Tags: []string{voiceReplyTag}},
		TagPrefsReader: v.prefs,
		ThinkingLevel:  voiceReplyThinking,
		MaxTokens:      &maxTokens,
		Routing:        v.routing,
		Failover:       types.FailoverPolicy{PreferredAccount: req.PreferredAccount},
		providers:      v.providers,
	}
}

// managedAPIModel is the gateway's name of def.
func managedAPIModel(def *models.ModelDefinition) string {
	if def != nil {
		for _, p := range def.Providers {
			if p.Driver == managedDriver {
				return p.APIModel
			}
		}
	}
	return ""
}

// fallbackModel is the model the person's Settings default continues on when
// the refusing provider is limited; "" when it is to wait, or cannot serve now.
func (v *VoiceReplier) fallbackModel(ctx context.Context, spec llmCallSpec, facts types.UsageLimitFacts) string {
	if facts.FallbackModel != "" {
		return facts.FallbackModel
	}
	value, _ := v.routing.Settings.GetSettingValue(ctx, spec.UserID, launch.ProviderPolicyDefaultsKey)
	policy := launch.EffectiveProviderPolicy(nil, chatselection.ProviderPolicy{}, launch.ParseProviderPolicyDefaults(value), facts.Provider)
	if policy.OnLimit != types.OnLimitFallback {
		return ""
	}
	return v.routing.fallbackModel(ctx, usageLimitContext{
		Scope: spec.scope(), Driver: models.DriverID(facts.Provider), Policy: types.FailoverPolicy{FallbackModel: policy.FallbackModel},
	})
}

// errVoiceRestarted ends a reply whose driver starts the request over after
// part of the answer was already spoken: the new answer would repeat it.
var errVoiceRestarted = errors.New("the provider restarted the reply after part of it was spoken")

// errVoiceSilent ends a reply that produced nothing for voiceFirstOutput.
var errVoiceSilent = errors.New("the provider produced no output in time")

// stream makes the request on resolved, emitting text as it arrives. spoke
// reports that some was.
func (v *VoiceReplier) stream(ctx context.Context, meter *usageMeter, resolved *resolvedLLMCall, req VoiceReplyRequest, emit func(VoiceReplyEvent)) (done VoiceReplyEvent, spoke bool, err error) {
	prompts, history := voiceHistory(req.Messages)
	offered := make([]tools.Tool, 0, len(req.Tools))
	for _, t := range req.Tools {
		offered = append(offered, tools.NewSchemaOnlyTool(t.Name, t.Description, t.Parameters))
	}
	history = prepareHistoryForLLM("voice-session:"+req.SessionID, history, prompts, offered, resolved.Model.ContextWindow)

	emit(VoiceReplyEvent{
		Type: "start", Provider: resolved.ProviderDriver, Model: definitionID(resolved.Definition), Thinking: resolved.ThinkingLevel,
		AccountID: usageAccountID(resolved), Funding: usageFunding(resolved, resolved.ProviderDriver),
	})

	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	silent := time.AfterFunc(voiceFirstOutput, func() { cancel(errVoiceSilent) })
	defer silent.Stop()
	meter.observe = func(ev llm.DriverEvent) {
		switch ev.Type {
		case llm.EventRetryWait:
			if spoke {
				cancel(errVoiceRestarted)
			}
		case llm.EventToolUseStart:
			silent.Stop()
		case llm.EventContentDelta:
			if ev.Content == "" || sctx.Err() != nil {
				return
			}
			silent.Stop()
			spoke = true
			emit(VoiceReplyEvent{Type: "text", Text: ev.Content})
		}
	}
	resp, err := meter.streamAndAccumulate(v.routing.observe(sctx, req.UserID, resolved.Account), resolved, prompts, history, offered)
	if err != nil {
		if cause := context.Cause(sctx); cause != nil && ctx.Err() == nil {
			err = cause
		}
		return VoiceReplyEvent{}, spoke, err
	}
	if !spoke && resp.Content != "" {
		// A driver that reports the text only on its final event.
		emit(VoiceReplyEvent{Type: "text", Text: resp.Content})
		spoke = true
	}
	done = VoiceReplyEvent{Type: "done"}
	for _, c := range resp.ToolCalls {
		done.ToolCalls = append(done.ToolCalls, VoiceToolCall{ID: c.ID, Name: c.Name, Arguments: c.Input, Signature: c.ThoughtSignature})
	}
	return done, spoke, nil
}

// voiceHistory is the call's messages as the drivers take them: the system
// messages apart, and the rest starting with the person, which some providers
// require (a call starts with the agent's greeting).
func voiceHistory(in []VoiceMessage) (prompts []string, history []message.Message) {
	toolNames := map[string]string{}
	for _, m := range in {
		var parts []message.ContentPart
		if m.Role == string(message.Tool) {
			history = append(history, message.Message{Role: message.Tool, Parts: []message.ContentPart{
				message.ToolResult{ToolCallID: m.ToolCallID, Name: toolNames[m.ToolCallID], Content: m.Content},
			}})
			continue
		}
		if strings.TrimSpace(m.Content) != "" {
			parts = append(parts, message.TextContent{Text: m.Content})
		}
		for _, c := range m.ToolCalls {
			toolNames[c.ID] = c.Name
			parts = append(parts, message.ToolCall{ID: c.ID, Name: c.Name, Input: c.Arguments, ThoughtSignature: c.Signature, Finished: true})
		}
		switch {
		case len(parts) == 0:
		case m.Role == string(message.System):
			prompts = append(prompts, m.Content)
		default:
			if len(history) == 0 && m.Role != string(message.User) {
				history = append(history, message.Message{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "[The call connected.]"}}})
			}
			history = append(history, message.Message{Role: message.MessageRole(m.Role), Parts: parts})
		}
	}
	return prompts, history
}

// signedOut reports a refusal the person settles by connecting an account
// again.
func signedOut(err error) bool {
	var resolution *resolveFailure
	var session *OAuthSessionRejectedError
	return errors.As(err, &session) || (errors.As(err, &resolution) && resolution.signedOut) || drivers.CredentialRejected(err)
}

// voiceFailure is err as the call hears of it. A cause the next reply would
// meet again is named even after part of this one was spoken.
func voiceFailure(err error, spoke bool) VoiceReplyEvent {
	out := VoiceReplyEvent{Type: "error", Code: VoiceFailUnavailable}
	if spoke {
		out.Code = VoiceFailInterrupted
	}
	var limit *types.UsageLimitFailure
	var consent *personalFundingRefused
	switch {
	case errors.As(err, &consent):
		out.Code, out.ProviderName = VoiceFailConsent, models.ProviderDisplayName(consent.Provider)
	case orgpolicy.IsRefusal(err):
		out.Code = VoiceFailOrgPolicy
	case errors.As(err, &limit):
		// Another account, or the fallback, serves the next reply.
		if !limit.Facts.AlternativeAccount && limit.Facts.FallbackModel == "" {
			out.Code = VoiceFailLimited
		}
		out.ProviderName = models.ProviderDisplayName(limit.Facts.Provider)
	case signedOut(err):
		out.Code = VoiceFailSignedOut
	case errors.Is(err, drivererrors.ErrNoServableProvider):
		out.Code = VoiceFailNoProvider
	}
	return out
}

// Validate refuses a request the replier cannot serve.
func (r VoiceReplyRequest) Validate() error {
	for name, v := range map[string]string{"user_id": r.UserID, "org_id": r.OrgID, "session_id": r.SessionID, "reply_id": r.ReplyID} {
		if v == "" || strings.TrimSpace(v) != v || len(v) > 255 {
			return fmt.Errorf("%s is required", name)
		}
	}
	roles := []string{string(message.System), string(message.User), string(message.Assistant), string(message.Tool)}
	spoken := false
	for _, m := range r.Messages {
		if !slices.Contains(roles, m.Role) {
			return fmt.Errorf("unknown role %q", m.Role)
		}
		spoken = spoken || m.Role != string(message.System)
		for _, c := range m.ToolCalls {
			if !json.Valid([]byte(c.Arguments)) {
				return errors.New("a tool call's arguments are not JSON")
			}
		}
	}
	if !spoken {
		return errors.New("messages is required")
	}
	return nil
}
