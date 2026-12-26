// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"net/http"

	"github.com/reliant-labs/reliant/internal/chatviews"

	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/analytics"
	"github.com/reliant-labs/reliant/internal/auth"
	cfgpkg "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/drivers/local"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/preset"
	"github.com/reliant-labs/reliant/internal/rctx"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/reliant/internal/rulefiles"
	"github.com/reliant-labs/reliant/internal/streaming"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/toolbindings"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
	"github.com/reliant-labs/reliant/internal/workflow/stopreason"
)

// ============================================================================
// TYPES - Input/output types defined in types.go
// ============================================================================

// streamProcessingState holds mutable state during stream event processing
type streamProcessingState struct {
	// retries are the provider requests the driver failed and retried inside
	// this call; each is a usage-ledger row of its own.
	retries *driverRetries

	blockStates       *BlockStreamState
	textParts         []string
	thinkingParts     []string // Extended thinking content parts
	thinkingSignature string   // Thinking signature for multi-turn preservation

	// redactedThinking is the opaque payload of a redacted_thinking block —
	// reasoning the provider withheld. Never rendered and never shown; kept
	// only so the next turn can replay it unchanged, which the API requires.
	// Deliberately NOT part of thinkingParts: it is not readable text, and
	// concatenating it there would put ciphertext on screen.
	redactedThinking string
	toolCalls        []message.ToolCall
	tokenCount       int            // Total tokens (prompt + response + context)
	usage            llm.TokenUsage // Full token usage for analytics and managed spend tracking
	cost             float64        // Request cost in USD returned by the provider response
	workingDir       string         // Working directory for trimming bash commands

	upstreamRequestID  string // Provider response header x-oai-request-id (if available)
	upstreamProxymanID string // Provider response header x-proxyman-id (if available)

	// finishReason is why the provider stopped. It is read for exactly one
	// decision — what to say when the turn came back with nothing in it — so
	// it only has to be right for the reasons that can produce no content.
	finishReason message.FinishReason

	// phase is the OpenAI Responses `phase` of this turn's final assistant
	// message ("commentary" / "final_answer"), empty on every other provider.
	// Recorded only so save_message can persist it and the next turn can
	// resend it; nothing in the runtime makes a decision from it.
	phase string

	// prematureStop is the driver's llm.PrematureStop hint for this turn
	// (OpenAI Responses only), read by planContinuation.
	prematureStop llm.PrematureStop

	// Delta identity: pre-allocated assistant message id (from
	// RuntimeContext.AssistantMessageID) and the per-message monotonically
	// increasing sequence stamped onto every published delta. Both zero when
	// the caller didn't pre-allocate (legacy histories).
	messageID string
	streamSeq int64

	// live is which of the reply's deltas are marked Transcript.
	live activitytypes.LiveTranscript

	// inProviderBackoff records that this thread has an OPEN provider-backoff
	// marker, so the marker is cleared exactly once — on the first event that
	// proves the provider answered — rather than on every streamed delta.
	inProviderBackoff bool

	// streamingToolCalls records every tool call the provider OPENED during
	// this stream, in block order, so an interrupt can say which calls it
	// stopped.
	//
	// state.toolCalls cannot answer that: it is populated only in handleComplete
	// from event.Response.ToolCalls, because a call's Input is still empty at
	// tool_use_start. A turn interrupted mid-tool-input therefore has an empty
	// toolCalls slice while the UI is already rendering a card for the call —
	// which is exactly the case that used to leave a tool spinning forever.
	streamingToolCalls []streamingToolCall
}

// streamingToolCall is a tool call opened by a tool_use_start delta, tracked so
// an interrupted stream can cancel precisely the calls it started.
type streamingToolCall struct {
	ID         string
	Name       string
	BlockIndex int
	// Settled marks a call this stream has already cancelled, so the
	// dropped-call and interrupt passes never cancel it twice.
	Settled bool
}

// ============================================================================
// ACTIVITY IMPLEMENTATION
// ============================================================================

// SpawnTree reads who spawned whom for a turn's capability grants: whether the
// thread has sub-agents of its own, and whether it inherited any by being a
// branch. store.ToolCallExtStore satisfies it.
type SpawnTree interface {
	ListSpawnChildren(ctx context.Context, threadID string) ([]*core.SpawnChild, error)
	ListInheritedSpawnChildren(ctx context.Context, threadID string) ([]*core.InheritedSpawnChild, error)
}

// CallLLMDeps is what a CallLLMActivity is built from.
type CallLLMDeps struct {
	// Store is what the activity reads and writes.
	Store CallLLMStore
	// Triggers reads the trigger side of the attendance rule (chatAttendance):
	// NewTriggerReads. Nil decides nothing, so the run is unattended and
	// spends the org's sources only.
	Triggers AttendanceTriggers
	// Spawns reads the thread's spawn tree for the turn's grants.
	Spawns SpawnTree
	// Threads saves the turn's messages and the notices it posts.
	Threads MessageSaver
	// Mailbox is the thread's queued mail: the turn peeks at it for late
	// arrivals and drains it at its boundary.
	Mailbox MailboxQueue
	// ToolResults recovers the tool results the history lost
	// (recoverPersistedToolResults).
	ToolResults ToolResultRecoveryStore
	// Hub carries the turn's streaming deltas.
	Hub streaming.StreamingHub
	// ToolsFactory builds the turn's tool set.
	ToolsFactory *tools.ToolsFactory
	// ConfigProvider reads the machine's synced config.
	ConfigProvider cfgpkg.ConfigProvider
	// DriverResolver picks the model driver.
	DriverResolver drivers.DriverResolver
	// MCPBinder binds MCP contexts for the turn's tools.
	MCPBinder toolexec.MCPContextBinder
	// MemoryRepos records the repos whose memory a thread carries in full
	// (fullMemoryRepos); nil reads them from the turn's history alone.
	MemoryRepos ThreadMemoryRepos
	// ThreadCache holds which prompt cache a thread is on (threadCacheTTL);
	// nil leaves every thread on the 5-minute one.
	ThreadCache ThreadCacheStore
	// GroupFolders reads what the chat's earlier turns stated about its
	// group folder (turnGroupFolder); nil remembers nothing.
	GroupFolders GroupFolderStatements
	// Waits reads the wait a drained WAIT_RESULT row reports on, for its
	// envelope (DrainAgentMessagesDeps.Waits); nil attributes it without.
	Waits WaitResults
}

// CallLLMActivity implements the call_llm activity.
// This activity streams LLM response by content blocks and is separate from message saving
type CallLLMActivity struct {
	repo           CallLLMStore
	triggers       AttendanceTriggers
	spawns         SpawnTree
	threads        MessageSaver
	mailbox        MailboxQueue
	toolResults    ToolResultRecoveryStore
	hub            streaming.StreamingHub
	toolsFactory   *tools.ToolsFactory
	configProvider cfgpkg.ConfigProvider
	driverResolver drivers.DriverResolver
	mcpBinder      toolexec.MCPContextBinder
	memoryRepos    ThreadMemoryRepos
	threadCache    ThreadCacheStore
	groupFolders   GroupFolderStatements
	// folderClock times the waits for a group chat's folder
	// (sendGroupFolderEnsure); zero is the real clock. Only tests set it.
	folderClock folderClock
	waits       WaitResults
	// localRelay carries local-model HTTP to the daemon that serves it; nil
	// where no daemon router exists, in which case local models are unavailable.
	localRelay toolexec.LocalModelRelay
	// modelEndpoints lists the user's configured model endpoints; nil lists none.
	modelEndpoints local.EndpointSource
	// machines resolves the turn's selector to the machine whose synced
	// config it reads (configMachine); nil reads the project's union for any
	// selector that names no id. Set by WithDaemonRouter.
	machines toolexec.DaemonRouter
	// allowPrivateEgress is the dial policy for user-supplied model endpoint
	// URLs; see WithPrivateEgress.
	allowPrivateEgress bool
	// routing picks the account of a provider that serves a thread and
	// handles an account that is refused; nil routes nothing.
	routing *AccountRouting
	// trackerFor returns the product-event tracker for a user; analytics.ForUser
	// outside tests.
	trackerFor func(ctx context.Context, userID string) analytics.Tracker
	// firstTokenNow is the first-token guard's clock; nil is time.Now. Tests
	// set it to decide exactly when the deadline passes.
	firstTokenNow func() time.Time
	// cacheNow is threadCacheTTL's clock; nil is time.Now. Tests set it to
	// decide a thread's gap.
	cacheNow func() time.Time
	// usage records each model request in the usage ledger; nil records
	// nothing.
	usage LLMUsageRecorder
	// backoff marks a thread parked in the driver's retry ladder; nil marks
	// nothing.
	backoff ProviderBackoffMarkers
	// chatProjects reads the projects attached to a chat: with more than
	// one project the turn's tools are offered `project` and the prompt
	// lists them. nil makes every chat its primary project alone.
	chatProjects ChatProjectLister
	// gate decides which gated features (featuregate) the run's owner is
	// entitled to in the run's org, and so which feature-gated tools exist
	// for the turn; nil entitles nothing.
	gate featuregate.Gate
	// entitlements keeps the gate's answers briefly (entitledFeatures).
	entitlements *entitlementCache
	// coreMemory builds the core memory block (memory_core.go); nil injects
	// none.
	coreMemory CoreMemory
}

// WithFeatureGate wires the gate that decides which feature-gated tools the
// run's owner may be offered (entitledFeatures), with a fresh answer cache.
func (a *CallLLMActivity) WithFeatureGate(g featuregate.Gate) *CallLLMActivity {
	a.gate = g
	a.entitlements = newEntitlementCache(nil)
	return a
}

// WithChatProjects wires the reader of a chat's attached projects.
func (a *CallLLMActivity) WithChatProjects(l ChatProjectLister) *CallLLMActivity {
	a.chatProjects = l
	return a
}

// WithProviderBackoff wires the marker a thread parked in a driver's retry
// ladder leaves behind.
func (a *CallLLMActivity) WithProviderBackoff(m ProviderBackoffMarkers) *CallLLMActivity {
	a.backoff = m
	return a
}

// WithUsageRecorder wires the usage ledger into the turn's requests.
func (a *CallLLMActivity) WithUsageRecorder(r LLMUsageRecorder) *CallLLMActivity {
	a.usage = r
	return a
}

// WithAccountRouting wires multi-account routing: which of a provider's
// accounts serves a thread, the rate-limit observer on its requests, and the
// bench plus failover facts when it is refused.
func (a *CallLLMActivity) WithAccountRouting(r *AccountRouting) *CallLLMActivity {
	a.routing = r
	return a
}

// WithPrivateEgress sets whether a user-supplied model endpoint URL may
// resolve to a private, loopback or link-local address (netguard.ForDeployment).
// Unset refuses them: the shared worker must not be pointed at its own network.
func (a *CallLLMActivity) WithPrivateEgress(allow bool) *CallLLMActivity {
	a.allowPrivateEgress = allow
	return a
}

// WithDaemonRouter wires the daemon router: the relay local models are
// reached through, and the resolution that picks the machine whose synced
// config (skills, memory, MCP servers) a turn reads.
func (a *CallLLMActivity) WithDaemonRouter(router toolexec.DaemonRouter) *CallLLMActivity {
	a.machines = router
	a.localRelay = router
	return a
}

// WithModelEndpoints lets "<name>@local" resolve the user's configured model
// endpoints (store.ModelEndpointExtStore); without it only detected local
// models resolve.
func (a *CallLLMActivity) WithModelEndpoints(endpoints local.EndpointSource) *CallLLMActivity {
	a.modelEndpoints = endpoints
	return a
}

// localModelSpec is what resolving a "<name>@local" selector needs. Without a
// relay, detected local models and via-machine endpoints report themselves
// unavailable; endpoints reached directly still work. A run with no machine
// gets no relay, because relaying IS reaching the user's machine.
func (a *CallLLMActivity) localModelSpec(preferDaemonID string, noMachine bool) *LocalModelSpec {
	var relay local.TransportFactory
	if a.localRelay != nil && !noMachine {
		relay = func(userID, daemonID, endpointID string) http.RoundTripper {
			return toolexec.NewLocalModelTransport(a.localRelay, userID, daemonID, endpointID)
		}
	}
	return &LocalModelSpec{
		Directory:      local.NewRepoDirectory(a.repo, a.modelEndpoints),
		Transport:      relay,
		PreferDaemonID: preferDaemonID,
		Custom: &local.CustomRoutes{
			Relay:  relay,
			Policy: netguard.ForDeployment(a.allowPrivateEgress),
		},
	}
}

// NewCallLLMActivity creates a new CallLLMActivity.
func NewCallLLMActivity(deps CallLLMDeps) *CallLLMActivity {
	return &CallLLMActivity{
		repo:           deps.Store,
		triggers:       deps.Triggers,
		spawns:         deps.Spawns,
		threads:        deps.Threads,
		mailbox:        deps.Mailbox,
		toolResults:    deps.ToolResults,
		hub:            deps.Hub,
		toolsFactory:   deps.ToolsFactory,
		configProvider: deps.ConfigProvider,
		driverResolver: deps.DriverResolver,
		mcpBinder:      deps.MCPBinder,
		memoryRepos:    deps.MemoryRepos,
		threadCache:    deps.ThreadCache,
		groupFolders:   deps.GroupFolders,
		waits:          deps.Waits,
		trackerFor:     analytics.ForUser,
	}
}

// Name returns the activity name for registration
func (a *CallLLMActivity) Name() string {
	return "CallLLM"
}

// OutlivesHeartbeatRPCFailure keeps a running LLM stream alive when a
// heartbeat RPC to the Temporal server merely times out (runtime's
// shieldFromSpuriousHeartbeatCancel). Real cancels — pause, interrupt, reset,
// an attempt the server has re-dispatched — still stop it.
//
// Without it, one heartbeat RPC that missed the SDK's 2s deadline killed the
// stream, discarded the partial turn, and re-ran it from the start
// (heartbeatKilledStream). On 2026-10-30 that was 669 streams in 25 minutes
// against a Temporal server whose persistence was slow, and every re-run added
// history events, heartbeats and provider spend to the load that caused it;
// the step ladders ran out and agents failed with "heartbeat RPC cancelled the
// LLM stream". A stream outlasting a slow heartbeat costs nothing: its
// message is keyed by runtime.callLLMIdempotencyKey, so a server-side
// re-dispatch cannot double-record the turn.
func (a *CallLLMActivity) OutlivesHeartbeatRPCFailure() bool {
	return true
}

// DisplayName returns human-readable name for UI
func (a *CallLLMActivity) DisplayName() string {
	return "Call LLM"
}

// Description returns what the activity does
func (a *CallLLMActivity) Description() string {
	return "Send a prompt to a language model and get a response with optional tool calls"
}

// Category returns the activity category for UI grouping
func (a *CallLLMActivity) Category() schema.ActivityCategory {
	return schema.CategoryMessageProcessing
}

// Execute is the Temporal-compatible entry point that takes ActivityInput.
func (a *CallLLMActivity) Execute(ctx context.Context, input ActivityInput) (*reliantv1.CallLLMOutput, error) {
	args := model.GetCallLLMArgs(input.Node)
	if args == nil {
		return nil, fmt.Errorf("expected call_llm node, got %s", model.NodeType(input.Node))
	}
	return a.executeCore(withRunAttribution(ctx, input.Runtime), input.Runtime, args)
}

// explicitCompactionThresholdIsSet reports whether the CallLLM args carry an
// explicit, positive compaction threshold literal. A literal <= 0 (or an unset
// value / CEL expression) is treated as "not set" so the model default can win.
func explicitCompactionThresholdIsSet(args *reliantv1.CallLLMArgs) bool {
	ct := args.GetCompactionThreshold()
	if !model.CelIntIsSet(ct) || model.CelIntIsExpr(ct) {
		return false
	}
	return model.CelIntValue(ct) > 0
}

// explicitCompactionThresholdArg returns the explicit compaction threshold from
// the CallLLM args when set to a positive literal, otherwise the global default.
// The resolved-model default is layered on top of this in executeCore.
func explicitCompactionThresholdArg(args *reliantv1.CallLLMArgs) int32 {
	if explicitCompactionThresholdIsSet(args) {
		return int32(model.CelIntValue(args.GetCompactionThreshold()))
	}
	if ct := model.CelModelSelectorValue(args.GetModel()).GetCompactionThreshold(); ct > 0 {
		return ct
	}
	return DefaultCompactionThreshold
}

// compactionThresholdIsSet reports whether the threshold comes from the node
// arg or the model value (as opposed to being derived from the resolved model).
func compactionThresholdIsSet(args *reliantv1.CallLLMArgs) bool {
	return explicitCompactionThresholdIsSet(args) ||
		model.CelModelSelectorValue(args.GetModel()).GetCompactionThreshold() > 0
}

// resolveCompactionThreshold returns the token count at which the agent loop
// compacts this call's thread. Precedence: node arg > model value > the user's
// tag preference > DERIVED from the resolved model's prompt ceiling for the
// selected provider (CompactionThresholdFraction × ProviderPromptCeiling, at
// most DefaultCompactionThresholdCap, with a per-model explicit override
// honored if the definition declares one; see
// models.CompactionThresholdForProvider). With no registry definition (an
// injected driver resolver, e.g. in tests) it derives from promptLimit, or
// falls back to the global default when that is unknown.
//
// A pinned value is capped at models.CompactionThresholdCeiling: a threshold
// past the point where the model runs out of room never fires, which leaves the
// trim backstop to shred the conversation on every turn instead. A pin chosen
// for a 1M-window model and carried onto a smaller one is exactly that.
//
// promptLimit is the resolved model's prompt ceiling (see promptCeiling).
func resolveCompactionThreshold(args *reliantv1.CallLLMArgs, tagThreshold int32, def *models.ModelDefinition, providerDriver string, promptLimit int64) int32 {
	threshold := explicitCompactionThresholdArg(args)
	pinned := compactionThresholdIsSet(args)
	if !pinned && tagThreshold > 0 {
		threshold = tagThreshold
		pinned = true
	}
	if pinned {
		if ceiling := int32(models.CompactionThresholdCeiling(def, int(promptLimit))); ceiling > 0 && threshold > ceiling {
			logging.Info("[CallLLM] Pinned compaction threshold is past the model's prompt ceiling; capping it",
				"pinned", threshold,
				"capped", ceiling,
				"promptCeiling", promptLimit,
				"provider", providerDriver)
			return ceiling
		}
		return threshold
	}
	if def != nil {
		return int32(models.CompactionThresholdForProvider(def, providerDriver))
	}
	return int32(models.DefaultCompactionThresholdForCeiling(int(promptLimit)))
}

// explicitSamplingOverrides applies precedence: node arg (author pinned) >
// model value. A nil temperature / empty level means "use the default".
func explicitSamplingOverrides(args *reliantv1.CallLLMArgs) (*float64, string) {
	var temperature *float64
	var thinkingLevel string
	if ms := model.CelModelSelectorValue(args.GetModel()); ms != nil {
		if ms.Temperature != nil {
			v := ms.GetTemperature()
			temperature = &v
		}
		thinkingLevel = ms.GetThinkingLevel()
	}
	if model.CelDoubleIsSet(args.GetTemperature()) && !model.CelDoubleIsExpr(args.GetTemperature()) {
		v := model.CelDoubleValue(args.GetTemperature())
		temperature = &v
	}
	if model.CelStringIsSet(args.GetThinkingLevel()) && !model.CelStringIsExpr(args.GetThinkingLevel()) {
		if v := model.CelStringValue(args.GetThinkingLevel()); v != "" {
			thinkingLevel = v
		}
	}
	return temperature, thinkingLevel
}

// executeCore contains PURE BUSINESS LOGIC only
func (a *CallLLMActivity) executeCore(ctx context.Context, rtx RuntimeContext, args *reliantv1.CallLLMArgs) (out *reliantv1.CallLLMOutput, retErr error) {
	logger := activity.GetLogger(ctx)

	// Thread path must be provided - no more "0" default
	thread := rtx.Thread
	if thread == "" {
		return nil, fmt.Errorf("thread is required")
	}

	// Validate thinking level if explicitly provided (empty string means "use model default")
	if model.CelStringIsSet(args.GetThinkingLevel()) && !model.CelStringIsExpr(args.GetThinkingLevel()) {
		if v := model.CelStringValue(args.GetThinkingLevel()); v != "" {
			tl := ThinkingLevel(v)
			if !tl.IsValid() {
				return nil, fmt.Errorf("invalid thinking_level: %s (must be one of: %s)", tl, strings.Join(models.KnownThinkingLevels, ", "))
			}
		}
	}

	// Load chat configuration
	chat, err := chatviews.Of(a.repo).GetChat(ctx, rtx.ChatID)
	if err != nil {
		return nil, fmt.Errorf("failed to get chat: %w", err)
	}

	// The agent turn's span (invoke_agent): this turn's provider calls are
	// its children, and its tool calls are opened under it by execute_tools,
	// which reads where it is from the output (trace_parent).
	ctx, turn := startAgentTurn(ctx, rtx, chat)
	defer func() {
		if out != nil {
			out.TraceParent = turn.TraceParent()
		}
		// The turn's failure is classed as its provider call's is: a
		// code, never the error's text (the activity's failure log keeps it).
		turn.EndAs(retErr, llm.ErrorType(retErr))
	}()

	// A running workflow may predate launch-time pinning. Its inputs are a
	// snapshot, but the chat's durable pin must still keep this turn on disk.
	rtx.DaemonSelector = chatDaemonSelector(chat, rtx.DaemonSelector)

	// Add userID to context for API key loading
	ctx = context.WithValue(ctx, auth.UserIDContextKey, chat.UserID)

	// A run with no machine marks its context so nothing below — tool
	// discovery, MCP, a @local model relay — reaches for a daemon. The menu
	// itself is filtered in getAvailableToolsWithSpawn.
	if chat.NoMachine {
		ctx = nomachine.With(ctx)
	}

	// Latch before assembling or sending anything. Durable thread lineage is
	// authoritative after coarse restarts and stopped-agent resumption, which
	// may reconstruct runtime inputs without their former in-memory policy.
	rtx.ExcludeAmbientMemory, err = a.repo.ResolveThreadAmbientMemoryExclusion(ctx, chat.ID, thread,
		rtx.ExcludeAmbientMemory || args.GetExcludeAmbientMemory())
	if err != nil {
		return nil, fmt.Errorf("resolve ambient memory exclusion: %w", err)
	}

	// Hydrate the user's JWT into the in-memory auth map so the Reliant LLM
	// driver can be resolved on workers that didn't see the originating gRPC
	// request. The JWT travels through workflow inputs; see RuntimeContext.
	if rtx.UserJWT != "" {
		auth.OfferUserJWT(chat.UserID, rtx.UserJWT)
	}

	// Deliver anything queued in this thread's mailbox BEFORE reading history,
	// so a message the user sent while the agent was working is part of the
	// turn it is about to take rather than the one after.
	//
	// This is the only delivery point (agent_mailbox.go version 3). Doing it
	// here rather than at the loop boundary is what makes the tool-pairing
	// invariant structural: the history read immediately below is going to a
	// provider, so it must already be consistent, and there is no window in
	// which a delivered message can land between an assistant's tool_calls and
	// its tool_results.
	//
	// Best-effort, exactly as the boundary drain was: a mailbox hiccup must not
	// fail the turn. The rows stay queued (status=1) and the next call picks
	// them up.
	a.drainAgentMailbox(ctx, rtx.ChatID, thread)

	// Load conversation history
	history, err := a.loadConversationHistory(ctx, rtx.ChatID, thread, rtx.ContextSequence)
	if err != nil {
		return nil, fmt.Errorf("failed to load conversation history: %w", err)
	}

	if len(history) == 0 && len(args.GetMessages()) == 0 {
		return nil, fmt.Errorf("cannot call LLM with empty message history (chat=%s, thread=%s)", rtx.ChatID, thread)
	}

	// Defense-in-depth: warn if the conversation doesn't end with a user/tool message.
	// This helps diagnose thread routing mismatches where SendMessage saves to a
	// different thread than CallLLM reads from. Trailing System messages are
	// framing the run appended after the request (the greenfield guidance), not
	// the end of the conversation, so the check looks past them.
	tail := len(history) - 1
	for tail >= 0 && history[tail].Role == message.System {
		tail--
	}
	if tail >= 0 {
		if lastMsg := history[tail]; lastMsg.Role != message.User && lastMsg.Role != message.Tool && lastMsg.Role != message.Agent {
			logger.Warn("[CallLLM] Conversation does not end with user/tool message - possible thread mismatch",
				"chatID", rtx.ChatID,
				"thread", thread,
				"lastRole", lastMsg.Role,
				"lastMsgID", lastMsg.ID,
				"historyLen", len(history),
			)
		}
	}

	// Stream LLM response and collect data in memory
	output, err := a.streamLLMResponse(ctx, chat, thread, history, rtx, args, requestedContinuation(args))
	if err != nil {
		return nil, fmt.Errorf("failed to stream LLM response: %w", err)
	}

	// Did anything arrive in the mailbox WHILE we were streaming?
	//
	// The drain above ran before the history read, so a message queued during
	// the response is not part of this turn. That is fine as long as another
	// turn follows — but if the model returned no tool calls, the agent loop is
	// about to exit on a thread that still has an undelivered message, and
	// nothing would ever deliver it. Reporting it here lets the loop's
	// while-condition keep going, which routes back through CallLLM, which
	// delivers it.
	//
	// Cheap: one indexed SELECT against the partial index on queued rows, once
	// per LLM call — negligible next to the call itself.
	//
	// This is now the SOLE source of pending_inbox. It used to be ORed with a
	// value streamLLMResponse set from streamInterrupted, and that OR is what
	// made the flag unfalsifiable: once an interrupt set it true, an empty
	// mailbox could not clear it, so the loop re-entered CallLLM forever on a
	// thread with nothing to deliver. The flag now means what the loop reads it
	// to mean — "a real queued message exists and the next turn will deliver
	// it" — so re-entering ends history with a USER message, and an empty
	// mailbox exits the loop and yields to the user.
	//
	// The probe runs on a context detached from cancellation. An interrupted
	// turn arrives here with ctx already dead, and the whole point of the
	// interrupt path is to take one more turn to deliver what the interrupt was
	// issued for — a probe that returned false merely because the context was
	// cancelled would strand exactly the message the user just sent. Bounded so
	// a dead pool cannot hold the unwind open.
	//
	// The residual race is a message queued AFTER this SELECT. That window
	// cannot be closed here — any check has an after — so it is closed by what
	// runs after this turn, and which mechanism closes it depends on who
	// queued the row:
	//
	//   - A background spawn's report rings no doorbell. It is written by
	//     EnqueueAgentMessage from the spawn's detached goroutine, inside this
	//     same workflow, and this thread is not parked when that happens — it
	//     is mid-turn, or on its way to the loop-exit gate. What delivers it is
	//     that gate (awaitLiveDetachedSpawnsOrHandoff in loop_executor.go): the
	//     spawn's completion is counted in the workflow, and the gate measures
	//     from the START of this turn rather than from when it is reached. A
	//     spawn that finished after this probe — before the thread got to the
	//     gate, or while it waits there — therefore buys one more turn, and
	//     that turn's drain delivers the report. Measured from the gate, a
	//     child that had already left the live set looked like no progress and
	//     the run ended with its report unread; see
	//     TestSpawnReportUnreadE2E/TestReportLandingAfterTheLastProbeIsStillDelivered.
	//   - A row queued from outside the workflow (SendAgentMessage, spawn_send)
	//     rings the thread-wake doorbell (notifyThreadWake). The gate counts it
	//     from the turn's start the same way, so it re-enters a thread that
	//     still has live spawns whether it landed mid-turn or after the thread
	//     parked. A thread with NOTHING live exits without a turn for it (a
	//     known gap, pinned by TestLateUserMessageE2E): the row waits for the
	//     user's next send, whose run's first CallLLM drains it, unless the
	//     reconciler resolves it first (below) — the finished run has stamped
	//     the thread terminal.
	//   - A row that outlives every turn is marked undeliverable by the
	//     reconciler's resolveOrphanedAgentMessages rather than sitting queued
	//     forever.
	//
	// A message that misses this probe is therefore late or reported
	// undelivered, never silently lost — whereas the old "assume yes" answer
	// traded that for a chat that could not advance at all.
	probeCtx, cancelProbe := context.WithTimeout(context.WithoutCancel(ctx), pendingInboxProbeTimeout)
	output.PendingInbox = a.hasQueuedAgentMessages(probeCtx, thread)
	cancelProbe()

	logger.Debug("[CallLLM] Completed",
		"chatID", rtx.ChatID,
		"toolCalls", len(output.ToolCalls),
		"tokenCount", output.TokenCount,
		"pendingInbox", output.PendingInbox,
		"x_oai_request_id", strings.TrimSpace(output.GetUpstreamRequestId()),
		"x_proxyman_id", strings.TrimSpace(output.GetUpstreamProxymanId()))

	// An interrupted turn persists its own partial before unwinding.
	//
	// There is no way to hand it back through Temporal: the workflow no longer
	// waits for a cancelled activity (see activityOptions), and the SDK discards
	// a cancelled activity's late return regardless. Writing the row here is what
	// makes the turn survive, and the step's position-derived idempotency key is
	// what stops the re-dispatch that follows from adding a second one.
	if ctx.Err() != nil {
		a.persistInterruptedTurn(ctx, rtx, thread, output)
	}
	return output, nil
}

// persistInterruptedTurn saves the partial assistant message of a turn whose
// context was cancelled mid-stream, on a context detached from that
// cancellation.
//
// Best-effort by construction: the turn is already over, and a failure here
// costs a partial message, whereas returning an error would cost the whole
// cancellation path. Both outcomes are logged rather than surfaced.
func (a *CallLLMActivity) persistInterruptedTurn(
	ctx context.Context,
	rtx RuntimeContext,
	thread string,
	output *reliantv1.CallLLMOutput,
) {
	if output == nil || thread == "" {
		return
	}
	// Nothing streamed and no tools requested: an empty assistant row would be
	// noise in the transcript and in the provider history.
	if strings.TrimSpace(output.GetResponseText()) == "" && len(output.GetToolCalls()) == 0 {
		return
	}

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), interruptedTurnWriteTimeout)
	defer cancel()

	var workflowID *string
	if rtx.WorkflowID != "" {
		workflowID = &rtx.WorkflowID
	}
	var thinking *threads.ThinkingContent
	if t := output.GetThinking(); t != nil &&
		(t.GetContent() != "" || t.GetSignature() != "" || t.GetRedacted() != "") {
		thinking = &threads.ThinkingContent{
			Content:   t.GetContent(),
			Signature: t.GetSignature(),
			Redacted:  t.GetRedacted(),
		}
	}
	activityID := rtx.MessageIdempotencyKey

	// The transcript shows the partial only of a reply the node's save_message
	// had declared part of it. Keep the whole partial hidden if it includes
	// undeclared tool calls: all calls must survive for model history, but must
	// not leak into the transcript. The turn that resumes continues it from
	// history (continuesCutOffTurn).
	style := reliantv1.DisplayStyle_DISPLAY_STYLE_UNSPECIFIED
	if !rtx.LiveTranscript.Text || (len(output.GetToolCalls()) > 0 && !rtx.LiveTranscript.ToolCalls) {
		style = reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN
	}

	if _, err := a.threads.SaveMessage(writeCtx, threads.SaveMessageOpts{
		ChatID:            rtx.ChatID,
		Thread:            thread,
		Role:              int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT),
		Content:           output.GetResponseText(),
		ToolCalls:         convertToolCalls(protoToolCallsToMessage(output.GetToolCalls())),
		Thinking:          thinking,
		TokenCount:        int(output.GetTokenCount()),
		Cost:              output.GetCost(),
		Model:             output.GetModel(),
		ThinkingLevel:     output.GetThinkingLevel(),
		ProviderAccountID: output.GetProviderAccountId(),
		WorkflowID:        workflowID,
		StepID:            rtx.StepID,
		ActivityID:        &activityID,
		MessageID:         output.GetMessageId(),
		DisplayStyle:      int32(style),
	}); err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not persist the partial turn of an interrupted call",
			"chatID", rtx.ChatID, "thread", thread, "error", err)
	}
}

// resumeContinueText is the hidden user message that continues a cut-off
// turn on resume. It is LLM-only (DISPLAY_STYLE_HIDDEN): the transcript the
// user sees is unchanged.
const resumeContinueText = "Your previous turn was cut off before it finished, and the run has now resumed. " +
	"Continue where you left off."

// historyStartsTurn reports whether a call over history begins a turn: the
// newest message past any trailing system framing is a person's or an agent's
// (new input), not a tool result inside a turn. A turn start is the only point
// a thread moves up to a better account tier (org-provider-accounts §4.5).
func historyStartsTurn(history []message.Message) bool {
	tail := len(history) - 1
	for tail >= 0 && history[tail].Role == message.System {
		tail--
	}
	return tail >= 0 && (history[tail].Role == message.User || history[tail].Role == message.Agent)
}

// cutOffAssistantTail returns the assistant message history ends with, past
// any trailing system framing, when it requested no tools: on a turn that
// knows its tail was cut off (continuesCutOffTurn), the cut-off turn itself
// (reasoning only, or a partial reply). One with tool calls is not: the
// orphan repair already gave its calls results, and the provider can be
// called as it is.
func cutOffAssistantTail(history []message.Message) (message.Message, bool) {
	tail := len(history) - 1
	for tail >= 0 && history[tail].Role == message.System {
		tail--
	}
	if tail >= 0 && history[tail].Role == message.Assistant && len(history[tail].ToolCalls()) == 0 {
		return history[tail], true
	}
	return message.Message{}, false
}

// continuesCutOffTurn reports whether this turn continues the cut-off
// assistant turn history ends with, rather than yielding it.
//
// Two turns know their tail was cut off. A resumed loop's first turn
// (ResumeTurn) knows it from the loop having stopped mid-work. A call_llm
// re-dispatched after a pause knows it by id: the pause cancelled its previous
// dispatch mid-stream, which persisted its partial under CutOffMessageID.
// Without the second, a pause whose resume brought no new input re-entered on
// that partial and yielded it as the agent's answer: a sub-agent streaming
// when its root's provider failed for good (which pauses the run) finished
// with half a reply when the user resumed (reliant #2759, chat e1041795). The
// id match keeps it exact: a tail that is any other assistant message, such as
// a finished answer the dispatch never got past, still yields.
func continuesCutOffTurn(rtx RuntimeContext, history []message.Message) bool {
	tail, ok := cutOffAssistantTail(history)
	if !ok {
		return false
	}
	return rtx.ResumeTurn || (rtx.CutOffMessageID != "" && tail.ID == rtx.CutOffMessageID)
}

// resumeCutOffTurn saves the hidden "continue" user message for a resumed
// loop whose history ends with its cut-off turn, and returns it for this
// request.
//
// Why: an agent stopped on a failure (a usage limit, a spent provider) whose
// last saved turn was cut off is resumed with no new input by a capacity wake.
// Its first turn found history ending with the assistant and yielded, so the
// resumed agent did no work and "failed again" with the report its parent
// already had (reliant #2394: sub-agent ae9723c5, a thinking-only turn).
//
// Saved, not only sent, so the conversation stays well-formed for the turns
// after this one. Keyed on the turn's position (MessageIdempotencyKey), so a
// retry of this activity finds the row it already wrote. A failed save is
// logged and the message still goes on this request: the turn proceeding
// matters more than the row.
func (a *CallLLMActivity) resumeCutOffTurn(ctx context.Context, rtx RuntimeContext, chatID, thread string) message.Message {
	continued := message.Message{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: resumeContinueText}},
	}
	key := rtx.MessageIdempotencyKey
	if key == "" && activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		key = info.WorkflowExecution.ID + "-" + info.ActivityID
	}
	key += "|resume-continue"
	// Each pause can cut the same position's turn off again, and each cut-off
	// partial needs its own continue message after it, not the first one's.
	if rtx.CutOffMessageID != "" {
		key += "|" + rtx.CutOffMessageID
	}
	var workflowID *string
	if rtx.WorkflowID != "" {
		workflowID = &rtx.WorkflowID
	}
	saved, err := a.threads.SaveMessage(ctx, threads.SaveMessageOpts{
		ChatID:       chatID,
		Thread:       thread,
		Role:         int32(reliantv1.MessageRole_MESSAGE_ROLE_USER),
		Content:      resumeContinueText,
		WorkflowID:   workflowID,
		StepID:       rtx.StepID,
		ActivityID:   &key,
		DisplayStyle: int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN),
	})
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not save the hidden continue message of a resumed turn; sending it anyway",
			"chatID", chatID, "thread", thread, "error", err)
		return continued
	}
	if saved != nil {
		continued.ID = saved.MessageID
	}
	logging.InfoContext(ctx, "[CallLLM] Resumed loop's history ends with its cut-off turn; continuing it with a hidden message",
		"chatID", chatID, "thread", thread, "resumeTurn", rtx.ResumeTurn, "cutOffMessageID", rtx.CutOffMessageID)
	return continued
}

// interruptedTurnWriteTimeout bounds the detached write of an interrupted
// turn's partial. Short: one insert on a live pool, with the caller unwinding.
const interruptedTurnWriteTimeout = 5 * time.Second

// cancelInFlightStreamingToolCalls settles every tool call this stream opened
// but never finished, when the stream is interrupted (pause / cancel /
// thread-interrupt).
//
// # WHY THE SERVER HAS TO DO THIS
//
// Until now nothing did. `tool_cancelled` was declared in
// internal/streaming/types.go and handled by the client in two places, but no
// Go code ever constructed one — so on an interrupt the client had only the
// `stream_cancelled` marker and had to INFER which tools had died, marking
// those guesses `inferred: true`. The durable repair that would have corrected
// the guess (CleanupActivity.cancelOrphanedToolCalls) runs solely from
// handleWorkflowCompletion, and a pause does not complete the workflow. So a
// paused turn left the UI's inference as the only record, with nothing behind
// it — and where that inference was grafted onto a message the server never
// persisted, no later snapshot could reach it and the card span forever.
//
// This closes that gap at the point the truth is known: the stream that opened
// the calls is the only place that knows which ones were still open.
//
// Each cancelled call gets BOTH halves, matching what ExecuteTools does for a
// tool it stops:
//
//   - the ephemeral `tool_cancelled` delta, so an open UI settles immediately
//     rather than inferring; and
//   - a durable tool_call row + persisted tool_call chat_update, so a reload,
//     a late-joining client and the orphan-repair pass all agree.
//
// Ordering matters: the durable write goes first, so a client that reloads
// between the two never sees a settled delta with no durable backing.
//
// SAFETY. Only calls with no terminal outcome are touched, and
// db.UpsertToolCallStatus independently refuses to move a row that is already
// terminal (tool_call_status_write.go:57-63) — so a tool that genuinely
// finished microseconds before the interrupt keeps its real result and cannot
// be repainted as cancelled. Best-effort throughout: the turn is already
// ending, and failing here would cost the whole cancellation path.
//
// The context arriving here is normally already dead (that is what an interrupt
// means), so every write is detached, exactly like persistInterruptedTurn and
// emitToolStatus.
func (a *CallLLMActivity) cancelInFlightStreamingToolCalls(
	ctx context.Context,
	chatID string,
	thread string,
	state *streamProcessingState,
) {
	if state == nil || len(state.streamingToolCalls) == 0 {
		return
	}

	// A call the provider finished describing IS in state.toolCalls (populated
	// by handleComplete). Those belong to the turn that gets persisted and
	// re-dispatched; they are not what the interrupt orphaned.
	completed := make(map[string]struct{}, len(state.toolCalls))
	for _, call := range state.toolCalls {
		completed[call.ID] = struct{}{}
	}

	cancelled := a.cancelStreamingToolCalls(ctx, chatID, thread, state, func(call streamingToolCall) bool {
		_, done := completed[call.ID]
		return !done
	})

	if cancelled > 0 {
		logging.InfoContext(ctx, "[CallLLM] Cancelled in-flight tool calls of an interrupted stream",
			"chatID", chatID, "thread", thread, "cancelledToolCalls", cancelled)
	}
}

// cancelDroppedStreamingToolCalls settles the tool calls a finished stream
// opened but the driver will not run (llm.DriverResponse.DroppedToolCalls):
// the calls of a Responses response that did not complete, or ones the stream
// never named. Without it their cards stayed "preparing" / "requested" in the
// live UI, since nothing executes them and so nothing reports an outcome.
//
// It is the interrupt path's cancellation, for a different reason: each call
// gets the durable row and the ephemeral tool_cancelled delta. The driver
// names each call by the ID its EventToolUseStart carried, which is the ID
// the card was opened under; only calls this stream actually opened are
// touched.
func (a *CallLLMActivity) cancelDroppedStreamingToolCalls(
	ctx context.Context,
	chatID string,
	thread string,
	resp *llm.DriverResponse,
	state *streamProcessingState,
) {
	if resp == nil || len(resp.DroppedToolCalls) == 0 || state == nil || len(state.streamingToolCalls) == 0 {
		return
	}
	dropped := make(map[string]string, len(resp.DroppedToolCalls))
	for _, call := range resp.DroppedToolCalls {
		dropped[call.ID] = call.Name
	}
	// The start usually came before the name was known; the driver knows it now.
	for i := range state.streamingToolCalls {
		if name := dropped[state.streamingToolCalls[i].ID]; name != "" && state.streamingToolCalls[i].Name == "" {
			state.streamingToolCalls[i].Name = name
		}
	}

	cancelled := a.cancelStreamingToolCalls(ctx, chatID, thread, state, func(call streamingToolCall) bool {
		_, ok := dropped[call.ID]
		return ok
	})

	if cancelled > 0 {
		logging.InfoContext(ctx, "[CallLLM] Cancelled tool calls the provider did not finish; they will not run",
			"chatID", chatID, "thread", thread, "cancelledToolCalls", cancelled)
	}
}

// cancelStreamingToolCalls cancels, durably and on the live stream, each open
// streaming tool call pick selects, and returns how many it cancelled. A call
// is settled once: a later pass skips it. See cancelInFlightStreamingToolCalls
// for why each call gets both halves, in that order.
func (a *CallLLMActivity) cancelStreamingToolCalls(
	ctx context.Context,
	chatID string,
	thread string,
	state *streamProcessingState,
	pick func(streamingToolCall) bool,
) int {
	writeCtx, cancel := detachedForTerminalWrite(ctx)
	defer cancel()

	// ThreadID is optional on core.ToolCall (a call can be recorded before its
	// assistant message is finalized), so only set it when we have one.
	var threadID *string
	if thread != "" {
		threadID = &thread
	}

	cancelled := 0
	for i := range state.streamingToolCalls {
		call := state.streamingToolCalls[i]
		if call.ID == "" || call.Settled || !pick(call) {
			continue
		}

		now := time.Now().UTC()

		// Durable first — see the ordering note above. UpsertToolCallStatus
		// declines to overwrite a terminal row, so a real outcome wins.
		if err := db.UpsertToolCallStatus(writeCtx, a.repo, &core.ToolCall{
			ID:          call.ID,
			ChatID:      chatID,
			ThreadID:    threadID,
			ToolName:    call.Name,
			Status:      core.ToolCallStatusCancelled,
			CompletedAt: &now,
			RequestedAt: now,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			logging.WarnContext(ctx, "[CallLLM] Could not persist cancelled status for a streaming tool call",
				"chatID", chatID, "toolCallID", call.ID, "toolName", call.Name, "error", err)
		}

		if err := db.EmitToolCallUpdate(writeCtx, a.repo, chatID, db.ToolCallUpdate{
			ToolCallID:  call.ID,
			ToolName:    call.Name,
			Status:      db.ToolCallStatus(core.ToolCallStatusCancelled),
			Timestamp:   now.Format(time.RFC3339),
			CompletedAt: now.Format(time.RFC3339),
		}); err != nil {
			logging.WarnContext(ctx, "[CallLLM] Could not emit cancelled update for a streaming tool call",
				"chatID", chatID, "toolCallID", call.ID, "toolName", call.Name, "error", err)
		}

		// The ephemeral half. writeStreamingDelta drops non-stream_cancelled
		// deltas once ctx is dead, and on the interrupt path ctx is dead by
		// definition, so this publishes on the detached context.
		a.writeStreamingDelta(writeCtx, chatID, "tool_cancelled", map[string]interface{}{
			"block_index": call.BlockIndex,
			"thread":      thread,
			"tool_call": map[string]interface{}{
				"id":   call.ID,
				"name": call.Name,
			},
		}, state)

		state.streamingToolCalls[i].Settled = true
		cancelled++
	}
	return cancelled
}

// contentFreeTurnExplanation reports whether a finished turn came back with
// nothing in it, and what to say about it. Split out from streamLLMResponse so
// the decision is testable on its own: it is the single guard between a
// content-free provider response and a chat that stops with nothing to show.
// signedThinking and redactedThinking are what the turn produced BESIDES
// readable output. Either one means the provider did real work and sealed or
// signed it, so the turn is recoverable: it gets persisted and replayed rather
// than reported as an empty response. Treating those as "nothing" is what made
// a signed-but-textless turn look identical to a refusal.
func contentFreeTurnExplanation(
	interrupted bool,
	responseText string,
	thinkingText string,
	signedThinking string,
	redactedThinking string,
	toolCallCount int,
	reason message.FinishReason,
) (string, bool) {
	if interrupted {
		return "", false
	}
	if responseText != "" || thinkingText != "" || toolCallCount > 0 {
		return "", false
	}
	if signedThinking != "" || redactedThinking != "" {
		return "", false
	}
	return contentFreeTurnText(reason), true
}

// heartbeatKilledStream reports whether ctx was cancelled by a heartbeat RPC
// that merely failed locally, rather than by a real instruction to stop.
//
// Deliberately mirrors runtime.spuriousHeartbeatCancel rather than calling it:
// that one is unexported and lives in the package that IMPORTS this one, so
// sharing it directly would invert the dependency. The two must agree — if
// this says "spurious" and the wrapper disagrees, the turn fails without being
// retried — so the classification is kept identical and narrow: a cause that
// is a genuine cancel, pause, or reset is NOT spurious; anything else the SDK
// cancelled us with is.
//
// Worker shutdown is intentionally absent here. It is handled by the wrapper's
// own workerStopped branch (which rewrites the error to a retryable
// WorkerShutdown), and both branches lead to a retry, so a shutdown that
// reaches this path still ends up doing the right thing.
//
// NOTE for whoever builds out-of-band activity cancellation (the "option B"
// per-activity CancelFunc registry in specs/fast-cancel-design-findings.md):
// such a cancel is indistinguishable from a blown heartbeat unless it carries a
// distinguishing cause, and it must be taught to BOTH this function and
// runtime.spuriousHeartbeatCancel. Teaching only one is worse than teaching
// neither — the two would disagree, and the turn would fail here without the
// wrapper converting it to a retry. The interrupt fast path in
// threads.InterruptThread does not reach this code today: it cancels tool_calls
// and daemon processes, and CallLLM holds neither, so its cancels arrive via
// Temporal like any other.
func heartbeatKilledStream(ctx context.Context) bool {
	if !errors.Is(ctx.Err(), context.Canceled) {
		return false
	}
	cause := context.Cause(ctx)
	if cause == nil || errors.Is(cause, context.Canceled) {
		// No distinguishing cause recorded — treat as a real cancellation so a
		// genuine pause or interrupt is never mistaken for infrastructure
		// noise and retried against the user's intent.
		return false
	}
	if temporal.IsCanceledError(cause) ||
		errors.Is(cause, activity.ErrActivityPaused) ||
		errors.Is(cause, activity.ErrActivityReset) {
		return false
	}
	return true
}

// workerStopKilledStream reports whether ctx was cancelled because the worker
// running this activity began stopping, rather than by a real instruction to
// stop the turn.
//
// A real stop wins when both happened: a server-side cancel, pause or reset
// recorded as the cause means the workflow no longer wants this attempt, and
// retrying it on the next worker would run a turn nobody is waiting for. Only
// a cancel with no such cause, on a worker whose stop channel is closed, is
// the shutdown's own (ActivityWrapper's cancelForWorkerStop).
func workerStopKilledStream(ctx context.Context) bool {
	if !errors.Is(ctx.Err(), context.Canceled) || !activity.IsActivity(ctx) {
		return false
	}
	cause := context.Cause(ctx)
	if temporal.IsCanceledError(cause) ||
		errors.Is(cause, activity.ErrActivityPaused) ||
		errors.Is(cause, activity.ErrActivityReset) {
		return false
	}
	select {
	case <-activity.GetWorkerStopChannel(ctx):
		return true
	default:
		return false
	}
}

// reportContentFreeTurn puts the content-free turn on screen as an error.
//
// Best-effort by construction: the turn is over either way, and a chat that
// stops without explanation is the failure being fixed — it must not be traded
// for a turn that fails because the explanation could not be written. Emitted
// on a context detached from cancellation for the same reason the interrupted
// turn's write is.
func (a *CallLLMActivity) reportContentFreeTurn(
	ctx context.Context,
	chatID string,
	thread string,
	rtx RuntimeContext,
	reason message.FinishReason,
	explanation string,
) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), contentFreeTurnReportTimeout)
	defer cancel()

	if _, err := WriteWorkflowError(writeCtx, a.repo, WorkflowErrorInput{
		ChatID:     chatID,
		WorkflowID: rtx.WorkflowID,
		// WorkflowName is deliberately unset: WriteWorkflowError does not put it
		// in the payload, and RuntimeContext does not carry it, so naming one
		// here would be a guess nothing reads.
		ErrorType:    "provider_empty_response",
		ErrorSummary: contentFreeTurnSummary(reason),
		ErrorMessage: fmt.Sprintf(
			"The provider ended this turn with no text, no reasoning and no tool calls (finish reason: %s). "+
				"Nothing was produced, so nothing was written to the transcript.\n\n%s",
			reason, explanation,
		),
		Thread: thread,
	}); err != nil {
		// The log is the last line of defense for the very thing this function
		// exists to prevent, so it is loud.
		logging.ErrorContext(ctx, "[CallLLM] Could not report a content-free turn to the chat — "+
			"the run has stopped and the user has no indication why",
			"chatID", chatID, "thread", thread, "finishReason", string(reason), "error", err)
	}
}

// contentFreeTurnReportTimeout bounds the detached write of the error that
// explains a content-free turn. Short: one insert, with the turn already over.
const contentFreeTurnReportTimeout = 5 * time.Second

// contentFreeTurnSummary is the one-line headline WorkflowErrorMessage shows
// collapsed; contentFreeTurnText is the detail behind it.
func contentFreeTurnSummary(reason message.FinishReason) string {
	switch reason {
	case message.FinishReasonRefusal:
		return "The model declined this request and returned no response"
	case message.FinishReasonMaxTokens:
		return "The model hit its output limit before producing anything"
	case message.FinishReasonPauseTurn:
		return "The model paused this turn before producing anything, and the run stopped there"
	default:
		return "The model returned an empty response"
	}
}

// contentFreeTurnText is what the assistant says when the provider answered
// with nothing at all. It is a normal assistant message — the turn is over and
// the loop is about to yield — so it is written for the user, not for a log.
//
// The refusal case is the one that actually happens: Anthropic's stop_reason
// "refusal" (and the OpenAI-shaped "content_filter") stops generation without
// emitting the model's own explanation, so there is nothing to relay and the
// message has to supply the context itself.
func contentFreeTurnText(reason message.FinishReason) string {
	switch reason {
	case message.FinishReasonRefusal:
		return "I wasn't able to answer that — the model's safety system stopped this turn and returned no explanation with it.\n\n" +
			"This usually responds to rephrasing. Requests that ask for access to an account or system, or that carry " +
			"credentials inline, are the common trigger; stating what you're trying to accomplish and why you're " +
			"authorized to do it generally gets a normal answer."
	case message.FinishReasonMaxTokens:
		return "This turn hit the model's output limit before producing anything. Try narrowing the request, or continue and I'll work in smaller steps."
	case message.FinishReasonPauseTurn:
		// pause_turn is the model stopping part-way expecting to be resumed,
		// not finishing. Nothing resumes it here yet, so the honest thing to
		// say is that the turn stopped short — not that it ended.
		return "The model paused part-way through this turn — it stopped expecting to carry on rather than finishing — and it hadn't produced anything yet.\n\n" +
			"Paused turns aren't picked back up automatically, so this one stopped here. Sending your message again starts the turn over, which normally gets through."
	default:
		return fmt.Sprintf(
			"The model returned an empty response for this turn (finish reason: %s), so there is nothing to show. Sending your message again usually works.",
			reason,
		)
	}
}

// pendingInboxProbeTimeout bounds the detached mailbox probe that decides
// whether the agent loop takes another turn. Short: one indexed SELECT, and on
// the interrupt path the caller is already unwinding.
const pendingInboxProbeTimeout = 5 * time.Second

// hasQueuedAgentMessages reports whether thread's mailbox holds undelivered
// messages right now.
//
// Errors resolve to false rather than being surfaced: this only decides
// whether to take one more loop iteration, and failing the whole turn over a
// mailbox probe would be a far worse outcome than the message waiting for the
// user's next send (which absorbs the mailbox anyway).
func (a *CallLLMActivity) hasQueuedAgentMessages(ctx context.Context, thread string) bool {
	if thread == "" {
		return false
	}
	queued, err := a.mailbox.ListQueuedAgentMessagesForThread(ctx, thread)
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not check the mailbox for late arrivals; "+
			"a message queued during this turn may wait for the next send",
			"thread", thread, "error", err)
		return false
	}
	return len(queued) > 0
}

// yieldLogger is the subset of the activity logger logAssistantTailYield uses.
type yieldLogger interface {
	Info(msg string, keyvals ...interface{})
	Error(msg string, keyvals ...interface{})
}

// logAssistantTailYield reports a turn that yields because history still ends
// with the assistant after the mailbox drain.
//
// Whether that is a fault depends on why the loop took the turn, which only
// the workflow knows (RuntimeContext.SpeculativeTurn). A turn taken on a tool
// result or on a pending_inbox the probe saw was promised new input, so an
// assistant tail means something upstream is wrong: ERROR, worded as before
// so it stays one Sentry issue. A turn the loop-exit gate took on a hint was
// promised nothing — the gate counts wakes and reports, not rows, and the
// previous turn may already have read what they were for — so the yield is
// that turn's correct answer: INFO.
//
// The ERROR carries what tells its causes apart without a database query.
// The thread goes under an id key, so it is a Sentry tag: a spawned thread
// runs inline in its parent's Temporal execution, so neither chatID nor
// WorkflowID names it. The tail's shape goes too: tool calls on it are
// results that never landed; neither text nor tool calls is an empty or
// interrupted message; text alone is a reply the loop re-entered after with
// nothing new to read (or a partial one — the lastMsgID row tells them apart).
func logAssistantTailYield(logger yieldLogger, speculative bool, chatID, thread string, tail message.Message, msgCount int) {
	if speculative {
		logger.Info("[CallLLM] Nothing new since the previous turn — yielding without calling the provider. "+
			"The loop re-entered on a hint (a wake, or a background spawn's report, counted after the "+
			"previous turn began) that the previous turn had already read.",
			"chatID", chatID,
			"threadID", thread,
			"lastMsgID", tail.ID,
			"msgCount", msgCount,
		)
		return
	}
	hasText := false
	for _, text := range tail.TextContents() {
		if strings.TrimSpace(text.Text) != "" {
			hasText = true
			break
		}
	}
	logger.Error(
		"[CallLLM] History ends with an assistant message after the mailbox drain — "+
			"yielding the turn instead of calling the provider. Causes, in order of "+
			"likelihood: the previous turn produced text with no tool calls and the loop "+
			"re-entered anyway (a pending_inbox that did not correspond to a real queued "+
			"message); an interrupted turn persisted a partial assistant message and the "+
			"mailbox it expected to drain was empty; or, rarely, the user message was "+
			"written to a different thread than this one.",
		"chatID", chatID,
		"threadID", thread,
		"lastMsgID", tail.ID,
		"msgCount", msgCount,
		"tailToolCalls", len(tail.ToolCalls()),
		"tailHasText", hasText,
	)
}

// loadConversationHistory loads all messages for the conversation.
// For branched chats, this automatically includes inherited parent messages.
//
// This delegates to LoadMessagesForLLM which handles:
//   - Fork chain traversal (inherits messages from parent threads)
//   - Compaction boundary detection
//   - DB-level orphan repair (Layer 2)
//   - In-memory orphan repair (Layer 3)
func (a *CallLLMActivity) loadConversationHistory(ctx context.Context, chatID string, thread string, explicitContextSeq *int) ([]message.Message, error) {
	return LoadMessagesForLLM(ctx, a.repo, a.toolResults, chatID, thread, explicitContextSeq)
}

// drainAgentMailbox folds any queued agent_messages for thread into its
// history. Called immediately before the history read in executeCore.
//
// Reuses DrainAgentMessagesActivity's logic rather than reimplementing it: the
// delivery rules (a hidden envelope for LLM-only framing, visible bodies for
// human messages, hidden bodies plus a system notification for spawn results,
// all in one transaction with the mark-delivered bookkeeping) are subtle and
// must not fork.
//
// Errors are logged, never returned. A turn that cannot deliver its mailbox is
// still a turn worth taking, and the undelivered rows remain queued for the
// next call. Returning an error here would fail the activity and, through the
// step executor, skip the save_message that persists this turn's output.
func (a *CallLLMActivity) drainAgentMailbox(ctx context.Context, chatID, thread string) int {
	if thread == "" {
		return 0
	}

	drain := NewDrainAgentMessagesActivity(DrainAgentMessagesDeps{Store: a.repo, Mailbox: a.mailbox, Threads: a.threads, Waits: a.waits})
	out, err := drain.Execute(ctx, DrainAgentMessagesInput{ChatID: chatID, Thread: thread})
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Failed to deliver queued agent messages; they stay queued for the next turn",
			"chatID", chatID, "thread", thread, "error", err)
		return 0
	}
	if out.HasMessages {
		logging.InfoContext(ctx, "[CallLLM] Delivered queued agent messages into history",
			"chatID", chatID, "thread", thread, "count", out.Count)
	}
	return out.Count
}

// getProjectConfig reads the project's config as daemonID (the machine the
// turn's tools run on) synced it: its skills, memories and MCP servers, not
// the last pusher's.
func (a *CallLLMActivity) getProjectConfig(ctx context.Context, project *db.Project, daemonID string) (*cfgpkg.Config, error) {
	if project == nil {
		return nil, fmt.Errorf("project is nil")
	}

	if a.configProvider == nil {
		return nil, fmt.Errorf("config provider is required")
	}

	cfg, err := a.configProvider.GetProjectConfig(ctx, cfgpkg.ProjectRef{
		ProjectID: project.ID,
		DaemonID:  daemonID,
	})
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

func (a *CallLLMActivity) mcpRuntimeFromContext(ctx context.Context) tools.MCPRuntime {
	if a.mcpBinder == nil {
		return nil
	}
	toolCtx := rctx.NewToolContext(ctx, "", "", nil, nil)
	bound := a.mcpBinder.Bind(toolCtx)
	if bound == nil {
		return nil
	}
	return bound.MCP
}

// streamLLMResponse streams an LLM response to content_block_chunks (UI-only) and collects data in memory
func (a *CallLLMActivity) streamLLMResponse(ctx context.Context, chat *db.Chat, thread string, history []message.Message, rtx RuntimeContext, args *reliantv1.CallLLMArgs, continuation string) (*reliantv1.CallLLMOutput, error) {
	// Extract options from runtime context
	// Check if this workflow has reached the maximum spawn depth (prevents unbounded recursive spawn)
	spawnDisabled := !tools.SpawnAllowedAtDepth(rtx.SpawnDepth)

	// Resolve tools configuration. There is no separate "are tools enabled"
	// switch: the expanded list IS the answer, and a node that declares nothing
	// expands to nothing. The tool-list assembly below records why a switch
	// derived from field presence was the wrong shape.
	tc := args.GetToolsConfig()
	if chat.GeneralChat {
		// The durable chat profile wins over workflow arguments and presets.
		// In particular, an empty list is not enough if a later preset can
		// add loadable tools, spawn or named connections: only the allowed
		// preloaded names survive (general_chat_tools.go).
		tc = generalChatToolsConfig(tc)
	}

	// Resolve permission level (defaults to mutating when no tools_config)
	permission := tools.PermissionMutating
	if tc != nil && model.CelStringIsSet(tc.GetPermission()) {
		permission = model.CelStringValue(tc.GetPermission())
	}
	// Cap permission to parent's level for spawned workflows.
	// A plan-mode parent should not spawn a child with mutating permission.
	if rtx.ParentPermission != "" && !tools.PermissionAtLeast(rtx.ParentPermission, permission) {
		activity.GetLogger(ctx).Debug("[CallLLM] Capping child permission to parent level",
			"child_permission", permission,
			"parent_permission", rtx.ParentPermission,
			"thread", thread)
		permission = rtx.ParentPermission
	}

	// Model must be provided via workflow inputs
	if !model.CelModelSelectorIsSet(args.GetModel()) {
		return nil, fmt.Errorf("model is required - must be provided via workflow inputs")
	}

	protoModel := model.CelModelSelectorValue(args.GetModel())
	modelSelector := models.ModelSelector{}
	if protoModel != nil {
		modelSelector.ID = protoModel.GetId()
		modelSelector.Tags = protoModel.GetTags()
		modelSelector.Providers = protoModel.GetProviders()
	}
	modelSelector = agentTurnSelector(modelSelector)
	// While the thread is on a fallback model (its own provider hit a usage
	// limit and the chat allows another), that model replaces the selector.
	// The workflow only sets it inside the lease, so this needs no clock.
	if rtx.FallbackModel != "" && rtx.ChatProvider == "" {
		modelSelector = models.ModelSelector{ID: rtx.FallbackModel}
	}

	// Load project and project config via provider abstraction. This happens
	// before model/driver resolution so the registry reflects the project's
	// model config and the working directory can be attached to the driver.
	project, err := a.repo.GetProject(ctx, chat.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("failed to load project: %w", err)
	}
	// General conversations have no checkout or project-scoped configuration,
	// even if a backing project later acquires one.
	var worktreePath string
	// worktreeDaemonID is the daemon that physically owns this worktree's
	// checkout. It is the first input to shell-platform resolution because it
	// is also the first branch of ExecuteTools' daemon routing: whichever
	// daemon will RUN the command is the one whose shell the description must
	// describe.
	var worktreeDaemonID string
	// A thread explicitly bound to main never runs in a group folder.
	var threadBoundToMain bool
	var effectiveWorktree *string
	var worktreeThreadBound bool
	chatPrimary := project
	if !chat.GeneralChat {
		effectiveWorktree, worktreeThreadBound, err = effectiveWorktreeID(ctx, a.repo, chat, thread)
		if err != nil {
			return nil, err
		}
	}
	if effectiveWorktree != nil && !chat.GeneralChat {
		worktree, err := a.repo.GetWorktree(ctx, *effectiveWorktree)
		if err != nil {
			return nil, fmt.Errorf("failed to load worktree %s for chat %s thread %s: %w", *effectiveWorktree, chat.ID, thread, err)
		}
		// Resolve the thread's home before main clears branch routing state:
		// an attached project's main row still belongs to that project.
		if worktreeThreadBound {
			if home := threadHome(ctx, a.repo, chat, project, worktree.ID); home != nil {
				project = home
			}
		}
		// The main worktree row mirrors projects.path, the creating
		// machine's: the main checkout is resolved on this turn's machine.
		if worktree.IsMain {
			// Bound to the main row: the main checkout, routed like it.
			threadBoundToMain = worktreeThreadBound
			worktreeThreadBound = false
		} else {
			worktreePath = worktree.Path
			if worktree.DaemonID != nil {
				worktreeDaemonID = *worktree.DaemonID
			}
		}
	}

	// The project's checkout on the machine this turn's tools run on (routed
	// as ExecuteTools routes them), for the prompt's working directory. A
	// machine with no checkout leaves it unset; the tools say why.
	turnSelector := toolDaemonSelector(worktreeDaemonID, threadBoundExplicit(worktreeThreadBound, worktreeDaemonID, chatDaemonSelector(chat, rtx.DaemonSelector)))
	var turnCheckout callCheckout
	if !chat.GeneralChat {
		turnCheckout = resolveCallCheckout(ctx, a.repo, a.machines, project, turnSelector, worktreePath == "")
	}
	projectPath := turnCheckout.main.Path

	// Determine working directory (prefer worktree path over project path)
	workingDir := projectPath
	if worktreePath != "" {
		workingDir = worktreePath
	}
	checkoutPath := workingDir // keep the effective root separate from tool-relative paths

	// The project config (skills, memory, MCP servers) is the one the machine
	// this turn's tools run on synced: routed as ExecuteTools routes them.
	var projectCfg *cfgpkg.Config
	if !chat.GeneralChat {
		projectCfg, err = a.getProjectConfig(ctx, project,
			configMachine(ctx, a.machines, chat.UserID, toolDaemonSelector(worktreeDaemonID, threadBoundExplicit(worktreeThreadBound, worktreeDaemonID, rtx.DaemonSelector))))
		if err != nil {
			return nil, fmt.Errorf("failed to load project config: %w", err)
		}
	}
	if args.GetExcludeSkillCatalog() || chat.GeneralChat {
		if !chat.GeneralChat && len(model.CelStringListValue(args.GetSkills())) > 0 {
			return nil, fmt.Errorf("exclude_skill_catalog cannot be combined with nonempty skills")
		}
		// The snapshot may be shared across concurrent calls. Filter a shallow
		// copy so all downstream consumers (announcement, forge auto-preload,
		// and skill-tool factory) see no catalog without mutating the snapshot.
		if projectCfg != nil {
			filtered := *projectCfg
			filtered.Skills = nil
			projectCfg = &filtered
		}
	}

	// Explicit per-call overrides from workflow args. Zero values mean "use
	// the model default" — resolveLLMCall (the request-construction path
	// shared with Compact) layers model defaults and reconciles the thinking
	// level against model capabilities the same way for every caller.
	explicitTemperature, explicitThinkingLevel := explicitSamplingOverrides(args)
	var explicitMaxTokens *int64
	if model.CelIntIsSet(args.GetMaxTokens()) {
		v := model.CelIntValue(args.GetMaxTokens())
		explicitMaxTokens = &v
	}

	// Resolve model and driver through the shared request-construction path.
	// When a custom driver resolver is injected (e.g., in tests), it skips
	// registry resolution and probes the resolver for its model.
	who := chatAttendance(ctx, a.repo, a.triggers, chat)
	resolved, err := resolveLLMCall(ctx, a.driverResolver, llmCallSpec{
		UserID:              chat.UserID,
		OrgID:               chatOrgID(chat),
		Attended:            who.attended,
		UnattendedAnySource: who.anySource,
		Collaborator:        who.collaborator,
		SessionID:           chat.ID,
		ChatID:              chat.ID,
		TurnStart:           historyStartsTurn(history),
		Selector:            modelSelector,
		RunProviders:        rtx.ProviderPreference,
		ChatProvider:        rtx.ChatProvider,
		ClearProviderPins:   rtx.ClearProviderPins,
		Descendant:          rtx.Descendant,
		PresetModelTags:     rtx.PresetModelTags,
		ChatModel:           chatModelSelector(rtx.ChatModel),
		ThreadModelChosen:   rtx.ThreadModelChosen,
		ThreadID:            thread,
		Routing:             a.routing,
		Failover:            rtx.Failover,
		Temperature:         explicitTemperature,
		ThinkingLevel:       explicitThinkingLevel,
		MaxTokens:           explicitMaxTokens,
		WorkingDir:          workingDir,
		TagPrefsReader:      a.repo,
		Local:               a.localModelSpec(worktreeDaemonID, chat.NoMachine),
		CacheTTL: func(ctx context.Context, provider string) string {
			now := time.Now
			if a.cacheNow != nil {
				now = a.cacheNow
			}
			return a.threadCacheTTL(ctx, chat.ID, thread, provider, now())
		},
	})
	if err != nil {
		return nil, err
	}
	driver := resolved.Driver
	accountID := ""
	if resolved.Account != nil {
		accountID = resolved.Account.Config.AccountID
	}
	a.announceRouting(ctx, chat, thread, rtx, resolved)

	// Capture the concrete model that will serve this completion so the inline
	// save_message can persist it onto messages.model. This is the resolved
	// model AFTER tag/selector resolution (e.g. "claude-4.8-opus"), not the raw
	// "tags:[flagship]" selector. Prefer the registry definition ID; fall back
	// to the probed model ID when an injected resolver supplied the driver.
	resolvedModelID := ""
	if resolved.Definition != nil {
		resolvedModelID = resolved.Definition.ID
	} else if resolved.Model.ID != "" {
		resolvedModelID = string(resolved.Model.ID)
	}

	if resolved.Definition != nil {
		activity.GetLogger(ctx).Debug("[CallLLM] Resolved model",
			"selector", modelSelector,
			"modelID", resolved.Definition.ID,
			"modelIDWithDriver", resolved.ModelID)
	} else {
		activity.GetLogger(ctx).Debug("[CallLLM] Using injected driver resolver",
			"modelID", resolved.Model.ID)
	}

	// The largest prompt the resolved model accepts from the SELECTED provider.
	// The compaction trigger, the pin cap, the trim backstop and the
	// stored-token-count sanity check all scale from this one number.
	ceiling := promptCeiling(resolved.Definition, resolved.ProviderDriver, resolved.Model)
	effectiveCompactionThreshold := resolveCompactionThreshold(args, resolved.TagCompactionThreshold,
		resolved.Definition, resolved.ProviderDriver, ceiling)

	// Observability: record whether extended reasoning is engaged for this call
	// and at what effort. GPT/codex (and every reasoning driver) only emit
	// reasoning when the request carries a reasoning-effort param, which is
	// derived from the effective, capability-reconciled thinking level
	// (resolved.ThinkingLevel → llm.WithReasoningEffort in resolveLLMCall). An
	// empty thinking level on a reasoning model still engages reasoning at the
	// driver's medium default. Logging this here lets a run confirm reasoning was
	// actually requested (no token values or secrets are logged).
	activity.GetLogger(ctx).Debug("[CallLLM] Reasoning",
		"chatID", chat.ID,
		"modelID", resolvedModelID,
		"provider", resolved.ProviderDriver,
		"canReason", resolved.Model.CanReason,
		"thinkingLevel", resolved.ThinkingLevel,
		"engaged", resolved.Model.CanReason)

	// The node's structured-output tool, if any. It is part of what the model
	// is offered, so the capability set names it too.
	responseToolName := ""
	if rt := args.GetResponseTool(); rt != nil && !chat.GeneralChat {
		responseToolName = model.CelStringValue(rt.GetName())
	}

	// Get available tools (filtered by tools_config). caps is this turn's
	// capability set: the tool array below is built FROM it, and it is
	// recorded in the output so execute_tools enforces exactly what the model
	// was shown (research/TOOL_CAPABILITIES.md).
	var availableTools []tools.Tool
	var caps *tools.Capabilities
	mcpSource := tools.MCPToolsUnrequested
	var bindingScopes toolbindings.Scopes
	if tc == nil {
		// No tools_config is the same statement as an empty one: this node's
		// model calls nothing. Formerly a `toolsEnabled` boolean said this,
		// derived from whether a particular FIELD was set — a second encoding
		// of a fact the expansion below already knows. The two could disagree,
		// and did: when the list field was renamed, the gate kept checking the
		// old name, read every migrated workflow as "no tools", and switched
		// tools off product-wide. A model handed nothing does not error — it
		// narrates the call it wanted in prose — so this surfaced as broken
		// tool rendering and an agent that stopped early, naming neither tools
		// nor the gate. One source of truth now: the list.
		availableTools = []tools.Tool{}
		caps = tools.ResolveCapabilities(tools.CapabilityInputs{
			Permission:   permission,
			NoMachine:    chat.NoMachine,
			ResponseTool: responseToolName,
			Unattended:   rtx.Unattended,
		})
	} else {
		toolFilter := model.CelStringListValue(tc.GetPreloadedTools())
		// spawn_send is only meaningful to an agent that has a counterpart to
		// message: a sub-agent replying to the parent that spawned it, or an
		// orchestrator actually configured to spawn children. A plain root
		// agent has neither, so offering it there is pure tool-surface noise on
		// every request.
		//
		// spawn_stop is narrower still: it only acts on a sub-agent the caller
		// spawned, so it rides canSpawnChildren alone. A sub-agent at
		// tools.MaxSpawnDepth cannot spawn: it has a parent to report to but
		// no children to stop.
		canSpawnChildren := !spawnDisabled && len(model.CelStringListValue(tc.GetSpawn())) > 0
		mailboxReachable := rtx.SpawnDepth > 0 || canSpawnChildren
		// loadable_tools bounds what load_tool may reach, and declaring nothing
		// means nothing: reaching the whole registry is spelled ["*"].
		loadable := model.CelStringListValue(tc.GetLoadableTools())

		// Spawn configs from tools_config.spawn. Workflows at max spawn depth
		// get none, to prevent unbounded recursion. Parsed before resolution
		// because the presets are a resolver input: any preset at all is what
		// offers the spawn tool.
		var spawnConfigs []tools.SpawnFilterConfig
		var spawnPresets []string
		if !spawnDisabled {
			for _, entry := range model.CelStringListValue(tc.GetSpawn()) {
				if spawnConfig := tools.ParseSpawnEntry(entry); spawnConfig != nil {
					spawnConfigs = append(spawnConfigs, *spawnConfig)
					spawnPresets = append(spawnPresets, spawnConfig.Presets...)
				}
			}
		} else {
			activity.GetLogger(ctx).Debug("[CallLLM] Skipping spawn tool for spawn-spawned workflow", "thread", thread)
		}

		// MCP discovery runs on the run's daemon, resolved the way
		// ExecuteTools resolves it: node/workflow selector over the worktree's
		// owning daemon over default resolution.
		toolCtx := toolexec.WithDaemonSelector(ctx, toolDaemonSelector(worktreeDaemonID, threadBoundExplicit(worktreeThreadBound, worktreeDaemonID, rtx.DaemonSelector)))
		toolsResult := a.getAvailableTools(toolCtx, chat, workingDir, worktreeDaemonID, projectCfg, toolRequest{
			Preloaded:        toolFilter,
			Loadable:         loadable,
			Permission:       permission,
			Thread:           thread,
			Grants:           rtx.ToolGrants,
			MailboxReachable: mailboxReachable,
			CanSpawnChildren: canSpawnChildren,
			SpawnDepthMaxed:  spawnDisabled,
			SpawnPresets:     spawnPresets,
			ResponseTool:     responseToolName,
			Unattended:       rtx.Unattended,
			NamedConnections: namedConnections(args),
			// Latched above, before anything was assembled: the memory
			// tools are the ambient memory's back door (D7).
			ExcludeAmbientMemory: rtx.ExcludeAmbientMemory,
			Withheld:             resolved.WithheldTools,
		})
		availableTools = toolsResult.Tools
		caps = toolsResult.Capabilities
		mcpSource = toolsResult.MCPSource

		// Emit warning to chat if MCP servers failed to load
		if len(toolsResult.FailedMCPServers) > 0 {
			a.writeStreamingDelta(ctx, chat.ID, "mcp_warning", map[string]interface{}{
				"message":        fmt.Sprintf("Some MCP servers failed to start: %v. Tools from these servers will be unavailable.", toolsResult.FailedMCPServers),
				"failed_servers": toolsResult.FailedMCPServers,
				"thread":         thread,
			}, nil)
		}

		for _, spawnConfig := range spawnConfigs {
			if spawnTool := a.getSpawnToolFromFilterConfig(ctx, spawnPresetSource{projectID: chat.ProjectID, daemonID: launchRunMachine(chat), pin: rtx.CatalogPin}, spawnConfig, rtx.SpawnDepth); spawnTool != nil {
				availableTools = append(availableTools, spawnTool)
				activity.GetLogger(ctx).Debug("[CallLLM] Added spawn tool from tools_config",
					"workflow", spawnConfig.Workflow,
					"presets", spawnConfig.Presets)
			}
		}

		// Bind configured parameters onto the tools before the driver ever
		// sees them. This is the chokepoint: below here the list goes to
		// ParamSchema(), so a parameter bound at any scope is removed from
		// what the model is offered, and a parameter left open is not.
		//
		// It runs after spawn tools are appended so the spawn tool is
		// bindable too, and before the response tool is appended because a
		// response tool is a per-node structured-output shape rather than a
		// registry tool anyone can configure globally.
		bindingScopes = a.resolveToolBindingScopes(ctx, chat.UserID, tc)
		availableTools = applyToolBindings(ctx, availableTools, bindingScopes)
	}

	// Add custom response tool defined in the workflow
	// This is outside the tools check because response tools are for structured output,
	// not general tool calling. tools: false should disable MCP/regular tools, not response tools.
	if rt := args.GetResponseTool(); rt != nil && !chat.GeneralChat {
		// Convert proto V2ResponseTool to tools.ResponseToolDefinition
		var schema map[string]interface{}
		if rt.GetSchema() != nil {
			schema = rt.GetSchema().AsMap()
		}
		rtName := model.CelStringValue(rt.GetName())
		rtDesc := model.CelStringValue(rt.GetDescription())
		responseTool := tools.NewResponseTool(tools.ResponseToolDefinition{
			Name:        rtName,
			Description: rtDesc,
			Schema:      schema,
		})
		availableTools = append(availableTools, responseTool)
		activity.GetLogger(ctx).Debug("[CallLLM] Added response tool", "name", rtName)
	}

	// The tool array is final. Record exactly what it carries as this turn's
	// offered set: a factory that declined to build a tool is not offered,
	// and the spawn and response tools appended above are. Recorded before
	// the system prompts, which say what this turn may do from the same set.
	caps.RecordOffered(toolNames(availableTools))
	// And what it binds, from the same array: a parameter hidden from the
	// model here is the parameter execute_tools merges over its call. The
	// tool instances bound above only shape the schema — the executor builds
	// a fresh tool for every call.
	caps.RecordBoundParams(toolbindings.WithShellLimits(toolbindings.Recorded(availableTools, bindingScopes), bindingScopes))

	// Generate system prompts
	// Always include base prompts for the driver (claude-code requires specific prompts for sk-ant-oat keys)

	// Repos drive the multi-repo hint in the system prompt. Failures here are
	// non-fatal — the prompt just omits the hint.
	var repos []*core.Repo
	if !chat.GeneralChat {
		repos, _ = a.repo.ListReposByProject(ctx, project.ID)
	}

	// A chat with several projects: its file, search and shell tools take
	// `project`, and the prompt says which projects there are. A group chat
	// working in its own workspace of its primary (its main checkout, or its
	// branch workspace when it works on branches) works from its folder of
	// every project's workspace instead, when the machine could make it
	// (chat_group_folder.go): that folder is the working directory the
	// prompt states. A chat with one project gets exactly the tools and
	// prompt it always did (the prompt prefix is cached).
	projects := homedAt(chatProjects(ctx, a.chatProjects, a.repo, chat, chatPrimary), project.ID)
	var projectCheckouts []callCheckout
	var folder *groupFolder
	var folderStatement *reliantv1.GroupFolderStatement
	var scope groupScope
	promptWorktreePath := worktreePath
	if !chat.GeneralChat && len(projects) > 1 {
		projectCheckouts = chatProjectCheckouts(ctx, a.repo, a.machines, projects, turnCheckout, turnCheckout.pin(turnSelector))
		// Match execute_tools: the chat's own workspace can use its folder;
		// a thread's workspace or an explicit run path cannot.
		chatRoot := worktreePath
		if chatRoot == "" {
			chatRoot = projectPath
		}
		runPath := groupRunPath(chat, rtx.ProjectPath, turnCheckout, worktreePath)
		inChatWorkspace := !worktreeThreadBound && !threadBoundToMain && (chatRoot == "" || samePath(turnCheckout.path(runPath, worktreePath), chatRoot))
		inPrimaryMain := inChatWorkspace && worktreePath == ""
		if inChatWorkspace && chatRoot != "" {
			folder, folderStatement = a.turnGroupFolder(ctx, chat, project.UserID, turnCheckout.pin(turnSelector), turnCheckout.daemonID, projects, projectCheckouts)
		}
		if folder != nil {
			promptWorktreePath = folder.path
		}
		scope = chatGroupScope(chat, folder, inPrimaryMain)
	}

	systemPrompts := a.getSystemPrompts(
		chat,
		projectPath,
		promptWorktreePath,
		projectCfg,
		repos,
		celStringValuePtr(args.GetSystemPrompt()),
		caps.CanLoad(tools.ToolWorktree),
	)
	if note := subAgentScratchNote(chat, rtx.Thread, rtx.SpawnDepth, projectPath != "" || worktreePath != ""); !chat.GeneralChat && note != "" {
		systemPrompts = append(systemPrompts, note)
	}
	if chat.NoMachine && !chat.GeneralChat {
		systemPrompts = append(systemPrompts, noMachineNotes(caps, projectGitHubRepos(project, repos))...)
	}
	if chat.GeneralChat && len(caps.Offered) > 0 {
		systemPrompts = append(systemPrompts, generalChatToolsNote)
	}
	if note := bugReportNote(caps); note != "" {
		systemPrompts = append(systemPrompts, note)
	}

	// Set deferred tools on the load_tool so its description advertises them
	if len(availableTools) > 0 {
		if deferred := caps.Deferred(); len(deferred) > 0 {
			for _, t := range availableTools {
				if u, ok := t.(interface{ Unwrap() any }); ok {
					if inner, ok := u.Unwrap().(tools.DeferredToolsAware); ok {
						inner.SetDeferredTools(deferred)
						break
					}
				}
			}
		}
	}

	if !chat.GeneralChat && len(projects) > 1 {
		availableTools = withChatProjectParam(availableTools, projects, scope)
		systemPrompts = append(systemPrompts, a.chatProjectsNote(ctx, projects, projectCheckouts, folder, scope, caps.CanLoad(tools.ToolWorktree)))
		activity.GetLogger(ctx).Debug("[CallLLM] Chat has several projects; tools take `project`", "chatID", chat.ID, "projects", len(projects))
	}

	// A Temporal retry sends exactly the prompts the failed attempt sent. There
	// is deliberately no "your last response was cut off" reminder: the
	// failures that reach a retry are dropped connections, idle/stall
	// timeouts and provider errors, none of which the model caused or can fix
	// by changing its answer. A turn that genuinely hits max_tokens finishes
	// successfully and is never retried here. Rewriting the system prompt on
	// retry also changed the first, cached system block, so every retry paid
	// for a full prompt-cache miss on top of the failure.

	// Initialize in-memory state for collecting response data
	streamState := &streamProcessingState{
		blockStates:       NewBlockStreamState(),
		textParts:         []string{},
		thinkingParts:     []string{},
		thinkingSignature: "",
		toolCalls:         []message.ToolCall{},
		tokenCount:        0,
		workingDir:        workingDir,
		messageID:         rtx.AssistantMessageID,
		live:              rtx.LiveTranscript,
	}

	// Setup cancellation context
	// Temporal's signal-based activity cancellation (workflow.WithCancel + CancelFunc)
	// propagates cancellation through the context when the workflow is paused/cancelled.
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	// What the provider says about this account's limits lands under THIS
	// account, not whichever the process last used.
	streamCtx = a.routing.observe(streamCtx, chat.UserID, resolved.Account)

	// Build prefix messages that appear before conversation history:
	// 1. Memory (reliant.md) — global/project context
	// 2. Recommended skill bodies from active preset(s)
	// These are NOT saved to DB — re-injected each turn so the Anthropic
	// cache handles deduplication.
	var prefix []message.Message
	// This excludes only automatic memory injection, not bootstrap prompts,
	// history, explicit skills/messages or tool access. An inherited exclusion
	// cannot be undone by this call's default/false value.
	excludeAmbientMemory := chat.GeneralChat || rtx.ExcludeAmbientMemory || args.GetExcludeAmbientMemory()
	var memoryContent string
	if !excludeAmbientMemory {
		memoryContent = formatStoredMemories(projectCfg)
	} else if projectCfg != nil {
		// The sandbox capability note shares the memory block historically,
		// but is harness guidance, not user memory. Keep it under exclusion.
		memoryContent = daemonRuntimeLimitationNote(projectCfg.DaemonRuntimeType)
	}
	if memoryContent != "" {
		prefix = append(prefix, message.Message{
			Role:  message.System,
			Parts: []message.ContentPart{message.TextContent{Text: memoryContent}},
		})
	}
	// Per-repo memory: eagerly inject sub-repo reliant.md content from the
	// config snapshot, within a share of this model's window (see
	// repoMemoryBudgetFraction). Sorted by repo name for prefix-cache
	// stability. When the memories are large, only the repos this thread
	// works in are sent in full and the rest are indexed
	// (formatScopedRepoMemoryMessages).
	if !excludeAmbientMemory && projectCfg != nil && len(projectCfg.RepoMemories) > 0 {
		budget := repoMemoryBudgetChars(ceiling)
		var full []string // nil: every repo memory in full
		if indexesRepoMemories(projectCfg.RepoMemories) {
			keys := make([]string, 0, len(projectCfg.RepoMemories))
			for k := range projectCfg.RepoMemories {
				keys = append(keys, k)
			}
			full = a.fullMemoryRepos(ctx, chat.ID, thread, reposWorkedIn(history, keys, repos, projectPath, checkoutPath, workingDir))
		}
		memMsgs, omitted := formatScopedRepoMemoryMessages(projectCfg.RepoMemories, full, budget)
		if len(memMsgs) > 0 {
			prefix = append(prefix, memMsgs...)
		}
		if len(omitted) > 0 {
			repoMemoryOmissions.warn(chat.ProjectID, omitted, budget)
		}
	}
	// Core memory (L1): the facts Reliant remembers for this person, project
	// and org, after the rule files and under the same exclusion. It is
	// chosen once per context window, so these bytes do not change between
	// the window's turns and the prompt cache holds.
	if !excludeAmbientMemory {
		if core := a.coreMemoryMessage(ctx, chat, thread, rtx, ceiling); core != nil {
			prefix = append(prefix, *core)
		}
	}
	if len(prefix) > 0 {
		history = append(prefix, history...)
	}

	// Preloaded skills for THIS call_llm node, declared on args.skills (the
	// unified skill param — presets feed it through their own `skills` param, and
	// a node can also declare it directly for per-phase preloading). The resolved
	// skills are seeded as ONE user turn that reproduces each body verbatim under
	// an explicit harness attribution, where the body is byte-identical to the
	// agent loading the skill by hand (tools.LoadSkillForInjection reuses the
	// skill tool's own resolver). The model reads a preloaded skill as something
	// the harness handed it, NOT as a tool call it made — see
	// preloadedSkillsPreamble for the run that made that distinction load-bearing.
	// The turn is EPHEMERAL — re-seeded each turn, never persisted, so the
	// Anthropic prompt cache dedups the repeated prefix.
	//
	// The seed is spliced in immediately AFTER the first user turn in history, so
	// it sits next to the brief that named the skills. The requested-vs-injected
	// counts are logged whenever skills were requested (even when zero resolve) so
	// a silent no-op — a path that doesn't resolve against the catalog, or a
	// skills arg that never resolved from CEL to a literal — shows up in the logs
	// instead of looking like the agent simply chose to load the same skills by
	// hand.
	requestedSkills := model.CelStringListValue(args.GetSkills())
	if chat.GeneralChat {
		requestedSkills = nil
	}
	// In a forge project, an agent that preloads skills and writes files also
	// gets forge's own start-here skill — see withForgeStartHere for the rule
	// and why.
	var harnessSkills []string
	if projectCfg != nil {
		requestedSkills, harnessSkills = withForgeStartHere(requestedSkills, projectCfg.Skills, offersFileWrites(availableTools))
	}
	if len(requestedSkills) > 0 {
		seededMsgs, injectedSkills, oversizedSkills, missingSkills := buildSeededSkillMessages(projectCfg, requestedSkills)
		catalogSize := 0
		snapshotSynced := false
		if projectCfg != nil {
			catalogSize = len(projectCfg.Skills)
			snapshotSynced = projectCfg.SnapshotSynced
		}
		// Retryable only while no daemon has pushed a snapshot — see
		// preloadSkillMissError, which is where that split lives and is tested.
		if err := preloadSkillMissError(snapshotSynced, catalogSize, requestedSkills, missingSkills); err != nil {
			return nil, err
		}
		if len(missingSkills) > 0 {
			activity.GetLogger(ctx).Warn("[CallLLM] Preloaded skills do not exist in this project's catalog",
				"chatID", chat.ID,
				"missing", missingSkills,
				"requested", len(requestedSkills),
				"catalogSize", catalogSize)
		}
		if len(seededMsgs) > 0 {
			history = insertSeededMessagesAfterFirstUserTurn(history, seededMsgs)
		}
		activity.GetLogger(ctx).Debug("[CallLLM] Preload skills",
			"chatID", chat.ID,
			"requested", len(requestedSkills),
			"injected", len(injectedSkills),
			"skills", requestedSkills,
			"harnessAdded", harnessSkills,
			"catalogSize", catalogSize)
		// Oversize skills degrade every turn that preloads them, so they are
		// surfaced as a warning rather than folded into the info line.
		if len(oversizedSkills) > 0 {
			activity.GetLogger(ctx).Warn("[CallLLM] Preloaded skills exceed delivery budget and were truncated",
				"chatID", chat.ID,
				"skills", oversizedSkills,
				"budgetBytes", tools.MaxSkillBodySize)
		}
	}

	// Append injected messages to history (for ad-hoc LLM calls like filtering)
	if len(args.GetMessages()) > 0 {
		for _, msg := range args.GetMessages() {
			injectedMsg := message.Message{
				Role: message.MessageRole(msg.GetRole()),
			}
			if msg.GetContent() != "" {
				injectedMsg.Parts = []message.ContentPart{message.TextContent{Text: msg.GetContent()}}
			}
			if msg.GetToolResult() != nil {
				tr := msg.GetToolResult()
				injectedMsg.Parts = append(injectedMsg.Parts, message.ToolResult{
					ToolCallID: tr.GetToolCallId(),
					Name:       tr.GetName(),
					Content:    tr.GetContent(),
					IsError:    tr.GetIsError(),
				})
			}
			// ToolCalls for assistant messages (e.g., showing what tools were requested)
			for _, tc := range msg.GetToolCalls() {
				injectedMsg.Parts = append(injectedMsg.Parts, message.ToolCall{
					ID:    tc.GetId(),
					Name:  tc.GetName(),
					Input: tc.GetInput(),
				})
			}
			history = append(history, injectedMsg)
		}
		activity.GetLogger(ctx).Debug("[CallLLM] Appended injected messages",
			"count", len(args.GetMessages()))
	}

	// A loop resumed mid-work, or a turn re-dispatched after a pause cut it
	// off, with nothing new to read: continue the cut-off turn rather than
	// yield it as the agent's last word (resumeCutOffTurn). A turn the
	// harness asked to continue (truncated, or a premature stop) carries its
	// own hidden nudge instead (call_llm_continuation.go).
	if continuation != "" {
		nudge, err := a.continuationNudge(ctx, rtx, chat.ID, thread, continuation)
		if err != nil {
			return nil, err
		}
		history = appendContinuationNudge(history, nudge)
	} else if !model.CelBoolValue(args.GetContinueTurn()) && continuesCutOffTurn(rtx, history) {
		history = append(history, a.resumeCutOffTurn(ctx, rtx, chat.ID, thread))
	}
	// The request as the thread holds it, nudges and their Hidden flag
	// included, for planContinuation's counts after the turn.
	continuationHistory := history

	if err := validateToolNamesForLLMRequest(availableTools); err != nil {
		activity.GetLogger(ctx).Error("[CallLLM] Tool name invariant violation before LLM request",
			"chatID", chat.ID,
			"thread", thread,
			"error", err,
			"toolNames", summarizeToolNamesForLogging(availableTools))
		return nil, fmt.Errorf("tool name invariant violation: %w", err)
	}

	// Standard pre-request history transforms (shared with Compact):
	// flatten tool blocks when the request carries no tools, trim to fit the
	// context window, and normalize roles for API compatibility. The trim
	// backstop threshold scales with the prompt ceiling, matching the
	// compaction trigger above.
	// Reasoning another account of the same provider produced is unverifiable
	// here (Codex/OpenAI envelopes are organisation-bound): drop it before the
	// request rather than learn that from a 400.
	history = stripForeignReasoning(history, models.DriverID(resolved.ProviderDriver), accountID)
	// Snapshot before the trim, so a request the provider refuses as too long
	// can be resent trimmed further (contextOverflowRecovery).
	overflowRecovery := newContextOverflowRecovery(chat.ID, resolved.ProviderDriver, resolvedModelID, history, systemPrompts, availableTools, ceiling)
	history = overflowRecovery.sending(prepareHistoryForLLM(chat.ID, history, systemPrompts, availableTools, ceiling))

	toolNameDebug := summarizeToolNamesForLogging(availableTools)
	activity.GetLogger(ctx).Debug("[CallLLM] Starting stream",
		"chatID", chat.ID,
		"thread", thread,
		"contextSequence", rtx.ContextSequence,
		"historyMessages", len(history),
		"systemPrompts", len(systemPrompts),
		"tools", len(availableTools),
		"toolNames", toolNameDebug,
	)

	// An assistant-tailed history means this turn has nothing to send.
	//
	// The mailbox drain ran before the history read, so by this point every
	// queued message is already folded in. If the last message is STILL the
	// assistant's, there is no new input to respond to — the previous turn
	// already had the last word. That is a complete turn, not a failure.
	//
	// This used to return an error, and that error is what bricked chats. The
	// retry ladder re-runs CallLLM, the tail is unchanged, and it fails
	// identically every time: the thread can never advance again, and no user
	// action recovers it. Yielding instead ends the turn cleanly — the agent
	// loop sees no tool calls and no pending inbox, exits, and hands control
	// back to the user, whose next message becomes the new tail. A thread
	// already carrying this shape heals on its next turn.
	//
	// Logged at ERROR because reaching here is still a bug upstream (see
	// below for the real causes); it must stay greppable rather than being
	// silently absorbed. What changes is that the chat survives it — except
	// on a SPECULATIVE turn, where it is the expected answer and logged at
	// INFO: the loop-exit gate re-entered on a hint (a wake, or a background
	// spawn's report, counted after the previous turn began) without knowing
	// whether that turn had already read what it was for. See
	// logAssistantTailYield.
	//
	// The one exception is a turn the provider PAUSED (stop_reason
	// "incomplete"): it ended with the assistant on purpose and expects the
	// conversation handed back so the model can carry on. The loop that saw
	// that says so with continue_turn, and only then is an assistant tail the
	// expected shape rather than a bug.
	continueTurn := model.CelBoolValue(args.GetContinueTurn()) || continuation != ""
	if len(history) > 0 && continueTurn && history[len(history)-1].Role == message.Assistant {
		activity.GetLogger(ctx).Info("[CallLLM] Continuing a paused turn — history ends with the assistant by design",
			"chatID", chat.ID,
			"thread", thread,
			"lastMsgID", history[len(history)-1].ID,
		)
	}
	if len(history) > 0 && !continueTurn {
		lastMsg := history[len(history)-1]
		if lastMsg.Role == message.Assistant {
			logAssistantTailYield(activity.GetLogger(ctx), rtx.SpeculativeTurn, chat.ID, thread, lastMsg, len(history))
			return &reliantv1.CallLLMOutput{
				Message: &reliantv1.MessageOutput{Role: "assistant", Text: ""},
				// No tool calls and (set by the caller from a real mailbox
				// probe) no pending inbox: both agent loops exit on this.
				CompactionThreshold: effectiveCompactionThreshold,
				Model:               resolvedModelID,
				ThinkingLevel:       string(resolved.ThinkingLevel),
				MessageId:           streamState.messageID,
				// Yielding without calling the provider IS a finished turn —
				// the previous turn already had the last word. Saying "done"
				// keeps every loop exiting rather than treating the yield as
				// trouble worth retrying, which would spin against an
				// unchanged history.
				StopReason:   stopreason.Done,
				FinishReason: string(message.FinishReasonEndTurn),
			}, nil
		}
	}

	// Delta identity: open the stream with a message_start carrying the
	// pre-allocated id. A retry re-streams under the same id, and this marker
	// tells consumers to reset any partially rendered blocks for it.
	if streamState.messageID != "" {
		a.writeStreamingDelta(ctx, chat.ID, "message_start", map[string]interface{}{
			"thread": thread,
			"role":   "assistant",
			"model":  resolvedModelID,
		}, streamState)
	}

	// Fingerprint exactly what is about to be sent, and diff it against this
	// thread's previous request. Logged on the Usage line below, so a turn that
	// rewrote most of its prompt into the cache names the section that moved.
	shape := computePromptShape(resolvedModelID, systemPrompts, history, availableTools)
	shape.mcpToolsSource = mcpSource
	shapeDiff := callLLMShapes.observe(chat.ID+"|"+thread, shape)

	// Stream response with cancellation support. The transport reports on
	// liveness what it reads inside an open content block: the keepalives,
	// which the progress guard below needs, and every frame, which the
	// first-token guard needs. No driver event carries either.
	llmCallStart := time.Now()
	streamState.retries = newDriverRetries()
	liveness := llm.NewStreamLiveness()
	eventChan := driver.StreamResponse(streamState.retries.watch(llm.WithStreamLiveness(streamCtx, liveness)), systemPrompts, history, availableTools)
	var streamErr error
	streamInterrupted := false
	// driverErrored is set when the driver itself reported the failure, as
	// opposed to a cancel, a deadline or the progress guard cutting the turn.
	driverErrored := false

	// Progress guard, armed above the transport. The idle and content-stall
	// timers in internal/llm watch bytes, so neither can see a driver that
	// stopped emitting events after its bytes arrived; that shape previously
	// ran to an outer deadline and settled as a successful empty turn.
	//
	// Reset on every event below, so it measures the gap BETWEEN events rather
	// than the stream's total duration.
	progressTimeout := llm.StreamProgressTimeout()
	progressTimer := time.NewTimer(progressTimeout)
	defer progressTimer.Stop()
	resetProgressTimer := func() {
		if !progressTimer.Stop() {
			select {
			case <-progressTimer.C:
			default:
			}
		}
		progressTimer.Reset(progressTimeout)
	}

	// First-token guard: the progress guard measures the gap between events,
	// so a stream trickling non-output events never trips it. This one bounds
	// the total time to the first output token (see ErrStreamFirstTokenTimeout
	// and firstTokenGuard for the one exception, a block being generated
	// without output).
	firstToken := newFirstTokenGuard(llm.StreamFirstTokenTimeout(), llm.StreamIdleTimeout(), llm.StreamFirstTokenHoldCap(), a.firstTokenNow)
	defer firstToken.stop()
	holdLogged := false
	cutForFirstToken := func() {
		// What the stream did send, by name and count and never its content:
		// without it a cut cannot say why the stream was not held.
		frames, lastFrame := liveness.Frames()
		activity.GetLogger(ctx).Warn("[CallLLM] Stream produced no output token; cutting the turn for retry",
			"chatID", chat.ID,
			"thread", thread,
			"provider", resolved.ProviderDriver,
			"model", resolvedModelID,
			"firstTokenTimeout", firstToken.timeout,
			"heldOnKeepalives", firstToken.held,
			"frames", frames,
			"lastFrame", lastFrame,
			"elapsed", time.Since(llmCallStart))
		streamErr = llm.ErrStreamFirstTokenTimeout
		cancelStream()
	}

streamLoop:
	for {
		// Events the provider has already handed us are part of this turn, even
		// though it is ending. Go's select picks at random among ready cases, so
		// without this the cancel branch can win while text is still buffered and
		// the partial is silently dropped — the interrupted turn then settles
		// with an empty response_text and the user loses output they watched
		// stream in.
		select {
		case event, ok := <-eventChan:
			if ok {
				resetProgressTimer()
				// A continuously ready channel never reaches the select
				// below, so the deadline is checked here too: framing
				// events alone must not hold the stream open past it, and
				// an output token queued after it does not disarm it.
				if firstToken.admit(event, liveness) {
					cutForFirstToken()
					break streamLoop
				}
				if err := a.processStreamEvent(ctx, chat.ID, thread, event, streamState); err != nil {
					// A request refused as too long is resent smaller.
					next, failed := overflowRecovery.resend(llm.WithStreamLiveness(streamCtx, liveness), driver, eventChan, err, streamState)
					if next != nil {
						eventChan = next
						continue
					}
					streamErr = failed
					driverErrored = true
					break streamLoop
				}
				continue
			}
		default:
		}

		select {
		case <-streamCtx.Done():
			// A DEADLINE is not a user decision. Treating every context expiry
			// as an interrupt made an expired Temporal activity deadline settle
			// as a successful empty turn: streamInterrupted skips the error
			// reporting below, and the agent loop reads "no output, no error"
			// as the model being finished. Only a real cancellation is an
			// interrupt; a deadline has to fail so the turn is retried.
			deadlineExpired := errors.Is(streamCtx.Err(), context.DeadlineExceeded)

			activity.GetLogger(ctx).Info("[CallLLM] Streaming cancelled",
				"chatID", chat.ID,
				"reason", streamCtx.Err())

			// Notify UI that streaming stopped. A deadline is not something the
			// user did, so do not report it to them as their own cancellation.
			cancelReason := "user_cancelled"
			if deadlineExpired {
				cancelReason = "deadline_exceeded"
			}
			// Use the original ctx (not streamCtx) since streamCtx is already cancelled
			a.writeStreamingDelta(ctx, chat.ID, "stream_cancelled", map[string]interface{}{
				"reason": cancelReason,
				"thread": thread,
			}, streamState)

			if deadlineExpired {
				streamErr = fmt.Errorf("streaming deadline exceeded: %w", streamCtx.Err())
				break streamLoop
			}

			streamErr = errors.New("streaming cancelled by user")
			streamInterrupted = true
			break streamLoop

		case <-progressTimer.C:
			// No event for the whole progress window — but a redacted
			// thinking block produces none until it ends, and may legitimately
			// run past this window. If the transport has been reading
			// keepalives inside an open block, the driver's goroutine is alive
			// and the provider is mid-block; the transport's own mid-block
			// deadline bounds that, so wait out the rest of the window from
			// the last keepalive instead of cutting a working turn.
			if sinceKeepalive, ok := liveness.Since(); ok && sinceKeepalive < progressTimeout {
				progressTimer.Reset(progressTimeout - sinceKeepalive)
				continue
			}
			// Not an interrupt: the turn failed and must be retried, so
			// streamInterrupted stays false and the error surfaces below.
			frames, lastFrame := liveness.Frames()
			activity.GetLogger(ctx).Warn("[CallLLM] Stream produced no events; cutting the turn for retry",
				"chatID", chat.ID,
				"thread", thread,
				"provider", resolved.ProviderDriver,
				"model", resolvedModelID,
				"progressTimeout", progressTimeout,
				"frames", frames,
				"lastFrame", lastFrame)
			streamErr = llm.ErrStreamProgressTimeout
			cancelStream()
			break streamLoop

		case <-firstToken.C():
			// The deadline, or the end of a hold (see firstTokenGuard for
			// the rule).
			if !firstToken.fire(liveness) {
				if firstToken.held && !holdLogged {
					holdLogged = true
					frames, lastFrame := liveness.Frames()
					activity.GetLogger(ctx).Info("[CallLLM] No output token yet, but a content block is open and streaming; holding the turn",
						"chatID", chat.ID,
						"thread", thread,
						"provider", resolved.ProviderDriver,
						"model", resolvedModelID,
						"frames", frames,
						"lastFrame", lastFrame)
				}
				continue
			}
			cutForFirstToken()
			break streamLoop

		case event, ok := <-eventChan:
			if !ok {
				if streamCtx.Err() != nil {
					activity.GetLogger(ctx).Info("[CallLLM] Streaming cancelled as channel closed",
						"chatID", chat.ID,
						"reason", streamCtx.Err())
					a.writeStreamingDelta(ctx, chat.ID, "stream_cancelled", map[string]interface{}{
						"reason": "user_cancelled",
						"thread": thread,
					}, streamState)
					streamErr = errors.New("streaming cancelled by user")
					streamInterrupted = true
				}
				// Channel closed, stream complete
				break streamLoop
			}

			// An event arrived: the stream is progressing. Reset here as well
			// as in the drain above, or a healthy stream whose events all
			// arrive through this branch would trip the progress timer.
			resetProgressTimer()
			// Select picks at random among ready cases, so a busy event
			// channel can keep winning over a fired first-token timer; an
			// output token that arrives after it fired is late.
			if firstToken.admit(event, liveness) {
				cutForFirstToken()
				break streamLoop
			}

			// CRITICAL: Check for cancellation before processing each event
			// This is necessary because Go's select is non-deterministic, and when
			// events are continuously available, the Done() case may never be selected.
			// This check ensures we respond to cancellation within ~100ms even during
			// continuous streaming.
			select {
			case <-streamCtx.Done():
				activity.GetLogger(ctx).Info("[CallLLM] Streaming cancelled during event processing",
					"chatID", chat.ID,
					"reason", streamCtx.Err())
				a.writeStreamingDelta(ctx, chat.ID, "stream_cancelled", map[string]interface{}{
					"reason": "user_cancelled",
					"thread": thread,
				}, streamState)
				streamErr = errors.New("streaming cancelled by user")
				streamInterrupted = true
				break streamLoop
			default:
				// Not cancelled, continue processing
			}

			// Record heartbeat during streaming
			func() {
				defer func() {
					// Recover from panic if not in activity context
					_ = recover()
				}()
				activity.RecordHeartbeat(ctx, "streaming")
			}()

			// Process event through handler methods
			if err := a.processStreamEvent(ctx, chat.ID, thread, event, streamState); err != nil {
				// A request refused as too long is resent smaller.
				next, failed := overflowRecovery.resend(llm.WithStreamLiveness(streamCtx, liveness), driver, eventChan, err, streamState)
				if next != nil {
					eventChan = next
					continue
				}
				streamErr = failed
				driverErrored = true
				break streamLoop
			}
		}
	}

	if driverErrored {
		a.collectUsageAfterStreamError(eventChan, streamState)
	}
	// The request ends here: the bookkeeping below, and the ledger writes of
	// any request the driver retried, are not part of its latency.
	llmLatencyMs := streamState.retries.finish().Sub(llmCallStart).Milliseconds()

	// A cancelled stream closes the channel without a further event, so the
	// backoff marker would otherwise outlive the call that opened it and report a
	// dead thread as parked. Uses ctx, not streamCtx, which may already be dead.
	a.releaseProviderBackoff(ctx, thread, streamState)

	// Settle any tool call this stream opened and never finished. Runs on the
	// interrupt path only: a stream that ended normally has its outcomes
	// written by execute_tools. See cancelInFlightStreamingToolCalls for why
	// the server has to do this rather than leaving the client to infer it.
	if streamInterrupted {
		a.cancelInFlightStreamingToolCalls(ctx, chat.ID, thread, streamState)
	}

	usageErr := streamErr
	if streamInterrupted {
		usageErr = nil
	}
	a.recordLLMCallUsage(ctx, chat, usageProvider(resolved, driver), resolvedModelID, resolved, llmLatencyMs, streamState.usage, streamState.upstreamRequestID, streamErr, streamInterrupted, streamState.retries)
	a.logLLMUsage(ctx, chat, driver, llmLatencyMs, streamState.usage, usageErr, resolved.CacheTTL, shape, shapeDiff)
	a.trackLLMCallCompleted(ctx, chat, driver, rtx.WorkflowID, rtx.StepID, llmLatencyMs, streamState.usage, usageErr)

	if streamState.upstreamRequestID != "" || streamState.upstreamProxymanID != "" {
		activity.GetLogger(ctx).Info("[CallLLM] Upstream correlation",
			"chatID", chat.ID,
			"thread", thread,
			"x_oai_request_id", streamState.upstreamRequestID,
			"x_proxyman_id", streamState.upstreamProxymanID)
	}

	// Handle stream error. A user/thread interrupt is not a failed LLM turn: it
	// deliberately stops the stream at the partial output already shown to the
	// user, then lets the workflow persist that partial assistant message and run
	// one more mailbox-draining turn. Provider errors still fail normally.
	if streamErr != nil && !streamInterrupted {
		// A content stall is the one stream failure whose cause the user can
		// act on, and the one they cannot diagnose from the chat: the
		// provider returned 200 and then sent keepalives and nothing else,
		// which historically presented as a chat that stayed active for half
		// an hour with no output and no error. Name the model and provider and
		// say what it means; the error also carries its own retry schedule
		// (see streamStalledError). The marker survives Temporal's error
		// stringification so the chat UI can route on it; see
		// internal/chatmarkers.
		var stall *llm.StreamStallError
		if errors.As(streamErr, &stall) {
			stalled := newStreamStalledError(ctx, stall, resolved.ProviderDriver, resolvedModelID)
			retryDelay, retry := stalled.RetryAfter()
			activity.GetLogger(ctx).Warn("[CallLLM] Provider streamed only keepalives; cutting the turn",
				"chatID", chat.ID,
				"thread", thread,
				"provider", resolved.ProviderDriver,
				"model", resolvedModelID,
				"phase", stall.Phase,
				"stallTimeout", stall.Timeout,
				"attempt", stalled.attempt,
				"retry", retry,
				"retryDelay", retryDelay)
			return nil, stalled
		}
		// Malformed model output (Gemini's MALFORMED_FUNCTION_CALL and kin)
		// is retried once, by the error's own schedule; see
		// malformedOutputError.
		if errors.Is(streamErr, drivererrors.ErrMalformedModelOutput) {
			malformed := newMalformedOutputError(ctx, streamErr, resolved.ProviderDriver, resolvedModelID)
			_, retry := malformed.RetryAfter()
			activity.GetLogger(ctx).Warn("[CallLLM] Provider reported malformed model output",
				"chatID", chat.ID, "thread", thread, "provider", resolved.ProviderDriver,
				"model", resolvedModelID, "attempt", malformed.attempt, "retry", retry, "error", streamErr)
			return nil, malformed
		}
		failedCall := usageLimitContext{
			Scope: llmCallSpec{UserID: chat.UserID, OrgID: chatOrgID(chat), Attended: who.attended, UnattendedAnySource: who.anySource, Collaborator: who.collaborator}.scope(), ThreadID: thread, Driver: models.DriverID(resolved.ProviderDriver),
			ModelID: definitionID(resolved.Definition), Account: resolved.Account, Policy: rtx.Failover,
			ChatID: chat.ID, Plan: resolved.plan,
		}
		return nil, a.routing.providerFailure(ctx, streamErr, failedCall)
	}

	// A heartbeat RPC that merely timed out is NOT an instruction to stop.
	//
	// The SDK gives each heartbeat a deadline equal to the throttle interval,
	// floored at minRPCTimeout=1s, and cancels the activity context on ANY
	// retryable heartbeat error — context.DeadlineExceeded converts to
	// codes.Unknown, which is in that set. So one slow round trip to the
	// Temporal server kills a healthy stream, and it arrives here looking
	// exactly like a user interrupt: streamCtx.Done() with "context canceled".
	//
	// ActivityWrapper.spuriousHeartbeatCancel exists precisely to absorb this
	// and convert it to a retry, but it only runs when the activity returns an
	// ERROR. Treating the cancel as an interrupt returns success, so the guard
	// was skipped, the turn settled with zero tool calls, and the agent loop
	// read that as "the model is done". That is how chat 7da3935c's sub-agent
	// was killed 1.75s into a stream — two edits in — and reported to its
	// parent as a clean finish. Three activities across two unrelated chats
	// were cancelled inside 2.6s that afternoon, which is the signature of a
	// briefly slow server rather than anything those turns did.
	//
	// Failing here hands the decision back to the wrapper, which recognises the
	// spurious cancel and returns a retryable HeartbeatCancel — so the turn is
	// re-dispatched and the work continues, instead of being silently dropped.
	//
	// A REAL cancel is unaffected: it carries a CanceledError cause (or
	// ErrActivityPaused / ErrActivityReset), which spuriousHeartbeatCancel
	// explicitly excludes, so pause and thread-interrupt keep their existing
	// persist-the-partial-and-drain behavior on the path above.
	if streamInterrupted && heartbeatKilledStream(ctx) {
		activity.GetLogger(ctx).Warn(
			"[CallLLM] Stream cancelled by a failed heartbeat RPC, not by a real interrupt — "+
				"failing the turn so it is retried rather than reported as a completed turn",
			"chatID", chat.ID,
			"thread", thread,
			"cause", context.Cause(ctx),
			"responseChars", len(strings.Join(streamState.textParts, "")),
			"toolCalls", len(streamState.toolCalls),
		)
		return nil, fmt.Errorf("heartbeat RPC cancelled the LLM stream: %w", context.Cause(ctx))
	}

	// The same holds for the worker going away under the turn: a rollout or a
	// hot reload is not the user asking the agent to stop. ActivityWrapper
	// cancels every in-flight activity the moment the worker begins stopping
	// (cancelForWorkerStop, a plain cancel with no cause), so the stream
	// arrives here looking like an interrupt. Treated as one, the partial was
	// persisted as the turn's final answer and the activity returned success,
	// which skipped the wrapper's WorkerShutdown retry: the loop then
	// re-entered on a history that ended with that partial and yielded it as
	// the agent's last word ("History ends with an assistant message after
	// the mailbox drain", every prod event of which landed within seconds of
	// a worker stop; chat 84e0a94f's sub-agent handed its parent a truncated
	// answer that way). Failing here lets the wrapper rewrite the error to a
	// retryable WorkerShutdown, and the next worker re-streams the turn under
	// the same pre-allocated message id.
	if streamInterrupted && workerStopKilledStream(ctx) {
		activity.GetLogger(ctx).Info(
			"[CallLLM] Stream cancelled because the worker is stopping, not by a real interrupt — "+
				"failing the turn so the next worker retries it",
			"chatID", chat.ID,
			"thread", thread,
			"responseChars", len(strings.Join(streamState.textParts, "")),
			"toolCalls", len(streamState.toolCalls),
		)
		return nil, fmt.Errorf("worker stopped during the LLM stream: %w", context.Cause(ctx))
	}

	// The provider served the turn, so a chat that was returning to it is back.
	if !streamInterrupted {
		a.announceReturn(ctx, chat, thread, rtx, resolved)
	}

	// Combine all text parts
	responseText := strings.Join(streamState.textParts, "")

	// Combine all thinking parts
	thinkingText := strings.Join(streamState.thinkingParts, "")

	// Thinking is the ONLY output field whose loss is silent: an empty
	// CallLLMOutput.Thinking is indistinguishable (proto3 omits zero values,
	// and step_executor backfills the key with an empty map) from "this turn
	// did not think". Downstream that means no thinking block is persisted and
	// none is replayed next turn, which breaks the provider's cached prefix.
	// Log what actually reached the output boundary so a future regression is
	// one grep rather than another packet capture.
	// toolCallSignatures counts the same way for tool-call thought signatures,
	// which Gemini 3.x requires echoed back on the next request and which went
	// missing silently for exactly the same reason.
	toolCallSignatures := 0
	for _, tc := range streamState.toolCalls {
		if tc.ThoughtSignature != "" {
			toolCallSignatures++
		}
	}
	activity.GetLogger(ctx).Debug("[CallLLM] Thinking captured",
		"chatID", chat.ID,
		"thread", thread,
		"thinkingLen", len(thinkingText),
		"signatureLen", len(streamState.thinkingSignature),
		"thinkingParts", len(streamState.thinkingParts),
		"toolCalls", len(streamState.toolCalls),
		"toolCallSignatures", toolCallSignatures,
	)

	toolCalls := streamState.toolCalls

	// A completed turn that produced NOTHING must not pass for a normal turn.
	//
	// No text, no thinking, no tool calls means SaveMessage refuses the row —
	// correctly, since a blockless assistant row poisons every later turn of
	// the thread — the step executor logs that refusal and carries on, the
	// agent loop sees no tool calls and exits, and the workflow reports
	// success. Every link behaves as designed and the user is left with a chat
	// that stopped mid-task: nothing on screen, nothing in the transcript, no
	// error anywhere they can see.
	//
	// Measured: chat 58cc003f "Website Review And Analysis", one tool round in.
	// The provider answered the next turn with stop_reason "refusal" and zero
	// content blocks, and the chat died silently at 23:27:31.
	//
	// So say so, as an error. It goes to chat_updates in the shape
	// WorkflowErrorMessage.tsx renders — a headline from error_summary and the
	// detail one click away — which is the surface that already exists for
	// "this run hit something you should know about". A fabricated assistant
	// message would be the wrong surface twice over: the model did not say it,
	// and saying it would put words in the provider's history for every
	// following turn.
	//
	// The explanation still reaches ResponseText, because a spawned agent's
	// response_text IS the tool result its parent reads — an empty one tells
	// the parent nothing, and the parent has no other way to learn the child
	// was refused.
	//
	// Interrupts are excluded deliberately. A stream the user cancelled before
	// it produced anything is a turn they chose not to have, and
	// persistInterruptedTurn already declines to write a row for it; reporting
	// it as an error would flag the user's own cancel as a failure.
	contentFreeExplanation, contentFree := contentFreeTurnExplanation(
		streamInterrupted, responseText, thinkingText,
		streamState.thinkingSignature, streamState.redactedThinking,
		len(toolCalls), streamState.finishReason,
	)
	if contentFree {
		a.reportContentFreeTurn(ctx, chat.ID, thread, rtx, streamState.finishReason, contentFreeExplanation)
	}

	protoCalls := messageToolCallsToProto(toolCalls)
	if folder != nil {
		for _, call := range protoCalls {
			call.AdvertisedGroupFolder = folder.path
		}
	}
	output := &reliantv1.CallLLMOutput{
		// What this turn may call and load. Recorded in history so the
		// execute_tools that runs these tool calls — on whichever worker —
		// enforces exactly what the model was shown, spawn presets included.
		Capabilities:       caps.Proto(),
		ResponseText:       responseText,
		ToolCalls:          protoCalls,
		TokenCount:         int32(streamState.tokenCount),
		Cost:               streamState.cost,
		UpstreamRequestId:  streamState.upstreamRequestID,
		UpstreamProxymanId: streamState.upstreamProxymanID,
		// Why this turn ended — the one field a loop's while-condition reads.
		// Zero tool calls is ambiguous on its own: a finished turn, a
		// truncated one, a cut stream and a paused one all look identical, so
		// the reason is carried explicitly.
		//
		// streamInterrupted makes it "interrupted", which keeps an agent loop
		// going after an involuntary abort. A spawned agent killed mid-edit
		// used to read as finished (chat 7da3935c, thread 5e3fe370: cancelled
		// 1.75s in with two edits applied, reported to its parent as a clean
		// completion). It cannot wedge: it is recomputed from each turn's own
		// stream, so the first turn that streams to completion clears it. It
		// is set for a user/thread interrupt too, deliberately — an interrupt
		// is specified to persist the partial and take one more
		// mailbox-draining turn, and re-entering is what that turn IS.
		StopReason: stopreason.Derive(stopreason.Turn{
			FinishReason: streamState.finishReason,
			ToolCalls:    len(toolCalls),
			Interrupted:  streamInterrupted,
			ProducedText: strings.TrimSpace(responseText) != "",
		}),
		FinishReason: string(streamState.finishReason),
		Thinking: &reliantv1.ThinkingOutput{
			Content:   thinkingText,
			Signature: streamState.thinkingSignature,
			Redacted:  streamState.redactedThinking,
		},
		Message: &reliantv1.MessageOutput{
			Role: "assistant",
			Text: responseText,
			// Carried so save_message can persist it onto the text block and
			// the next turn can resend it — see llm.DriverResponse.Phase.
			Phase: streamState.phase,
		},
		// Deliberately NOT set from streamInterrupted.
		//
		// It used to be, and that is the bug that wedged chats. An interrupt
		// wants one more mailbox-draining turn, but "was interrupted" is not
		// evidence that anything is queued: interrupting with an empty mailbox
		// set this true, the loop re-entered CallLLM, the drain delivered
		// nothing, and history still ended with the partial assistant message.
		//
		// pending_inbox now means exactly one thing — a real queued message
		// exists and the next turn will deliver it — so re-entering CallLLM
		// genuinely ends history with a USER message. executeCore sets it from
		// the mailbox probe. The interrupt case is not lost: an interrupt is
		// only ever issued against a thread that has something queued (see
		// specs/thread-interrupt.md — the UI offers it only from the queued
		// strip), so the probe finds that row and returns the same true.
		//
		// Interrupt's OWN wake-up does not depend on this flag either: the
		// enqueue rings the doorbell signal (notifyThreadWake), and a
		// row that outlives every turn is swept by the reconciler's
		// resolveOrphanedAgentMessages. See the probe in executeCore for the
		// residual microsecond race and why it is closed there, not here.
		PendingInbox:        false,
		CompactionThreshold: effectiveCompactionThreshold,
		Model:               resolvedModelID,
		ThinkingLevel:       string(resolved.ThinkingLevel),
		ProviderAccountId:   accountID,
		MessageId:           streamState.messageID,
		LastStreamSeq:       streamState.streamSeq,
		GroupFolder:         folderStatement,
	}

	// The explanation goes to ResponseText and NOT to Message.Text. That split
	// is the whole point: ResponseText is what a parent reads back from a
	// spawned agent, while Message.Text is what gets persisted as something the
	// assistant said. Nothing was said, so nothing is persisted — the empty
	// Message.Text also means the inline save_message declines the write rather
	// than failing it.
	if contentFree {
		output.ResponseText = contentFreeExplanation
	}

	// Whether the harness continues this turn (a truncation, or a premature
	// Responses stop): the loop hands it back as the next call's continuation.
	output.Continuation = planContinuation(output.StopReason, streamState.prematureStop, continuation, continuationHistory)
	logContinuationPlan(ctx, chat.ID, thread, output.StopReason, streamState.prematureStop, continuation, output.Continuation)

	// When a response_tool is configured, the LLM returns structured data as a
	// tool call rather than text. Extract the response tool's input into
	// ResponseData (structured) and ResponseText (raw JSON string) so consumers
	// can use whichever form they need.
	if rt := args.GetResponseTool(); rt != nil {
		rtName := model.CelStringValue(rt.GetName())
		for _, tc := range toolCalls {
			if tc.Name == rtName {
				output.ResponseText = tc.Input
				output.Message.Text = tc.Input
				var parsed map[string]interface{}
				if err := json.Unmarshal([]byte(tc.Input), &parsed); err == nil {
					if s, err := structpb.NewStruct(parsed); err == nil {
						output.ResponseData = s
					}
				}
				break
			}
		}
	}

	return output, nil
}

// toolRequest is what one turn's tool resolution is decided from, besides the
// chat, its project and its daemon: the node's declaration and the runtime
// facts the workflow handed this activity.
type toolRequest struct {
	Preloaded        []string // tools_config.preloaded_tools
	Loadable         []string // tools_config.loadable_tools
	Permission       string   // resolved tier, already capped to the parent's
	Thread           string   // the run the tools would execute in; integration availability is asked for it
	Grants           []string // load_tool grants recorded for this thread (rtx.ToolGrants)
	MailboxReachable bool
	CanSpawnChildren bool
	SpawnDepthMaxed  bool // the agent's spawn depth reached tools.MaxSpawnDepth: it is offered no spawn
	SpawnPresets     []string
	ResponseTool     string
	Unattended       bool // rtx.Unattended: nobody is attending the run
	// ExcludeAmbientMemory is the thread's latched exclusion: the memory
	// tools are withheld.
	ExcludeAmbientMemory bool
	// NamedConnections are the connections the node names for its
	// integration tools (its `connections` argument): integration id to
	// connection id. A named integration is offered only while that
	// connection is usable (usableIntegrations).
	NamedConnections map[string]string
	// Withheld are tools this turn is not offered, preloaded or granted
	// earlier: the provider accounts cannot run them
	// (resolvedLLMCall.WithheldTools).
	Withheld []string
}

// availableToolsResult is a turn's resolved capability set and the tools
// instantiated from it.
type availableToolsResult struct {
	Tools            []tools.Tool
	Capabilities     *tools.Capabilities
	FailedMCPServers []string // Names of MCP servers that failed to load
	// MCPSource says where this turn's MCP tools came from: a live listing,
	// the last known good one (the machine could not answer), or nothing.
	MCPSource tools.MCPToolsSource
}

// toolNames is the name of every tool in a request's tool array.
func toolNames(toolsList []tools.Tool) []string {
	names := make([]string, 0, len(toolsList))
	for _, t := range toolsList {
		if t != nil {
			names = append(names, t.Name())
		}
	}
	return names
}

func scopedToolsFactoryForProject(baseFactory *tools.ToolsFactory, scopePath string) *tools.ToolsFactory {
	if baseFactory == nil {
		return nil
	}
	return baseFactory.WithMCPProjectPath(scopePath)
}

func summarizeToolNamesForLogging(availableTools []tools.Tool) []string {
	summaries := make([]string, 0, len(availableTools))
	for index, availableTool := range availableTools {
		if availableTool == nil {
			summaries = append(summaries, fmt.Sprintf("[%d] <nil>", index))
			continue
		}
		name := availableTool.Name()
		summary := fmt.Sprintf("[%d] %s (len=%d)", index, name, len(name))
		if strings.Contains(name, "::") || strings.Contains(name, "/") || len(name) > 64 {
			summary += " [suspicious]"
		}
		summaries = append(summaries, summary)
	}
	return summaries
}

func validateToolNamesForLLMRequest(availableTools []tools.Tool) error {
	for index, availableTool := range availableTools {
		if availableTool == nil {
			continue
		}
		toolName := availableTool.Name()
		if strings.Contains(toolName, "::") || strings.Contains(toolName, "/") {
			return fmt.Errorf("invalid tool name at index %d: %q contains forbidden scoped delimiters", index, toolName)
		}
		if len(toolName) > 64 {
			return fmt.Errorf("invalid tool name at index %d: %q exceeds max length 64", index, toolName)
		}
	}
	return nil
}

// getAvailableTools resolves this turn's capability set and instantiates the
// tools it offers: registry tools, connected MCP tools, and the structural
// tools (load_tool, spawn_status, spawn_send, spawn_stop). The caller appends
// the spawn and response tools, which the set already names.
//
// The set is computed by tools.ResolveCapabilities from durable inputs only —
// the node's declaration, the chat row, the grants the workflow recorded for
// this thread, and a re-discovery of MCP — so nothing here depends on which
// worker ran an earlier turn.
func (a *CallLLMActivity) getAvailableTools(ctx context.Context, chat *db.Chat, scopePath string, worktreeDaemonID string, projectCfg *cfgpkg.Config, req toolRequest) availableToolsResult {
	noMachine := chat != nil && chat.NoMachine

	logWarn := func(msg string, keyvals ...interface{}) {
		if !activity.IsActivity(ctx) {
			return
		}
		activity.GetLogger(ctx).Warn(msg, keyvals...)
	}
	logDebug := func(msg string, keyvals ...interface{}) {
		if !activity.IsActivity(ctx) {
			return
		}
		activity.GetLogger(ctx).Debug(msg, keyvals...)
	}

	projectScopedToolsFactory := scopedToolsFactoryForProject(a.toolsFactory, scopePath)
	if projectScopedToolsFactory != nil {
		// The shell tool's description must match the shell that will RUN
		// the command — the daemon's, which is routinely a different OS from
		// this worker's. Resolved from the daemon record here, at request
		// time, because this is where tool instances are constructed and the
		// last point at which the chat (and therefore its daemon) is still in
		// scope.
		shellPlatform := resolveShellPlatform(ctx, a.repo, chat, worktreeDaemonID)
		projectScopedToolsFactory = projectScopedToolsFactory.WithShellPlatform(shellPlatform)
		slog.DebugContext(ctx, "[CallLLM] Resolved shell platform for tool descriptions",
			"chatID", chat.ID, "platform", string(shellPlatform))

		// Inject skills loaded via the project config so the skill tool never
		// touches the filesystem on the server side. execute_tools reads the
		// same config row for the skill tool it runs.
		if projectCfg != nil && len(projectCfg.Skills) > 0 {
			slog.DebugContext(ctx, "[CallLLM] Injecting skills into tools factory", "skillCount", len(projectCfg.Skills))
			projectScopedToolsFactory = projectScopedToolsFactory.WithSkills(projectCfg.Skills)
		} else {
			slog.DebugContext(ctx, "[CallLLM] No skills available", "projectCfgNil", projectCfg == nil)
		}
	}

	// MCP servers for this project are loaded before their tools are listed.
	// Execution-time MCP binding for actual tool runs happens at the executor boundary.
	var failedMCPServers []string
	// Asking for MCP tools sends daemon commands, which wake a suspended
	// daemon. Only a node whose filters can name an mcp__ tool has any use for
	// the answer, so every other node leaves the daemon alone.
	//
	// A run with no machine has no MCP servers to ask: every user-configured
	// server runs on the daemon.
	var toolRuntime tools.MCPRuntime
	if projectScopedToolsFactory != nil && !noMachine && tools.FilterReachesMCP(req.Preloaded, req.Loadable) {
		toolRuntime = a.mcpRuntimeFromContext(ctx)
	}
	// A listing the machine cannot answer (suspended, still starting) yields
	// the last good one rather than nothing: the tools array leads the
	// provider's prompt-cache prefix, so an MCP tool that vanishes for one
	// request and returns on the next re-writes the whole conversation twice.
	// Only a successful listing changes the list. A complete one serves the
	// turns of the next minutes without asking the machine (turnMCPTools).
	var mcpToolSet tools.MCPToolSet
	if projectScopedToolsFactory != nil {
		var load *mcp.ProjectServerLoadResult
		mcpToolSet, load = a.turnMCPTools(ctx, projectScopedToolsFactory, toolRuntime, chat, scopePath, projectCfg)
		if load != nil && load.HasFailures() {
			failedMCPServers = load.FailedServers
			logWarn("Some MCP servers failed to load (tools from these servers will be unavailable)",
				"scopePath", scopePath,
				"failedServers", load.FailedServers)
		}
	}
	// An org's agents are offered only the MCP servers its policy allows
	// (org-policies §4.5), before access is resolved: a disallowed server's
	// tools are never in the model's context, never load_tool-able and never
	// in a tag:mcp expansion.
	mcpTools := mcpToolsAllowedByOrg(ctx, chatOrgID(chat), mcpToolSet.Tools)
	mcpToolNames := toolNames(mcpTools)

	// The node's declaration: what it is handed, and what load_tool may
	// reach. A run with no machine has its whole reach narrowed to tools that
	// run without one, so neither this turn nor a later load can offer one
	// that cannot run — withoutMachineTools is also where a no-machine-only
	// tool is preloaded.
	access := tools.ResolveToolAccess(req.Preloaded, req.Loadable, mcpToolNames)
	if noMachine {
		access = withoutMachineTools(access)
	} else if projectScopedToolsFactory.ObservesMachine() {
		// The machine is remote, so it can drop mid-turn: a node that reaches
		// any machine tool is handed wait_for_machine to ride that out.
		access = withWaitForMachine(access)
	}
	// A general chat's reach is generalChatTools at most, whatever the
	// narrowing above added.
	if chat != nil && chat.GeneralChat {
		access = generalChatAccess(access)
	}
	grants := req.Grants
	if len(req.Withheld) > 0 {
		withheld := func(name string) bool { return slices.Contains(req.Withheld, name) }
		access.Preloaded = slices.DeleteFunc(slices.Clone(access.Preloaded), withheld)
		grants = slices.DeleteFunc(slices.Clone(grants), withheld)
	}

	// Integration tools that need a connection reach only an owner who has
	// one: ask which of the integrations this declaration can reach the
	// owner can use. The resolver withholds the rest.
	var usable map[string]bool
	if chat != nil {
		usable = usableIntegrations(ctx, projectScopedToolsFactory, chat, req.Thread, access, req.NamedConnections)
	}
	// A feature-gated tool exists only for an owner entitled to its feature
	// in the run's org: ask which of the features this declaration reaches.
	// The resolver excludes the rest as if they did not exist.
	entitled := entitledFeatures(ctx, a.gate, a.entitlements, chat, access)

	// Whether this thread has sub-agents — its own, or inherited by branching
	// — decides which spawn management tools it is offered. Read from the
	// database so the answer is the same on every worker.
	ownChildren, inheritedChildren := a.spawnHistory(ctx, chat, req.Thread)

	caps := tools.ResolveCapabilities(tools.CapabilityInputs{
		Access:              access,
		Permission:          req.Permission,
		NoMachine:           noMachine,
		Grants:              grants,
		MCPTools:            mcpToolNames,
		MailboxReachable:    req.MailboxReachable,
		CanSpawnChildren:    req.CanSpawnChildren,
		OwnChildren:         ownChildren,
		InheritedChildren:   inheritedChildren,
		SpawnPresets:        req.SpawnPresets,
		SpawnDepthExhausted: req.SpawnDepthMaxed,
		ResponseTool:        req.ResponseTool,
		UsableIntegrations:  usable,
		Unattended:          req.Unattended,
		EntitledFeatures:    entitled,
		// A worker with no control plane (self-hosted) has no hosted
		// secrets: list_secrets does not exist for its runs.
		NoControlPlane: !a.toolsFactory.HasControlPlane(),
		// A thread that excludes ambient memory gets no memory tools (D7).
		ExcludeAmbientMemory: req.ExcludeAmbientMemory,
	})

	logDebug("[CallLLM] Tool capabilities resolved",
		"input_filter", req.Preloaded,
		"offered", len(caps.Offered),
		"grants", req.Grants,
		"permission", caps.Permission,
		"loadable_all", caps.LoadableAll,
		"unattended", caps.Unattended,
		"unattended_opt_in", caps.UnattendedOptIn,
		"available_mcp_tools", len(mcpToolNames))

	if projectScopedToolsFactory == nil {
		return availableToolsResult{Capabilities: caps, FailedMCPServers: failedMCPServers, MCPSource: mcpToolSet.Source}
	}

	// Instantiate exactly what the set offers.
	toolsList := make([]tools.Tool, 0, len(caps.Offered))
	built := make(map[string]bool, len(caps.Offered))
	for _, def := range tools.GetToolRegistry() {
		if !caps.Offers(def.Name) || built[def.Name] {
			continue
		}
		if tool := def.Factory(projectScopedToolsFactory); tool != nil {
			toolsList = append(toolsList, tool)
			built[def.Name] = true
		}
	}
	for _, mcpTool := range mcpTools {
		if caps.Offers(mcpTool.Name()) && !built[mcpTool.Name()] {
			toolsList = append(toolsList, mcpTool)
			built[mcpTool.Name()] = true
		}
	}

	// The spawn and response tools are built by the caller.
	var unbuilt []string
	for _, name := range caps.Offered {
		if !built[name] && name != tools.ToolSpawn && name != req.ResponseTool {
			unbuilt = append(unbuilt, name)
		}
	}
	if len(unbuilt) > 0 {
		logWarn("[CallLLM] Offered tools could not be built", "tools", unbuilt)
	}

	sort.Slice(toolsList, func(i, j int) bool {
		return toolsList[i].Name() < toolsList[j].Name()
	})

	logDebug("[CallLLM] Available tools",
		"count", len(toolsList),
		"hasCustomFilter", len(req.Preloaded) > 0)

	return availableToolsResult{
		Tools:            toolsList,
		Capabilities:     caps,
		FailedMCPServers: failedMCPServers,
		MCPSource:        mcpToolSet.Source,
	}
}

// spawnHistory reports whether thread has sub-agents of its own — a spawn
// call that actually started a child — and whether it inherited any by being
// a branch of the conversation that spawned them.
//
// Read from the database rather than remembered in-process, so the answer
// survives a worker restart and does not depend on which worker ran the spawn.
// These are capability inputs (tools.CapabilityInputs.OwnChildren and
// InheritedChildren), so the tools they grant are in the turn's recorded set
// and execute_tools accepts their calls. Best-effort: a failed read withholds
// those grants for this turn only — the next turn reads again — so it is
// logged rather than failing the turn.
func (a *CallLLMActivity) spawnHistory(ctx context.Context, chat *db.Chat, thread string) (ownChildren, inheritedChildren bool) {
	if a.repo == nil || a.spawns == nil || chat == nil || thread == "" {
		return false, false
	}
	children, err := a.spawns.ListSpawnChildren(ctx, thread)
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not read spawn history; spawn management tools not auto-granted",
			"chatID", chat.ID, "thread", thread, "error", err)
		return false, false
	}
	for _, child := range children {
		if child.ChildThreadID != nil {
			ownChildren = true
			break
		}
	}
	inherited, err := a.spawns.ListInheritedSpawnChildren(ctx, thread)
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not read inherited sub-agents",
			"chatID", chat.ID, "thread", thread, "error", err)
		return ownChildren, false
	}
	return ownChildren, len(inherited) > 0
}

// spawnPresetSource is where the spawn tool reads the project presets it
// describes: the run's pinned catalog when it has one, else its machine's (the
// union when the machine never synced), exactly where LoadPresetParams loads
// the preset a spawn then runs (projectPresets). The model is shown the
// presets the run will actually spawn with, not a later push.
type spawnPresetSource struct {
	projectID, daemonID, pin string
}

// getSpawnToolFromFilterConfig creates a spawn tool from a SpawnFilterConfig.
// Used when spawn configurations come from tool_filter syntax.
func (a *CallLLMActivity) getSpawnToolFromFilterConfig(ctx context.Context, source spawnPresetSource, config tools.SpawnFilterConfig, spawnerDepth int) tools.Tool {
	if len(config.Presets) == 0 {
		return nil
	}

	// Convert SpawnFilterConfig to SpawnConfig
	spawnConfig := &SpawnConfig{
		Workflow:     config.Workflow,
		Presets:      config.Presets,
		SpawnerDepth: spawnerDepth,
	}

	return a.getSpawnTool(ctx, source, spawnConfig)
}

// spawnNestingNote is the spawn tool's paragraph on nesting and concurrency
// limits, for an agent at spawnerDepth. Spawning nests tools.MaxSpawnDepth
// levels deep: a root agent's sub-agents may fan out once more, and theirs may
// not, so the advice differs by depth (reliant#2757).
func spawnNestingNote(spawnerDepth int) string {
	limits := fmt.Sprintf("HARD LIMITS: by default at most %d of your sub-agents run at once, and at most %d across the whole run (inputs max_concurrent_sub_agents, max_concurrent_sub_agents_total). A spawn past either is refused, nothing started: wait for one to finish, then spawn again.",
		activitytypes.DefaultMaxConcurrentSubAgents, activitytypes.DefaultMaxConcurrentSubAgentsTotal)
	if spawnerDepth+1 >= tools.MaxSpawnDepth {
		return fmt.Sprintf(`A sub-agent you spawn CANNOT spawn sub-agents of its own (spawning nests %d levels deep, and you are already a sub-agent). Fan out yourself, one unit of work per sub-agent; never tell one to "use sub-agents" or "fan out": it has no spawn tool and would work serially.

%s`, tools.MaxSpawnDepth, limits)
	}
	return fmt.Sprintf(`A sub-agent you spawn may spawn sub-agents of its own if its preset declares spawn presets, but THEIRS cannot (spawning nests %d levels deep): tell one you hand a large slice to fan it out once more, leaving the leaf work to its sub-agents.

%s`, tools.MaxSpawnDepth, limits)
}

// getSpawnTool returns a spawn tool for orchestration workflows.
// The spawn tool allows the LLM to delegate tasks to child workflows with specific presets.
// config contains the workflow to spawn and available presets.
func (a *CallLLMActivity) getSpawnTool(ctx context.Context, source spawnPresetSource, config *SpawnConfig) tools.Tool {
	if config == nil || len(config.Presets) == 0 {
		return nil
	}

	// Load preset descriptions from the run's catalog (spawnPresetSource) +
	// builtins. This runs on every turn of an orchestrating node, so it reads
	// only presets: the whole config row carries every indexed skill and was
	// 3.3 GB of worker allocation per 22 minutes in prod.
	var storedPresets []cfgpkg.StoredPreset
	if source.projectID != "" && a.repo != nil {
		presets, err := projectPresets(ctx, a.repo, source.projectID, source.daemonID, source.pin)
		if err != nil {
			logging.WarnContext(ctx, "[CallLLM] Could not read the run's presets for the spawn tool; listing names only",
				"projectID", source.projectID, "catalogPin", source.pin, "error", err)
		}
		storedPresets = presets
	}

	var presetDescriptions []string
	for _, presetName := range config.Presets {
		var p *preset.Preset

		// Try stored project presets
		sp := cfgpkg.FindStoredPresetByName(storedPresets, presetName)
		if sp != nil {
			p, _ = preset.ParsePreset([]byte(sp.YAMLContent), presetName)
		}

		// Try builtin presets
		if p == nil {
			data, err := builtin.BuiltinPresetsFS.ReadFile("presets/" + presetName + ".yaml")
			if err == nil {
				p, _ = preset.ParsePreset(data, presetName)
			}
		}

		if p == nil {
			presetDescriptions = append(presetDescriptions, fmt.Sprintf("- %s", presetName))
		} else {
			desc := p.Description
			if desc == "" {
				desc = presetName
			}
			presetDescriptions = append(presetDescriptions, fmt.Sprintf("- %s: %s", presetName, desc))
		}
	}

	presetList := strings.Join(presetDescriptions, "\n")

	description := fmt.Sprintf(`Spawn a sub-agent to delegate a task. It returns a handle IMMEDIATELY, not the result: you are notified in a later turn when the agent finishes. Keep working meanwhile; work found mid-run can join an in-flight fan-out.

KEEP ABOUT 6 SUB-AGENTS OUTSTANDING: past that the provider throttles and a 7th makes all seven slower. More units is fine: queue the extras, spawning the next as each finishes. Never merge units to get under six: an oversized unit sets the floor for the whole wave.

spawn_status(agent_id) checks progress; wait: true blocks until it finishes (only when you cannot proceed without it); no agent_id lists your children. spawn_send redirects an agent mid-flight; prefer it to spawn_stop, which discards unreported work and lands at the agent's next step boundary (confirm with spawn_status wait: true).

An agent that fails for good stops alone; you are notified (status="failed", the error, its agent_id). Resume it with spawn(agent_id, prompt), retry fresh, or continue without it.

A sub-agent sees ONLY its prompt — not this conversation, and not the images or files the user attached to it. Save such a file to the workspace (save_attachment) and pass the path, or pass its attachment_id for it to save_attachment or read_attachment.

%s

Available presets:
%s

Omit providers to follow the chat's provider policy (a pinned chat keeps sub-agents on its provider, waiting out limits unless the user chose fallback); set it only to run this task elsewhere.`, spawnNestingNote(config.SpawnerDepth), presetList)

	return tools.NewSchemaOnlyTool(
		"spawn",
		description,
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"preset": map[string]interface{}{
					"type":        "string",
					"enum":        config.Presets,
					"description": "Name of the preset to use for the spawned workflow",
				},
				"prompt": map[string]interface{}{
					"type":        "string",
					"description": "Detailed task description for the spawned workflow",
				},
				"title": map[string]interface{}{
					"type":        "string",
					"description": "Optional - Human-readable title for the spawned thread (defaults to preset name)",
				},
				"agent_id": map[string]interface{}{
					"type":        "string",
					"description": "Optional - Agent ID to resume existing conversation",
				},
				"worktree": map[string]interface{}{
					"type":        "string",
					"description": "Optional - name of a worktree created with the worktree tool; the sub-agent works in that workspace (its own branch) instead of yours",
				},
				"providers": map[string]interface{}{
					"type":        "object",
					"description": "Optional - provider policy for this sub-agent only; overrides its preset's and the chat's",
					"properties": map[string]interface{}{
						"prefer": map[string]interface{}{
							"type":        "array",
							"items":       map[string]interface{}{"type": "string"},
							"description": "Ordered providers, \"<driver>\" or \"<driver>:<account email or label>\", e.g. [\"codex\", \"claude:work@acme.com\"]",
						},
						"on_limit": map[string]interface{}{
							"type":        "string",
							"enum":        []string{"wait", "fallback"},
							"description": "What to do when the provider is rate-limited: wait for the reset (default), or continue on the fallback model until it resets",
						},
						"fallback": map[string]interface{}{
							"type":        "string",
							"description": "Model to continue on with on_limit \"fallback\", \"<model>@<driver>\"",
						},
					},
					"additionalProperties": false,
				},
			},
			"required": []string{"preset", "prompt"},
		},
	)
}

// getAskUserTool returns a schema-only tool that lets the LLM ask the user a question.
// getSystemPrompts generates system prompts for the LLM
func (a *CallLLMActivity) getSystemPrompts(
	chat *db.Chat,
	projectPath string,
	worktreePath string,
	projectCfg *cfgpkg.Config,
	repos []*core.Repo,
	systemPrompt *string,
	worktreeReachable bool,
) []string {
	if chat != nil && chat.GeneralChat {
		// Do not include project paths, instructions, capabilities or a
		// caller-supplied agent prompt in a general conversation.
		return []string{"You are Reliant, a helpful conversational assistant."}
	}
	// Add project context
	workingDir := projectPath
	if worktreePath != "" {
		workingDir = worktreePath
	}
	var bb strings.Builder
	bb.WriteString("You are Reliant, a world class Software Engineer with advanced reasoning and capabilities. Note: it is very likely you are working in parallel with other agents, potentially in the same directory, or across multiple git worktrees. Please be careful of other's work. Be extremely careful with destructive commands that can discard another agent's uncommitted work, such as git checkout, git stash, and git reset.")
	// Research agents read ~/src checkouts 500-900 commits behind origin and
	// reported long-fixed code as current (2026-12-14). The research,
	// code-review and debug skills carry a full preflight (forge#3522,
	// #3574); this is the one line every agent gets, whatever it loaded.
	bb.WriteString(" Before analysing a git checkout you did not just create, run `git fetch` and compare it with origin's default branch (`git rev-list --left-right --count HEAD...origin/HEAD`): a local main can be hundreds of commits behind, and conclusions drawn from it are then stale. Read the remote ref (`git show`, or a worktree of it) rather than pulling into a checkout you do not own.")
	// Agents left to themselves run `git worktree add ../<repo>-<feature>`,
	// which litters the user's project folder with checkouts the UI never
	// sees. Saying where worktrees come from up front steers them; it is a
	// preference, not a rule, because the user's own memory may name a
	// worktree layout of its own, and that wins (shell_worktree_hint.go).
	// Only said when the worktree tool is reachable this step (preloaded or
	// grantable by load_tool); otherwise it points at a tool the agent
	// cannot have.
	if worktreeReachable {
		bb.WriteString(" To work on a separate branch, prefer to create a worktree with the worktree tool over `git worktree add`: it makes the workspace the Reliant UI shows, and spawn(worktree=<name>) runs a sub-agent in it. If the user's or project's memory says where worktrees go, follow that instead.")
	}

	// The working directory is stated as an ABSOLUTE PATH and as the literal
	// root every relative path resolves against, because a thread that does
	// not know it invents one. Measured across two forge-one-shot runs: ten
	// of fifteen spawned units issued reads against `/path/to/project/...` —
	// a placeholder the model supplied itself, never emitted by reliant or
	// forge — producing eighteen File-not-found errors before they recovered.
	//
	// A spawned unit is the case that matters. It starts with no history, so
	// this prompt is the ONLY place the path appears, and "you are working in
	// a git worktree at X" reads as provenance rather than as the answer to
	// "where do I open FORGE_PLAN.md".
	if workingDir != "" {
		bb.WriteString("\n\nIMPORTANT: Your working directory is: ")
		bb.WriteString(workingDir)
		bb.WriteString("\nThis is an absolute path and it is the root of the project you are working on. ")
		bb.WriteString("Every relative path you use resolves against it, and shell commands start there. ")
		bb.WriteString("Read a project file by joining it to this root (")
		bb.WriteString(workingDir)
		bb.WriteString("/README.md) or by its plain relative path (README.md). ")
		bb.WriteString("NEVER guess a project root and never write a placeholder path such as /path/to/project — the real one is on this line.")
		// A workspace that is archived is cleaned up by reclaim. Files loose at
		// its root, outside every git checkout, are saved only up to a size
		// cap and otherwise keep the directory on disk, so scratch belongs
		// elsewhere (and a worktree's checkout is the place for anything to keep).
		bb.WriteString("\nKeep scratch files (notes, plans, logs, temporary output) outside this directory, so they never sit loose at the workspace root where git cannot see them; put anything meant to last inside a repository checkout. ")
		bb.WriteString(scratchDirGuidance(chat))
		// The UI turns a path in a reply into a link and resolves a relative
		// one against the project root, so a scratch file named bare or
		// relative to its own directory opens as File not found.
		bb.WriteString("\nWhen you mention a file in a reply, give its absolute path unless it is relative to this working directory; that is how its link opens.")
	}

	// Multi-repo hint. When the project has more than one repo, every fs/process
	// tool accepts a `repo` param to scope the operation. Naming the available
	// repos here keeps the LLM aware that the choice exists without a separate
	// tool call to discover them.
	if len(repos) > 1 {
		bb.WriteString("\n\nThis project has multiple nested repos. Tools that take a `repo` parameter accept these values:")
		bb.WriteString("\n- root (project root)")
		for _, r := range repos {
			if r == nil || r.Name == "" {
				continue
			}
			bb.WriteString("\n- ")
			bb.WriteString(r.Name)
			if r.RelativePath != "" && r.RelativePath != r.Name {
				bb.WriteString(" (")
				bb.WriteString(r.RelativePath)
				bb.WriteString(")")
			}
		}
		bb.WriteString("\nOmit `repo` to inherit the chat's bound worktree.")
	}

	// What Reliant can do: the live routing guide (reliant_capabilities.go).
	// Static bytes, so it rides the cached prefix; it goes before the skills
	// announcement, which changes whenever a skill does.
	bb.WriteString("\n\n")
	bb.WriteString(strings.TrimSpace(reliantCapabilities))

	// Append skill announcement if any skills are available. Skills are
	// synced from the daemon via project config — this is pure in-memory.
	if projectCfg != nil {
		if announcement := tools.SkillsAnnouncement(projectCfg.Skills); announcement != "" {
			bb.WriteString(announcement)
		}
	}

	prompts := []string{bb.String()}
	// Add custom system prompt if provided
	if systemPrompt != nil && *systemPrompt != "" {
		prompts = append(prompts, *systemPrompt)
	}

	return prompts
}

// ============================================================================
// TOOL ESTIMATION HELPER
// ============================================================================

// toolDefWrapper wraps a tools.Tool to implement message.ToolDefinition
type toolDefWrapper struct {
	tool tools.Tool
}

func (w toolDefWrapper) Name() string {
	return w.tool.Name()
}

func (w toolDefWrapper) Description() string {
	return w.tool.Description()
}

func (w toolDefWrapper) ParamSchemaJSON() []byte {
	schema := w.tool.ParamSchema()
	if schema == nil {
		return nil
	}
	// Marshal the schema to JSON for token estimation
	data, err := json.Marshal(schema)
	if err != nil {
		return nil
	}
	return data
}

// wrapToolsForEstimation converts tools.Tool slice to message.ToolDefinition slice
// for accurate token estimation
func wrapToolsForEstimation(toolsList []tools.Tool) []message.ToolDefinition {
	result := make([]message.ToolDefinition, len(toolsList))
	for i, t := range toolsList {
		result[i] = toolDefWrapper{tool: t}
	}
	return result
}

// ============================================================================
// BLOCK STREAM STATE HELPER
// ============================================================================

// BlockStreamState tracks the state of each content block as it streams
type BlockStreamState struct {
	position              int
	chunkIndex            int
	currentTextBlock      string
	currentToolBlock      string
	thinkingBlockPosition int // Track the position of the thinking block (-1 if none)
}

// NewBlockStreamState creates a new block stream state tracker
func NewBlockStreamState() *BlockStreamState {
	return &BlockStreamState{
		position:              0,
		chunkIndex:            0,
		thinkingBlockPosition: -1, // No thinking block yet
	}
}

// NextPosition returns the next block position and increments the counter
func (s *BlockStreamState) NextPosition() int {
	pos := s.position
	s.position++
	s.chunkIndex = 0 // Reset chunk index for new block
	return pos
}

// CurrentPosition returns the current block position without incrementing
func (s *BlockStreamState) CurrentPosition() int {
	return s.position
}

// NextChunkIndex returns the next chunk index and increments the counter
func (s *BlockStreamState) NextChunkIndex() int {
	idx := s.chunkIndex
	s.chunkIndex++
	return idx
}

// StartTextBlock starts tracking a new text block
func (s *BlockStreamState) StartTextBlock(blockID string) {
	s.currentTextBlock = blockID
	s.NextPosition()
}

// EndTextBlock ends tracking the current text block
func (s *BlockStreamState) EndTextBlock() {
	s.currentTextBlock = ""
}

// StartToolBlock starts tracking a new tool block
func (s *BlockStreamState) StartToolBlock(blockID string) {
	s.currentToolBlock = blockID
	s.NextPosition()
}

// EndToolBlock ends tracking the current tool block
func (s *BlockStreamState) EndToolBlock() {
	s.currentToolBlock = ""
}

// StartThinkingBlock starts tracking a thinking block and returns its position
func (s *BlockStreamState) StartThinkingBlock() int {
	if s.thinkingBlockPosition < 0 {
		s.thinkingBlockPosition = s.NextPosition()
	}
	return s.thinkingBlockPosition
}

// GetThinkingBlockPosition returns the thinking block position, or -1 if none
func (s *BlockStreamState) GetThinkingBlockPosition() int {
	return s.thinkingBlockPosition
}

// ============================================================================
// STREAM EVENT HANDLERS
// ============================================================================

// processStreamEvent dispatches stream events to their appropriate handlers
func (a *CallLLMActivity) processStreamEvent(ctx context.Context, chatID string, thread string, event llm.DriverEvent, state *streamProcessingState) error {
	// A driver announces a provider retry BEFORE it sleeps; anything else it
	// sends is proof the provider answered. Recording on the one and releasing on
	// the other keeps the marker true at every instant, at two writes per backoff
	// episode rather than one per delta.
	if state.retries != nil {
		// The ledger's view of the call's requests: each retry, and when
		// the answering one produced its first token.
		state.retries.observeEvent(event)
	}
	if event.Type == llm.EventRetryWait {
		a.recordProviderBackoff(ctx, chatID, thread, event.Retry, state)
		return nil
	}
	a.releaseProviderBackoff(ctx, thread, state)

	switch event.Type {
	case llm.EventContentStart:
		a.handleContentStart(ctx, chatID, thread, event, state)
	case llm.EventContentDelta:
		a.handleContentDelta(ctx, chatID, thread, event, state)
	case llm.EventToolUseStart:
		a.handleToolUseStart(ctx, chatID, thread, event, state)
	case llm.EventToolUseDelta:
		// Currently unused - for streaming partial tool input if needed
	case llm.EventThinkingDelta:
		a.handleThinkingDelta(ctx, chatID, thread, event, state)
	case llm.EventToolUseStop:
		a.handleToolUseStop(ctx, chatID, thread, state)
	case llm.EventComplete:
		a.handleComplete(ctx, event, state)
		a.cancelDroppedStreamingToolCalls(ctx, chatID, thread, event.Response, state)
	case llm.EventError:
		return a.handleError(event)
	}
	return nil
}

// backoffLogger is the subset of both loggers this file's backoff path uses.
type backoffLogger interface {
	Warn(msg string, keyvals ...interface{})
	Error(msg string, keyvals ...interface{})
}

// providerBackoffLogger returns the Temporal activity logger when there is one
// and the process logger otherwise. activity.GetLogger PANICS outside an
// activity context, which would make the backoff path untestable anywhere but
// in a live worker — and an observability fix that cannot be tested is not one.
func providerBackoffLogger(ctx context.Context) backoffLogger {
	if activity.IsActivity(ctx) {
		return activity.GetLogger(ctx)
	}
	return slog.Default()
}

// recordProviderBackoff writes the durable marker that says THIS thread is
// parked in a provider retry ladder, before the driver takes the wait.
//
// This is the only evidence the ladder produces. It runs inside one Temporal
// activity attempt, so nothing else moves while it waits: no message, no step
// execution, no workflow status change, nothing on the update feed. Measured on
// forge-one-shot run b7aa4056, eight of ten fan-out units spent ~113s of their
// ~129s life here and every supervisor — human and agent — read it as the model
// thinking and concluded fan-out was broken.
//
// Failures are logged, never returned: an unobservable backoff is bad, but
// failing the LLM call because its observability write failed is worse.
func (a *CallLLMActivity) recordProviderBackoff(ctx context.Context, chatID, thread string, wait *llm.RetryWait, state *streamProcessingState) {
	if wait == nil || thread == "" {
		return
	}
	log := providerBackoffLogger(ctx)
	log.Warn("[CallLLM] Provider backoff",
		"chatID", chatID,
		"thread", thread,
		"attempt", wait.Attempt,
		"maxAttempts", wait.MaxAttempts,
		"delayMs", wait.Delay.Milliseconds(),
		"statusCode", wait.StatusCode,
		"reason", wait.Reason)

	if a.backoff == nil {
		return
	}
	if err := a.backoff.RecordProviderBackoff(ctx, chatID, thread,
		wait.Attempt, wait.MaxAttempts, wait.StatusCode, wait.Reason, wait.Delay, time.Now()); err != nil {
		log.Error("[CallLLM] Failed to record provider backoff marker",
			"chatID", chatID, "thread", thread, "error", err)
		return
	}
	state.inProviderBackoff = true
}

// releaseProviderBackoff clears an open backoff marker once the provider has
// answered. Cheap and idempotent: the flag means the DB is touched twice per
// backoff episode, not once per streamed delta.
func (a *CallLLMActivity) releaseProviderBackoff(ctx context.Context, thread string, state *streamProcessingState) {
	if state == nil || !state.inProviderBackoff {
		return
	}
	state.inProviderBackoff = false
	if a.backoff == nil {
		return
	}
	if err := a.backoff.ClearProviderBackoff(ctx, thread, time.Now()); err != nil {
		providerBackoffLogger(ctx).Error("[CallLLM] Failed to clear provider backoff marker",
			"thread", thread, "error", err)
	}
}

// handleContentStart handles the start of a new content block
func (a *CallLLMActivity) handleContentStart(ctx context.Context, chatID string, thread string, _ llm.DriverEvent, state *streamProcessingState) {
	// Start tracking a new text block
	state.blockStates.StartTextBlock("")
	state.textParts = append(state.textParts, "")

	// Dual-write: Write content_block_start delta to chat_updates
	a.writeStreamingDelta(ctx, chatID, "content_block_start", map[string]interface{}{
		"block_index": len(state.textParts) - 1,
		"block_type":  "text",
		"thread":      thread,
	}, state)
}

// handleContentDelta handles content delta events (text streaming)
func (a *CallLLMActivity) handleContentDelta(ctx context.Context, chatID string, thread string, event llm.DriverEvent, state *streamProcessingState) {
	// Append to current text block
	currentBlockIndex := len(state.textParts) - 1
	if currentBlockIndex < 0 {
		// No current text block - start a new one
		state.blockStates.StartTextBlock("")
		state.textParts = append(state.textParts, "")
		currentBlockIndex = 0
	}

	// Append to in-memory text
	state.textParts[currentBlockIndex] += event.Content

	// Dual-write: Write content_block_delta to chat_updates
	a.writeStreamingDelta(ctx, chatID, "content_block_delta", map[string]interface{}{
		"block_index": currentBlockIndex,
		"delta":       event.Content,
		"thread":      thread,
	}, state)
}

// handleThinkingDelta handles thinking delta events (extended thinking streaming)
func (a *CallLLMActivity) handleThinkingDelta(ctx context.Context, chatID string, thread string, event llm.DriverEvent, state *streamProcessingState) {
	if event.Thinking == "" {
		return
	}

	// Start a new thinking block if needed
	if len(state.thinkingParts) == 0 {
		state.thinkingParts = append(state.thinkingParts, "")
		// Track thinking block position properly
		state.blockStates.StartThinkingBlock()
	}

	// Append to thinking content. It reaches the client with the persisted
	// message, never as a live delta: no client renders thinking while it
	// streams (the web store discards thinking deltas on arrival), and
	// publishing them made them most of every chat's delta stream. In prod
	// they were 82% of the deltas a chat open replays from the 5-minute
	// deltas buffer: 1,443 of 1,752 frames sent to a phone opening one
	// active chat, before a single one could be shown.
	state.thinkingParts[0] += event.Thinking
}

// handleToolUseStart handles the start of a tool use block
func (a *CallLLMActivity) handleToolUseStart(ctx context.Context, chatID string, thread string, event llm.DriverEvent, state *streamProcessingState) {
	// End current text block
	state.blockStates.EndTextBlock()

	if event.ToolCall != nil {
		// NOTE: DO NOT capture tool calls here - Input is empty at this point!
		// Tool calls will be extracted from event.Response.ToolCalls in EventComplete
		state.blockStates.StartToolBlock("")

		// Record the OPEN call (id, name, block) even though its input is not
		// known yet. This is deliberately separate from state.toolCalls, which
		// only fills in on a completed turn: if the stream is interrupted
		// before then, this slice is the only record of what the UI is
		// currently showing a card for, and cancelInFlightStreamingToolCalls
		// reads it to settle exactly those calls.
		state.streamingToolCalls = append(state.streamingToolCalls, streamingToolCall{
			ID:         event.ToolCall.ID,
			Name:       event.ToolCall.Name,
			BlockIndex: state.blockStates.CurrentPosition() - 1,
		})

		// Dual-write: Write tool_use_start delta to chat_updates
		// NOTE: Input is not included because it's empty at this point
		// Status is "preparing" - LLM is still writing the tool request
		// Use CurrentPosition() - 1 since StartToolBlock already advanced the position
		a.writeStreamingDelta(ctx, chatID, "tool_use_start", map[string]interface{}{
			"block_index": state.blockStates.CurrentPosition() - 1,
			"thread":      thread,
			"tool_call": map[string]interface{}{
				"id":     event.ToolCall.ID,
				"name":   event.ToolCall.Name,
				"status": "preparing", // LLM is writing tool request
			},
		}, state)
	}
}

// handleToolUseStop handles the end of a tool use block
func (a *CallLLMActivity) handleToolUseStop(ctx context.Context, chatID string, thread string, state *streamProcessingState) {
	// Get the current position before ending the block (this is the tool block's position)
	toolBlockPos := state.blockStates.CurrentPosition() - 1
	state.blockStates.EndToolBlock()

	// Dual-write: Write tool_use_stop delta to chat_updates
	// Status is now "requested" - LLM finished writing, ready for approval/execution
	// Use the position we captured before ending the block
	a.writeStreamingDelta(ctx, chatID, "tool_use_stop", map[string]interface{}{
		"block_index": toolBlockPos,
		"status":      "requested", // LLM finished writing tool request
		"thread":      thread,
	}, state)
}

// handleComplete handles the completion event with token usage and final tool calls
func (a *CallLLMActivity) handleComplete(ctx context.Context, event llm.DriverEvent, state *streamProcessingState) {
	if event.Response == nil {
		return
	}

	// Collect usage from the final response for analytics, spend tracking, and compaction decisions.
	state.usage = event.Response.Usage
	state.tokenCount = int(event.Response.Usage.TokenCount)
	state.cost = event.Response.Usage.Cost

	// Extract thinking signature from the response (for multi-turn thinking preservation)
	if event.Response.ThinkingSignature != "" {
		state.thinkingSignature = event.Response.ThinkingSignature
	}

	state.upstreamRequestID = strings.TrimSpace(event.Response.UpstreamRequestID)
	state.upstreamProxymanID = strings.TrimSpace(event.Response.UpstreamProxymanID)

	state.finishReason = event.Response.FinishReason
	state.phase = event.Response.Phase
	state.prematureStop = event.Response.PrematureStop

	// CRITICAL: Extract complete tool calls with full inputs from the final response
	// This is done here instead of EventToolUseStart because Input is empty at that point
	if len(event.Response.ToolCalls) > 0 {
		state.toolCalls = make([]message.ToolCall, len(event.Response.ToolCalls))
		for i, tc := range event.Response.ToolCalls {
			toolInput := tc.Input
			// Trim redundant cd prefix from Bash commands
			if tc.Name == "Bash" && state.workingDir != "" {
				toolInput = trimBashWorkspaceCD(toolInput, state.workingDir)
			}
			state.toolCalls[i] = message.ToolCall{
				ID:               tc.ID,
				Name:             tc.Name,
				Input:            toolInput,
				BlockIndex:       i,
				ThoughtSignature: tc.ThoughtSignature,
			}
		}
	}

	// Use authoritative response content when available.
	// During streaming, text is accumulated from EventContentDelta events which may contain
	// raw embedded function call patterns (e.g., "to=functions.view {json}") that the driver
	// strips in its authoritative done-event text. Override with the clean final content.
	if event.Response.Content != "" {
		state.textParts = []string{event.Response.Content}
	}

	// Same for thinking, and for the same reason — but this one had been
	// missing, which is how a turn could reach the end holding a signature and
	// no reasoning to go with it.
	//
	// thinkingParts is otherwise fed ONLY by streamed thinking_delta events,
	// and a driver may legitimately never emit one while still returning
	// thinking on the final message (the SDK accumulates the block itself, and
	// deltas carrying empty text are skipped upstream). When that happened the
	// signature survived — handled just above — while the reasoning it signs
	// did not, so save_message saw a content-free turn and wrote no row at all.
	//
	// Only ever widens what we captured: a driver that did stream its thinking
	// produces the same text here, and a driver that returns none leaves the
	// streamed parts untouched.
	if event.Response.Thinking != "" {
		state.thinkingParts = []string{event.Response.Thinking}
	}

	// Redacted thinking is opaque and encrypted — there is no readable text to
	// show and none to accumulate. It still has to survive the round trip:
	// Anthropic requires redacted_thinking blocks be passed back unchanged, so
	// dropping it silently corrupts the history of every following turn.
	if event.Response.RedactedThinking != "" {
		state.redactedThinking = event.Response.RedactedThinking
	}
}

// logLLMUsage logs per-call usage next to the latency that produced it.
func (a *CallLLMActivity) logLLMUsage(ctx context.Context, chat *db.Chat, driver llm.Driver, latencyMs int64, usage llm.TokenUsage, streamErr error, cacheTTL string, shape promptShape, diff shapeDiff) {
	model := driver.Model()

	// Per-call usage, logged next to the latency that produced it. This is the
	// only place both are in hand, and without it a stalled turn is
	// unattributable: "[CallLLM] Completed" carries a single summed
	// tokenCount, which cannot distinguish a 200k prompt served from cache
	// (fast) from the same 200k prompt re-read in full (slow). cacheReadPct is
	// the at-a-glance answer — a long thread sitting near 0% is re-reading its
	// whole prefix every turn.
	//
	// Providers whose drivers don't populate the cache split report 0; see
	// llm.TokenUsage. Logged for failures too — a stall that ends in an error
	// still tells you how much prompt was processed first.
	cachedIn := usage.CacheReadInputTokens + usage.CacheCreationInputTokens
	promptTotal := usage.InputTokens + cachedIn
	cacheReadPct := 0
	if promptTotal > 0 {
		cacheReadPct = int(usage.CacheReadInputTokens * 100 / promptTotal)
	}
	// The shape fields answer "what changed since this thread's last request",
	// which the token counts alone cannot: a cache miss with toolsChanged=true is
	// the tool set moving, one with divergedKind=memory is the project memory
	// block, and one with divergedAt > 0 and no section changed is history that
	// was rewritten mid-conversation. Content-free hashes only.
	usageFields := []any{
		"chatID", chat.ID,
		"provider", driver.Name(),
		"model", string(model.ID),
		"latencyMs", latencyMs,
		"success", streamErr == nil,
		"promptTokens", promptTotal,
		"inputTokens", usage.InputTokens,
		"outputTokens", usage.OutputTokens,
		"cacheReadTokens", usage.CacheReadInputTokens,
		"cacheCreationTokens", usage.CacheCreationInputTokens,
		"cacheReadPct", cacheReadPct,
		"totalTokens", usage.TokenCount,
	}
	// The TTL the request's cache breakpoints were sent with, on the providers
	// that choose one (extendedCacheProviders).
	if cacheTTL != "" {
		usageFields = append(usageFields, "cacheTTL", cacheTTL)
	}
	logging.InfoContext(ctx, "[CallLLM] Usage", append(usageFields, shape.logFields(diff)...)...)
}

// trackLLMCallCompleted emits the product.llm_call_completed event: provider,
// model, token counts, latency and outcome. Never prompt or reply text.
//
// workflowID is the workflow that made the call (the runtime's), not the
// chat's root: a spawned sub-agent's calls belong to the sub-agent, so they
// join its own workflow events. Each call is its own event, even when two
// carry identical counts (CallID).
func (a *CallLLMActivity) trackLLMCallCompleted(ctx context.Context, chat *db.Chat, driver llm.Driver, workflowID, stepName string, latencyMs int64, usage llm.TokenUsage, streamErr error) {
	metrics := analytics.LLMCallMetrics{
		CallID:           uuid.NewString(),
		Provider:         driver.Name(),
		Model:            string(driver.Model().ID),
		InputTokens:      int(usage.InputTokens),
		OutputTokens:     int(usage.OutputTokens),
		CacheReadTokens:  int(usage.CacheReadInputTokens),
		CacheWriteTokens: int(usage.CacheCreationInputTokens),
		LatencyMs:        latencyMs,
		Success:          streamErr == nil,
		ErrorType:        classifyLLMError(streamErr),
		IsStreaming:      true,
		ChatID:           chat.ID,
		StepName:         stepName,
	}
	if metrics.InputTokens == 0 && metrics.OutputTokens == 0 {
		metrics.InputTokens = int(usage.TokenCount)
	}
	metrics.WorkflowID = workflowID
	if metrics.WorkflowID == "" && chat.WorkflowID != nil {
		metrics.WorkflowID = *chat.WorkflowID
	}
	trackerFor := a.trackerFor
	if trackerFor == nil {
		trackerFor = analytics.ForUser
	}
	trackerFor(ctx, chat.UserID).TrackLLMCallCompleted(metrics)
}

// classifyLLMError maps an LLM error to a coarse category for analytics.
func classifyLLMError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, drivererrors.ErrStreamEndedEarly) {
		return "network"
	}
	errMsg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(errMsg, "rate limit") || strings.Contains(errMsg, "429"):
		return "rate_limit"
	case strings.Contains(errMsg, "context length") || strings.Contains(errMsg, "too many tokens") || strings.Contains(errMsg, "maximum context"):
		return "context_length"
	case strings.Contains(errMsg, "auth") || strings.Contains(errMsg, "401") || strings.Contains(errMsg, "403") || strings.Contains(errMsg, "invalid api key"):
		return "auth"
	case strings.Contains(errMsg, "timeout") || strings.Contains(errMsg, "deadline"):
		return "timeout"
	case strings.Contains(errMsg, "cancelled") || strings.Contains(errMsg, "canceled"):
		return "cancelled"
	case strings.Contains(errMsg, "connection") || strings.Contains(errMsg, "network") || strings.Contains(errMsg, "eof"):
		return "network"
	default:
		return "unknown"
	}
}

// trimBashWorkspaceCD removes redundant "cd <workspace> && " prefix from Bash tool input.
// This is done for cleaner display since the shell tool already runs in the workspace directory.
func trimBashWorkspaceCD(toolInput string, workspaceDir string) string {
	if workspaceDir == "" {
		return toolInput
	}

	var params map[string]interface{}
	if err := json.Unmarshal([]byte(toolInput), &params); err != nil {
		return toolInput
	}

	command, ok := params["command"].(string)
	if !ok {
		return toolInput
	}

	prefix := "cd " + workspaceDir + " && "
	if strings.HasPrefix(command, prefix) {
		params["command"] = strings.TrimPrefix(command, prefix)
		newInput, err := json.Marshal(params)
		if err != nil {
			return toolInput
		}
		return string(newInput)
	}

	return toolInput
}

// usageAfterErrorWindow bounds how long a failed stream is read on for the
// usage its driver reports after the error.
const usageAfterErrorWindow = time.Second

// collectUsageAfterStreamError reads what a driver sent after it reported an
// error. Drivers send their final event, with the usage the provider billed,
// after the error as well as before it, and CallLLM stops reading at the error;
// without this the tokens a failed attempt consumed would reach the usage
// ledger as zero. Only the final event's usage is taken, and the read is
// bounded: a driver that has nothing more to say costs nothing.
func (a *CallLLMActivity) collectUsageAfterStreamError(eventChan <-chan llm.DriverEvent, state *streamProcessingState) {
	timer := time.NewTimer(usageAfterErrorWindow)
	defer timer.Stop()
	for {
		select {
		case event, ok := <-eventChan:
			if !ok {
				return
			}
			if event.Type == llm.EventComplete && event.Response != nil {
				state.usage = event.Response.Usage
				return
			}
		case <-timer.C:
			return
		}
	}
}

// handleError handles error events from the stream
func (a *CallLLMActivity) handleError(event llm.DriverEvent) error {
	return fmt.Errorf("LLM streaming error: %w", event.Error)
}

func formatStoredMemories(projectCfg *cfgpkg.Config) string {
	if projectCfg == nil {
		return ""
	}

	var memories []string
	if strings.TrimSpace(projectCfg.GlobalMemoryMD) != "" {
		memories = append(memories, "## Global Context\n\n"+projectCfg.GlobalMemoryMD)
	}
	// A reliant.md scaffolded before the routing guide moved into the system
	// prompt still carries a copy of it; the live one is the only one sent.
	if projectMemory := rulefiles.WithoutCapabilities(projectCfg.ProjectMemoryMD); strings.TrimSpace(projectMemory) != "" {
		memories = append(memories, "## Project Context\n\n"+projectMemory)
	}

	// Runtime capability heads-up for cloud daemons: tell the model up front
	// which operations the serving daemon's sandbox cannot perform. Empty for
	// local/unknown runtimes. Appended into the user-memories block (not a new
	// message) so it rides the same prefix-cache slot.
	runtimeNote := daemonRuntimeLimitationNote(projectCfg.DaemonRuntimeType)

	if len(memories) == 0 && runtimeNote == "" {
		return ""
	}

	var sections []string
	if len(memories) > 0 {
		preamble := "# User defined rules, memories, and context\n\nYou must adhere to the user's defined rules and context below at all times.\n\n"
		sections = append(sections, preamble)
		sections = append(sections, memories...)
	}
	if runtimeNote != "" {
		sections = append(sections, runtimeNote)
	}
	return strings.Join(sections, "\n\n")
}

// preloadedSkillsPreamble opens the seeded turn by naming who loaded these
// skills. It is the whole reason the seed is not shaped as a tool interaction:
// a fabricated assistant(tool_call) is indistinguishable to the model from one
// it issued itself, so a unit whose brief named skills it never "called"
// concluded it had erred — measured on run b7aa4056, where two fan-out units
// spent their entire lives on "That loaded the wrong skill. Let me load the
// correct ones specified in the brief." and "I loaded the wrong skill by
// mistake." The attribution must be explicit, and it must pre-empt the specific
// wrong conclusion, not merely avoid asserting the right one.
const preloadedSkillsPreamble = `<preloaded-skills>
The Reliant harness loaded the following skills into this conversation before
your turn began. You did NOT call the skill tool for them and you do not need
to — their full contents are reproduced verbatim below, exactly as the skill
tool would have returned them.

If your instructions name any skill listed here, that instruction is ALREADY
SATISFIED. Do not load it again, and do not read its absence from your own tool
calls as a mistake you need to correct.
`

// preloadSkillMissError decides whether preloaded skills that did not resolve
// fail the call, and returns nil when the call must proceed instead.
//
// Only one cause is worth failing over, and the deciding fact is whether a
// daemon has PUSHED a config snapshot — not whether the catalog is empty.
//
// UNSYNCED is TRANSIENT: the daemon has not answered yet, so the catalog is
// empty for a reason the next attempt can fix. One run went 37 -> 86 -> 114
// entries across three consecutive turns, silently dropping `db` and
// `forge/proto` from the very turns that chose the proto surface and authored
// the migrations. Erroring here lets Temporal retry against a warm snapshot.
//
// Anything SYNCED is PERMANENT, whether the catalog is empty or merely lacks
// the path. No number of retries conjures the skill, so failing would spend the
// whole retry budget to kill a run over what is usually a charter typo. The
// caller warns instead, and the seed tells the model exactly what it did not
// get (see buildSeededSkillMessages) so it proceeds knowingly rather than
// either assuming guidance it lacks or hunting a skill that does not exist.
//
// Keying on emptiness alone is what made a config snapshot that could never
// arrive look like one that had not arrived YET: an unsynced-forever project
// failed every attempt with a message promising a retry that could not help.
// The daemon only re-sends a snapshot whose content hash CHANGED
// (runProjectWatcher), so a snapshot the server drops is never re-offered —
// there is no "wait longer" that resolves it.
func preloadSkillMissError(snapshotSynced bool, catalogSize int, requested, missing []string) error {
	if len(missing) == 0 || snapshotSynced {
		return nil
	}
	return fmt.Errorf(
		"preload skills: no daemon has pushed a config snapshot for this project yet, so none of "+
			"the %d requested skills resolved (%v) against the %d-entry catalog; retrying",
		len(requested), missing, catalogSize)
}

// buildSeededSkillMessages resolves each requested skill path against the project
// skill catalog and returns the preloaded-skill seed: a single user turn that
// reproduces each resolved skill's body verbatim under an explicit harness
// attribution (preloadedSkillsPreamble).
//
// The body comes from the skill tool's OWN resolver
// (tools.LoadSkillForInjection), so the bytes a preloaded skill delivers are
// identical to the bytes the agent would get by loading it by hand — only the
// envelope around them differs, and it differs on purpose.
//
// Skills are deduped by resolved skill path (two paths that resolve to the same
// skill inject once); empty-body / unresolvable paths are skipped.
//
// Each body is passed through tools.DeliverSkillContent — the SAME renderer the
// skill tool uses when the agent loads a skill by hand. Without it the two
// delivery paths disagree: a hand-load of an oversize skill arrives capped
// while the seed injects the whole file, so the preloaded copy is both larger
// than the model would ever get on its own and permanently resident in the
// cached prefix of every turn. Sharing the renderer keeps the seeded body
// byte-identical to the hand-loaded one, and its report makes any drop explicit
// instead of letting a skill quietly end mid-sentence.
//
// A preloaded skill that was truncated is just as unreachable as a hand-loaded
// one, so the report names the skill-tool call that fetches the remainder. The
// text is deterministic per skill, so the seeded prefix stays byte-stable and
// prompt-cacheable across turns.
//
// The turn is a USER turn, not a System one. The original reason was a bug —
// the OpenAI-compatible family had no message.System case and dropped System
// history on the floor — and that bug is now fixed in every converter. The
// choice stands on its own merits: a preloaded skill body is context the agent
// is meant to treat as its own working knowledge, and attributing it to a user
// turn (with preloadedSkillsPreamble naming who loaded it) reads correctly to
// the model, where a system note would read as an instruction it must obey.
//
// Returns the seeded messages, the list of injected skill names, the names of
// any skills that had to be truncated, and the requested paths that did NOT
// resolve.
//
// The missing list is the important return. A preload that silently delivers a
// subset is a guard that cannot fail: the node runs, the model answers, and the
// only trace is a count in an INFO line nobody reads. Measured on one run — the
// first three LLM turns of the scaffold phase logged `requested=6 injected=2
// catalogSize=37`, then 86, then 114. The catalog was still filling, and the
// turns that chose the proto surface and the migrations ran without `db` or
// `forge/proto`. Nothing failed and nothing said so.
//
// A miss has two causes that want opposite handling, and the caller classifies
// them by catalog state (preloadSkillMissError) rather than this function
// guessing. The half that lands here is the permanent one: a warm catalog that
// does not hold the path is not retryable, so the run proceeds — and the seed
// below TELLS THE MODEL what it did not get, so it works knowingly instead of
// either assuming the guidance or burning turns trying to load a skill that
// does not exist.
func buildSeededSkillMessages(projectCfg *cfgpkg.Config, skillPaths []string) (msgsOut []message.Message, injected []string, oversized []string, missing []string) {
	if len(skillPaths) == 0 {
		return nil, nil, nil, nil
	}
	// A nil or empty catalog is the cold-catalog case, not "nothing was asked
	// for" — every requested path is missing and the caller must treat it as
	// such rather than reading zero-injected as success. No seed is emitted:
	// the caller is about to fail and retry, and a notice the model never sees
	// is not worth building.
	if projectCfg == nil || len(projectCfg.Skills) == 0 {
		return nil, nil, nil, append([]string(nil), skillPaths...)
	}

	var injectedNames []string
	var oversizedNames []string
	var missingPaths []string
	seen := make(map[string]bool)

	// Deterministic order (the requested order, deduped) so the seeded turn is
	// byte-stable across turns and the Anthropic prompt cache reuses it.
	var b strings.Builder
	b.WriteString(preloadedSkillsPreamble)

	for _, path := range skillPaths {
		skill, body, ok := tools.LoadSkillForInjection(projectCfg.Skills, path)
		if !ok {
			missingPaths = append(missingPaths, path)
			continue
		}
		// Keyed by the resolved skill's path, not its name: two paths
		// resolving to the same skill inject once (not missing), while two
		// different skills sharing a name — the `forge` namespace map and
		// forge's start-here at `forge/forge` — must both arrive.
		if seen[skill.SkillPath] {
			continue
		}
		seen[skill.SkillPath] = true
		name := skill.Name
		injectedNames = append(injectedNames, name)

		capped, wasTruncated := tools.DeliverSkillContent(path, body)
		if wasTruncated {
			oversizedNames = append(oversizedNames, name)
		}

		fmt.Fprintf(&b, "\n<skill name=%q path=%q>\n", name, path)
		b.WriteString(capped)
		b.WriteString("\n</skill>\n")
	}

	// Name what was asked for and not delivered, inside the seed the model
	// reads. Without this the model sees a preload that silently covers less
	// than its brief promised, and its two options are both bad: assume the
	// guidance it was told it had, or spend turns hunting a skill that is not
	// there. Neither is recoverable from a log line.
	//
	// The notice must also cancel the preamble for these paths. The preamble
	// says any skill listed here is ALREADY SATISFIED — true of the bodies
	// above it, and exactly the wrong conclusion for a skill that never
	// arrived, so the two must not be left to sit side by side unreconciled.
	if len(missingPaths) > 0 {
		fmt.Fprintf(&b, "\n<unavailable>\nThese skills were requested for you and are NOT available: %s.\n"+
			"Nothing was reproduced for them above, so the ALREADY SATISFIED note does not"+
			" cover them. They do not exist in this project's skill catalog, so do not try to"+
			" load them — the skill tool will fail the same way. Proceed without them and say"+
			" so if a decision genuinely needed one.\n</unavailable>\n",
			strings.Join(missingPaths, ", "))
	}

	// Past the cold-catalog gate every requested path either resolved or was
	// recorded missing, so a warm catalog always has something to say: bodies,
	// the unavailable notice, or both. There is no silent-nil case left.
	b.WriteString("</preloaded-skills>")

	return []message.Message{{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: b.String()}},
	}}, injectedNames, oversizedNames, missingPaths
}

// insertSeededMessagesAfterFirstUserTurn splices `seeded` in immediately after
// the first user turn (a User or Agent role message — Agent normalizes to User
// for the API) in history, pinning the seed to a stable early offset for
// prompt-cache reuse and placing it directly after the brief that names the
// skills. If history has no user turn to anchor to, the seed is dropped: a
// preload with nothing to attach to is the case the requested-vs-injected log
// line exists to make visible.
func insertSeededMessagesAfterFirstUserTurn(history []message.Message, seeded []message.Message) []message.Message {
	if len(seeded) == 0 {
		return history
	}
	for i, msg := range history {
		if msg.Role == message.User || msg.Role == message.Agent {
			out := make([]message.Message, 0, len(history)+len(seeded))
			out = append(out, history[:i+1]...)
			out = append(out, seeded...)
			out = append(out, history[i+1:]...)
			return out
		}
	}
	return history
}

// writeStreamingDelta publishes a streaming delta event to the in-memory hub
// This replaces the previous DB-based streaming_delta writes for better performance.
// When state carries a pre-allocated message id, the delta is stamped with that
// id and the next monotonically increasing stream_seq (delta identity
// protocol). Pass a nil state for non-message deltas (e.g. mcp_warning) —
// those stay id-less.
func (a *CallLLMActivity) writeStreamingDelta(ctx context.Context, chatID string, deltaType string, deltaData map[string]interface{}, state *streamProcessingState) {
	if a.hub == nil {
		return
	}
	// Check if context has been cancelled (via Temporal signal-based activity cancellation).
	// This prevents race conditions where streaming continues after cancellation status is emitted.
	// Allow "stream_cancelled" deltas through so the UI knows streaming stopped.
	if deltaType != "stream_cancelled" && ctx.Err() != nil {
		func() {
			defer func() { _ = recover() }() // safe outside activity context (tests)
			activity.GetLogger(ctx).Debug("[STREAMING_DELTA] Dropping delta - context cancelled",
				"delta_type", deltaType,
				"chat_id", chatID)
		}()
		return
	}

	hub := a.hub

	// Build streaming delta from deltaData
	delta := streaming.StreamingDelta{
		DeltaType: streaming.DeltaType(deltaType),
	}

	// Stamp delta identity centrally: every message delta carries the
	// pre-allocated id plus a strictly increasing per-message sequence.
	if state != nil && state.messageID != "" {
		state.streamSeq++
		delta.MessageID = state.messageID
		delta.StreamSeq = state.streamSeq
	}
	if state != nil {
		delta.Transcript = state.live.Text
		switch delta.DeltaType {
		case streaming.DeltaTypeToolUseStart, streaming.DeltaTypeToolUseStop, streaming.DeltaTypeToolCancelled:
			delta.Transcript = state.live.ToolCalls
		}
	}

	// Extract known fields from deltaData
	if thread, ok := deltaData["thread"].(string); ok {
		delta.Thread = thread
	}
	if blockIndex, ok := deltaData["block_index"].(int); ok {
		delta.BlockIndex = blockIndex
	}
	if blockType, ok := deltaData["block_type"].(string); ok {
		delta.BlockType = blockType
	}
	if deltaStr, ok := deltaData["delta"].(string); ok {
		delta.Delta = deltaStr
	}
	if messageID, ok := deltaData["message_id"].(string); ok {
		delta.MessageID = messageID
	}
	if role, ok := deltaData["role"].(string); ok {
		delta.Role = role
	}
	if model, ok := deltaData["model"].(string); ok {
		delta.Model = model
	}
	if tokenCount, ok := deltaData["token_count"].(int); ok {
		delta.TokenCount = tokenCount
	}
	if thinkingSig, ok := deltaData["thinking_signature"].(string); ok {
		delta.ThinkingSignature = thinkingSig
	}

	// Handle tool_call data
	if toolCall, ok := deltaData["tool_call"].(map[string]interface{}); ok {
		tc := &streaming.StreamingToolCall{}
		if id, ok := toolCall["id"].(string); ok {
			tc.ID = id
		}
		if name, ok := toolCall["name"].(string); ok {
			tc.Name = name
		}
		if input, ok := toolCall["input"].(string); ok {
			tc.Input = input
		}
		delta.ToolCall = tc
	}

	// Publish to hub (non-blocking)
	hub.Publish(ctx, chatID, delta)
}

// ============================================================================
// MESSAGE HISTORY REPAIR (in-memory, at the prompt-assembly boundary)
// ============================================================================

// repairMessageHistory rewrites a history so that every assistant tool_use has a
// matching tool_result in the message IMMEDIATELY after it — the adjacency the
// Anthropic API requires, not merely presence somewhere later.
//
// This is the ONLY repair that runs on the read path, and it is deliberately
// in-memory: it never writes to the database. It exists for orphans we cannot
// legitimately fix at rest — chiefly a fork/branch whose cut point falls between
// an assistant message and its tool message, where the inherited rows belong to
// the parent conversation and must not be rewritten. See the failure-policy note
// on convertAndRepairMessages in db_helpers.go for the full rationale.
//
// Every repair is logged. These are not routine: each one means a conversation
// reached this point in a state the schema and CleanupActivity were supposed to
// prevent, and silence here is what let that go unnoticed before.
//
// This handles:
//  1. Missing tool_results (creates synthetic ones)
//  2. Misplaced tool_results (moves them to the required adjacent position)
//  3. Partial tool_results (adds only the missing ones)
//  4. Orphaned tool_results whose tool_use is gone (drops them — a result the
//     model never asked for is itself a provider error)
func repairMessageHistory(msgs []message.Message) []message.Message {
	if len(msgs) == 0 {
		return msgs
	}

	// Build a map of tool_call_id -> tool_result (from anywhere in messages)
	// We'll use these to find existing results that may be misplaced.
	// Also build a set of all tool_call IDs from assistant messages so we can
	// detect truly orphaned tool_results (ones whose assistant message is gone).
	existingResults := make(map[string]message.ToolResult)
	allToolCallIDs := make(map[string]bool)
	for _, msg := range msgs {
		if msg.Role == message.Tool {
			for _, result := range msg.ToolResults() {
				existingResults[result.ToolCallID] = result
			}
		}
		if msg.Role == message.Assistant {
			for _, tc := range msg.ToolCalls() {
				allToolCallIDs[tc.ID] = true
			}
		}
	}

	// Build result by processing each message and ensuring tool_results
	// immediately follow their assistant messages with ALL required results
	result := make([]message.Message, 0, len(msgs))
	usedToolResultIDs := make(map[string]bool) // Track which results we've placed

	for i, msg := range msgs {
		// Skip tool messages - we'll add tool results in the right position after assistant messages
		if msg.Role == message.Tool {
			// Only keep tool messages that have unused results AND have a
			// corresponding tool_call in some assistant message. Tool results
			// whose assistant message was lost (compaction, fork, etc.) are
			// truly orphaned and would cause API errors if emitted.
			var unusedResults []message.ContentPart
			for _, tr := range msg.ToolResults() {
				if !allToolCallIDs[tr.ToolCallID] {
					logging.Warn("[repairMessageHistory] Dropping orphaned tool_result with no matching tool_call in any assistant message",
						"tool_call_id", tr.ToolCallID,
						"tool_name", tr.Name,
					)
					continue
				}
				if !usedToolResultIDs[tr.ToolCallID] {
					unusedResults = append(unusedResults, tr)
					usedToolResultIDs[tr.ToolCallID] = true
				}
			}
			if len(unusedResults) > 0 {
				result = append(result, message.Message{
					ID:    msg.ID,
					Role:  message.Tool,
					Parts: unusedResults,
				})
			}
			continue
		}

		// Add the message
		result = append(result, msg)

		// If this is an assistant message with tool_calls, ensure ALL tool_results follow immediately
		if msg.Role == message.Assistant {
			toolCalls := msg.ToolCalls()
			if len(toolCalls) == 0 {
				continue
			}

			// Collect ALL tool results for this assistant message's tool calls
			var toolResults []message.ContentPart
			for _, tc := range toolCalls {
				if usedToolResultIDs[tc.ID] {
					continue // Already placed (shouldn't happen, but safety check)
				}

				if existing, ok := existingResults[tc.ID]; ok {
					// Use existing result
					toolResults = append(toolResults, existing)
				} else {
					// Synthesize the missing result. Loud on purpose: reaching
					// here means a tool call never got a recorded outcome, and
					// the model is about to be told the outcome is unknown.
					logging.Warn("[repairMessageHistory] Synthesizing missing tool_result for orphaned tool_call",
						"tool_call_id", tc.ID,
						"tool_name", tc.Name,
						"assistant_message_id", msg.ID,
					)
					toolResults = append(toolResults, message.ToolResult{
						ToolCallID: tc.ID,
						Name:       tc.Name,
						Content:    InterruptedToolResultContent,
						IsError:    true,
					})
				}
				usedToolResultIDs[tc.ID] = true
			}

			if len(toolResults) > 0 {
				result = append(result, message.Message{
					ID:    fmt.Sprintf("synthetic-repair-%d", i),
					Role:  message.Tool,
					Parts: toolResults,
				})
			}
		}
	}

	return result
}

// normalizeRolesForLLM converts internal message roles to LLM-compatible roles.
// Agent role is treated as User for LLM APIs since these are the only
// standard roles supported by most providers.
func normalizeRolesForLLM(history []message.Message) []message.Message {
	result := make([]message.Message, len(history))
	for i, msg := range history {
		result[i] = msg
		switch msg.Role {
		case message.Agent:
			result[i].Role = message.User
		}
	}
	return result
}

// celStringValuePtr returns a *string for the literal value of a CelString, or nil if not set/is an expr.
func celStringValuePtr(c *reliantv1.CelString) *string {
	if !model.CelStringIsSet(c) || model.CelStringIsExpr(c) {
		return nil
	}
	v := model.CelStringValue(c)
	return &v
}

// toolDaemonSelector mirrors the daemon routing priority ExecuteTools applies:
// an explicit node/workflow selector beats the worktree's owning daemon, and
// neither means default resolution (nil).
//
// Except the chat's pin (a Session selector) when it names ANOTHER machine
// than a branch workspace's owner: that checkout exists on its owner alone,
// so the pinned machine has no directory to run in (or to repair). The pin
// is stale — a run launched before its chat moved to the workspace's machine
// carries the old one as session_daemon_id for its whole life, and a chat
// row that still names it (chatDaemonSelector reads the row) is an old one —
// and the owner wins. A selector the workflow or node configures is deliberate
// routing and keeps its precedence, whatever it names.
func toolDaemonSelector(worktreeDaemonID string, explicit *activitytypes.DaemonSelector) *toolexec.DaemonSelector {
	selector := (*toolexec.DaemonSelector)(nil)
	if worktreeDaemonID != "" {
		selector = &toolexec.DaemonSelector{ID: worktreeDaemonID}
	}
	if explicit != nil && explicit.Session && worktreeDaemonID != "" && explicit.ID != worktreeDaemonID {
		return selector
	}
	if explicit != nil {
		selector = &toolexec.DaemonSelector{ID: explicit.ID, Name: explicit.Name, Type: explicit.Type, Labels: explicit.Labels}
	}
	return selector
}

// threadBoundExplicit drops an inherited explicit selector when the thread's
// own worktree has an owner: that checkout exists on the owner alone.
func threadBoundExplicit(threadBound bool, ownerDaemonID string, explicit *activitytypes.DaemonSelector) *activitytypes.DaemonSelector {
	if threadBound && ownerDaemonID != "" {
		return nil
	}
	return explicit
}
