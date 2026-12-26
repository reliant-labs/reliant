package launch

import (
	"context"
	"crypto/sha256"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// verdictBrokenRoot is verdictRoot edited to a condition that is not CEL.
const verdictBrokenRoot = "name: root\nentry: [child]\nnodes:\n  - {id: child, type: workflow, ref: child, condition: \"nodes.child.output ===\"}\n"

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

// A listing says a workflow cannot start, as its save did.
func TestAnalyzeAuthoredWorkflow_FindsWhatFailsARunAtItsStart(t *testing.T) {
	const def = "name: root\ndescription: \"{{ item.name }}\"\nentry: [only]\nnodes:\n  - {id: only, type: run, command: echo ok}\n"
	got, err := AnalyzeAuthoredWorkflow(context.Background(), uuid.NewString(), parseVerdictWorkflow(t, def), nil)
	require.NoError(t, err)
	require.Len(t, got.Errors(), 1)
	require.Contains(t, got.Errors()[0].Error(), "root.description: {{ item.name }}")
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

// startRun resolves root as a run start does, on its own goroutine, and
// returns once it is waiting or done. Call it inside a synctest bubble.
func startRun(ctx context.Context, store WorkflowResolver, user string) chan error {
	out := make(chan error, 1)
	go func() {
		_, err := ResolveValidatedRunWorkflow(ctx, store, user, "root", "")
		out <- err
	}()
	synctest.Wait()
	return out
}

// A run start that waits on another caller's validation stops waiting when
// its own call is cancelled or runs out of time, and reports a failed lookup
// (retryable), not a verdict on the workflow.
func TestValidatedTree_RunStartWaitsOnlyAsLongAsItsOwnCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := gateAnalyses(t)
		user := uuid.NewString()
		store := verdictStore(map[string]string{"root": verdictRoot, "child": verdictValidChild})
		first := startRun(context.Background(), store, user)

		cancelled, cancel := context.WithCancel(context.Background())
		timed, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		byCancel, byDeadline := startRun(cancelled, store, user), startRun(timed, store, user)
		require.EqualValues(t, 1, started.Load(), "both wait for the first")
		cancel()

		var lookup *WorkflowLookupError
		err := <-byCancel
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorAs(t, err, &lookup)
		err = <-byDeadline
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorAs(t, err, &lookup)

		release()
		require.NoError(t, <-first, "the validation they waited for goes on")
	})
}

// A run started right after an edit is admitted by the edited text, also when
// the edit lands while the old text is still being validated: neither the old
// text's running validation nor its result answers for the new one.
func TestValidatedTree_RunStartAfterAnEditUsesTheNewText(t *testing.T) {
	for name, edited := range map[string]map[string]string{
		"the workflow itself": {"root": verdictBrokenRoot, "child": verdictValidChild},
		"a workflow it refs":  {"root": verdictRoot, "child": verdictBrokenChild},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				_, release := gateAnalyses(t)
				user := uuid.NewString()
				before := startRun(context.Background(), verdictStore(map[string]string{"root": verdictRoot, "child": verdictValidChild}), user)
				after := startRun(context.Background(), verdictStore(edited), user)
				release()

				require.NoError(t, <-before)
				var invalid *ValidationError
				require.ErrorAs(t, <-after, &invalid, "the edited text does not validate")
				// And once both are done, whichever was kept last.
				require.ErrorAs(t, <-startRun(context.Background(), verdictStore(edited), user), &invalid)
			})
		})
	}
}

// A validating call that panics releases the calls waiting on it, and each
// gets a result of its own.
func TestAnalyzeAuthoredWorkflow_PanicReleasesTheWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		var started atomic.Int32
		prev := analyzeTree
		analyzeTree = func(wf *reliantv1.Workflow, opts *validation.ValidationOptions) *validation.Result {
			if started.Add(1) == 1 {
				<-gate
				panic("validator bug")
			}
			return prev(wf, opts)
		}
		t.Cleanup(func() { analyzeTree = prev })

		user := uuid.NewString()
		load := authoredLoader(user, map[string]string{"child": verdictBrokenChild})
		wf := parseVerdictWorkflow(t, verdictRoot)
		panicked := make(chan any, 1)
		go func() {
			defer func() { panicked <- recover() }()
			_, _ = AnalyzeAuthoredWorkflow(context.Background(), user, wf, load)
		}()
		synctest.Wait()
		const waiters = 3
		results := make(chan *validation.Result, waiters)
		for range waiters {
			wf := parseVerdictWorkflow(t, verdictRoot)
			go func() {
				got, _ := AnalyzeAuthoredWorkflow(context.Background(), user, wf, load)
				results <- got
			}()
		}
		synctest.Wait()
		require.EqualValues(t, 1, started.Load(), "the others wait")

		close(gate)
		require.Equal(t, "validator bug", <-panicked)
		for range waiters {
			got := <-results
			require.NotNil(t, got)
			require.True(t, got.HasErrors())
		}
	})
}

// A validating call whose read failed releases the calls waiting on it, and
// its failure is not theirs.
func TestAnalyzeAuthoredWorkflow_FailedReadReleasesTheWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, release := gateAnalyses(t)
		user := uuid.NewString()
		call := func(load validation.WorkflowLoader) chan *validation.Result {
			wf := parseVerdictWorkflow(t, verdictRoot)
			out := make(chan *validation.Result, 1)
			go func() {
				got, _ := AnalyzeAuthoredWorkflow(context.Background(), user, wf, load)
				out <- got
			}()
			synctest.Wait()
			return out
		}
		failed := call(func(string) (*reliantv1.Workflow, error) {
			return nil, &workflowsource.StoreError{Err: errors.New("connection reset")}
		})
		waiter := call(authoredLoader(user, map[string]string{"child": verdictValidChild}))
		release()
		<-failed
		got := <-waiter
		require.NotNil(t, got)
		require.False(t, got.HasErrors())
	})
}

// The memo's lock guards its maps only: it is free during every read, those
// that check a kept verdict included, and during the validation.
func TestTreeVerdictCache_HoldsNoLockWhileReadingOrValidating(t *testing.T) {
	free := func(during string) {
		t.Helper()
		if !treeVerdicts.mu.TryLock() {
			t.Errorf("the memo is locked during %s", during)
			return
		}
		treeVerdicts.mu.Unlock()
	}
	validations, reads := 0, 0
	prev := analyzeTree
	analyzeTree = func(wf *reliantv1.Workflow, opts *validation.ValidationOptions) *validation.Result {
		validations++
		free("the validation")
		return prev(wf, opts)
	}
	t.Cleanup(func() { analyzeTree = prev })
	user := uuid.NewString()
	inner := authoredLoader(user, map[string]string{"child": verdictValidChild})
	load := func(ref string) (*reliantv1.Workflow, error) {
		reads++
		free("a read")
		return inner(ref)
	}
	check := func() {
		_, err := AnalyzeAuthoredWorkflow(context.Background(), user, parseVerdictWorkflow(t, verdictRoot), load)
		require.NoError(t, err)
	}
	check()
	require.Equal(t, 1, validations)
	first := reads
	check()
	require.Equal(t, 1, validations)
	require.Greater(t, reads, first, "a kept verdict is checked by reading again")
}

// What a kept verdict costs for the largest builtin: as many as the memo may
// count fit its bytes many times over, so they bound only broken workflows. The
// log also gives the same workflow with every node reference broken.
func TestTreeVerdict_IsSmall(t *testing.T) {
	const largest = "daily-brief.yaml"
	data, err := builtin.BuiltinWorkflowsFS.ReadFile(largest)
	require.NoError(t, err)
	user := uuid.NewString()
	size := func(def string) (bytes, findings int) {
		v := analyzeRecorded(parseVerdictWorkflow(t, def), validation.ValidationOptions{WorkflowLoader: authoredLoader(user, nil), Authoring: true})
		return v.size(), len(v.result.All())
	}
	bytes, findings := size(string(data))
	t.Logf("%s (%d bytes): verdict %d bytes, %d findings, x%d = %d KiB", largest, len(data), bytes, findings, treeVerdictCacheSize, bytes*treeVerdictCacheSize>>10)
	require.Less(t, bytes*treeVerdictCacheSize, treeVerdictCacheBytes/4)
	bytes, findings = size(strings.ReplaceAll(string(data), "nodes.", "nodez."))
	t.Logf("%s with every node reference broken: verdict %d bytes, %d findings, %d fit in the memo", largest, bytes, findings, treeVerdictCacheBytes/bytes)
	require.Less(t, bytes, treeVerdictCacheBytes)
}

// verdictOf is a verdict with one finding of n bytes.
func verdictOf(n int) *treeVerdict {
	v := newTreeVerdict()
	v.result = validation.NewResult()
	v.result.AddError(validation.CategoryStructure, nil, "", strings.Repeat("x", n))
	return v
}

// heldBytes is what the memo's verdicts add up to, counted afresh.
func heldBytes(c *treeVerdictCache) int {
	n := 0
	for _, v := range c.items {
		n += v.size()
	}
	return n
}

// Large verdicts are bounded by their bytes, long before their number: the
// oldest go first, and a verdict replaced is the newest and counted once.
func TestTreeVerdictCache_DropsTheOldestBeyondItsBytes(t *testing.T) {
	c := newTreeVerdictCache()
	key := func(i int) [sha256.Size]byte { return sha256.Sum256([]byte(strconv.Itoa(i))) }
	kept := func(i int) bool { _, ok := c.get(key(i)); return ok }
	const each = treeVerdictCacheBytes / 5 // with what is counted around it, four fit
	for i := range 4 {
		c.add(key(i), verdictOf(each/9*8))
	}
	require.Len(t, c.items, 4)
	c.add(key(0), verdictOf(each/9*8))
	require.Len(t, c.items, 4, "a replaced verdict is counted once")
	c.add(key(4), verdictOf(each/9*8))

	require.True(t, kept(0), "replaced, so newer than the rest")
	require.False(t, kept(1), "the oldest goes")
	require.True(t, kept(4))
	require.LessOrEqual(t, c.bytes, treeVerdictCacheBytes)
	require.Equal(t, heldBytes(c), c.bytes)
	require.Len(t, c.order, len(c.items))
}

// A verdict larger than the whole memo is not kept, and pushes none out.
func TestTreeVerdictCache_LeavesOutAVerdictLargerThanItself(t *testing.T) {
	c := newTreeVerdictCache()
	small, large := sha256.Sum256([]byte("small")), sha256.Sum256([]byte("large"))
	c.add(small, verdictOf(10))
	c.add(large, verdictOf(treeVerdictCacheBytes))
	_, ok := c.get(large)
	require.False(t, ok)
	_, ok = c.get(small)
	require.True(t, ok)
	require.Equal(t, heldBytes(c), c.bytes)
	require.Len(t, c.order, 1)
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
