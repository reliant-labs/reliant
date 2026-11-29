package runtime

import (
	"strings"
	"testing"
)

const providerTimeoutSummary = "Request to the AI provider timed out"

// The prod card (chat 4d6e6e12) read "Request to the AI provider timed out"
// for an approval whose UPDATE of the chat row waited out its deadline on a
// row lock. No provider was involved; the summary must say what timed out.
func TestTimeoutSummaryNamesTheRealCause(t *testing.T) {
	// The activity's own error, as the activity wrapper reports it.
	approvalRaw := "failed to mark chat unread: update chat unread: failed to update chat unread: update chats: timeout: context deadline exceeded"

	cases := []struct {
		name         string
		activityType string
		errMsg       string
		want         string
	}{
		{
			name:         "a database statement cut short by its deadline",
			activityType: "ApprovalCreate",
			errMsg:       approvalRaw,
			want:         databaseTimeoutSummary,
		},
		{
			name:   "the same failure at the workflow, read from its Temporal frame",
			errMsg: "activity error (type: ApprovalCreate, scheduledEventID: 12, startedEventID: 13, identity: worker-1): " + approvalRaw + " (type: wrapError, retryable: true)",
			want:   databaseTimeoutSummary,
		},
		{
			name:   "a database timeout with no activity known",
			errMsg: approvalRaw,
			want:   databaseTimeoutSummary,
		},
		{
			name:   "postgres statement_timeout",
			errMsg: "list chats: ERROR: canceling statement due to statement timeout (SQLSTATE 57014)",
			want:   databaseTimeoutSummary,
		},
		{
			name:   "postgres lock_timeout",
			errMsg: "lock trigger: ERROR: canceling statement due to lock timeout (SQLSTATE 55P03)",
			want:   databaseTimeoutSummary,
		},
		{
			name:         "a non-LLM step that ran out of time",
			activityType: "ApprovalCreate",
			errMsg:       "emit blocked: context deadline exceeded",
			want:         "A workflow step took too long and timed out",
		},
		{
			name:   "Temporal's start-to-close timeout of a non-LLM step",
			errMsg: "activity error (type: QuestionCreate, scheduledEventID: 5, startedEventID: 6, identity: w): activity StartToClose timeout (type: StartToClose)",
			want:   "A workflow step took too long and timed out",
		},
		{
			name:         "a tool step that ran out of time",
			activityType: "ExecuteTools",
			errMsg:       "execute tools: context deadline exceeded",
			want:         "A tool call took too long and timed out",
		},
		{
			name:         "a real LLM timeout keeps the provider message",
			activityType: "CallLLM",
			errMsg:       "context deadline exceeded: timeout waiting for LLM response",
			want:         providerTimeoutSummary,
		},
		{
			name:   "a real LLM timeout at the workflow keeps the provider message",
			errMsg: "activity error (type: CallLLM, scheduledEventID: 5, startedEventID: 6, identity: w): activity StartToClose timeout (type: StartToClose)",
			want:   providerTimeoutSummary,
		},
		{
			name:   "with no activity known a bare timeout keeps the provider message",
			errMsg: "context deadline exceeded: timeout waiting for LLM response",
			want:   providerTimeoutSummary,
		},
		{
			name:         "a provider gateway timeout in an LLM call",
			activityType: "CallLLM",
			errMsg:       "litellm: 504 gateway timeout",
			want:         "The AI provider timed out",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			if tc.activityType != "" {
				got = extractActivityErrorSummary(tc.activityType, tc.errMsg)
			} else {
				got = extractLLMErrorSummary(tc.errMsg)
			}
			if got != tc.want {
				t.Errorf("summary = %q, want %q", got, tc.want)
			}
		})
	}
}

// A non-LLM step's failures that are not timeouts keep their summaries: the
// step reading changes only what a timeout is attributed to.
func TestStepTimeoutLeavesOtherSummariesAlone(t *testing.T) {
	for _, tc := range []struct{ errMsg, wantPart string }{
		{"create approval: ERROR: deadlock detected (SQLSTATE 40P01)", "retrying"},
		{"create approval: context canceled", "Stopped"},
		{"create approval: timeout: context canceled", "Stopped"},
	} {
		got := extractActivityErrorSummary("ApprovalCreate", tc.errMsg)
		if !strings.Contains(got, tc.wantPart) {
			t.Errorf("summary of %q = %q, want it to mention %q", tc.errMsg, got, tc.wantPart)
		}
		if strings.Contains(got, "AI provider") {
			t.Errorf("summary of %q blames the AI provider: %q", tc.errMsg, got)
		}
	}
}

func TestFailedActivityType(t *testing.T) {
	for raw, want := range map[string]string{
		"activity error (type: ApprovalCreate, scheduledEventID: 1, startedEventID: 2, identity: w): boom":                                                                                                      "ApprovalCreate",
		"child workflow execution error (type: Child, workflowID: a, runID: b, initiatedEventID: 1, startedEventID: 2): activity error (type: CallLLM, scheduledEventID: 3, startedEventID: 4, identity: w): x": "CallLLM",
		"update chats: timeout: context deadline exceeded": "",
	} {
		if got := failedActivityType(raw); got != want {
			t.Errorf("failedActivityType(%q) = %q, want %q", raw, got, want)
		}
	}
}
