package genai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

var (
	testTraceID = trace.TraceID{0x0a, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	testSpanID  = trace.SpanID{0x0b, 1, 2, 3, 4, 5, 6, 7}
)

func TestScoreValidate(t *testing.T) {
	ok := Score{Name: "helpfulness", Type: ScoreNumeric, Value: 4, TraceID: testTraceID}
	for name, tc := range map[string]struct {
		s    Score
		want error
	}{
		"numeric on a trace":        {ok, nil},
		"boolean on a span":         {Score{Name: "cites_source", Type: ScoreBoolean, Value: 1, TraceID: testTraceID, SpanID: testSpanID}, nil},
		"categorical on a chat":     {Score{Name: "intent", Type: ScoreCategorical, Label: "refund", ConversationID: "chat-1"}, nil},
		"text on a sample":          {Score{Name: "notes", Type: ScoreText, Text: "too long", SampleID: "s-1"}, nil},
		"response id alone":         {Score{Name: "relevance", Type: ScoreNumeric, ResponseID: "chatcmpl-1"}, nil},
		"empty name":                {Score{Type: ScoreNumeric, TraceID: testTraceID}, ErrScoreName},
		"name with a space":         {Score{Name: "is good", Type: ScoreNumeric, TraceID: testTraceID}, ErrScoreName},
		"unknown type":              {Score{Name: "x", Type: "stars", TraceID: testTraceID}, ErrScoreType},
		"boolean of 2":              {Score{Name: "x", Type: ScoreBoolean, Value: 2, TraceID: testTraceID}, ErrScoreValue},
		"categorical with no label": {Score{Name: "x", Type: ScoreCategorical, TraceID: testTraceID}, ErrScoreValue},
		"text with no text":         {Score{Name: "x", Type: ScoreText, TraceID: testTraceID}, ErrScoreValue},
		"unknown source":            {Score{Name: "x", Type: ScoreNumeric, TraceID: testTraceID, Source: "gut"}, ErrScoreSource},
		"no target":                 {Score{Name: "x", Type: ScoreNumeric}, ErrScoreTarget},
		"span with no trace":        {Score{Name: "x", Type: ScoreNumeric, SpanID: testSpanID}, ErrScoreTarget},
	} {
		t.Run(name, func(t *testing.T) {
			if err := tc.s.Validate(); !errors.Is(err, tc.want) {
				t.Errorf("Validate() = %v, want %v", err, tc.want)
			}
		})
	}
}

// RecordScore writes the conventions' evaluation event with the forge keys a
// scores view reads, the target named explicitly.
func TestRecordScoreWritesTheEvaluationEvent(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	err := RecordScore(context.Background(), logger, Score{
		Name: "cites_source", Type: ScoreBoolean, Value: 1, Comment: strings.Repeat("é", MaxScoreCommentLen+10),
		Source: SourceLLMJudge, Author: "cites-source@2", TraceID: testTraceID, SpanID: testSpanID,
	})
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("not one JSON record: %v\n%s", err, buf.String())
	}
	for k, want := range map[string]string{
		"msg": EventEvaluationResult, "level": "INFO", "event.name": EventEvaluationResult,
		AttrEvaluationName: "cites_source", AttrScoreType: "boolean",
		AttrScoreSource: "llm_judge", AttrScoreAuthor: "cites-source@2",
		AttrScoreTraceID: testTraceID.String(), AttrScoreSpanID: testSpanID.String(),
	} {
		if got, _ := rec[k].(string); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if got := rec[AttrEvaluationScoreValue]; got != float64(1) {
		t.Errorf("score value = %v (%T), want JSON number 1", got, got)
	}
	if c, _ := rec[AttrEvaluationExplanation].(string); len([]rune(c)) != MaxScoreCommentLen {
		t.Errorf("explanation is %d characters, want it cut to %d", len([]rune(c)), MaxScoreCommentLen)
	}
	for _, k := range []string{AttrEvaluationScoreLabel, AttrScoreText, AttrScoreID, AttrConversationID} {
		if _, ok := rec[k]; ok {
			t.Errorf("%s is set on a score that has none", k)
		}
	}
}

func TestRecordScoreWritesNumericValues(t *testing.T) {
	for _, tc := range []struct {
		typ   ScoreType
		value float64
	}{
		{ScoreNumeric, 0.75},
		{ScoreNumeric, 0},
		{ScoreBoolean, 1},
		{ScoreBoolean, 0},
	} {
		var buf bytes.Buffer
		err := RecordScore(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)), Score{
			Name: "quality", Type: tc.typ, Value: tc.value, TraceID: testTraceID,
		})
		if err != nil {
			t.Fatal(err)
		}
		var rec map[string]any
		if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
			t.Fatal(err)
		}
		if got := rec[AttrEvaluationScoreValue]; got != tc.value {
			t.Errorf("%s score value = %v (%T), want JSON number %v", tc.typ, got, got, tc.value)
		}
	}
}

func TestRecordScoreRejectsNonFiniteValues(t *testing.T) {
	for name, value := range map[string]float64{
		"NaN":               math.NaN(),
		"positive infinity": math.Inf(1),
		"negative infinity": math.Inf(-1),
	} {
		t.Run(name, func(t *testing.T) {
			s := Score{Name: "quality", Type: ScoreNumeric, Value: value, TraceID: testTraceID}
			if err := s.Validate(); !errors.Is(err, ErrScoreValue) {
				t.Errorf("Validate() = %v, want ErrScoreValue", err)
			}
			var buf bytes.Buffer
			if err := RecordScore(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)), s); !errors.Is(err, ErrScoreValue) {
				t.Errorf("RecordScore() = %v, want ErrScoreValue", err)
			}
			if buf.Len() != 0 {
				t.Errorf("wrote %q", buf.String())
			}
		})
	}
}

func TestRecordScoreDefaultsTheSourceToCode(t *testing.T) {
	var buf bytes.Buffer
	if err := RecordScore(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)),
		Score{Name: "intent", Type: ScoreCategorical, Label: "refund", ConversationID: "chat-1"}); err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	_ = json.Unmarshal(buf.Bytes(), &rec)
	if rec[AttrScoreSource] != string(SourceCode) || rec[AttrEvaluationScoreLabel] != "refund" || rec[AttrConversationID] != "chat-1" {
		t.Errorf("record = %v", rec)
	}
	if _, ok := rec[AttrEvaluationScoreValue]; ok {
		t.Error("a categorical score carries a value")
	}
}

func TestRecordScoreWritesNothingForAnInvalidScore(t *testing.T) {
	var buf bytes.Buffer
	if err := RecordScore(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)), Score{Name: "x", Type: ScoreNumeric}); !errors.Is(err, ErrScoreTarget) {
		t.Fatalf("err = %v, want ErrScoreTarget", err)
	}
	if buf.Len() != 0 {
		t.Errorf("wrote %q", buf.String())
	}
}

// The feedback event's name is a legal product event name, and its property
// keys are legal web-runtime prop keys (PROP_KEY_RE).
func TestFeedbackEventNamesAreProductEventNames(t *testing.T) {
	if !regexpMatch(`^[a-z][a-z0-9_]{0,63}$`, EventAIFeedback) {
		t.Errorf("EventAIFeedback %q is not a product event name", EventAIFeedback)
	}
	for _, k := range []string{FeedbackPropTraceID, FeedbackPropSpanID, FeedbackPropConversationID, FeedbackPropValue, FeedbackPropName, FeedbackPropType, FeedbackPropScoreID} {
		if !regexpMatch(`^[a-z0-9_.]{1,64}$`, k) {
			t.Errorf("prop %q is not a product event prop key", k)
		}
	}
	if !ValidScoreSource(SourceUserFeedback) || !scoreNameRE.MatchString(ScoreNameUserFeedback) {
		t.Error("user feedback is not a valid score")
	}
}

func regexpMatch(pattern, s string) bool { return regexp.MustCompile(pattern).MatchString(s) }
