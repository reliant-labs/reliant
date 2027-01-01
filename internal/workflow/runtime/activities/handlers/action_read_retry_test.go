// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// scriptedCall is what one call of the scripted action answers.
type scriptedCall struct {
	res *httpaction.Result
	err error
}

func ok200() scriptedCall {
	return scriptedCall{res: &httpaction.Result{StatusCode: 200, Data: map[string]any{}}}
}

func unavailable(content string) scriptedCall {
	return scriptedCall{res: &httpaction.Result{IsError: true, Retryable: true, StatusCode: 503, Content: content}}
}

// limited is a rate limit the rate-limit wait knows (the runner or executor
// marked it).
func limited() scriptedCall {
	return scriptedCall{res: &httpaction.Result{IsError: true, Retryable: true, StatusCode: 429, Content: "slow down",
		RateLimited: httpaction.RateLimitTooManyRequests}}
}

// scripted is an action over the answers in order, the last one repeating,
// and how many calls it has had. A write when mutates. Steps may call it side
// by side.
func scripted(t *testing.T, mutates bool, answers ...scriptedCall) (*ActionActivity, types.ActivityInput, *int) {
	t.Helper()
	src := signManifest
	if mutates {
		src = strings.Replace(src, "placement: server\n", "placement: server\n    mutates: true\n", 1)
	}
	m, err := manifest.Parse([]byte(src), manifest.TrustCurated)
	require.NoError(t, err)
	var mu sync.Mutex
	calls := new(int)
	reg := httpaction.NewExecutorRegistry()
	require.NoError(t, reg.Register("signer.sign", func(context.Context, httpaction.ExecutorCall) (*httpaction.Result, error) {
		mu.Lock()
		next := answers[min(*calls, len(answers)-1)]
		*calls++
		mu.Unlock()
		if next.res == nil {
			return nil, next.err
		}
		res := *next.res
		return &res, nil
	}))
	a := NewActionActivityWith(catalog.New([]*reliantv1.IntegrationManifest{m}),
		httpaction.NewRunner(netguard.New()).WithExecutors(reg), staticCred{id: "conn_s", secret: "k-secret-9"})
	input := types.ActivityInput{
		Runtime: types.RuntimeContext{WorkflowID: "run-1", StepID: "sign"},
		Node: &reliantv1.Node{Id: "sign", Type: "action", Args: &reliantv1.Node_Action{Action: &reliantv1.ActionArgs{
			Uses: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "signer/sign@1"}},
			With: map[string]*structpb.Value{"text": structpb.NewStringValue("hello")},
		}}},
	}
	return a, input, calls
}

// runStep runs the action as one step of a workflow with a ladder of
// attempts, and returns what the graph gets.
func runStep(t *testing.T, a *ActionActivity, input types.ActivityInput, attempts int32) *reliantv1.ActionOutput {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivity(a.Execute)
	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: attempts},
		})
		var out reliantv1.ActionOutput
		if err := workflow.ExecuteActivity(ctx, a.Execute, input).Get(ctx, &out); err != nil {
			return "", err
		}
		encoded, err := protojson.Marshal(&out)
		return string(encoded), err
	})
	require.NoError(t, env.GetWorkflowError(), "the step never fails for what its action answered")
	var encoded string
	require.NoError(t, env.GetWorkflowResult(&encoded))
	out := &reliantv1.ActionOutput{}
	require.NoError(t, protojson.Unmarshal([]byte(encoded), out))
	return out
}

// failedOutput is the output of a failed call, as the graph has always got it.
func failedOutput(status int32, retryable bool, content string) *reliantv1.ActionOutput {
	return &reliantv1.ActionOutput{Uses: "signer/sign@1", ConnectionId: "conn_s",
		IsError: true, Retryable: retryable, StatusCode: status, Content: content}
}

func assertOutput(t *testing.T, want, got *reliantv1.ActionOutput) {
	t.Helper()
	assert.True(t, proto.Equal(want, got), "want %v, got %v", want, got)
}

// A read gets one more try after a transient failure, and only the first
// attempt of a step is ever tried again for one, whatever else spent the
// attempts before it.
func TestActionNodeTriesAFailedReadOnceMore(t *testing.T) {
	t.Parallel()

	ladder := types.StepActivityMaxAttempts
	cases := map[string]struct {
		mutates bool
		ladder  int32
		answers []scriptedCall
		calls   int
		// want is nil when the graph sees the success.
		want *reliantv1.ActionOutput
	}{
		"a read recovers on its second try": {
			ladder: ladder, answers: []scriptedCall{unavailable("first"), ok200()}, calls: 2,
		},
		"a read failing twice answers with what the second got": {
			ladder: ladder, answers: []scriptedCall{unavailable("first"), unavailable("second"), ok200()}, calls: 2,
			want: failedOutput(503, true, "second"),
		},
		"no answer at all is tried again too": {
			ladder: ladder, calls: 2,
			answers: []scriptedCall{{res: &httpaction.Result{IsError: true, Retryable: true, Content: "could not reach it"}}, ok200()},
		},
		"a write is never tried again": {
			mutates: true, ladder: ladder, answers: []scriptedCall{unavailable("first"), ok200()}, calls: 1,
			want: failedOutput(503, true, "first"),
		},
		"a permanent failure is not tried again": {
			ladder: ladder, calls: 1,
			answers: []scriptedCall{{res: &httpaction.Result{IsError: true, StatusCode: http.StatusBadRequest, Content: "bad"}}, ok200()},
			want:    failedOutput(400, false, "bad"),
		},
		"a 503 on the step's last attempt answers as it always did": {
			ladder: ladder, calls: int(ladder),
			answers: []scriptedCall{limited(), limited(), limited(), limited(), unavailable("last"), ok200()},
			want:    failedOutput(503, true, "last"),
		},
		"a 429 nothing marked as a rate limit answers at once": {
			ladder: ladder, calls: 1,
			answers: []scriptedCall{{res: &httpaction.Result{IsError: true, Retryable: true, StatusCode: 429, Content: "limit"}}, ok200()},
			want:    failedOutput(429, true, "limit"),
		},
		"nor does a quota 403 nothing marked": {
			ladder: ladder, calls: 1,
			answers: []scriptedCall{{res: &httpaction.Result{IsError: true, Retryable: true, StatusCode: 403, Content: "quota"}}, ok200()},
			want:    failedOutput(403, true, "quota"),
		},
		"nor does a rate limit sent as a 400": {
			ladder: ladder, calls: 1,
			answers: []scriptedCall{{res: &httpaction.Result{IsError: true, Retryable: true, StatusCode: 400, Content: "20429"}}, ok200()},
			want:    failedOutput(400, true, "20429"),
		},
		"a rate limit is waited out as before": {
			ladder: ladder, answers: []scriptedCall{limited(), limited(), ok200()}, calls: 3,
		},
		"a rate limit then a 503 answers with the 503": {
			ladder: ladder, answers: []scriptedCall{limited(), unavailable("second"), ok200()}, calls: 2,
			want: failedOutput(503, true, "second"),
		},
		"a 503 then a rate limit waits out the limit": {
			ladder: ladder, answers: []scriptedCall{unavailable("first"), limited(), ok200()}, calls: 3,
		},
		"a 503, a rate limit and another 503 stops at the second 503": {
			ladder: ladder, answers: []scriptedCall{unavailable("first"), limited(), unavailable("third"), ok200()}, calls: 3,
			want: failedOutput(503, true, "third"),
		},
		"a 503 then a rate limit that never lifts ends with the ladder": {
			ladder: ladder, answers: []scriptedCall{unavailable("first"), limited()}, calls: int(ladder),
			want: failedOutput(429, true, "slow down"),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, input, calls := scripted(t, tc.mutates, tc.answers...)
			out := runStep(t, a, input, tc.ladder)
			assert.Equal(t, tc.calls, *calls)
			if tc.want == nil {
				assert.False(t, out.GetIsError(), out.GetContent())
				assert.EqualValues(t, 200, out.GetStatusCode())
				return
			}
			assertOutput(t, tc.want, out)
		})
	}
}

// A call that returned no result (a refused credential, an executor's own
// error) carries no retryable verdict, so it answers at once.
func TestActionNodeDoesNotTryAReadAgainForAnError(t *testing.T) {
	t.Parallel()

	a, input, calls := scripted(t, false, scriptedCall{err: errors.New("no such thing")}, ok200())
	out := runStep(t, a, input, types.StepActivityMaxAttempts)

	assert.Equal(t, 1, *calls)
	assert.True(t, out.GetIsError())
	assert.False(t, out.GetRetryable())
}

// A call cut off by its own context (a pause, a worker stopping) is not the
// provider's failure, so it is not tried again.
func TestActionNodeDoesNotTryAReadAgainOnceItsContextEnded(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a, input, calls := scripted(t, false, unavailable("cut off"))
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.SetWorkerOptions(worker.Options{BackgroundActivityContext: ctx})
	env.RegisterActivity(a.Execute)

	val, err := env.ExecuteActivity(a.Execute, input)

	require.NoError(t, err)
	var out reliantv1.ActionOutput
	require.NoError(t, val.Get(&out))
	assert.Equal(t, 1, *calls)
	assert.Equal(t, "cut off", out.GetContent())
}

// Only the first of at least two attempts has one more try. A retry policy
// the server sends is its word for how many there are (the test environment
// sends none).
func TestTriesReadAgain(t *testing.T) {
	t.Parallel()

	ladder := func(attempt, maxAttempts int32) activity.Info {
		return activity.Info{Attempt: attempt, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: maxAttempts}}
	}
	assert.True(t, triesReadAgain(ladder(1, 2)))
	assert.True(t, triesReadAgain(activity.Info{Attempt: 1}), "no policy sent: the graph step's ladder")
	assert.False(t, triesReadAgain(ladder(1, 1)), "the step's only attempt is its last")
	assert.False(t, triesReadAgain(ladder(2, 5)))
}

// Outside an activity there is no attempt to fail.
func TestReadRetryNeedsAnActivity(t *testing.T) {
	t.Parallel()

	assert.Nil(t, readRetry(context.Background(), &reliantv1.ActionSpec{}, unavailable("first").res))
}
