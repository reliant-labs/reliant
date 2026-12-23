package launch

import (
	"context"
	"crypto/sha256"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func parseVerdictWorkflow(t *testing.T, def string) *reliantv1.Workflow {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(def))
	require.NoError(t, err)
	return wf
}

// authoredLoader resolves refs as a listing does, over one user's workflows.
func authoredLoader(user string, defs map[string]string) validation.WorkflowLoader {
	return workflowsource.DraftLoader(context.Background(), verdictStore(defs), user, nil)
}

// ListWorkflows asks for every saved workflow's findings on every call: they
// are computed once, and are the ones a direct analysis finds.
func TestAnalyzeAuthoredWorkflow_UnchangedWorkflowIsAnalysedOnce(t *testing.T) {
	analyses := countAnalyses(t)
	user := uuid.NewString()
	load := authoredLoader(user, map[string]string{"child": verdictBrokenChild})
	want := validation.StaticAnalysisWithOptions(parseVerdictWorkflow(t, verdictRoot),
		&validation.ValidationOptions{WorkflowLoader: load, Authoring: true})
	require.True(t, want.HasErrors())

	for range 3 {
		got, err := AnalyzeAuthoredWorkflow(context.Background(), user, parseVerdictWorkflow(t, verdictRoot), load)
		require.NoError(t, err)
		require.Equal(t, want.All(), got.All())
		// Each caller has its own copy: what one adds, the next never sees.
		got.All()[0].Message = "changed by a caller"
		got.AddError(validation.CategoryStructure, nil, "", "added by a caller")
	}
	require.Equal(t, 1, *analyses)
}

// A ref that is edited, stops resolving, or resolves again is a new analysis.
func TestAnalyzeAuthoredWorkflow_ChangedRefIsReanalysed(t *testing.T) {
	analyses := countAnalyses(t)
	user := uuid.NewString()
	defs := map[string]string{"child": verdictValidChild}
	load := authoredLoader(user, defs)
	check := func() *validation.Result {
		t.Helper()
		got, err := AnalyzeAuthoredWorkflow(context.Background(), user, parseVerdictWorkflow(t, verdictRoot), load)
		require.NoError(t, err)
		return got
	}

	require.False(t, check().HasErrors())
	defs["child"] = verdictBrokenChild
	require.True(t, check().HasErrors(), "an edited child must be analysed, not ride the root's saved result")
	require.Equal(t, 2, *analyses)
	delete(defs, "child")
	check()
	require.Equal(t, 3, *analyses, "a deleted child must be analysed again")
	defs["child"] = verdictValidChild
	require.False(t, check().HasErrors())
	require.Equal(t, 4, *analyses)
}

// Two people save the same definition, whose ref names each one's own
// workflow: each gets the findings on their own, whoever asked first.
func TestAnalyzeAuthoredWorkflow_ResultIsNotSharedBetweenUsers(t *testing.T) {
	analyses := countAnalyses(t)
	valid, broken := uuid.NewString(), uuid.NewString()
	loads := map[string]validation.WorkflowLoader{
		valid:  authoredLoader(valid, map[string]string{"child": verdictValidChild}),
		broken: authoredLoader(broken, map[string]string{"child": verdictBrokenChild}),
	}
	for range 2 {
		for _, user := range []string{valid, broken} {
			got, err := AnalyzeAuthoredWorkflow(context.Background(), user, parseVerdictWorkflow(t, verdictRoot), loads[user])
			require.NoError(t, err)
			require.Equal(t, user == broken, got.HasErrors())
		}
	}
	require.Equal(t, 2, *analyses, "one user's result does not evict the other's")
}

// What a run is admitted by and what an author is shown differ (Authoring),
// so neither answers for the other.
func TestAnalyzeAuthoredWorkflow_IsKeptApartFromRunAdmission(t *testing.T) {
	analyses := countAnalyses(t)
	user := uuid.NewString()
	defs := map[string]string{"root": verdictRoot, "child": verdictValidChild}
	_, err := ResolveValidatedRunWorkflow(context.Background(), verdictStore(defs), user, "root", "")
	require.NoError(t, err)
	_, err = AnalyzeAuthoredWorkflow(context.Background(), user, parseVerdictWorkflow(t, verdictRoot), authoredLoader(user, defs))
	require.NoError(t, err)
	require.Equal(t, 2, *analyses)
}

// A ref that could not be read says nothing about the workflow: the result is
// not kept, whatever the read failed with.
func TestAnalyzeAuthoredWorkflow_FailedReadIsNotKept(t *testing.T) {
	for name, readErr := range map[string]error{
		"store":     &workflowsource.StoreError{Err: errors.New("connection reset")},
		"cancelled": context.Canceled,
		"timed out": context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			analyses := countAnalyses(t)
			user := uuid.NewString()
			failing := func(string) (*reliantv1.Workflow, error) { return nil, readErr }
			for range 2 {
				_, err := AnalyzeAuthoredWorkflow(context.Background(), user, parseVerdictWorkflow(t, verdictRoot), failing)
				require.NoError(t, err)
			}
			require.Equal(t, 2, *analyses)
		})
	}
}

// A call that ended while its analysis ran keeps nothing.
func TestAnalyzeAuthoredWorkflow_CancelledCallIsNotKept(t *testing.T) {
	analyses := countAnalyses(t)
	user := uuid.NewString()
	ctx, cancel := context.WithCancel(context.Background())
	load := authoredLoader(user, map[string]string{"child": verdictValidChild})
	_, err := AnalyzeAuthoredWorkflow(ctx, user, parseVerdictWorkflow(t, verdictRoot), func(ref string) (*reliantv1.Workflow, error) {
		cancel()
		return load(ref)
	})
	require.NoError(t, err)
	_, err = AnalyzeAuthoredWorkflow(context.Background(), user, parseVerdictWorkflow(t, verdictRoot), load)
	require.NoError(t, err)
	require.Equal(t, 2, *analyses)
}

// gateAnalyses holds every analysis until the returned release is called, and
// counts the ones started. Call it, and release, inside one synctest bubble.
func gateAnalyses(t *testing.T) (started *atomic.Int32, release func()) {
	t.Helper()
	started = new(atomic.Int32)
	gate := make(chan struct{})
	prev := analyzeTree
	analyzeTree = func(wf *reliantv1.Workflow, opts *validation.ValidationOptions) *validation.Result {
		started.Add(1)
		<-gate
		return prev(wf, opts)
	}
	t.Cleanup(func() { analyzeTree = prev })
	return started, func() { close(gate) }
}

// Calls for one workflow at the same time share one analysis.
func TestAnalyzeAuthoredWorkflow_ConcurrentCallsAnalyseOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := gateAnalyses(t)
		user := uuid.NewString()
		const calls = 8
		results := make(chan *validation.Result, calls)
		for range calls {
			wf := parseVerdictWorkflow(t, verdictRoot)
			load := authoredLoader(user, map[string]string{"child": verdictBrokenChild})
			go func() {
				got, _ := AnalyzeAuthoredWorkflow(context.Background(), user, wf, load)
				results <- got
			}()
		}
		synctest.Wait()
		release()
		for range calls {
			got := <-results
			require.NotNil(t, got)
			require.True(t, got.HasErrors())
		}
		require.EqualValues(t, 1, started.Load())
	})
}

// A call that waited on another's analysis takes its result only if its own
// refs resolve to the same definitions: here the child was edited between the
// two calls' reads.
func TestAnalyzeAuthoredWorkflow_WaiterWithAnotherChildAnalysesItsOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := gateAnalyses(t)
		user := uuid.NewString()
		analyse := func(child string) chan *validation.Result {
			wf := parseVerdictWorkflow(t, verdictRoot)
			load := authoredLoader(user, map[string]string{"child": child})
			out := make(chan *validation.Result, 1)
			go func() {
				got, _ := AnalyzeAuthoredWorkflow(context.Background(), user, wf, load)
				out <- got
			}()
			synctest.Wait()
			return out
		}
		before, after := analyse(verdictValidChild), analyse(verdictBrokenChild)
		require.EqualValues(t, 1, started.Load(), "the second call waits for the first")
		release()
		require.False(t, (<-before).HasErrors())
		require.True(t, (<-after).HasErrors())
	})
}

// Cancelling the call that runs the analysis costs the others nothing but the
// wait: one of them takes over. A waiter that is itself cancelled leaves.
func TestAnalyzeAuthoredWorkflow_CancelledCallHandsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := gateAnalyses(t)
		user := uuid.NewString()
		type outcome struct {
			result *validation.Result
			err    error
		}
		call := func(ctx context.Context) chan outcome {
			wf := parseVerdictWorkflow(t, verdictRoot)
			load := authoredLoader(user, map[string]string{"child": verdictBrokenChild})
			out := make(chan outcome, 1)
			go func() {
				got, err := AnalyzeAuthoredWorkflow(ctx, user, wf, load)
				out <- outcome{got, err}
			}()
			synctest.Wait()
			return out
		}
		leadCtx, cancelLead := context.WithCancel(context.Background())
		waitCtx, cancelWait := context.WithCancel(context.Background())
		defer cancelWait()
		call(leadCtx)
		leaves := call(waitCtx)
		stays := []chan outcome{call(context.Background()), call(context.Background())}

		cancelWait()
		require.ErrorIs(t, (<-leaves).err, context.Canceled)
		cancelLead()
		release()
		for _, out := range stays {
			got := <-out
			require.NoError(t, got.err)
			require.True(t, got.result.HasErrors())
		}
		require.EqualValues(t, 2, started.Load(), "the cancelled call's, then one for everyone still waiting")
	})
}

// The memo holds a fixed number of verdicts and drops the oldest.
func TestTreeVerdictCache_DropsTheOldest(t *testing.T) {
	c := newTreeVerdictCache()
	key := func(i int) [sha256.Size]byte { return sha256.Sum256([]byte(strconv.Itoa(i))) }
	for i := range treeVerdictCacheSize + 1 {
		c.add(key(i), newTreeVerdict())
	}
	require.Len(t, c.items, treeVerdictCacheSize)
	require.Len(t, c.order, treeVerdictCacheSize)
	_, oldest := c.get(key(0))
	require.False(t, oldest)
	_, newest := c.get(key(treeVerdictCacheSize))
	require.True(t, newest)
}
