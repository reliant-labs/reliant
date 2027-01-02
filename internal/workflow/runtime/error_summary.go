package runtime

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/reliant-labs/reliant/internal/chatmarkers"
	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/llm/drivererrors"
)

// llmAPIErrorJSON matches the JSON error payload from Anthropic/LLM streaming errors.
// Example: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}
var llmAPIErrorJSON = regexp.MustCompile(`\{"type":"error","error":\{[^}]*"type":"([^"]+)","message":"([^"]+)"\}`)

// knownAPIErrorTypes maps API error type strings to user-friendly descriptions.
var knownAPIErrorTypes = map[string]string{
	"overloaded_error":      "The AI provider is currently overloaded",
	"rate_limit_error":      "Rate limited by the AI provider",
	"api_error":             "AI provider internal server error",
	"authentication_error":  "Authentication failed with the AI provider",
	"permission_error":      "Permission denied by the AI provider",
	"not_found_error":       "Model or resource not found at the AI provider",
	"request_too_large":     "Request too large for the AI provider",
	"invalid_request_error": "Invalid request sent to the AI provider",
}

// knownErrorPatterns matches common error substrings to user-friendly descriptions.
var knownErrorPatterns = []struct {
	pattern string
	summary string
}{
	{"reauthentication is needed", "Local Google Cloud auth expired. Run `gcloud auth application-default login` and retry"},
	{"application-default login", "Local Google Cloud auth expired. Run `gcloud auth application-default login` and retry"},
	{"overloaded", "The AI provider is currently overloaded"},
	{"rate limit", "Rate limited by the AI provider"},
	{"too many requests", "Rate limited by the AI provider"},
	{"internal server error", "AI provider internal server error"},
	{"service unavailable", "The AI provider is temporarily unavailable"},
	{"bad gateway", "The AI provider returned a bad gateway error"},
	{"gateway timeout", "The AI provider timed out"},
	{"timeout", "Request to the AI provider timed out"},
}

// firstTokenTimeoutSummary is what we tell a user whose turn Reliant cut
// because the model had shown no output for too long
// (llm.ErrStreamFirstTokenTimeout). The limit is ours and the model may well
// have been thinking, so the text says who stopped the call and blames no
// provider. It names no duration: the cut comes at 3 minutes, or later when
// the turn was held. What happens next is added by the row that shows it.
const firstTokenTimeoutSummary = "Reliant stopped this model call because no output appeared for several minutes. " +
	"If this keeps happening, choose a lower thinking level or another model"

// isFirstTokenTimeout reports whether Reliant's own first-token limit ended
// the call.
func isFirstTokenTimeout(errLower string) bool {
	return strings.Contains(errLower, drivererrors.StreamNoOutputTimeoutText)
}

// networkFailureSummary is what we tell a user whose transport never reached the
// provider. It deliberately names no provider and proposes no re-authentication:
// the credentials were never presented, so nothing about them is known.
const networkFailureSummary = "Cannot reach the AI provider — check your network connection"

// networkFailureSignals appear only when the request failed below HTTP — the
// socket was never opened, or died before a response arrived. Any of them alone
// is conclusive.
var networkFailureSignals = []string{
	"no such host",
	"dial tcp",
	"dial udp",
	"connection refused",
	"connection reset",
	"broken pipe",
	"i/o timeout",
	"network is unreachable",
	"no route to host",
	"tls handshake timeout",
}

// transportLayerSignals name the syscall that failed. They qualify errors that
// are ambiguous on their own — "context deadline exceeded" is a plain request
// timeout everywhere else in this codebase.
var transportLayerSignals = []string{"dial tcp", "dial udp", "read tcp", "write tcp"}

// isNetworkFailure reports whether the transport never produced a usable HTTP
// response. It must be consulted before any provider-specific matching: a
// provider's hostname appears in the URL of every failed request to it, so
// matching on the hostname alone reports DNS and connectivity outages as
// expired credentials and sends users to re-authenticate for no reason.
func isNetworkFailure(errLower string) bool {
	for _, signal := range networkFailureSignals {
		if strings.Contains(errLower, signal) {
			return true
		}
	}

	// A truncated stream reads as EOF. Anchor on the delimiter so an unrelated
	// word that merely ends in those three letters cannot match.
	if strings.Contains(errLower, "unexpected eof") ||
		strings.Contains(errLower, ": eof") ||
		strings.HasSuffix(errLower, " eof") {
		return true
	}

	if strings.Contains(errLower, "context deadline exceeded") {
		for _, signal := range transportLayerSignals {
			if strings.Contains(errLower, signal) {
				return true
			}
		}
	}

	return false
}

// Temporal wraps every failure in scaffolding frames naming the history event
// that failed. Those identifiers mean nothing outside the Temporal history UI
// and crowd out the actual cause. These patterns mirror the Error() methods in
// go.temporal.io/sdk/internal/error.go and must track the version in go.mod.
var temporalFrames = []*regexp.Regexp{
	regexp.MustCompile(`activity error \(type: [^,)]*, scheduledEventID: \d+, startedEventID: \d+, identity: [^)]*\): ?`),
	regexp.MustCompile(`child workflow execution error \(type: [^,)]*, workflowID: [^,)]*, runID: [^,)]*, initiatedEventID: \d+, startedEventID: \d+\): ?`),
	regexp.MustCompile(`workflow execution error \(type: [^,)]*, workflowID: [^,)]*, runID: [^)]*\): ?`),
}

// applicationErrorSuffix matches the Go error type and retry disposition that
// ApplicationError appends at every layer. Retryability is already conveyed by
// the retry badge in the UI header.
var applicationErrorSuffix = regexp.MustCompile(` \(type: [^,)]*, retryable: (?:true|false)\)`)

// cleanTemporalError strips Temporal's bookkeeping from an error string,
// leaving the causal chain that explains the failure. It returns the input
// unchanged when the scaffolding turns out to be the whole message.
func cleanTemporalError(errMsg string) string {
	if errMsg == "" {
		return errMsg
	}

	cleaned := errMsg
	for _, frame := range temporalFrames {
		cleaned = frame.ReplaceAllString(cleaned, "")
	}
	cleaned = applicationErrorSuffix.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(strings.TrimLeft(cleaned, ": "))

	if cleaned == "" {
		return errMsg
	}
	return cleaned
}

// codexBackendHost identifies a request to Codex's responses API. A 401 against
// this host is a Codex credential problem no matter how the body is worded, so
// it is the signal that lets us name Codex without letting a bare "401" from
// some other provider claim a Codex-specific message.
const codexBackendHost = "chatgpt.com/backend-api/codex"

// anthropicAPIHost identifies a request to Claude's messages API. Like
// codexBackendHost it only names the provider — it must be paired with an auth
// signal to mean anything, because this hostname appears in the URL of every
// failed Anthropic request, including overloads, 500s and outages.
const anthropicAPIHost = "api.anthropic.com"

// extractProviderReconnectSummary recognizes provider-specific auth failures that
// should surface a concrete reconnect action instead of a generic auth error.
func extractProviderReconnectSummary(errLower string) string {
	unauthorized := strings.Contains(errLower, "401 unauthorized")
	tokenExpired := strings.Contains(errLower, "token_expired")

	switch {
	case strings.Contains(errLower, "claude session expired"), strings.Contains(errLower, "please reconnect claude"):
		return "Claude session expired. Please reconnect Claude"
	case strings.Contains(errLower, "codex session expired"), strings.Contains(errLower, "please reconnect codex"), strings.Contains(errLower, "codex authentication required"):
		return "Codex session expired. Please reconnect Codex"
	case strings.Contains(errLower, codexBackendHost) && (unauthorized || tokenExpired):
		return "Codex session expired. Please reconnect Codex"
	case strings.Contains(errLower, anthropicAPIHost) && (unauthorized || tokenExpired):
		return "Claude session expired. Please reconnect Claude"
	case strings.Contains(errLower, "authentication_error"), strings.Contains(errLower, "invalid authentication credentials"):
		return "Claude session expired. Please reconnect Claude"
	case tokenExpired:
		return "Authentication token expired. Please reconnect your AI provider"
	case unauthorized:
		return "Authentication failed with the AI provider"
	default:
		return ""
	}
}

// modelGroupPattern pulls the model the gateway was asked for out of a LiteLLM
// routing error. LiteLLM reports it as `Received Model Group=<name>`, which is
// the model id the user actually selected — the upstream publisher path in the
// same message is an internal Vertex resource name and means nothing to them.
var modelGroupPattern = regexp.MustCompile(`Received Model Group=([^\s\n]+)`)

// extractModelUnavailableSummary recognizes a model that the gateway advertises
// but cannot currently serve.
//
// This reached a user mid-stream, verbatim, as a red card:
//
//	litellm.NotFoundError: VertexAIException - Publisher model
//	`projects/.../publishers/anthropic/models/claude-opus-5` was not found
//	Received Model Group=claude-opus-5
//	Available Model Group Fallbacks=None
//
// The cause is real and outside the user's control: the model is listed in the
// catalog and offered in the picker, but the deployment is not entitled to it
// upstream. Nothing in that blob says so. It reads like a crash, names a Vertex
// resource path the user has never seen, and buries the one useful fact — which
// model failed — in the middle.
//
// The summary says what is true (this model is unavailable to this deployment),
// and what to do (pick another), because the user cannot fix an entitlement and
// retrying the same model cannot succeed.
func extractModelUnavailableSummary(errMsg, errLower string) string {
	// Anchored on LiteLLM's own routing vocabulary rather than a bare "was not
	// found": the gateway is the only thing that emits these, and a loose match
	// would claim unrelated not-found errors (a missing file, a deleted chat)
	// as model-availability problems.
	routingMiss := strings.Contains(errLower, "model group fallbacks") ||
		strings.Contains(errLower, "received model group")
	notFound := strings.Contains(errLower, "notfounderror") ||
		strings.Contains(errLower, "was not found") ||
		strings.Contains(errLower, "invalid model name")
	if !routingMiss || !notFound {
		return ""
	}

	if matches := modelGroupPattern.FindStringSubmatch(errMsg); len(matches) == 2 {
		return fmt.Sprintf(
			"%s isn't available on your account right now — pick a different model to continue",
			matches[1])
	}
	return "That model isn't available on your account right now — pick a different model to continue"
}

// resolutionFailurePrefix opens every model-resolution failure (see
// handlers.resolutionError); the text after it is already written for the user.
const resolutionFailurePrefix = "failed to resolve model: "

// extractResolutionSummary returns a model-resolution failure's own
// explanation without the activity and Temporal wrapping around it (Temporal
// appends " (type: TerminalError, retryable: false): <the chain again>").
func extractResolutionSummary(errMsg string) string {
	_, rest, ok := strings.Cut(errMsg, resolutionFailurePrefix)
	if !ok {
		return ""
	}
	if i := strings.Index(rest, " (type: "); i >= 0 {
		rest = rest[:i]
	}
	return strings.TrimSpace(rest)
}

// extractInfrastructureSummary describes a failure in OUR storage layer rather
// than at the provider.
//
// This exists because the transcript showed users this, verbatim, in a red
// error card:
//
//	failed to save message: failed to create chat_update: failed to get next
//	sequence number: allocate chat update sequence: ERROR: could not serialize
//	access due to concurrent update (SQLSTATE 40001)
//
// Four layers of Go wrapping and a Postgres error code, describing a transient
// write conflict the system retries on its own. Nothing in that string is
// actionable, and its prominence implies the user's work was lost when it
// almost certainly was not.
//
// Each summary names what happened in the user's terms AND whether it is
// self-correcting, because that is the distinction that decides whether they
// should wait or intervene. A generic "something went wrong" would hide
// exactly that.
func extractInfrastructureSummary(errLower string) string {
	switch {
	case strings.Contains(errLower, "sqlstate 40001"),
		strings.Contains(errLower, "sqlstate 40p01"),
		strings.Contains(errLower, "could not serialize"),
		strings.Contains(errLower, "deadlock detected"),
		strings.Contains(errLower, ormConflictText):
		return transactionConflictSummary

	case strings.Contains(errLower, "context canceled"):
		return "Stopped before this step finished"

	case strings.Contains(errLower, "driver: bad connection"):
		return "Lost the database connection — retrying automatically"

	// A restart, failover or maintenance window: the step waits for the
	// database and carries on (db_outage.go). Before the timeout, whose words
	// the driver also uses for a call an outage cut short.
	case dbconn.UnavailableText(errLower):
		return databaseUnavailableSummary

	case isDatabaseTimeout(errLower):
		return databaseTimeoutSummary
	}

	// Deliberately NOT handled here: "context deadline exceeded" and bare
	// "timeout". Both are far more often a provider transport failure than a
	// storage one, and isNetworkFailure / the provider patterns below already
	// classify them correctly — claiming them here would relabel a real
	// network diagnosis as a database problem and send the user the wrong way.
	// Only the database's own timeout wording (isDatabaseTimeout) is claimed.
	return ""
}

// retryingSuffix ends the summary of a failure the step retries on its own.
const retryingSuffix = " — retrying automatically"

// databaseUnavailableSummary is a database that did not answer.
const databaseUnavailableSummary = "The database is briefly unavailable" + retryingSuffix

// pausedSummary is summary once the retries are used up and the run has paused:
// the step is not tried again until the run resumes.
func pausedSummary(summary string) string {
	return strings.TrimSuffix(summary, retryingSuffix) + ". Workflow paused — send a message to retry."
}

// transactionConflictSummary is a serialization failure or deadlock: a
// transient write conflict the step retries on its own.
const transactionConflictSummary = "Busy saving several things at once — retrying automatically"

// ormConflictText is the message forge's transactions give a conflict they
// could not retry away: svcerr.Aborted, with the driver error as its cause
// (orm.Client.RunTx). That cause is server-only, so the error's text does not
// carry the SQLSTATE; once the error is only a string (a Temporal activity
// failure), this message is all that is left of it.
const ormConflictText = "conflicted with concurrent changes"

// isTransactionConflict reports a serialization failure (40001) or deadlock
// (40P01) anywhere in err's chain: a raw driver error, or forge's Aborted
// with the driver error as its cause.
func isTransactionConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01")
}

// databaseTimeoutSummary is a statement the database did not finish before
// the step's deadline: most often a wait for a row another transaction holds.
const databaseTimeoutSummary = "The database took too long to answer, so this step timed out"

// databaseTimeoutSignals are timeouts only the database layer words this way.
// pgconn reports a statement its context cut short as "timeout: <ctx err>"
// (pgconn.errTimeout); Postgres itself cancels one with SQLSTATE 57014
// (statement_timeout) or 55P03 (lock_timeout). The prod card that read
// "Request to the AI provider timed out" was the first: an approval's
// "update chats: timeout: context deadline exceeded", waiting on a row lock,
// in a step that never calls a provider.
var databaseTimeoutSignals = []string{
	"timeout: context deadline exceeded",
	"canceling statement due to statement timeout",
	"canceling statement due to lock timeout",
	"sqlstate 57014",
	"sqlstate 55p03",
}

func isDatabaseTimeout(errLower string) bool {
	for _, signal := range databaseTimeoutSignals {
		if strings.Contains(errLower, signal) {
			return true
		}
	}
	return false
}

// llmActivityTypes are the activities that call an AI provider. Only their
// timeouts may be summarized as the provider's.
var llmActivityTypes = map[string]bool{
	callLLMActivityName: true,
}

// toolActivityTypes run an agent's tool calls.
var toolActivityTypes = map[string]bool{
	executeToolsActivityName: true,
}

// failedActivityFrame names the activity in Temporal's "activity error"
// frame, which a failure carries once it reaches the workflow.
var failedActivityFrame = regexp.MustCompile(`activity error \(type: ([^,)]+),`)

// failedActivityType is the activity errMsg's Temporal frame names, or ""
// when it names none (a failure reported from inside the activity).
func failedActivityType(errMsg string) string {
	if m := failedActivityFrame.FindStringSubmatch(errMsg); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// stepTimeoutSummary is a timeout in a step that calls no AI provider:
// saying the provider timed out would send the user to the wrong place.
// activityType is known and not in llmActivityTypes.
func stepTimeoutSummary(activityType string) string {
	if toolActivityTypes[strings.TrimPrefix(activityType, "V2_")] {
		return "A tool call took too long and timed out"
	}
	return "A workflow step took too long and timed out"
}

// isStepTimeout reports a timeout in a known activity that calls no AI
// provider. With no activity known it is false, and the provider patterns
// keep their reading: that is every LLM path's error before this existed.
func isStepTimeout(activityType, errLower string) bool {
	if activityType == "" || llmActivityTypes[strings.TrimPrefix(activityType, "V2_")] {
		return false
	}
	return strings.Contains(errLower, "timeout") || strings.Contains(errLower, "deadline exceeded")
}

// extractLLMErrorSummary extracts a clean, user-friendly error summary from a
// potentially deeply-nested error string. It looks for embedded JSON error payloads
// from LLM APIs (e.g. Anthropic's {"type":"error","error":{"type":"overloaded_error",...}})
// and known error patterns.
//
// Returns an empty string if no recognizable LLM error is found.
//
// The activity that failed is read from errMsg's Temporal frame; a caller
// that knows it without one (the activity wrapper) uses
// extractActivityErrorSummary.
func extractLLMErrorSummary(errMsg string) string {
	return extractActivityErrorSummary(failedActivityType(errMsg), errMsg)
}

// extractActivityFailureSummary is extractActivityErrorSummary for a failure
// still held as an error value, so a transaction conflict is recognised by its
// type before any text is matched.
func extractActivityFailureSummary(activityType string, err error) string {
	if isTransactionConflict(err) {
		return transactionConflictSummary
	}
	return extractActivityErrorSummary(activityType, err.Error())
}

// extractActivityErrorSummary is extractLLMErrorSummary for a failure of
// activityType ("" when unknown). Knowing the activity decides what a
// timeout means: only an activity that calls an AI provider can have timed
// out at the provider.
func extractActivityErrorSummary(activityType, errMsg string) string {
	// Exact text of ours, which no pattern below describes.
	if summary := writeCutOffSummary(errMsg); summary != "" {
		return summary
	}
	// A provider usage window names its own reset time; the generic
	// "Rate limited by the AI provider" below would drop it.
	if summary := chatmarkers.ProviderUsageLimitSummary(errMsg); summary != "" {
		return summary
	}
	// A stalled stream names the model, the provider and what the silence
	// usually means; matched on "timeout" below it read as a bare
	// "Request to the AI provider timed out".
	if summary := chatmarkers.ProviderStreamStalledSummary(errMsg); summary != "" {
		return summary
	}

	// The free trial's limits on the managed key: matched on the gateway's
	// reason before the rate-limit and JSON patterns below, which would not
	// say that adding credit lifts them.
	if summary := drivererrors.SummarizeTrialRefusal(errMsg); summary != "" {
		return summary
	}

	errLower := strings.ToLower(errMsg)

	// Our own limit, not the provider's: matched on "timeout" below it read
	// as "Request to the AI provider timed out".
	if isFirstTokenTimeout(errLower) {
		return firstTokenTimeoutSummary
	}

	// Infrastructure failures first. They are not provider errors at all, and
	// the provider-shaped patterns below would mis-describe them — a 40001
	// contains "serialize", not "rate limit", so it would fall through every
	// branch and reach the user as the raw wrap chain.
	if summary := extractInfrastructureSummary(errLower); summary != "" {
		return summary
	}

	// Before anything else: if the request never reached the provider, no
	// provider-specific claim about it can be true.
	if isNetworkFailure(errLower) {
		return networkFailureSummary
	}

	// A model no connected provider can serve. Its own text already names the
	// provider, why it cannot serve and how to fix it; the reconnect patterns
	// below would flatten a rejected-credential reason to a generic one.
	if summary := extractResolutionSummary(errMsg); summary != "" {
		return summary
	}

	if reconnectSummary := extractProviderReconnectSummary(errLower); reconnectSummary != "" {
		return reconnectSummary
	}

	// A model the gateway advertises but cannot serve. Placed AFTER the auth
	// branches (a 401 on a model request is an auth problem, not an
	// availability one) and BEFORE the JSON/pattern fallbacks, which would
	// otherwise classify it by its embedded "not_found_error" type as the
	// generic "Model or resource not found at the AI provider" — true, but it
	// neither names the model nor says what to do about it.
	if modelSummary := extractModelUnavailableSummary(errMsg, errLower); modelSummary != "" {
		return modelSummary
	}

	// Provider credit/quota exhaustion often arrives as a 429, but retrying the
	// same request cannot succeed until the billing/quota state changes. Match it
	// before the JSON and generic rate-limit fallbacks so the user sees the
	// billing action instead of a misleading "try again later" message.
	if summary := drivererrors.SummarizeProviderCreditExhaustion(errMsg); summary != "" {
		return summary
	}

	// First, try to extract from embedded JSON error payload
	if matches := llmAPIErrorJSON.FindStringSubmatch(errMsg); len(matches) == 3 {
		errorType := matches[1]
		errorMessage := matches[2]

		if friendly, ok := knownAPIErrorTypes[errorType]; ok {
			return fmt.Sprintf("%s (%s)", friendly, errorMessage)
		}
		// Unknown error type but we have the JSON — still better than the raw mess
		return fmt.Sprintf("AI provider error: %s", errorMessage)
	}

	// A timeout in a step that calls no AI provider is that step's, never
	// the provider's: an approval or tool that ran out of time.
	if isStepTimeout(activityType, errLower) {
		return stepTimeoutSummary(activityType)
	}

	// Fallback: check for known error patterns in the raw string
	for _, kp := range knownErrorPatterns {
		if strings.Contains(errLower, kp.pattern) {
			return kp.summary
		}
	}

	return ""
}
