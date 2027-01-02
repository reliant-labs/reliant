package launch

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
)

const (
	verdictRoot       = "name: root\nentry: [child]\nnodes:\n  - {id: child, type: workflow, ref: child}\n"
	verdictValidChild = "name: child\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: ok}\n"
	// Parses, but its condition is not CEL: only the tree's analysis can say so.
	verdictBrokenChild = "name: child\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: ok}\n    condition: \"nodes.a.output ===\"\n"
)

// verdictStore serves the user's own workflows from defs.
func verdictStore(defs map[string]string) *MockWorkflowResolver {
	return &MockWorkflowResolver{
		GetUsableWorkflowBySlugFunc: func(_ context.Context, _, slug string) (*db.WorkflowDraft, error) {
			def, ok := defs[slug]
			if !ok {
				return nil, nil
			}
			return &db.WorkflowDraft{Definition: def}, nil
		},
	}
}

// countAnalyses counts the tree analyses run for the rest of the test.
func countAnalyses(t *testing.T) *int {
	t.Helper()
	n := new(int)
	prev := analyzeTree
	analyzeTree = func(wf *reliantv1.Workflow, opts *validation.ValidationOptions) *validation.Result {
		*n++
		return prev(wf, opts)
	}
	t.Cleanup(func() { analyzeTree = prev })
	return n
}

// ListInbox resolves every activated workflow on every read: an unchanged tree
// is analysed once, and every later resolution reuses that verdict.
func TestValidatedTree_UnchangedTreeIsAnalysedOnce(t *testing.T) {
	analyses := countAnalyses(t)
	user := uuid.NewString()
	store := verdictStore(map[string]string{"root": verdictRoot, "child": verdictValidChild})

	for range 3 {
		wf, err := ResolveValidatedRunWorkflow(context.Background(), store, user, "root", "")
		require.NoError(t, err)
		require.Equal(t, "root", wf.GetName())
	}
	require.Equal(t, 1, *analyses)
}

// The memo is keyed by the root, but its verdict depends on the children too:
// a child that changes after a valid verdict is analysed, and fails, rather
// than riding the root's cached pass. Fixing it passes again.
func TestValidatedTree_ChangedChildIsReanalysed(t *testing.T) {
	analyses := countAnalyses(t)
	user := uuid.NewString()
	defs := map[string]string{"root": verdictRoot, "child": verdictValidChild}
	store := verdictStore(defs)
	ctx := context.Background()

	_, err := ResolveValidatedRunWorkflow(ctx, store, user, "root", "")
	require.NoError(t, err)

	defs["child"] = verdictBrokenChild
	_, err = ResolveValidatedRunWorkflow(ctx, store, user, "root", "")
	var invalid *ValidationError
	require.ErrorAs(t, err, &invalid, "the broken child must fail the root, cached pass or not")
	require.Contains(t, invalid.Reason, "workflow tree validation failed for 'root'")
	require.Equal(t, 2, *analyses)

	// The failing verdict is memoized as well, and each caller gets its own error.
	_, again := ResolveValidatedRunWorkflow(ctx, store, user, "root", "")
	require.EqualError(t, again, err.Error())
	require.NotSame(t, err, again)
	require.Equal(t, 2, *analyses)

	defs["child"] = verdictValidChild
	_, err = ResolveValidatedRunWorkflow(ctx, store, user, "root", "")
	require.NoError(t, err)
}

// A child that cannot be read is not a verdict: nothing is memoized, so the
// next resolution, after the store recovers, analyses the tree.
func TestValidatedTree_ChildLookupFailureIsNotMemoized(t *testing.T) {
	analyses := countAnalyses(t)
	ctx, user := context.Background(), uuid.NewString()
	_, err := ResolveValidatedRunWorkflow(ctx, admissionStore{}, user, "root", "project")
	var lookup *WorkflowLookupError
	require.ErrorAs(t, err, &lookup)
	_, err = ResolveValidatedRunWorkflow(ctx, admissionStore{}, user, "root", "project")
	require.ErrorAs(t, err, &lookup)
	require.Equal(t, 2, *analyses)
}

// hintingStore is verdictStore with no project, whose every miss is explained
// by hint. Each explanation reads every machine's catalog in production.
func hintingStore(defs map[string]string, hint *string) *MockWorkflowResolver {
	store := verdictStore(defs)
	store.GetWorkflowDraftBySlugFunc = func(context.Context, string, string) (*db.WorkflowDraft, error) { return nil, nil }
	store.WorkflowSourceDiagnosticFunc = func(context.Context, string, string, string) (string, error) { return *hint, nil }
	return store
}

const verdictListener = "name: root\ntriggers:\n  - name: after\n    workflow_event: {workflows: [child]}\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: ok}\n"

// A workflow_event naming a workflow nobody has is a warning, which admission
// drops: nobody reads where the workflow is, so nobody asks. ListInbox read
// every machine's catalog for it on every call, a saved verdict or not.
func TestValidatedTree_MissingEventWorkflowIsNotDiagnosed(t *testing.T) {
	analyses := countAnalyses(t)
	hint := "it is defined on machine \"other\""
	defs := map[string]string{"root": verdictListener}
	store, user := hintingStore(defs, &hint), uuid.NewString()
	for range 3 {
		_, err := ResolveValidatedRunWorkflow(context.Background(), store, user, "root", "")
		require.NoError(t, err)
	}
	require.Equal(t, 1, *analyses)
	require.Empty(t, store.WorkflowSourceDiagnosticCalls())

	// The workflow it names is still part of the tree once it exists.
	defs["child"] = verdictBrokenChild
	_, err := ResolveValidatedRunWorkflow(context.Background(), store, user, "root", "")
	var invalid *ValidationError
	require.ErrorAs(t, err, &invalid)
	require.Empty(t, store.WorkflowSourceDiagnosticCalls())
}

// A tree refused for a workflow it cannot find says where that workflow is,
// from a saved verdict too, and says the new place when it moves.
func TestValidatedTree_MissingChildSaysWhereItIs(t *testing.T) {
	analyses := countAnalyses(t)
	hint := "it is defined on machine \"other\""
	defs := map[string]string{"root": verdictRoot}
	user := uuid.NewString()
	// Each call has a store of its own, as each request has: what an earlier
	// call saw must come from the saved verdict.
	resolve := func() error {
		_, err := ResolveValidatedRunWorkflow(context.Background(), hintingStore(defs, &hint), user, "root", "")
		return err
	}
	var invalid *ValidationError
	for range 2 {
		require.ErrorAs(t, resolve(), &invalid)
		require.Contains(t, invalid.Reason, hint)
	}
	require.Equal(t, 2, *analyses, "once without the hint and once with it")

	hint = "it was last synced from child.yaml"
	require.ErrorAs(t, resolve(), &invalid)
	require.Contains(t, invalid.Reason, hint)

	defs["child"] = verdictValidChild
	require.NoError(t, resolve())
}

// So does every call that shares another's analysis.
func TestValidatedTree_MissingChildSaysWhereItIsToEveryWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := gateAnalyses(t)
		hint := "it is defined on machine \"other\""
		user := uuid.NewString()
		var calls []chan error
		for range 8 {
			calls = append(calls, startRun(context.Background(), hintingStore(map[string]string{"root": verdictRoot}, &hint), user))
		}
		require.EqualValues(t, 1, started.Load(), "the others wait for the first")
		release()
		for _, call := range calls {
			require.ErrorContains(t, <-call, hint)
		}
		require.EqualValues(t, 2, started.Load(), "once without the hint and once with it, for all of them")
	})
}

// A builtin needs no store, and is admitted without one.
func TestValidatedTree_BuiltinNeedsNoStore(t *testing.T) {
	_, err := ResolveValidatedRunWorkflow(context.Background(), nil, uuid.NewString(), "builtin://agent", "")
	require.NoError(t, err)
}
