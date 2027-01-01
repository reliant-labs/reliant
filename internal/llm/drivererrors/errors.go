// Copyright (c) 2025 Reliant Labs
package drivererrors

import (
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// ErrEmptyInput is a sentinel error for LLM calls that have no usable input.
// Callers can use errors.Is(err, ErrEmptyInput) to classify deterministically.
var ErrEmptyInput = fmt.Errorf("llm request has no input")

// ErrNoServableProvider matches a model resolution that found no connected,
// credential-accepted provider able to serve the requested model. It is
// deterministic for the life of a retry ladder — only the user reconnecting a
// provider or picking another model changes it — so it is terminal: the call
// fails once, with its explanation, instead of retrying the same failure.
//
// For the same reason it is a USER error (svcerr.ClassUser): it logs at INFO
// and never reaches Sentry, whichever error wraps it.
var ErrNoServableProvider = svcerr.WithClass(errors.New("no servable provider"), svcerr.ClassUser)

// ErrMalformedModelOutput matches a response the provider itself reported as
// malformed model output: Gemini's MALFORMED_FUNCTION_CALL,
// UNEXPECTED_TOOL_CALL and MALFORMED_RESPONSE finish reasons, where the model
// emitted a tool call (or response) the server could not parse. Nothing is
// wrong with the request, and sampling again usually produces a well-formed
// one, so opencode classifies these as a retryable incomplete stream
// (packages/ai/src/protocols/gemini.ts) rather than ending the turn.
//
// CallLLM recognises it by identity and retries the turn ONCE (see
// handlers.malformedOutputError): a model that keeps producing the same
// malformed call would otherwise loop. It lives here, in a leaf package, for
// the same reason as ErrStreamEndedEarly: the drivers wrap it and the workflow
// runtime recognises it, and neither can import the other. Its text says
// "malformed", which the runtime's text rules treat as terminal, so a copy
// that reaches a classifier without CallLLM's wrapper is never retried
// without bound.
var ErrMalformedModelOutput = errors.New("the model produced a malformed response")

// StreamNoOutputTimeoutText opens the text of llm.ErrStreamFirstTokenTimeout,
// the turn Reliant itself cut because no output came in time. The workflow
// runtime recognises that failure by this text: it sees the error only after
// Temporal turned it into a string, and it cannot import internal/llm.
const StreamNoOutputTimeoutText = "llm stream first-token timeout"

// ErrStreamEndedEarly matches a stream that closed cleanly — no transport
// error — before the provider sent the event that terminates a response
// (`response.completed` / `response.incomplete` / `response.failed` on the
// Responses API).
//
// The stream guards in internal/llm (idle, content stall, progress, first
// token) all fire on a stream that stays OPEN without progress. This is the
// opposite fault: the stream ends, but too soon. A proxy or load
// balancer that closes an HTTP/2 stream mid-response does exactly that, and
// the SSE reader sees an orderly EOF. Treating that as a finished turn ended
// the run as a success with half-streamed text, and dropped any tool call
// whose arguments were still arriving. Codex CLI raises "stream closed before
// response.completed" for the same condition and retries it with backoff
// (codex-rs codex-api/src/sse/responses.rs); so do opencode and hermes.
//
// The runtime's classifiers (runtime.classifyError, activities.ClassifyError)
// recognise it by identity, before any text rule, and retry it; it lives here,
// in a leaf package, because internal/llm imports the workflow runtime and the
// runtime cannot import it back. It is still phrased to read as transient
// ("network"), so a copy that lost its identity is retried too. Drivers wrap it
// with what was missing.
var ErrStreamEndedEarly = errors.New("llm stream ended early: the provider closed the stream before its terminal event (a network or proxy cut the response short)")

// EmptyInputError describes a request that could not be sent because message
// conversion produced no input items.
type EmptyInputError struct {
	Provider     string
	MessageCount int
	PromptCount  int
	ToolCount    int
}

func (e *EmptyInputError) Error() string {
	return fmt.Sprintf(
		"%s request has no input items after message conversion (messages=%d prompts=%d tools=%d)",
		e.Provider,
		e.MessageCount,
		e.PromptCount,
		e.ToolCount,
	)
}

// Is enables errors.Is(err, ErrEmptyInput).
func (e *EmptyInputError) Is(target error) bool {
	return target == ErrEmptyInput
}

// NewEmptyInputError creates a typed empty-input error for request preflight.
func NewEmptyInputError(provider string, messages int, prompts int, tools int) error {
	return &EmptyInputError{
		Provider:     provider,
		MessageCount: messages,
		PromptCount:  prompts,
		ToolCount:    tools,
	}
}

const (
	// ProviderCreditExhaustedSummary is the user-facing summary for provider-side
	// quota / billing exhaustion. It deliberately does not mention Reliant credit:
	// BYO provider keys and provider subscriptions have their own billing
	// relationship, while reliant-managed credit uses a separate marker path.
	ProviderCreditExhaustedSummary = "AI provider quota or credits are exhausted — check provider billing or switch providers" //nolint:gosec // G101: user-facing message text, not a credential

	// ProviderLongContextCreditsRequiredSummary is more specific than the generic
	// quota summary because the provider is telling the user how to recover:
	// either add credits for long context, or choose a shorter-context model.
	ProviderLongContextCreditsRequiredSummary = "AI provider credits are required for long context requests — add provider credits or choose a shorter-context model"
)

// The reasons the gateway refuses a call with for an org whose only Reliant
// credit is the free sandbox trial's, each sent as x-forge-error-reason and as
// the error body's code. Adding credit lifts both limits.
const (
	// ReasonTrialModelNotIncluded is a 400, never retried: a model, or a
	// kind of request, the trial's credit does not cover.
	ReasonTrialModelNotIncluded = "sandbox_trial_model_not_included"
	// ReasonTrialParallelLimit is a 429 with a Retry-After, which the driver
	// retries: too many requests in flight at once.
	ReasonTrialParallelLimit = "sandbox_trial_parallel_limit"
)

// SummarizeTrialRefusal is what the chat says about a call refused under the
// free trial's limits, "" for any other error.
func SummarizeTrialRefusal(message string) string {
	switch {
	case strings.Contains(message, ReasonTrialModelNotIncluded):
		return "The free trial's AI credit does not cover this request: it includes Claude Sonnet and cheaper models, without image or video generation. Add credit to lift the limit, or pick an included model"
	case strings.Contains(message, ReasonTrialParallelLimit):
		return "The free trial's AI credit runs only a few requests at once, and they were all busy. Add credit to lift the limit, or try again when the other work finishes"
	}
	return ""
}

// ManagedKeyBudgetType is the error type the gateway refuses a call with when
// the Reliant AI key it goes out with has spent its budget. LiteLLM sends it,
// with a status that is configurable (422 today), so the type decides.
const ManagedKeyBudgetType = "budget_exceeded"

// ManagedKeyBudgetSummary is what the person reads then. Nobody can raise a
// key's budget in the app, and adding credit does not either.
const ManagedKeyBudgetSummary = "Your Reliant AI key has reached its spending limit. Contact support@reliantlabs.io to raise it, or pick a model from another connected AI account"

// ErrManagedKeyBudgetSpent replaces that refusal, whose own text names the
// key's spend and budget. Terminal: SummarizeProviderCreditExhaustion knows it
// by its text, which survives Temporal.
var ErrManagedKeyBudgetSpent = svcerr.WithClass(errors.New(ManagedKeyBudgetSummary), svcerr.ClassUser) //nolint:staticcheck // ST1005: shown to the person verbatim, as a sentence.

// SummarizeProviderCreditExhaustion recognizes provider-side credit, quota, and
// billing exhaustion messages that are terminal within a Temporal retry ladder.
// It intentionally avoids broad strings such as "remaining credit": stream-stall
// retry guidance uses that wording while describing a retryable transport stall.
func SummarizeProviderCreditExhaustion(message string) string {
	if strings.Contains(message, ManagedKeyBudgetSummary) {
		return ManagedKeyBudgetSummary
	}
	lower := strings.ToLower(message)
	if strings.Contains(lower, "usage credits are required for long context requests") {
		return ProviderLongContextCreditsRequiredSummary
	}
	if containsProviderCreditExhaustionSignal(lower) {
		return ProviderCreditExhaustedSummary
	}
	return ""
}

// IsProviderCreditExhaustion reports whether err is provider-side billing/quota
// exhaustion. A true result means retrying the same request cannot succeed until
// the user changes billing/quota state or switches providers.
func IsProviderCreditExhaustion(err error) bool {
	if err == nil {
		return false
	}
	return SummarizeProviderCreditExhaustion(err.Error()) != ""
}

// IsProviderPromptRefusal reports whether err is the provider refusing the
// prompt under its usage policy: OpenAI's invalid_prompt, "your prompt was
// flagged as potentially violating our usage policy", and its cyber_policy,
// "this content was flagged for possible cybersecurity risk" (prod
// reliant-temporal-worker c1ef7abd, 2026-11-20, logged as an ERROR). The content is the
// user's; resending the same prompt is refused the same way, and only the user
// can change it. Matched on the provider's own code and sentence, never on a
// bare 400.
func IsProviderPromptRefusal(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, `"code":"invalid_prompt"`) ||
		strings.Contains(lower, "flagged as potentially violating our usage policy") ||
		strings.Contains(lower, `"code":"cyber_policy"`) ||
		strings.Contains(lower, "flagged for possible cybersecurity risk")
}

func containsProviderCreditExhaustionSignal(lower string) bool {
	for _, signal := range []string{
		"insufficient_quota",
		"quota_exceeded",
		"quota exceeded",
		"out of credits",
		"billing hard limit",
		"payment required",
		"exceeded your current quota",
	} {
		if strings.Contains(lower, signal) {
			return true
		}
	}
	return false
}
