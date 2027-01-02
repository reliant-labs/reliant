// Copyright (c) 2025 Reliant Labs
package launch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"

	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

// treeVerdictCacheSize bounds the memoized verdicts: one per distinct
// (workflow definition, scope), so a few per activated workflow.
const treeVerdictCacheSize = 1024

// treeVerdictCacheBytes bounds what they hold together (treeVerdict.size). A
// valid workflow's verdict is next to nothing, but a badly broken one's lists
// every finding: about 140 KB for the largest builtin with each of its node
// references broken.
const treeVerdictCacheBytes = 16 << 20

// treeVerdicts memoizes validateResolvedWorkflowTree and
// AnalyzeAuthoredWorkflow. Static analysis of a workflow tree is a pure
// function of the root's definition and of what its loaders return (the
// children and presets it reaches), and it is expensive: it compiles and
// type-checks every CEL expression in the tree. ListInbox resolves every
// enabled activation's workflow on every read, and for one user with twenty
// activations over a 420 KB catalog that analysis was ~3s of each read in prod
// (2026-10-31).
//
// An entry is keyed by the root's content and the scope, and records a
// digest of everything the analysis loaded. It is reused only after every one
// of those loads is repeated and returns the same content (holds), so a
// changed child, a preset edit or a re-sync that moves a ref to another file
// is a miss. The loads are resolutions, not analysis: cheap.
//
// The rules an analysis applies are compiled into the binary, so an entry
// never outlives them: a new release starts with an empty memo.
var treeVerdicts = newTreeVerdictCache()

// analyzeTree is the analysis treeVerdicts saves; a test counts its runs.
var analyzeTree = validation.StaticAnalysisWithOptions

type treeVerdictCache struct {
	mu      sync.Mutex
	items   map[[sha256.Size]byte]*treeVerdict
	order   [][sha256.Size]byte // insertion order, oldest first
	bytes   int                 // the size of every item
	flights map[[sha256.Size]byte]*treeFlight
}

// treeFlight is an analysis in progress, which callers of the same key wait
// for instead of running their own.
type treeFlight struct {
	done chan struct{}
	// cancelled is set, before done closes, when the call running the
	// analysis had ended: its verdict was not kept.
	cancelled bool
}

func newTreeVerdictCache() *treeVerdictCache {
	return &treeVerdictCache{
		items:   make(map[[sha256.Size]byte]*treeVerdict, treeVerdictCacheSize),
		flights: map[[sha256.Size]byte]*treeFlight{},
	}
}

// analyze returns the verdict on wf: the saved one while it holds, else a new
// analysis's. Calls for one key at the same time share one analysis. A caller
// that waited checks the shared verdict against its own loads, as it does a
// saved one, and analyses for itself when it does not hold.
//
// The error is ctx's, when ctx ends while another call's analysis runs.
func (c *treeVerdictCache) analyze(ctx context.Context, key [sha256.Size]byte, wf *reliantv1.Workflow, opts validation.ValidationOptions) (*treeVerdict, error) {
	var stale *treeVerdict // the last verdict that did not hold
	saved := func() *treeVerdict {
		v, ok := c.get(key)
		if !ok || v == stale {
			return nil
		}
		if v.holds(opts.WorkflowLoader, opts.PresetLoader) {
			return v
		}
		stale = v
		return nil
	}
	for {
		if v := saved(); v != nil {
			return v, nil
		}
		flight, leads := c.join(key)
		if leads {
			return func() *treeVerdict {
				// Deferred, so a panic in the analysis does not leave the
				// callers waiting on it.
				defer func() { c.land(key, flight, ctx.Err() != nil) }()
				// A flight that landed since the look above may have saved one.
				if v := saved(); v != nil {
					return v
				}
				return c.run(ctx, key, wf, opts)
			}(), nil
		}
		select {
		case <-flight.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if v := saved(); v != nil {
			return v, nil
		}
		if !flight.cancelled {
			return c.run(ctx, key, wf, opts), nil
		}
		// The call it waited for was cancelled: one of those waiting takes over.
	}
}

// run analyses wf and keeps the verdict, unless it is not one to reuse: a
// load failed or changed underway, or the call was cancelled or timed out.
func (c *treeVerdictCache) run(ctx context.Context, key [sha256.Size]byte, wf *reliantv1.Workflow, opts validation.ValidationOptions) *treeVerdict {
	v := analyzeRecorded(wf, opts)
	if v.keepable && ctx.Err() == nil {
		c.add(key, v)
	}
	return v
}

// analyzeRecorded analyses wf, recording what it loads through opts.
func analyzeRecorded(wf *reliantv1.Workflow, opts validation.ValidationOptions) *treeVerdict {
	v := newTreeVerdict()
	if loadChild := opts.WorkflowLoader; loadChild != nil {
		opts.WorkflowLoader = func(ref string) (*reliantv1.Workflow, error) {
			child, err := loadChild(ref)
			v.recordChild(ref, child, err)
			return child, err
		}
	}
	if loadPreset := opts.PresetLoader; loadPreset != nil {
		opts.PresetLoader = func(name string) (map[string]interface{}, error) {
			params, err := loadPreset(name)
			v.recordPreset(name, params, err)
			return params, err
		}
	}
	v.result = analyzeTree(wf, &opts)
	if opts.Authoring {
		v2.AddStartFindings(wf, v.result)
	}
	return v
}

// join returns key's analysis in progress, or starts one that the caller
// leads and must land.
func (c *treeVerdictCache) join(key [sha256.Size]byte) (flight *treeFlight, leads bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if flight, ok := c.flights[key]; ok {
		return flight, false
	}
	flight = &treeFlight{done: make(chan struct{})}
	c.flights[key] = flight
	return flight, true
}

func (c *treeVerdictCache) land(key [sha256.Size]byte, flight *treeFlight, cancelled bool) {
	c.mu.Lock()
	delete(c.flights, key)
	c.mu.Unlock()
	flight.cancelled = cancelled
	close(flight.done)
}

func (c *treeVerdictCache) get(key [sha256.Size]byte) (*treeVerdict, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.items[key]
	return v, ok
}

// add keeps v as key's verdict, dropping the oldest ones beyond the memo's
// bounds. A verdict larger than all of them may be together is not kept, and
// costs no other its place.
func (c *treeVerdictCache) add(key [sha256.Size]byte, v *treeVerdict) {
	v.bytes = v.size()
	if v.bytes > treeVerdictCacheBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.items[key]; ok {
		c.bytes -= old.bytes
		c.order = slices.DeleteFunc(c.order, func(k [sha256.Size]byte) bool { return k == key })
	}
	c.items[key] = v
	c.order = append(c.order, key)
	c.bytes += v.bytes
	for len(c.order) > treeVerdictCacheSize || c.bytes > treeVerdictCacheBytes {
		c.bytes -= c.items[c.order[0]].bytes
		delete(c.items, c.order[0])
		c.order = c.order[1:]
	}
}

// runVerdictKey identifies the analysis a run is admitted by: the root's
// definition, the name it is validated as (it decides which refs are the root
// itself) and every scope field resolution reads.
func runVerdictKey(kind string, scope Scope, workflowName string, wf *reliantv1.Workflow) (key [sha256.Size]byte, keyed bool) {
	return treeVerdictKey(wf, kind,
		workflowName, scope.UserID, scope.ProjectID, scope.DaemonID, scope.CatalogPin, scope.draftRoot,
		strconv.FormatBool(scope.ProjectFirst), strconv.FormatBool(scope.draftOptional),
	)
}

// treeVerdictKey digests an analysis's root and what else decides its
// verdict: the kind of analysis first, then who and what its refs resolve
// for. keyed is false when the root cannot be serialized, which leaves it
// unmemoized.
func treeVerdictKey(wf *reliantv1.Workflow, kind string, parts ...string) (key [sha256.Size]byte, keyed bool) {
	root, err := proto.MarshalOptions{Deterministic: true}.Marshal(wf)
	if err != nil {
		return key, false
	}
	h := sha256.New()
	for _, s := range append([]string{kind}, parts...) {
		h.Write([]byte(strconv.Itoa(len(s))))
		h.Write([]byte{':'})
		h.Write([]byte(s))
	}
	h.Write(root)
	copy(key[:], h.Sum(nil))
	return key, true
}

// AnalyzeAuthoredWorkflow is the static analysis of wf, one of userID's own
// workflows, as its author is shown it (validation.ValidationOptions.Authoring).
// It is memoized with the verdicts runs are admitted by (treeVerdicts):
// ListWorkflows asks for every saved workflow's on every call.
//
// load resolves wf's refs, and must do so by userID alone, as
// workflowsource.DraftLoader does: an org or a project that decided a ref
// would have to be part of the key. The result is the caller's own copy. The
// error is ctx's, when ctx ends before there is a result.
func AnalyzeAuthoredWorkflow(ctx context.Context, userID string, wf *reliantv1.Workflow, load validation.WorkflowLoader) (*validation.Result, error) {
	opts := validation.ValidationOptions{WorkflowLoader: load, Authoring: true}
	key, keyed := treeVerdictKey(wf, "authored", userID)
	if !keyed {
		return analyzeRecorded(wf, opts).result, nil
	}
	verdict, err := treeVerdicts.analyze(ctx, key, wf, opts)
	if err != nil {
		return nil, err
	}
	return verdict.result.Clone(), nil
}

// treeVerdict is one analysis's outcome and what it depended on.
type treeVerdict struct {
	// children and presets map each ref and preset name the analysis loaded
	// to a digest of what the load returned (its definition or its error).
	children, presets map[string][sha256.Size]byte
	// keepable is false when a load failed, or when one ref or preset loaded
	// two different ways within the analysis (a sync landed mid-way): the
	// verdict is not kept.
	keepable bool
	// missed is whether a child was not found. It is the verdict's own, so a
	// call answered by a saved verdict, or by another call's, knows it too.
	missed bool
	// lookupErr is the last child or preset load that failed to read the store.
	lookupErr error
	// result is every finding. Callers share it and must not change it.
	result *validation.Result
	// bytes is the verdict's size as the memo counted it, set when it is added.
	bytes int
}

// size estimates the memory a kept verdict holds. It is meant to err high: each
// constant is rounded up from what the runtime allocates, maps and slices are
// taken at their emptiest, and a string shared with another finding is counted
// again.
func (v *treeVerdict) size() int {
	const (
		verdict = 2048 // the structs, two maps' first groups, and its place in the memo
		load    = 160  // a map slot: a name's header and its digest
		finding = 160  // a validation.Error and the pointer to it
		header  = 32   // a string's header in a path
	)
	text := func(s string) int { return len(s) + len(s)/8 + 16 }
	n := verdict
	for _, loads := range []map[string][sha256.Size]byte{v.children, v.presets} {
		for name := range loads {
			n += load + text(name)
		}
	}
	if v.result == nil {
		return n
	}
	for _, e := range v.result.All() {
		n += finding + text(string(e.Category)) + text(e.Field) + text(e.Message) + text(e.Suggestion)
		for _, p := range e.Path {
			n += header + text(p)
		}
	}
	return n
}

func newTreeVerdict() *treeVerdict {
	return &treeVerdict{children: map[string][sha256.Size]byte{}, presets: map[string][sha256.Size]byte{}, keepable: true}
}

// refused reports whether the verdict has an error, which is what err returns.
func (v *treeVerdict) refused() bool { return v.result != nil && v.result.HasErrors() }

// err is the verdict as validateResolvedWorkflowTree returns it: a fresh
// error per call, so no caller shares one.
func (v *treeVerdict) err(workflowName string) error {
	if !v.refused() {
		return nil
	}
	return &ValidationError{
		Kind:   ValidationFailedPrecondition,
		Reason: fmt.Sprintf("workflow tree validation failed for '%s': %s", workflowName, v.result.Error()),
	}
}

func (v *treeVerdict) recordChild(ref string, wf *reliantv1.Workflow, err error) {
	if readFailed(err) {
		v.lookupErr = err
	}
	if errors.Is(err, workflowref.ErrNotFound) {
		v.missed = true
	}
	digest, ok := workflowDigest(wf, err)
	v.record(v.children, ref, digest, ok && !readFailed(err))
}

func (v *treeVerdict) recordPreset(name string, params map[string]interface{}, err error) {
	if readFailed(err) {
		v.lookupErr = err
	}
	digest, ok := presetDigest(params, err)
	v.record(v.presets, name, digest, ok && !readFailed(err))
}

// readFailed reports whether a load's err says the store could not be read,
// rather than something about the definition.
func readFailed(err error) bool {
	var store *workflowsource.StoreError
	return errors.As(err, &store) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// record notes one load. A load that failed or cannot be digested (ok false),
// or that returned something else earlier in the same analysis, leaves the
// verdict unkept.
func (v *treeVerdict) record(m map[string][sha256.Size]byte, name string, digest [sha256.Size]byte, ok bool) {
	if prev, seen := m[name]; !ok || (seen && prev != digest) {
		v.keepable = false
	}
	m[name] = digest
}

// holds repeats every load the analysis made and reports whether each still
// returns what it did then.
func (v *treeVerdict) holds(loadChild func(string) (*reliantv1.Workflow, error), loadPreset func(string) (map[string]interface{}, error)) bool {
	for ref, want := range v.children {
		if got, ok := workflowDigest(loadChild(ref)); !ok || got != want {
			return false
		}
	}
	for name, want := range v.presets {
		if loadPreset == nil {
			return false
		}
		if got, ok := presetDigest(loadPreset(name)); !ok || got != want {
			return false
		}
	}
	return true
}

// workflowDigest digests what a child load returned: its definition, its
// error, or neither (a ref left unresolved). ok is false when the definition
// cannot be serialized.
func workflowDigest(wf *reliantv1.Workflow, err error) (digest [sha256.Size]byte, ok bool) {
	if err != nil {
		return sha256.Sum256([]byte("err:" + err.Error())), true
	}
	if wf == nil {
		return sha256.Sum256([]byte("none")), true
	}
	b, merr := proto.MarshalOptions{Deterministic: true}.Marshal(wf)
	if merr != nil {
		return digest, false
	}
	return sha256.Sum256(append([]byte("wf:"), b...)), true
}

// presetDigest is workflowDigest for a preset load.
func presetDigest(params map[string]interface{}, err error) (digest [sha256.Size]byte, ok bool) {
	if err != nil {
		return sha256.Sum256([]byte("err:" + err.Error())), true
	}
	b, merr := json.Marshal(params) // sorts map keys: deterministic
	if merr != nil {
		return digest, false
	}
	return sha256.Sum256(append([]byte("preset:"), b...)), true
}
