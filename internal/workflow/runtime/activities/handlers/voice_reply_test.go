// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/modelprefs"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
)

// voiceScript answers one request of an account.
type voiceScript func(ctx context.Context, history []message.Message, offered []tools.Tool) []llm.DriverEvent

func says(text string, calls ...message.ToolCall) voiceScript {
	return func(context.Context, []message.Message, []tools.Tool) []llm.DriverEvent {
		return []llm.DriverEvent{
			{Type: llm.EventContentDelta, Content: text},
			{Type: llm.EventComplete, Response: &llm.DriverResponse{Content: text, ToolCalls: calls, FinishReason: message.FinishReasonEndTurn, Usage: llm.TokenUsage{InputTokens: 100, OutputTokens: 9}}},
		}
	}
}

func fails(err error, before ...llm.DriverEvent) voiceScript {
	return func(context.Context, []message.Message, []tools.Tool) []llm.DriverEvent {
		return append(before, llm.DriverEvent{Type: llm.EventError, Error: err})
	}
}

type voiceDriver struct {
	mockLLMDriverForIdempotency
	script voiceScript
}

func (d *voiceDriver) StreamResponse(ctx context.Context, _ []string, history []message.Message, offered []tools.Tool) <-chan llm.DriverEvent {
	ch := make(chan llm.DriverEvent)
	go func() {
		defer close(ch)
		for _, ev := range d.script(ctx, history, offered) {
			ch <- ev
		}
	}()
	return ch
}

type usageRows struct {
	mu   sync.Mutex
	rows []db.LLMCallUsage
}

func (u *usageRows) RecordLLMCallUsage(_ context.Context, rec db.LLMCallUsage) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rows = append(u.rows, rec)
	return true, nil
}

type voiceEnv struct {
	*routingEnv
	replier *VoiceReplier
	usage   *usageRows
	called  []string // the accounts requests were sent from
	scripts map[string]voiceScript
	models  []models.ModelID
}

func newVoiceEnv(t *testing.T, settings map[string]string, scripts map[string]voiceScript) *voiceEnv {
	t.Helper()
	env := &voiceEnv{routingEnv: newRoutingEnv(t), usage: &usageRows{}, scripts: scripts}
	env.routing.Settings = fakeSettings(settings)
	env.routing.Funding = newFundingFake()
	env.routing.DriverFor = func(_ context.Context, _ string, cfg models.DriverConfig, m models.Model, _ ...llm.DriverOption) (llm.Driver, error) {
		script := env.scripts[cfg.AccountID]
		return &voiceDriver{script: func(ctx context.Context, h []message.Message, o []tools.Tool) []llm.DriverEvent {
			env.called, env.models = append(env.called, cfg.AccountID), append(env.models, m.ID)
			return script(ctx, h, o)
		}}, nil
	}
	replier, err := NewVoiceReplier(env.routing, env.usage, fakeSettingsReader{rows: settings})
	require.NoError(t, err)
	env.replier = replier
	return env
}

func voiceRequest() VoiceReplyRequest {
	return VoiceReplyRequest{UserID: "u1", OrgID: "org-1", SessionID: "sess", ReplyID: "r1", Messages: []VoiceMessage{
		{Role: "system", Content: "be brief"}, {Role: "assistant", Content: "Hi, what's up?"}, {Role: "user", Content: "what's running"},
	}}
}

func (e *voiceEnv) reply(t *testing.T, req VoiceReplyRequest) (text string, last VoiceReplyEvent, all []VoiceReplyEvent) {
	t.Helper()
	require.NoError(t, req.Validate())
	e.replier.Reply(context.Background(), req, func(ev VoiceReplyEvent) {
		text += ev.Text
		all = append(all, ev)
	})
	require.NotEmpty(t, all)
	return text, all[len(all)-1], all
}

func funded(a models.AccountConfig, funding string) models.AccountConfig {
	a.Funding = funding
	return a
}

// managedAccount is the caller's Reliant key: credits.
func managedAccount() models.AccountConfig {
	return models.AccountConfig{
		DriverConfig: models.DriverConfig{DriverID: "reliant", AccountID: "managed", Enabled: true, APIKey: "k", BaseURL: "http://gateway"},
		Status:       models.AccountAvailable, Funding: models.FundingOrgWallet,
	}
}

func voiceClaude() models.AccountConfig {
	return funded(claudeAccount("a", "alice@acme.com", 0), models.FundingPersonal)
}

func voiceCodex() models.AccountConfig { return funded(codexAccount("cx"), models.FundingPersonal) }

// A caller with a provider of their own is answered on it, on the moderate
// tier at low effort, and the ledger says who paid. Credits are not touched.
func TestVoiceReply_RunsOnTheCallersOwnAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		account  models.AccountConfig
		settings map[string]string
		model    string
	}{
		"claude": {voiceClaude(), nil, "claude-5.6-sonnet"},
		"codex":  {voiceCodex(), map[string]string{modelprefs.ProviderPreferenceKey: `{"providers":["codex"]}`}, "gpt-6.1-terra"},
	} {
		t.Run(name, func(t *testing.T) {
			withAvailableDrivers(t, driversWith(tc.account, managedAccount()))
			env := newVoiceEnv(t, tc.settings, map[string]voiceScript{tc.account.AccountID: says("Two chats.")})
			text, last, all := env.reply(t, voiceRequest())

			assert.Equal(t, "Two chats.", text)
			assert.Equal(t, "done", last.Type)
			assert.Equal(t, VoiceReplyEvent{Type: "start", Provider: name, Model: tc.model, Thinking: "low", AccountID: tc.account.AccountID, Funding: "personal"}, all[0])
			assert.Equal(t, []string{tc.account.AccountID}, env.called, "nothing is sent on the Reliant key")
			require.Len(t, env.usage.rows, 1)
			row := env.usage.rows[0]
			assert.Equal(t, []string{store.LLMPurposeVoice, "personal", name, tc.model, "u1", "org-1", tc.account.AccountID},
				[]string{row.Purpose, row.Funding, row.Provider, row.Model, row.UserID, row.OrgID, row.AccountID})
			assert.EqualValues(t, 100, row.InputTokens)
		})
	}
}

// Each reply is its own ledger row; the same reply sent again is the same one.
func TestVoiceReply_LedgerIdentity(t *testing.T) {
	withAvailableDrivers(t, driversWith(voiceClaude()))
	env := newVoiceEnv(t, nil, map[string]voiceScript{"a": says("Hi.")})
	second := voiceRequest()
	second.ReplyID = "r2"
	for _, req := range []VoiceReplyRequest{voiceRequest(), voiceRequest(), second} {
		env.reply(t, req)
	}
	rows := env.usage.rows
	require.Len(t, rows, 3)
	assert.Equal(t, rows[0].ID, rows[1].ID)
	assert.NotEqual(t, rows[0].ID, rows[2].ID)
}

// Credits serve exactly where the resolver a chat uses picks the Reliant key,
// and the answer names the moderate model it picked. The reply is never made
// here.
func TestVoiceReply_SaysWhenCreditsServe(t *testing.T) {
	reliantFirst := map[string]string{modelprefs.ProviderPreferenceKey: `{"providers":["reliant"]}`}
	// A call reaches no local model, so a preference for one gives way.
	localModerate := map[string]string{modelprefs.KeyPrefix + voiceReplyTag: `{"model_id":"qwen3:latest@local"}`}
	for name, tc := range map[string]struct {
		accounts    []models.AccountConfig
		settings    map[string]string
		creditsOnly bool
	}{
		"only the Reliant key":           {accounts: []models.AccountConfig{managedAccount()}},
		"Reliant is their default":       {accounts: []models.AccountConfig{voiceClaude(), managedAccount()}, settings: reliantFirst},
		"the tier ranks Reliant's first": {accounts: []models.AccountConfig{voiceCodex(), managedAccount()}},
		"a token for credits only":       {accounts: []models.AccountConfig{voiceClaude(), managedAccount()}, creditsOnly: true},
		"credits only, local preferred":  {accounts: []models.AccountConfig{managedAccount()}, settings: localModerate, creditsOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			withAvailableDrivers(t, driversWith(tc.accounts...))
			env := newVoiceEnv(t, tc.settings, nil)
			req := voiceRequest()
			req.CreditsOnly = tc.creditsOnly
			_, last, all := env.reply(t, req)
			assert.Equal(t, VoiceReplyEvent{Type: "credits", Model: "claude-sonnet-5-5", Thinking: "low"}, last)
			assert.Len(t, all, 1)
			assert.Empty(t, env.called)
			assert.Empty(t, env.usage.rows)

			spec := env.replier.spec(voiceRequest())
			spec.ThinkingLevel = ""
			if chat, err := resolveLLMCall(context.Background(), nil, spec); !tc.creditsOnly {
				require.NoError(t, err)
				assert.Equal(t, managedDriver, chat.ProviderDriver, "a chat runs on credits too")
			}
		})
	}
}

// Where a chat would not run, a call does not start spending credits.
func TestVoiceReply_NothingConnectedIsAnError(t *testing.T) {
	for name, tc := range map[string]struct {
		accounts    []models.AccountConfig
		creditsOnly bool
	}{
		"nothing connected":                    {},
		"a credits-only token, no Reliant key": {[]models.AccountConfig{voiceClaude()}, true},
	} {
		t.Run(name, func(t *testing.T) {
			withAvailableDrivers(t, driversWith(tc.accounts...))
			env := newVoiceEnv(t, nil, nil)
			req := voiceRequest()
			req.CreditsOnly = tc.creditsOnly
			_, last, _ := env.reply(t, req)
			assert.Equal(t, []string{"error", VoiceFailNoProvider}, []string{last.Type, last.Code})
			assert.Empty(t, env.called)
		})
	}
}

// A caller whose only provider needs signing in again, and who has no Reliant
// key, is told so: a chat of theirs would not run either.
func TestVoiceReply_ASignedOutProviderIsNotAReasonToSpendCredits(t *testing.T) {
	avail := driversWith()
	avail.Unavailable = map[models.DriverID]string{"claude": "Claude needs you to sign in again"}
	withAvailableDrivers(t, avail)
	env := newVoiceEnv(t, nil, nil)
	_, last, _ := env.reply(t, voiceRequest())
	assert.Equal(t, []string{"error", VoiceFailSignedOut}, []string{last.Type, last.Code})
}

// The accounts read are the authenticated caller's in the call's org, whatever
// the request prefers.
func TestVoiceReply_UsesOnlyTheCallersAccounts(t *testing.T) {
	orig := lookupAvailableDrivers
	t.Cleanup(func() { lookupAvailableDrivers = orig })
	var scopes []drivers.Scope
	lookupAvailableDrivers = func(_ context.Context, scope drivers.Scope) (models.AvailableDrivers, error) {
		scopes = append(scopes, scope)
		if scope.UserID == "u1" {
			return driversWith(voiceClaude()), nil
		}
		return driversWith(funded(claudeAccount("theirs", "bob@acme.com", 0), models.FundingPersonal)), nil
	}
	env := newVoiceEnv(t, nil, map[string]voiceScript{"a": says("Hi."), "theirs": says("Leaked.")})
	req := voiceRequest()
	req.PreferredAccount = map[string]string{"claude": "theirs"}
	text, _, _ := env.reply(t, req)
	assert.Equal(t, "Hi.", text)
	assert.Equal(t, []string{"a"}, env.called)
	for _, s := range scopes {
		assert.Equal(t, drivers.Scope{UserID: "u1", OrgID: "org-1", Attended: true}, s)
	}
}

// A limit follows the caller's own policy: another account, else their
// fallback, else the reply fails as limited. Never credits by itself.
func TestVoiceReply_LimitFollowsTheCallersPolicy(t *testing.T) {
	limited := fails(sevenDayLimit(time.Now().Add(time.Hour)))
	second := funded(claudeAccount("b", "bob@acme.com", 1), models.FundingPersonal)
	fallback := func(model string) map[string]string {
		return map[string]string{launch.ProviderPolicyDefaultsKey: `{"claude":{"on_limit":"fallback","fallback_model":"` + model + `"}}`}
	}
	for name, tc := range map[string]struct {
		accounts []models.AccountConfig
		settings map[string]string
		called   []string
		last     VoiceReplyEvent
	}{
		"another account":    {[]models.AccountConfig{voiceClaude(), second}, nil, []string{"a", "b"}, VoiceReplyEvent{Type: "done"}},
		"their fallback":     {[]models.AccountConfig{voiceClaude(), voiceCodex()}, fallback("gpt-6.1-terra@codex"), []string{"a", "cx"}, VoiceReplyEvent{Type: "done"}},
		"fallback is credit": {[]models.AccountConfig{voiceClaude(), managedAccount()}, fallback("claude-5.5-sonnet@reliant"), []string{"a"}, VoiceReplyEvent{Type: "credits", Model: "claude-sonnet-5-5", Thinking: "low"}},
		"wait":               {[]models.AccountConfig{voiceClaude(), voiceCodex(), managedAccount()}, nil, []string{"a"}, VoiceReplyEvent{Type: "error", Code: VoiceFailLimited, ProviderName: models.ProviderDisplayName("claude")}},
	} {
		t.Run(name, func(t *testing.T) {
			withAvailableDrivers(t, driversWith(tc.accounts...))
			env := newVoiceEnv(t, tc.settings, map[string]voiceScript{"a": limited, "b": says("Hi."), "cx": says("Hi.")})
			_, last, _ := env.reply(t, voiceRequest())
			assert.Equal(t, tc.last, last)
			assert.Equal(t, tc.called, env.called)
			assert.Equal(t, []string{"a"}, env.recorder.benched, "the next reply does not meet the limit again")
		})
	}
}

// A limit met after part of the reply was spoken ends that reply. The call
// hears "limited" only when nothing can serve the next one.
func TestVoiceReply_LimitAfterSpeakingKeepsTheFallbackForTheNextReply(t *testing.T) {
	spoken := llm.DriverEvent{Type: llm.EventContentDelta, Content: "Two chats "}
	for name, tc := range map[string]struct {
		settings map[string]string
		code     string
	}{
		"a fallback": {map[string]string{launch.ProviderPolicyDefaultsKey: `{"claude":{"on_limit":"fallback","fallback_model":"gpt-6.1-terra@codex"}}`}, VoiceFailInterrupted},
		"wait":       {nil, VoiceFailLimited},
	} {
		t.Run(name, func(t *testing.T) {
			withAvailableDrivers(t, driversWith(voiceClaude(), voiceCodex()))
			env := newVoiceEnv(t, tc.settings, map[string]voiceScript{"a": fails(sevenDayLimit(time.Now().Add(time.Hour)), spoken), "cx": says("Hi.")})
			text, last, _ := env.reply(t, voiceRequest())
			assert.Equal(t, "Two chats ", text, "nothing is repeated on the fallback")
			assert.Equal(t, VoiceReplyEvent{Type: "error", Code: tc.code, ProviderName: models.ProviderDisplayName("claude")}, last)
			assert.Equal(t, []string{"a"}, env.called)
		})
	}
}

// Nothing is said twice: a reply that breaks, or whose driver starts over,
// after some of it was spoken ends there.
func TestVoiceReply_IsNotRepeatedOnceSpoken(t *testing.T) {
	spoken := llm.DriverEvent{Type: llm.EventContentDelta, Content: "Two chats "}
	restarts := func(ctx context.Context, _ []message.Message, _ []tools.Tool) []llm.DriverEvent {
		return []llm.DriverEvent{spoken, {Type: llm.EventRetryWait, Retry: &llm.RetryWait{Attempt: 1, StatusCode: 503, Reason: "http_503"}}, spoken,
			{Type: llm.EventError, Error: context.Canceled}}
	}
	for name, script := range map[string]voiceScript{"breaks": fails(errors.New("connection reset"), spoken), "driver restarts": restarts} {
		t.Run(name, func(t *testing.T) {
			withAvailableDrivers(t, driversWith(voiceClaude(), managedAccount()))
			env := newVoiceEnv(t, nil, map[string]voiceScript{"a": script})
			text, last, _ := env.reply(t, voiceRequest())
			assert.Equal(t, "Two chats ", text)
			assert.Equal(t, []string{"error", VoiceFailInterrupted}, []string{last.Type, last.Code})
			assert.Len(t, env.called, 1)
		})
	}
}

// A provider that says nothing fails the reply instead of leaving the line
// silent.
func TestVoiceReply_ASilentProviderFails(t *testing.T) {
	orig := voiceFirstOutput
	voiceFirstOutput = 20 * time.Millisecond
	t.Cleanup(func() { voiceFirstOutput = orig })
	withAvailableDrivers(t, driversWith(voiceClaude()))
	env := newVoiceEnv(t, nil, map[string]voiceScript{"a": func(ctx context.Context, _ []message.Message, _ []tools.Tool) []llm.DriverEvent {
		<-ctx.Done()
		return []llm.DriverEvent{{Type: llm.EventError, Error: ctx.Err()}}
	}})
	_, last, _ := env.reply(t, voiceRequest())
	assert.Equal(t, []string{"error", VoiceFailUnavailable}, []string{last.Type, last.Code})
}

// The person talking over the reply cancels the request, and nothing more is
// sent.
func TestVoiceReply_BargeInCancelsTheRequest(t *testing.T) {
	withAvailableDrivers(t, driversWith(voiceClaude()))
	ctx, cancel := context.WithCancel(context.Background())
	env := newVoiceEnv(t, nil, map[string]voiceScript{"a": func(ctx context.Context, _ []message.Message, _ []tools.Tool) []llm.DriverEvent {
		cancel()
		<-ctx.Done()
		return []llm.DriverEvent{{Type: llm.EventError, Error: ctx.Err()}}
	}})
	var got []string
	env.replier.Reply(ctx, voiceRequest(), func(ev VoiceReplyEvent) { got = append(got, ev.Type) })
	assert.Equal(t, []string{"start"}, got)
	require.Len(t, env.usage.rows, 1)
	assert.Equal(t, store.LLMOutcomeCancelled, env.usage.rows[0].Outcome)
}

// Tool calls and their results reach the driver as its own kinds: the result
// names its tool, and a provider's signature comes back with its call.
func TestVoiceReply_ToolCallsRoundTrip(t *testing.T) {
	withAvailableDrivers(t, driversWith(voiceClaude()))
	var history []message.Message
	var offered []tools.Tool
	env := newVoiceEnv(t, nil, map[string]voiceScript{"a": func(ctx context.Context, h []message.Message, o []tools.Tool) []llm.DriverEvent {
		history, offered = h, o
		return says("", message.ToolCall{ID: "c2", Name: "call_status", Input: `{"q":"x"}`, ThoughtSignature: "sig2"})(ctx, h, o)
	}})
	req := voiceRequest()
	req.Tools = []VoiceTool{{Name: "call_status", Description: "d", Parameters: map[string]any{"type": "object"}}}
	req.Messages = append(req.Messages,
		VoiceMessage{Role: "assistant", ToolCalls: []VoiceToolCall{{ID: "c1", Name: "call_status", Arguments: `{}`, Signature: "sig1"}}},
		VoiceMessage{Role: "tool", ToolCallID: "c1", Content: "two running"})
	_, last, _ := env.reply(t, req)
	assert.Equal(t, []VoiceToolCall{{ID: "c2", Name: "call_status", Arguments: `{"q":"x"}`, Signature: "sig2"}}, last.ToolCalls)

	require.Len(t, offered, 1)
	assert.Equal(t, "call_status", offered[0].Name())
	require.Len(t, history, 5, "an opening line for the person, then the call")
	assert.Equal(t, message.User, history[0].Role)
	assert.Equal(t, []message.ToolCall{{ID: "c1", Name: "call_status", Input: "{}", ThoughtSignature: "sig1", Finished: true}}, history[3].ToolCalls())
	assert.Equal(t, "call_status", history[4].ToolResults()[0].Name)
}

func TestVoiceReplyRequest_Validate(t *testing.T) {
	for name, edit := range map[string]func(*VoiceReplyRequest){
		"no user":       func(r *VoiceReplyRequest) { r.UserID = "" },
		"no org":        func(r *VoiceReplyRequest) { r.OrgID = "" },
		"long id":       func(r *VoiceReplyRequest) { r.ReplyID = strings.Repeat("x", 256) },
		"unknown role":  func(r *VoiceReplyRequest) { r.Messages[0].Role = "developer" },
		"only a prompt": func(r *VoiceReplyRequest) { r.Messages = r.Messages[:1] },
		"broken call":   func(r *VoiceReplyRequest) { r.Messages[1].ToolCalls = []VoiceToolCall{{ID: "c", Arguments: "{"}} },
	} {
		req := voiceRequest()
		edit(&req)
		assert.Error(t, req.Validate(), name)
	}
}
