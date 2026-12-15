package cli

import (
	"context"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/observe/genai"
)

// The transcript of `obs trace --transcript`: a trace's GenAI steps as a
// person reads them in the console's GenAI lens (reliant's genaiTrace.ts, the
// reference model; the two classify, nest, count and price alike), so a
// coding agent debugging the app reads what a person sees.
//
// Steps nest as the spans do (workflow → node → agent → model call / tool
// call). A span between two AI spans that is not one (an HTTP client call
// under a model call) is skipped and its AI children are lifted to the nearest
// AI ancestor, so the transcript reads as a conversation, not a waterfall.
//
// Metadata only. The builder reads the keys of transcriptKeys and nothing
// else, even where a span carries prompt, completion or tool-argument content:
// content capture is its own opt-in feature with its own storage and grant
// (docs/proposals/llm-agent-observability.md §4). attachTranscriptContent
// then fills step messages from that storage, through the backend's audited
// content read, when the caller holds the env's obs:content:read grant.

// transcriptKeys are the span attributes the transcript reads: an allowlist of
// metadata keys, never content.
var transcriptKeys = []string{
	genai.AttrOperationName, genai.AttrProviderName, genai.AttrSystem,
	genai.AttrRequestModel, genai.AttrResponseModel,
	genai.AttrUsageInputTokens, genai.AttrUsageOutputTokens,
	genai.AttrUsageCacheReadInputTokens, genai.AttrUsageCacheReadInputTokensLegacy,
	genai.AttrUsageCacheCreationInputTokens, genai.AttrUsageReasoningOutputTokens,
	genai.AttrResponseFinishReasons, genai.AttrAgentName, genai.AttrConversationID,
	genai.AttrToolName, genai.AttrRetries, genai.AttrErrorType,
	genai.AttrCostUSD, genai.AttrCostUSDReliant,
	genai.AttrWorkflowName, genai.AttrRunID, genai.AttrNodeID, genai.AttrConvention,
	genai.AttrUserID,
}

// Step kinds.
const (
	stepWorkflow = "workflow"
	stepNode     = "node"
	stepAgent    = "agent"
	stepModel    = "model"
	stepTool     = "tool"
	stepOther    = "other"
)

// costReported is a cost the provider or gateway stated on the span; a total
// over reported and estimated figures is costMixed. The transcript never
// prices a call itself, so today every figure is reported.
const (
	costReported = "reported"
	costMixed    = "mixed"
)

// transcriptContentNotCaptured is transcript.content: no step carries message
// content.
const transcriptContentNotCaptured = "not_captured"

const transcriptNote = "metadata only: prompt, completion and tool-argument content is not captured; content capture is a later opt-in feature"

// transcriptContentNotes are transcript.note for each transcript.content a
// content read can leave; not_captured keeps transcriptNote.
var transcriptContentNotes = map[obsbackend.GenAIContentState]string{
	obsbackend.GenAIContentCaptured:     "captured content attached to its steps' messages; content reads are audited",
	obsbackend.GenAIContentCaptureOff:   "metadata only: this env does not capture prompt, completion or tool-argument content (content capture is off)",
	obsbackend.GenAIContentNoPermission: "metadata only: reading captured content needs the obs:content:read grant for this env; ask an org admin for it",
	obsbackend.GenAIContentUnavailable:  "metadata only: captured content could not be read (this control plane may not serve content reads yet)",
}

// obsTranscriptMessage is one captured message of a step: a prompt, a
// completion, a tool call's arguments or result.
type obsTranscriptMessage struct {
	Kind      string `json:"kind"`
	Role      string `json:"role,omitempty"`
	Index     int    `json:"index"`
	Body      string `json:"body"`
	Truncated bool   `json:"truncated,omitempty"`
}

type obsTranscriptTokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Reasoning  int64 `json:"reasoning"`
}

func (t *obsTranscriptTokens) add(o obsTranscriptTokens) {
	t.Input += o.Input
	t.Output += o.Output
	t.CacheRead += o.CacheRead
	t.CacheWrite += o.CacheWrite
	t.Reasoning += o.Reasoning
}

type obsTranscriptStep struct {
	SpanID  string `json:"span_id"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Name    string `json:"name"`
	Service string `json:"service"`
	// Model is the model that served the call, else the one asked for;
	// Provider gen_ai.provider.name, else gen_ai.system. Model calls only.
	Model      string  `json:"model,omitempty"`
	Provider   string  `json:"provider,omitempty"`
	OffsetMs   float64 `json:"offset_ms"`
	DurationMs float64 `json:"duration_ms"`
	// TTFTMs is the start to the first token of a streamed model call.
	TTFTMs *float64 `json:"ttft_ms,omitempty"`
	// Tokens are this step's own (model calls).
	Tokens *obsTranscriptTokens `json:"tokens,omitempty"`
	// CostUSD is this step's own reported cost; absent when none was
	// reported, never 0.
	CostUSD    *float64 `json:"cost_usd,omitempty"`
	CostSource string   `json:"cost_source,omitempty"`
	// Failed is an error status that is not a cancellation.
	Failed        bool   `json:"failed,omitempty"`
	ErrorType     string `json:"error_type,omitempty"`
	Retries       int    `json:"retries,omitempty"`
	FinishReasons string `json:"finish_reasons,omitempty"`
	// Messages are the step's captured content, only when
	// transcript.content is "captured".
	Messages []obsTranscriptMessage `json:"messages,omitempty"`
	Children []*obsTranscriptStep   `json:"children,omitempty"`
}

type obsTranscriptTotals struct {
	ModelCalls int                 `json:"model_calls"`
	ToolCalls  int                 `json:"tool_calls"`
	AgentTurns int                 `json:"agent_turns"`
	Failed     int                 `json:"failed"`
	Tokens     obsTranscriptTokens `json:"tokens"`
	// CostUSD is absent when no step reports a cost: no figure, never $0.
	CostUSD    *float64 `json:"cost_usd,omitempty"`
	CostSource string   `json:"cost_source,omitempty"`
}

func (t *obsTranscriptTotals) addCost(usd *float64, source string) {
	if usd == nil {
		return
	}
	if t.CostUSD == nil {
		v := *usd
		t.CostUSD, t.CostSource = &v, source
		return
	}
	*t.CostUSD += *usd
	if t.CostSource != source {
		t.CostSource = costMixed
	}
}

// obsTraceTranscriptDoc is transcript in forge.obs.trace/v1.
type obsTraceTranscriptDoc struct {
	// ConversationID is gen_ai.conversation.id: the session the trace
	// belongs to. UserID is user.id.
	ConversationID string `json:"conversation_id,omitempty"`
	UserID         string `json:"user_id,omitempty"`
	// Conventions are the forge.ai.convention values seen: where the
	// canonical keys came from (genai, openinference, openllmetry).
	Conventions []string `json:"conventions"`
	// Content is whether steps carry message content: "captured", else
	// why not: "not_captured", "capture_off", "no_permission",
	// "unavailable" (obsbackend.GenAIContentState).
	Content string `json:"content"`
	Note    string `json:"note"`
	// ContentTruncated says the control plane capped the messages read.
	ContentTruncated bool `json:"content_truncated,omitempty"`
	// Truncated says the trace was read only in part, so steps past the
	// read are missing (the document's spans_read / read_until_ms say where
	// it stopped).
	Truncated bool                 `json:"truncated,omitempty"`
	Totals    obsTranscriptTotals  `json:"totals"`
	Steps     []*obsTranscriptStep `json:"steps"`
}

// attachTranscriptContent reads the transcript's captured content through b
// and attaches it to the steps whose spans carry it. A backend with no content
// reader, and any failure, leave the transcript metadata only: content is
// never what fails the command.
func attachTranscriptContent(ctx context.Context, b obsbackend.Backend, n obsbackend.Narrow, traceID string, doc *obsTraceTranscriptDoc) {
	r, ok := b.(obsbackend.GenAIContentReader)
	if !ok || len(doc.Steps) == 0 {
		return
	}
	bySpan := map[string]*obsTranscriptStep{}
	var ids []string
	var walk func([]*obsTranscriptStep)
	walk = func(steps []*obsTranscriptStep) {
		for _, st := range steps {
			if bySpan[st.SpanID] == nil {
				bySpan[st.SpanID] = st
				ids = append(ids, st.SpanID)
			}
			walk(st.Children)
		}
	}
	walk(doc.Steps)
	res, err := r.GenAIContent(ctx, obsbackend.GenAIContentRequest{Narrow: n, TraceID: traceID, SpanIDs: ids, Reason: "forge obs trace --transcript"})
	state := res.State
	if err != nil || state == "" {
		state = obsbackend.GenAIContentUnavailable
	}
	doc.Content = string(state)
	if note, ok := transcriptContentNotes[state]; ok {
		doc.Note = note
	}
	if state != obsbackend.GenAIContentCaptured {
		return
	}
	doc.ContentTruncated = res.Truncated
	items := append([]obsbackend.GenAIContentItem(nil), res.Items...)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Index < items[j].Index })
	for _, it := range items {
		if st := bySpan[it.SpanID]; st != nil {
			st.Messages = append(st.Messages, obsTranscriptMessage{Kind: it.Kind, Role: it.Role, Index: it.Index, Body: it.Body, Truncated: it.Truncated})
		}
	}
}

// hasGenAISpans reports whether any span is a GenAI span: the lens's switch.
func hasGenAISpans(spans []obsbackend.Span) bool {
	for _, s := range spans {
		if s.Attributes[genai.AttrOperationName] != "" {
			return true
		}
	}
	return false
}

// buildTranscript is the trace's GenAI steps and their totals. start is the
// trace's start, what every step's offset is from. It reads every span given,
// under no cap.
func buildTranscript(read []obsbackend.Span, start time.Time) *obsTraceTranscriptDoc {
	doc := &obsTraceTranscriptDoc{Conventions: []string{}, Content: transcriptContentNotCaptured, Note: transcriptNote, Steps: []*obsTranscriptStep{}}
	spans := metadataSpans(read)
	byID := make(map[string]bool, len(spans))
	for _, s := range spans {
		byID[s.SpanID] = true
	}
	kids := map[string][]*obsbackend.Span{}
	var roots []*obsbackend.Span
	for i := range spans {
		s := &spans[i]
		if s.ParentID == "" || !byID[s.ParentID] || s.ParentID == s.SpanID {
			roots = append(roots, s)
		} else {
			kids[s.ParentID] = append(kids[s.ParentID], s)
		}
	}
	b := transcriptBuilder{kids: kids, start: start, seen: map[string]bool{}}
	doc.Steps = append(doc.Steps, b.steps(orderedSpans(roots))...)
	for _, st := range doc.Steps {
		tallyTranscript(&doc.Totals, st)
	}
	seen := map[string]bool{}
	for _, s := range spans {
		a := s.Attributes
		if doc.ConversationID == "" {
			doc.ConversationID = a[genai.AttrConversationID]
		}
		if doc.UserID == "" {
			doc.UserID = a[genai.AttrUserID]
		}
		if c := a[genai.AttrConvention]; c != "" && !seen[c] {
			seen[c] = true
			doc.Conventions = append(doc.Conventions, c)
		}
	}
	sort.Strings(doc.Conventions)
	return doc
}

// metadataSpans copies spans with only their transcriptKeys attributes, so
// nothing past the allowlist can reach a step; events keep only the first
// token's time (their attributes may carry content).
func metadataSpans(spans []obsbackend.Span) []obsbackend.Span {
	out := make([]obsbackend.Span, len(spans))
	for i, s := range spans {
		s.Attributes = map[string]string{}
		for _, k := range transcriptKeys {
			if v, ok := spans[i].Attributes[k]; ok {
				s.Attributes[k] = v
			}
		}
		s.Events, s.StatusMessage = nil, ""
		for _, e := range spans[i].Events {
			if e.Name == genai.EventFirstToken {
				s.Events = []obsbackend.SpanEvent{{Name: e.Name, Time: e.Time}}
				break
			}
		}
		out[i] = s
	}
	return out
}

type transcriptBuilder struct {
	kids  map[string][]*obsbackend.Span
	start time.Time
	// seen guards against a parent cycle in malformed data.
	seen map[string]bool
}

// steps are the steps of spans, each AI span a step and each other span
// skipped with its AI descendants lifted in its place.
func (b transcriptBuilder) steps(spans []*obsbackend.Span) []*obsTranscriptStep {
	var out []*obsTranscriptStep
	for _, s := range spans {
		if b.seen[s.SpanID] {
			continue
		}
		b.seen[s.SpanID] = true
		children := b.steps(orderedSpans(b.kids[s.SpanID]))
		kind := transcriptKind(s)
		if kind == "" {
			out = append(out, children...)
			continue
		}
		st := transcriptStep(s, kind, b.start)
		st.Children = children
		out = append(out, st)
	}
	return out
}

func orderedSpans(ss []*obsbackend.Span) []*obsbackend.Span {
	sort.SliceStable(ss, func(i, j int) bool {
		if !ss[i].Start.Equal(ss[j].Start) {
			return ss[i].Start.Before(ss[j].Start)
		}
		return ss[i].SpanID < ss[j].SpanID
	})
	return ss
}

// transcriptKind is the span's step kind, "" when it is no AI step.
func transcriptKind(s *obsbackend.Span) string {
	switch op := s.Attributes[genai.AttrOperationName]; op {
	case "":
	case genai.OpChat, genai.OpTextCompletion, genai.OpGenerateContent, genai.OpEmbeddings:
		return stepModel
	case genai.OpExecuteTool:
		return stepTool
	case genai.OpInvokeAgent, genai.OpCreateAgent:
		return stepAgent
	case genai.OpInvokeWorkflow:
		return stepWorkflow
	default:
		return stepOther
	}
	// A workflow node carries forge.ai.* and no operation.
	if s.Attributes[genai.AttrNodeID] != "" || strings.HasPrefix(s.Name, "workflow.node") {
		return stepNode
	}
	return ""
}

func transcriptStep(s *obsbackend.Span, kind string, start time.Time) *obsTranscriptStep {
	a := s.Attributes
	model := a[genai.AttrResponseModel]
	if model == "" {
		model = a[genai.AttrRequestModel]
	}
	st := &obsTranscriptStep{SpanID: s.SpanID, Kind: kind, Name: s.Name, Service: s.Service,
		OffsetMs: durMs(s.Start.Sub(start)), DurationMs: float64(s.DurationNs) / 1e6, ErrorType: a[genai.AttrErrorType]}
	st.Label = map[string]string{
		stepAgent: a[genai.AttrAgentName], stepTool: a[genai.AttrToolName], stepModel: model,
		stepWorkflow: a[genai.AttrWorkflowName], stepNode: a[genai.AttrNodeID],
	}[kind]
	if st.Label == "" {
		st.Label = s.Name
	}
	// A cancellation is not a failure, whatever the status says.
	st.Failed = spanStatusError(s) && st.ErrorType != genai.ErrorTypeCanceled
	if kind == stepModel {
		st.Model = model
		st.Provider = a[genai.AttrProviderName]
		if st.Provider == "" {
			st.Provider = a[genai.AttrSystem]
		}
		cacheRead, ok := a[genai.AttrUsageCacheReadInputTokens]
		if !ok {
			cacheRead = a[genai.AttrUsageCacheReadInputTokensLegacy]
		}
		st.Tokens = &obsTranscriptTokens{
			Input: tokenCount(a[genai.AttrUsageInputTokens]), Output: tokenCount(a[genai.AttrUsageOutputTokens]),
			CacheRead: tokenCount(cacheRead), CacheWrite: tokenCount(a[genai.AttrUsageCacheCreationInputTokens]),
			Reasoning: tokenCount(a[genai.AttrUsageReasoningOutputTokens]),
		}
		for _, e := range s.Events {
			if e.Name == genai.EventFirstToken {
				ttft := max(0, durMs(e.Time.Sub(s.Start)))
				st.TTFTMs = &ttft
				break
			}
		}
		st.Retries = int(tokenCount(a[genai.AttrRetries]))
		st.FinishReasons = a[genai.AttrResponseFinishReasons]
	}
	reported, ok := a[genai.AttrCostUSD]
	if !ok {
		reported = a[genai.AttrCostUSDReliant]
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(reported), 64); err == nil && !math.IsInf(v, 0) && !math.IsNaN(v) {
		st.CostUSD, st.CostSource = &v, costReported
	}
	return st
}

// spanStatusError is the span's status alone ("error", "STATUS_CODE_ERROR"):
// an exception event on a span whose status is not an error (a retried
// call) is no failed step.
func spanStatusError(s *obsbackend.Span) bool {
	return strings.EqualFold(strings.TrimPrefix(strings.ToUpper(s.StatusCode), "STATUS_CODE_"), "error")
}

// tokenCount reads a count attribute: 0 when absent, unparsable or negative.
func tokenCount(v string) int64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0
	}
	return int64(n)
}

func tallyTranscript(t *obsTranscriptTotals, st *obsTranscriptStep) {
	switch st.Kind {
	case stepModel:
		t.ModelCalls++
	case stepTool:
		t.ToolCalls++
	case stepAgent:
		t.AgentTurns++
	}
	if st.Failed {
		t.Failed++
	}
	if st.Tokens != nil {
		t.Tokens.add(*st.Tokens)
	}
	t.addCost(st.CostUSD, st.CostSource)
	for _, c := range st.Children {
		tallyTranscript(t, c)
	}
}

// formatUSD is a cost for a person: four decimals under a dollar, two above
// (the lens's formatUsd).
func formatUSD(usd float64) string {
	switch {
	case usd == 0:
		return "$0"
	case math.Abs(usd) < 0.0001:
		return "<$0.0001"
	case math.Abs(usd) < 1:
		return "$" + strconv.FormatFloat(usd, 'f', 4, 64)
	}
	return "$" + strconv.FormatFloat(usd, 'f', 2, 64)
}

// renderTranscript writes the transcript: one line per step, indented as the
// steps nest, then the totals.
func renderTranscript(w io.Writer, doc obsTraceDoc) {
	t := doc.Transcript
	fmt.Fprintf(w, "trace %s  %s  %s\n", doc.TraceID, ms(doc.DurationMs), spansCounted(doc))
	if len(t.Steps) > 0 {
		var who []string
		if t.ConversationID != "" {
			who = append(who, "conversation "+t.ConversationID)
		}
		if t.UserID != "" {
			who = append(who, "user "+t.UserID)
		}
		if len(t.Conventions) > 0 {
			who = append(who, "convention "+strings.Join(t.Conventions, ","))
		}
		if len(who) > 0 {
			fmt.Fprintln(w, strings.Join(who, "  "))
		}
		if t.Content == string(obsbackend.GenAIContentCaptured) {
			fmt.Fprintln(w, "content: captured messages are shown under their steps; every content read is audited")
		}
		fmt.Fprintln(w)
		for _, st := range t.Steps {
			renderTranscriptStep(w, st, "", true)
		}
		fmt.Fprintf(w, "\n%s\n", transcriptTotalsLine(t.Totals))
	}
	fmt.Fprintf(w, "(%s)\n", t.Note)
	if t.ContentTruncated {
		fmt.Fprintln(w, "(the control plane capped the messages returned: later messages are not shown)")
	}
	if t.Truncated {
		fmt.Fprintf(w, "(read the first %s spans by start time, up to +%s: steps that start after it are not in the transcript)\n",
			thousands(doc.SpansRead), ms(doc.ReadUntilMs))
	}
	if len(doc.Errors) > 0 {
		fmt.Fprintln(w, "\nerrors:")
		for _, e := range doc.Errors {
			line := e.Service + " " + e.Name
			if e.Exception != "" {
				line += ": " + e.Exception
			} else if e.Message != "" {
				line += ": " + e.Message
			}
			fmt.Fprintf(w, "  %s  %s\n", e.SpanID, line)
		}
	}
}

func renderTranscriptStep(w io.Writer, st *obsTranscriptStep, indent string, root bool) {
	parts := []string{st.Kind + " " + st.Label}
	if st.Provider != "" {
		parts[0] += " (" + st.Provider + ")"
	}
	parts = append(parts, "+"+ms(st.OffsetMs), ms(st.DurationMs))
	if st.TTFTMs != nil {
		parts = append(parts, "ttft "+ms(*st.TTFTMs))
	}
	if st.Tokens != nil {
		parts = append(parts, tokensText(*st.Tokens))
	}
	if st.CostUSD != nil {
		parts = append(parts, formatUSD(*st.CostUSD)+" "+st.CostSource)
	}
	if st.Retries > 0 {
		parts = append(parts, fmt.Sprintf("retries %d", st.Retries))
	}
	if st.FinishReasons != "" {
		parts = append(parts, "finish "+st.FinishReasons)
	}
	switch {
	case st.Failed && st.ErrorType != "":
		parts = append(parts, "FAILED "+st.ErrorType)
	case st.Failed:
		parts = append(parts, "FAILED")
	case st.ErrorType == genai.ErrorTypeCanceled:
		parts = append(parts, "canceled")
	}
	prefix := indent
	if !root {
		prefix += "└─ "
	}
	fmt.Fprintf(w, "%s%s\n", prefix, strings.Join(parts, "  "))
	child := indent
	if !root {
		child += "   "
	}
	for _, m := range st.Messages {
		head := m.Kind
		if m.Role != "" {
			head += " " + m.Role
		}
		if m.Truncated {
			head += " (truncated)"
		}
		fmt.Fprintf(w, "%s  │ %s:\n", child, head)
		for _, line := range strings.Split(m.Body, "\n") {
			fmt.Fprintf(w, "%s  │   %s\n", child, line)
		}
	}
	for _, c := range st.Children {
		renderTranscriptStep(w, c, child, false)
	}
}

func tokensText(t obsTranscriptTokens) string {
	s := fmt.Sprintf("in %s out %s", thousands(int(t.Input)), thousands(int(t.Output)))
	for _, f := range []struct {
		name string
		n    int64
	}{{"cache_read", t.CacheRead}, {"cache_write", t.CacheWrite}, {"reasoning", t.Reasoning}} {
		if f.n > 0 {
			s += fmt.Sprintf(" %s %s", f.name, thousands(int(f.n)))
		}
	}
	return s
}

func transcriptTotalsLine(t obsTranscriptTotals) string {
	line := fmt.Sprintf("totals: %d %s, %d %s, %d %s, %d failed; tokens %s",
		t.ModelCalls, plural(t.ModelCalls, "model call", "model calls"), t.ToolCalls, plural(t.ToolCalls, "tool call", "tool calls"),
		t.AgentTurns, plural(t.AgentTurns, "agent turn", "agent turns"), t.Failed, tokensText(t.Tokens))
	if t.CostUSD != nil {
		return line + "; cost " + formatUSD(*t.CostUSD) + " (" + t.CostSource + ")"
	}
	return line + "; no cost reported"
}
