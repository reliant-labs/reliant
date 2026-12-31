package genai

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"unicode/utf8"

	"go.opentelemetry.io/otel/trace"
)

// The score contract: one judgment about one target (a span, a trace, a
// conversation or an eval sample). A score reaches the tenant's scores table
// three ways, and every name below is what they agree on (semver 1, never
// renamed in place):
//
//  1. An OTLP log record whose event name is EventEvaluationResult — the
//     GenAI conventions' evaluation event — carrying the gen_ai.evaluation.*
//     attributes, plus the forge.ai.score.* ones for what the conventions do
//     not name. RecordScore writes one; any SDK that emits the conventions'
//     event needs nothing new.
//  2. The control plane's ScoresService.CreateScore, with the same fields.
//  3. End-user feedback as the product event EventAIFeedback, with the
//     FeedbackProp* properties, from the browser's track() or the backend's
//     observe.Track. It travels the product-event pipeline (consent and PII
//     guards included) and is materialised into a score at ingest.
//
// No score carries prompt or completion content: a comment is the judge's or
// reviewer's rationale, bounded to MaxScoreCommentLen.

// EventEvaluationResult is the GenAI conventions' evaluation event
// (Development stability): a log record with this event name, parented to
// the span it judges where possible.
const EventEvaluationResult = "gen_ai.evaluation.result"

// gen_ai.evaluation.* attributes (OTel GenAI semantic conventions, events).
const (
	// AttrEvaluationName is the score's name ("helpfulness",
	// "user_feedback"). Required.
	AttrEvaluationName = "gen_ai.evaluation.name"
	// AttrEvaluationScoreValue is a numeric or boolean score's value, a
	// double (a boolean is 1 or 0).
	AttrEvaluationScoreValue = "gen_ai.evaluation.score.value"
	// AttrEvaluationScoreLabel is a categorical score's label ("pass",
	// "relevant"); low cardinality.
	AttrEvaluationScoreLabel = "gen_ai.evaluation.score.label"
	// AttrEvaluationExplanation is the rationale for the score, from a judge
	// or a reviewer.
	AttrEvaluationExplanation = "gen_ai.evaluation.explanation"
)

// forge.ai.score.* attributes: what the conventions' event does not name.
const (
	// AttrScoreID is the score's id. A newer record with the same id
	// replaces the older one (an edit). Absent, the id is derived at ingest
	// from the target, the name, the source and the author, so the same
	// evaluator re-scoring the same target replaces its earlier score.
	AttrScoreID = "forge.ai.score.id"
	// AttrScoreType is the score's ScoreType. Absent, ingest reads a record
	// with a label and no value as categorical, and anything else as
	// numeric.
	AttrScoreType = "forge.ai.score.type"
	// AttrScoreText is a text score's text.
	AttrScoreText = "forge.ai.score.text"
	// AttrScoreSource is the score's ScoreSource. Absent, it is SourceCode
	// on an evaluation event.
	AttrScoreSource = "forge.ai.score.source"
	// AttrScoreAuthor is who produced the score: a person's opaque id, or an
	// evaluator's key and version ("helpfulness-judge@3").
	AttrScoreAuthor = "forge.ai.score.author"
	// AttrScoreTraceID is the judged trace (32 hex), for a record that is
	// not parented to it. It wins over the record's own trace context.
	AttrScoreTraceID = "forge.ai.score.trace_id"
	// AttrScoreSpanID is the judged span (16 hex), with AttrScoreTraceID.
	AttrScoreSpanID = "forge.ai.score.span_id"
	// AttrScoreSampleID is the judged eval sample (an offline eval run's
	// dataset item).
	AttrScoreSampleID = "forge.ai.score.sample_id"
)

// A conversation target is AttrConversationID (gen_ai.conversation.id), the
// key the conversation's spans already carry.

// ScoreType is how a score's value is read: Langfuse's four.
type ScoreType string

const (
	// ScoreNumeric is a number in Score.Value.
	ScoreNumeric ScoreType = "numeric"
	// ScoreBoolean is 1 (true) or 0 (false) in Score.Value.
	ScoreBoolean ScoreType = "boolean"
	// ScoreCategorical is a label in Score.Label.
	ScoreCategorical ScoreType = "categorical"
	// ScoreText is free text in Score.Text.
	ScoreText ScoreType = "text"
)

// ScoreSource is what produced a score.
type ScoreSource string

const (
	// SourceUserFeedback is an end user's feedback (EventAIFeedback).
	SourceUserFeedback ScoreSource = "user_feedback"
	// SourceLLMJudge is an LLM-as-judge evaluator.
	SourceLLMJudge ScoreSource = "llm_judge"
	// SourceCode is a code evaluator, the default on an evaluation event.
	SourceCode ScoreSource = "code"
	// SourceHuman is a person reviewing (an annotation queue).
	SourceHuman ScoreSource = "human"
	// SourceAPI is a score written through ScoresService.CreateScore.
	SourceAPI ScoreSource = "api"
)

// ScoreNameUserFeedback is the name of an end user's thumbs-up or -down: the
// score an EventAIFeedback with no FeedbackPropName becomes.
const ScoreNameUserFeedback = "user_feedback"

// The end-user feedback product event. Its name is EventAIFeedback (so
// event.name "product.ai_feedback" on a backend record, and the browser's
// track span named the same), and its properties are the FeedbackProp* keys
// below. At least one target is required: FeedbackPropTraceID (with
// FeedbackPropSpanID for one span) or FeedbackPropConversationID. Any other
// property is kept on the score as an attribute (an app's own message id,
// say). There is no comment property: an end user's free text is content,
// which is opt-in capture's, not a product event's.
//
//	track("ai_feedback", {conversation_id: chatId, value: 1}) // thumbs up
const (
	// EventAIFeedback is the product event's name.
	EventAIFeedback = "ai_feedback"
	// FeedbackPropTraceID is the judged trace's id (32 hex).
	FeedbackPropTraceID = "trace_id"
	// FeedbackPropSpanID is the judged span's id (16 hex), with the trace.
	FeedbackPropSpanID = "span_id"
	// FeedbackPropConversationID is the judged conversation: the
	// gen_ai.conversation.id its spans carry.
	FeedbackPropConversationID = "conversation_id"
	// FeedbackPropValue is the value: 1 for thumbs-up, 0 for thumbs-down,
	// or a number for a FeedbackPropType of numeric (a star rating).
	FeedbackPropValue = "value"
	// FeedbackPropName is the score's name; absent, ScoreNameUserFeedback.
	FeedbackPropName = "name"
	// FeedbackPropType is the score's type; absent, ScoreBoolean.
	FeedbackPropType = "type"
	// FeedbackPropScoreID is the score's id (AttrScoreID). Set it when one
	// target takes several feedbacks — one per assistant reply in a
	// conversation, say "<message id>" — so each is its own score and the
	// user changing their mind replaces it. Ingest scopes it to the user
	// (the stored id is derived from it, the name and user.id), so two
	// users' feedback on one reply stays two scores. Absent, the derived id
	// is one per target, name and user.
	FeedbackPropScoreID = "score_id"
)

// Bounds on a score's free text, in characters. Longer values are cut.
const (
	MaxScoreNameLen    = 64
	MaxScoreLabelLen   = 128
	MaxScoreCommentLen = 2048
	MaxScoreTextLen    = 2048
)

var scoreNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}$`)

// Score is one judgment about one target.
type Score struct {
	// ID is the score's id; empty, ingest derives one (see AttrScoreID).
	ID string
	// Name is what was judged ("helpfulness"). Required.
	Name string
	// Type is how Value, Label or Text is read. Required.
	Type ScoreType
	// Value is a numeric score's number, or a boolean's 1 or 0.
	Value float64
	// Label is a categorical score's label.
	Label string
	// Text is a text score's text.
	Text string
	// Comment is the rationale.
	Comment string
	// Source is what produced the score; empty is SourceCode.
	Source ScoreSource
	// Author is the person's opaque id, or the evaluator's key and version.
	Author string

	// The target: a span (TraceID and SpanID), a trace (TraceID alone), a
	// conversation (ConversationID) or an eval sample (SampleID). At least
	// one is required.
	TraceID        trace.TraceID
	SpanID         trace.SpanID
	ConversationID string
	SampleID       string
	// ResponseID is the judged model response's id (gen_ai.response.id),
	// when the span is not known.
	ResponseID string
}

// Errors Validate returns.
var (
	ErrScoreName   = errors.New("genai: score name must match [A-Za-z][A-Za-z0-9_.:-]{0,63}")
	ErrScoreType   = errors.New("genai: unknown score type")
	ErrScoreValue  = errors.New("genai: score value does not fit its type")
	ErrScoreSource = errors.New("genai: unknown score source")
	ErrScoreTarget = errors.New("genai: a score needs a target: a trace, a conversation, an eval sample or a response id")
)

// Validate reports whether s is a score every way in accepts.
func (s Score) Validate() error {
	if !scoreNameRE.MatchString(s.Name) {
		return ErrScoreName
	}
	switch s.Type {
	case ScoreNumeric:
		if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
			return fmt.Errorf("%w: a numeric score must be finite, got %v", ErrScoreValue, s.Value)
		}
	case ScoreBoolean:
		if s.Value != 0 && s.Value != 1 {
			return fmt.Errorf("%w: a boolean is 1 or 0, got %v", ErrScoreValue, s.Value)
		}
	case ScoreCategorical:
		if s.Label == "" {
			return fmt.Errorf("%w: a categorical score needs a label", ErrScoreValue)
		}
	case ScoreText:
		if s.Text == "" {
			return fmt.Errorf("%w: a text score needs text", ErrScoreValue)
		}
	default:
		return fmt.Errorf("%w %q", ErrScoreType, s.Type)
	}
	if s.Source != "" && !ValidScoreSource(s.Source) {
		return fmt.Errorf("%w %q", ErrScoreSource, s.Source)
	}
	if s.SpanID.IsValid() && !s.TraceID.IsValid() {
		return fmt.Errorf("%w: a span target needs its trace id", ErrScoreTarget)
	}
	if !s.TraceID.IsValid() && s.ConversationID == "" && s.SampleID == "" && s.ResponseID == "" {
		return ErrScoreTarget
	}
	return nil
}

// ValidScoreType reports whether t is one of the four score types.
func ValidScoreType(t ScoreType) bool {
	switch t {
	case ScoreNumeric, ScoreBoolean, ScoreCategorical, ScoreText:
		return true
	}
	return false
}

// ValidScoreSource reports whether src is one of the score sources.
func ValidScoreSource(src ScoreSource) bool {
	switch src {
	case SourceUserFeedback, SourceLLMJudge, SourceCode, SourceHuman, SourceAPI:
		return true
	}
	return false
}

// Attrs is s as an evaluation event's record attributes: event.name
// EventEvaluationResult first (so a record that travels as a JSON log line,
// whose OTLP event name is lost, is still recognised), then the
// gen_ai.evaluation.* and forge.ai.score.* keys. Free text is cut to its
// bound. It does not validate s.
func (s Score) Attrs() []slog.Attr {
	src := s.Source
	if src == "" {
		src = SourceCode
	}
	out := []slog.Attr{
		slog.String("event.name", EventEvaluationResult),
		slog.String(AttrEvaluationName, truncate(s.Name, MaxScoreNameLen)),
		slog.String(AttrScoreType, string(s.Type)),
		slog.String(AttrScoreSource, string(src)),
	}
	switch s.Type {
	case ScoreNumeric, ScoreBoolean:
		out = append(out, slog.Float64(AttrEvaluationScoreValue, s.Value))
	}
	str := func(key, v string, max int) {
		if v != "" {
			out = append(out, slog.String(key, truncate(v, max)))
		}
	}
	str(AttrEvaluationScoreLabel, s.Label, MaxScoreLabelLen)
	str(AttrScoreText, s.Text, MaxScoreTextLen)
	str(AttrEvaluationExplanation, s.Comment, MaxScoreCommentLen)
	str(AttrScoreID, s.ID, 128)
	str(AttrScoreAuthor, s.Author, 256)
	if s.TraceID.IsValid() {
		out = append(out, slog.String(AttrScoreTraceID, s.TraceID.String()))
	}
	if s.SpanID.IsValid() {
		out = append(out, slog.String(AttrScoreSpanID, s.SpanID.String()))
	}
	str(AttrConversationID, s.ConversationID, 256)
	str(AttrScoreSampleID, s.SampleID, 256)
	str(AttrResponseID, s.ResponseID, 256)
	return out
}

// RecordScore writes s as one INFO evaluation event through logger: pass the
// app's process logger (observe.FromContext(ctx) in a forge app), so the
// record takes the same shipping path as the app's other logs, stdout or the
// OTLP bridge. The target is named explicitly (AttrScoreTraceID,
// AttrScoreSpanID) rather than through ctx, so an evaluator scoring a span it
// is not running inside needs nothing else. It returns Validate's error and
// writes nothing when s is not a valid score.
//
//	err := genai.RecordScore(ctx, observe.FromContext(ctx), genai.Score{
//		Name: "cites_source", Type: genai.ScoreBoolean, Value: 1,
//		Source: genai.SourceCode, Author: "cites-source@2",
//		TraceID: span.SpanContext().TraceID(), SpanID: span.SpanContext().SpanID(),
//	})
func RecordScore(ctx context.Context, logger *slog.Logger, s Score) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if logger == nil {
		logger = slog.Default()
	}
	logger.LogAttrs(ctx, slog.LevelInfo, EventEvaluationResult, s.Attrs()...)
	return nil
}

func truncate(s string, max int) string {
	if len(s) <= max || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}
