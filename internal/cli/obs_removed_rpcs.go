package cli

// `forge obs removed-rpcs <env>`: may this change remove the rpcs it removes?
// Which rpcs a diff takes away is internal/opindex's DiffRPCs; whether env
// still receives calls for them is the unsampled rpc.server.calls metric
// (obsbackend.RPCCalls), with the spans naming who calls.
//
// It is a verb of its own beside `obs blast-radius`, whose answer is the
// mapping: that one exits 0 whatever telemetry did, over a 7-day window of
// sampled spans. This one's answer is a verdict, and "no calls" is only a pass
// once the env's metrics are shown to cover the window (rpcEvidence.covers).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/internal/opindex"
	"github.com/reliant-labs/forge/internal/releasetimeline"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

const schemaObsRemovedRPCs = "forge.obs.removed_rpcs/v1"

// defaultRemovedRPCsWindow sees a weekly caller twice.
const defaultRemovedRPCsWindow = 14 * 24 * time.Hour

const overrideRemovedRPCsFlag = "override-removed-rpcs"

// rrMetrics are the metrics a service is heard of by (pkg/obsquery's
// rpc_calls.go).
const rrMetrics = "rpc.server.calls and go.goroutine.count"

// removedRPCsNotChecked is what the verdict says nothing about.
const removedRPCsNotChecked = "removed or renumbered fields, messages and enum values (buf breaking), HTTP routes that are not rpcs, and protos outside proto/"

var obsRemovedRPCsSchema = obsout.Schema{
	Name: schemaObsRemovedRPCs,
	Fields: []string{
		"base", "base_ref", "head", "head_ref", "first_deploy",
		"verdict", "reason_code",
		"override", "override.reason", "override.by",
		"removed", "removed.name", "removed.change", "removed.renamed_to", "removed.proto_file", "removed.proto_line",
		"removed.file", "removed.line",
		"removed.verdict", "removed.reason_code", "removed.reason", "removed.calls", "removed.calls_source", "removed.last_call",
		"removed.services", "removed.services.service", "removed.services.calls", "removed.services.last_call",
		"removed.callers", "removed.callers.service", "removed.callers.release", "removed.callers.calls",
		"removed.client_releases", "removed.client_releases.release", "removed.client_releases.calls",
		"deprecated", "deprecated.name", "deprecated.proto_file", "deprecated.proto_line", "deprecated.verdict", "deprecated.calls", "deprecated.last_call",
		"not_considered",
		"coverage", "coverage.service", "coverage.hours", "coverage.window_hours", "coverage.first_seen", "coverage.last_seen", "coverage.covers_window",
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to",
		"warnings", "suggested",
	},
}

// The verdicts of the document, and of each rpc in it.
const (
	rrVerdictPass       = "pass"
	rrVerdictFail       = "fail"
	rrVerdictCannotTell = "cannot_tell"
	// rrVerdictOverridden: --override-removed-rpcs admitted a fail or a
	// cannot_tell; reason_code still says which.
	rrVerdictOverridden = "overridden"

	rrCalled    = "called"
	rrNotCalled = "not_called"
)

// Why the verdict is what it is: reason_code.
const (
	rrReasonNothingRemoved     = "nothing_removed"
	rrReasonNoCalls            = "no_calls"
	rrReasonStillCalled        = "still_called"
	rrReasonBackendUnavailable = brReasonBackendUnavailable
	rrReasonQueryFailed        = brReasonQueryFailed
	// rrReasonNoRPCMetrics: no service of the env recorded rpc.server.calls.
	rrReasonNoRPCMetrics = "no_rpc_metrics"
	// rrReasonWindowNotCovered: the metrics of a workload that could serve the
	// rpc start after the window does, or have a gap in it.
	rrReasonWindowNotCovered = "window_not_covered"
	// rrReasonServerUnknown: neither metric of rrMetrics was seen from a
	// workload that could serve the rpc (rpcHostRules).
	rrReasonServerUnknown = "server_unknown"
	// rrReasonCallsUnsettled: the rpc's counter stood above zero when it was
	// first seen, too early in the window to say when those calls were made
	// (obsquery.RPCCalls.Unsettled).
	rrReasonCallsUnsettled = "calls_unsettled"
)

type rrServiceDoc struct {
	Service  string     `json:"service"`
	Calls    float64    `json:"calls"`
	LastCall *time.Time `json:"last_call,omitempty"`
}

type rrCallerDoc struct {
	Service string  `json:"service"`
	Release string  `json:"release,omitempty"`
	Calls   float64 `json:"calls"`
}

type rrReleaseDoc struct {
	Release string  `json:"release"`
	Calls   float64 `json:"calls"`
}

type rrRemovedDoc struct {
	Name       string `json:"name"`
	Change     string `json:"change"`
	RenamedTo  string `json:"renamed_to,omitempty"`
	ProtoFile  string `json:"proto_file,omitempty"`
	ProtoLine  int    `json:"proto_line,omitempty"`
	File       string `json:"file,omitempty"`
	Line       int    `json:"line,omitempty"`
	Verdict    string `json:"verdict"`
	ReasonCode string `json:"reason_code"`
	Reason     string `json:"reason"`
	// Calls is absent when nothing could be counted: never 0 for "unknown".
	Calls *float64 `json:"calls,omitempty"`
	// CallsSource is "metric", or "spans" when only spans recorded them.
	CallsSource string         `json:"calls_source,omitempty"`
	LastCall    *time.Time     `json:"last_call,omitempty"`
	Services    []rrServiceDoc `json:"services"`
	Callers     []rrCallerDoc  `json:"callers"`
	Releases    []rrReleaseDoc `json:"client_releases"`

	rpcService, handlerPkg string
	// coveredDays is rpcEvidence.coveredDays, for a window not covered.
	coveredDays int
}

type rrDeprecatedDoc struct {
	Name      string     `json:"name"`
	ProtoFile string     `json:"proto_file,omitempty"`
	ProtoLine int        `json:"proto_line,omitempty"`
	Verdict   string     `json:"verdict"`
	Calls     *float64   `json:"calls,omitempty"`
	LastCall  *time.Time `json:"last_call,omitempty"`

	rpcService, handlerPkg string
}

type rrCoverageDoc struct {
	Service      string    `json:"service"`
	Hours        float64   `json:"hours"`
	WindowHours  float64   `json:"window_hours"`
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
	CoversWindow bool      `json:"covers_window"`
}

type rrOverrideDoc struct {
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
}

type obsRemovedRPCsDoc struct {
	obsout.Head
	Base    string `json:"base"`
	BaseRef string `json:"base_ref"`
	// HeadSHA is the document's "head"; the name is taken by obsout.Head.
	HeadSHA string `json:"head"`
	HeadRef string `json:"head_ref"`
	// FirstDeploy is when the env was first deployed, set when that was
	// inside the window: calls are then judged from it.
	FirstDeploy *time.Time        `json:"first_deploy,omitempty"`
	Verdict     string            `json:"verdict"`
	ReasonCode  string            `json:"reason_code"`
	Override    *rrOverrideDoc    `json:"override,omitempty"`
	Removed     []rrRemovedDoc    `json:"removed"`
	Deprecated  []rrDeprecatedDoc `json:"deprecated"`
	Coverage    []rrCoverageDoc   `json:"coverage"`
	// NotConsidered is what the env runs that the verdict leaves out
	// (rpcHostsUnread), "Kind/name".
	NotConsidered []string     `json:"not_considered,omitempty"`
	Scope         obsout.Scope `json:"scope"`
	Warnings      []string     `json:"warnings,omitempty"`
	Suggested     []string     `json:"suggested,omitempty"`
}

type obsRemovedRPCsOpts struct {
	obsCommon
	base, head  string
	override    string
	overrideSet bool
	dir         string
}

func newObsRemovedRPCsCmd() *cobra.Command {
	var o obsRemovedRPCsOpts
	cmd := &cobra.Command{
		Use:   "removed-rpcs <env>",
		Short: "May this change remove its rpcs? An exit status: 0 nothing calls them in the env, 1 still called, 2 cannot tell",
		Long: `Refuse a change that removes an rpc <env> still receives calls for.

It compares the rpcs the change starts from with the ones it ends with, and
asks the env's telemetry whether anything called the missing ones over --since
(default 14d, so a weekly caller is seen twice; at most 30d):

  rpc_removed      the rpc is gone from its proto
  rpc_renamed      gone, and one new rpc looks like it under another name
                   (renamed_to). The old name's callers break all the same
  service_removed  its whole service is gone
  handler_removed  still declared, but the handler method that implemented it
                   is gone, so a call answers Unimplemented

  ` + Name() + ` obs removed-rpcs prod                    # this branch and the working tree
  ` + Name() + ` obs removed-rpcs prod --base origin/main --head HEAD --json
  ` + Name() + ` obs removed-rpcs prod --` + overrideRemovedRPCsFlag + ` "ACME moved to v2; its last cron is off"

Exit status (as obs slo check):
  0  pass: the change removes no rpc, or nothing called the removed ones and
     the env's metrics cover the window. Also an overridden verdict
  1  fail: a removed rpc is still called (or the request is wrong: a bad flag,
     a rev that names no commit)
  2  cannot tell: no telemetry, a query failed, or the metrics of a workload
     that could serve the rpc do not cover the window (reason_code). It is
     never reported as a pass

Calls are the rpc.server.calls metric every forge server records, which is not
sampled, so one call in the window is enough to fail. "No calls" passes only
when every workload that could serve the rpc exported metrics through the whole
window, give or take 1% of it (at least two hours). That is every long-running
workload the env declares, except one whose build cannot hold the handler (a web
frontend, another repository or Go module) and a Go binary that does not import
it when another one does. An image forge does not build counts, whatever its
name: it may be this project's, pushed by another pipeline. Metrics means one of
` + rrMetrics + `. A workload that sent neither, or
that started inside the window, makes the answer "cannot tell"; --since names a
shorter window, which the output states.

An object declared as raw YAML (forge.Manifests) counts when one of its
containers runs an image the env builds, unless it only runs sleep (an image
pre-pull). The others, and Helm charts, are not considered, and the output
names them (not_considered). An env the control plane runs and first
deployed inside the window is judged from that deploy (first_deploy), since
nothing could call it earlier.

Who calls: callers are the services whose own client spans name the rpc, and
client_releases the releases browser tabs sent with the call (the release
handshake, services/release-handshake). Both come from the last 7 days of
spans, which are sampled, so their counts are estimates and an empty list does
not mean nobody.

Removing an rpc safely: mark it ` + "`option deprecated = true;`" + `, move its callers,
watch its calls reach zero here (deprecated lists every deprecated rpc with its
calls), then remove it.

Not checked: ` + removedRPCsNotChecked + `.
A handler is a *Service method in internal/handlers/<svc>; one that moved
elsewhere reads as removed.

--` + overrideRemovedRPCsFlag + ` "<reason>" admits a fail or a cannot_tell with exit 0. The
verdict reads "overridden", and the document carries the reason, who gave it,
and what was overridden.

--base defaults to origin/main (main when there is none). The change starts at
the merge base of --base and the head, so rpcs the base branch gained since are
not read as removed.

` + obsRemovedRPCsSchema.Help(),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.dir = blastRadiusProjectDir()
			o.overrideSet = cmd.Flags().Changed(overrideRemovedRPCsFlag)
			return runObsRemovedRPCs(cmd.Context(), defaultObsDeps(cmd), args[0], &o)
		},
	}
	f := cmd.Flags()
	o.out.Register(f, 0)
	_ = f.MarkHidden("limit")
	f.StringVar(&o.backend, "backend", "", "local | cloud (default: from the env's declaration)")
	obsDurationVar(f, &o.since, "since", defaultRemovedRPCsWindow, "how far back to look for calls; at most 30d")
	f.StringVar(&o.base, "base", "", "what the change is compared with, at its merge base with the head (default: origin/main, else main)")
	f.StringVar(&o.head, "head", "", "the commit the change ends at (default: the working tree)")
	f.StringVar(&o.override, overrideRemovedRPCsFlag, "",
		"Pass even though a removed rpc is still called, or the calls cannot be read. Give the reason; it is recorded in the output with who overrode it")
	return cmd
}

// removedRPCsDiffFn is the static half's seam: tests hand it a synthetic diff
// without a git repository.
var removedRPCsDiffFn = removedRPCsDiff

// Tests with synthetic diffs can supply the corresponding base inventory.
var removedRPCsHostsAtFn = rpcHostsAt

func runObsRemovedRPCs(ctx context.Context, d obsDeps, env string, o *obsRemovedRPCsOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsRemovedRPCs, err) }
	fields, err := o.out.Parsed(obsRemovedRPCsSchema)
	if err != nil {
		return fail(err)
	}
	switch o.backend {
	case "", obsbackend.BackendLocal, obsbackend.BackendCloud:
	default:
		return fail(obsbackend.Wrong("--backend %q is not a backend; use %s or %s", o.backend, obsbackend.BackendLocal, obsbackend.BackendCloud))
	}
	if o.overrideSet && strings.TrimSpace(o.override) == "" {
		return fail(obsbackend.Wrong("--%s needs the reason: it is recorded with who gave it", overrideRemovedRPCsFlag))
	}
	n, err := o.narrow(d.Now())
	if err != nil {
		return fail(err)
	}
	if o.since > obsbackend.MaxRPCCallsRange {
		return fail(obsbackend.Wrong("--since %s is longer than the %s metrics are kept", rrDays(o.since), rrDays(obsbackend.MaxRPCCallsRange)))
	}

	diff, baseRef, err := removedRPCsDiffFn(ctx, o.dir, o.base, o.head)
	if err != nil {
		return fail(err)
	}
	doc := removedRPCsDoc(diff, baseRef, emptyAs(o.head, "working tree"))
	doc.Scope = obsout.Scope{Env: env, Backend: o.backend, From: n.Range.From, To: n.Range.To}
	if len(doc.Removed)+len(doc.Deprecated) > 0 {
		code, terr := doc.readCalls(ctx, d, o, env, n)
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		if terr != nil {
			doc.cannotTell(code, terr)
		}
	}
	verr := doc.conclude(env, o)
	doc.Stamp(schemaObsRemovedRPCs, verr)
	if done, err := o.out.Emit(d.Stdout, obsRemovedRPCsSchema, doc, fields); done || err != nil {
		return errors.Join(verr, err)
	}
	printRemovedRPCs(d.Stdout, doc, o.since)
	return verr
}

// removedRPCsDiff is the rpcs base..head removes from the project at dir, and
// the ref the base was resolved from. Errors are classed as blastRadiusMapping
// classes them, except that no shared history is a failure to look: it is what
// a shallow CI checkout gives.
func removedRPCsDiff(ctx context.Context, dir, base, head string) (opindex.RPCDiff, string, error) {
	none := func(err error) (opindex.RPCDiff, string, error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return opindex.RPCDiff{}, "", err
	}
	if _, err := brGit(ctx, dir, "rev-parse", "--git-dir"); err != nil {
		return none(obsbackend.Undetermined("%s is not in a git checkout forge can read; removed-rpcs compares two commits", dir).Cause(err))
	}
	if head != "" {
		if _, err := brRevParse(ctx, dir, head); err != nil {
			return none(obsbackend.Wrong("--head %q names no commit in %s", head, dir).Cause(err))
		}
	}
	ref := base
	if ref == "" {
		ref = "origin/main"
		if _, err := brRevParse(ctx, dir, ref); err != nil {
			ref = "main"
		}
	}
	if _, err := brRevParse(ctx, dir, ref); err != nil {
		if base == "" {
			return none(obsbackend.Wrong("no --base, and neither origin/main nor main exists in %s; pass --base <rev>", dir))
		}
		return none(obsbackend.Wrong("--base %q names no commit in %s", base, dir).Cause(err))
	}
	from, err := opindex.MergeBase(ctx, dir, ref, head)
	if err != nil {
		return none(obsbackend.Undetermined("%s and the head share no history here; a shallow checkout needs its full history (git fetch --unshallow, or fetch-depth: 0)", ref).Cause(err))
	}
	diff, err := opindex.DiffRPCs(ctx, dir, from, head)
	if err != nil {
		return none(obsbackend.Undetermined("cannot compare the rpcs of %s and %s", ref, emptyAs(head, "the working tree")).Cause(err))
	}
	return diff, ref, nil
}

func removedRPCsDoc(diff opindex.RPCDiff, baseRef, headRef string) obsRemovedRPCsDoc {
	doc := obsRemovedRPCsDoc{
		Base: diff.Base, BaseRef: baseRef, HeadSHA: diff.Head, HeadRef: headRef, Warnings: diff.Warnings,
		Removed: []rrRemovedDoc{}, Deprecated: []rrDeprecatedDoc{}, Coverage: []rrCoverageDoc{},
	}
	for _, r := range diff.Removed {
		doc.Removed = append(doc.Removed, rrRemovedDoc{
			Name: r.Name, Change: r.Change, RenamedTo: r.RenamedTo, ProtoFile: r.ProtoFile, ProtoLine: r.ProtoLine, File: r.File, Line: r.Line,
			Services: []rrServiceDoc{}, Callers: []rrCallerDoc{}, Releases: []rrReleaseDoc{}, rpcService: r.RPCService, handlerPkg: r.Package,
		})
	}
	for _, op := range diff.Deprecated {
		doc.Deprecated = append(doc.Deprecated, rrDeprecatedDoc{Name: op.Name, ProtoFile: op.ProtoFile, ProtoLine: op.ProtoLine, rpcService: op.RPCService, handlerPkg: op.Package})
	}
	return doc
}

// readCalls judges every rpc of the document by env's telemetry. An error
// (with its reason code) is a failure to look, and leaves them unjudged.
func (doc *obsRemovedRPCsDoc) readCalls(ctx context.Context, d obsDeps, o *obsRemovedRPCsOpts, env string, n obsbackend.Narrow) (string, error) {
	// A hosted dev env is shared by every checkout of it, and any of them
	// may hold the caller.
	o.inst.all = true
	b, _, err := o.open(ctx, d, env, "removed-rpcs")
	if err != nil {
		return rrReasonBackendUnavailable, err
	}
	doc.Scope = obsScope(b.Info(), n)
	var services []string
	for _, r := range doc.Removed {
		services = append(services, r.rpcService)
	}
	for _, r := range doc.Deprecated {
		services = append(services, r.rpcService)
	}
	slices.Sort(services)
	res, err := obsbackend.RPCCalls(ctx, b, n, slices.Compact(services))
	if err != nil {
		return rrReasonQueryFailed, err
	}
	baseHosts, baseUnread, inventoryErr := removedRPCsHostsAtFn(ctx, o.dir, doc.Base, env)
	doc.NotConsidered = slices.Compact(slices.Sorted(slices.Values(slices.Concat(o.facts.RPCUnread, baseUnread))))
	hosts := append(slices.Clone(o.facts.RPCHosts), baseHosts...)
	rules := newRPCHostRules(o.dir)
	rules.readReach(ctx, doc.Base, hosts)
	ev := newRPCEvidence(res, n.Range, hosts, rules)
	if inventoryErr != nil {
		ev.inventoryErr = fmt.Errorf("cannot establish the base environment's serving workloads: %w", inventoryErr)
	}
	if d.FirstDeploy != nil && doc.windowNotCovered(ev) && ev.controlPlaneRunsThem() {
		first, err := d.FirstDeploy(ctx, env, n.Range.From)
		switch {
		case err != nil:
			doc.Warnings = append(doc.Warnings, "when the env was first deployed is unknown: "+err.Error())
		case !first.IsZero():
			ev.rng.From, ev.young, doc.FirstDeploy = first, true, &first
		}
	}
	doc.Coverage = ev.docs()

	var callers []obsquery.RPCCaller
	if len(doc.Removed) > 0 {
		names := make([]string, len(doc.Removed))
		for i, r := range doc.Removed {
			names[i] = r.Name
		}
		// The metric is the evidence; the spans only name the callers.
		if callers, _, err = obsbackend.RPCCallers(ctx, b, n, names); err != nil {
			callers = nil
			doc.Warnings = append(doc.Warnings, "who calls the removed rpcs is unknown: "+err.Error())
		}
	}
	for i := range doc.Removed {
		doc.Removed[i].judge(ev, callers)
	}
	for i := range doc.Deprecated {
		r := &doc.Deprecated[i]
		r.Verdict = rrNotCalled
		calls, last, _ := ev.callsOf(r.Name)
		if calls == 0 {
			if code, _ := ev.noneMade(r.Name, r.rpcService, r.handlerPkg); code != "" {
				r.Verdict = rrVerdictCannotTell
				continue
			}
		} else {
			r.Verdict = rrCalled
		}
		r.Calls, r.LastCall = &calls, last
	}
	return "", nil
}

// windowNotCovered reports whether the metrics' reach is all that keeps some
// rpc of the document unjudged.
func (doc *obsRemovedRPCsDoc) windowNotCovered(ev rpcEvidence) bool {
	short := func(rpcService, handlerPkg string) bool {
		code, _ := ev.covers(rpcService, handlerPkg)
		return code == rrReasonWindowNotCovered
	}
	return slices.ContainsFunc(doc.Removed, func(r rrRemovedDoc) bool { return short(r.rpcService, r.handlerPkg) }) ||
		slices.ContainsFunc(doc.Deprecated, func(r rrDeprecatedDoc) bool { return short(r.rpcService, r.handlerPkg) })
}

// judge decides one removed rpc: one recorded call is enough to say it is
// called; none is only an answer when the metrics cover the window.
func (r *rrRemovedDoc) judge(ev rpcEvidence, callers []obsquery.RPCCaller) {
	calls, last, services := ev.callsOf(r.Name)
	r.Services = services
	releases := map[string]float64{}
	var fromServer, fromClient float64
	for _, c := range callers {
		switch {
		case c.Name != r.Name:
		case c.Side == obsquery.RPCSideClient:
			fromClient += c.Calls
			r.Callers = append(r.Callers, rrCallerDoc{Service: c.Service, Release: c.Release, Calls: c.Calls})
		default:
			fromServer += c.Calls
			if c.Release != "" {
				releases[c.Release] += c.Calls
			}
		}
	}
	for rel, n := range releases {
		r.Releases = append(r.Releases, rrReleaseDoc{Release: rel, Calls: n})
	}
	slices.SortFunc(r.Releases, func(a, b rrReleaseDoc) int {
		if a.Calls != b.Calls {
			return int(math.Copysign(1, b.Calls-a.Calls))
		}
		return strings.Compare(a.Release, b.Release)
	})

	source := "metric"
	if calls == 0 {
		if calls = max(fromServer, fromClient); calls > 0 {
			source = "spans"
		}
	}
	if calls > 0 {
		r.Verdict, r.ReasonCode = rrCalled, rrReasonStillCalled
		r.Calls, r.CallsSource, r.LastCall = &calls, source, last
		r.Reason = fmt.Sprintf("%s calls", rrCount(calls))
		if last != nil {
			r.Reason += ", the last around " + last.Format(time.RFC3339)
		}
		return
	}
	if code, why := ev.noneMade(r.Name, r.rpcService, r.handlerPkg); code != "" {
		r.Verdict, r.ReasonCode, r.Reason = rrVerdictCannotTell, code, why
		if code == rrReasonWindowNotCovered {
			r.coveredDays = ev.coveredDays(r.rpcService, r.handlerPkg)
		}
		return
	}
	r.Verdict, r.ReasonCode, r.Reason = rrNotCalled, rrReasonNoCalls, "no calls, and the metrics cover "+ev.period()
	r.Calls, r.CallsSource = &calls, source
}

// cannotTell marks every rpc unjudged for one reason.
func (doc *obsRemovedRPCsDoc) cannotTell(code string, err error) {
	for i := range doc.Removed {
		r := &doc.Removed[i]
		r.Verdict, r.ReasonCode, r.Reason = rrVerdictCannotTell, code, err.Error()
	}
	for i := range doc.Deprecated {
		doc.Deprecated[i].Verdict = rrVerdictCannotTell
	}
	if len(doc.Removed) == 0 {
		doc.Warnings = append(doc.Warnings, "the calls to the deprecated rpcs could not be read: "+err.Error())
	}
	doc.Suggested = obsout.Suggest(obsbackend.SuggestedOf(err)...)
}

// conclude sets the document's verdict from its rpcs' and returns the error
// that carries the exit status.
func (doc *obsRemovedRPCsDoc) conclude(env string, o *obsRemovedRPCsOpts) error {
	switch {
	case len(doc.Removed) == 0:
	case o.since < 7*24*time.Hour:
		doc.Warnings = append(doc.Warnings, fmt.Sprintf("the window is %s: a weekly caller may fall outside it", rrDays(o.since)))
	case doc.FirstDeploy != nil && doc.judgedFor() < 7*24*time.Hour:
		doc.Warnings = append(doc.Warnings, fmt.Sprintf("the env was first deployed %s ago: a weekly caller may not have called yet", rrAge(doc.judgedFor())))
	}
	var called, unknown []string
	var first *rrRemovedDoc // of the unknown
	days := math.MaxInt     // the longest window that answers for all of them
	for i := range doc.Removed {
		r := &doc.Removed[i]
		switch r.Verdict {
		case rrCalled:
			called = append(called, r.Name+" ("+r.Reason+")")
		case rrVerdictCannotTell:
			if first == nil {
				first = r
			}
			days = min(days, r.coveredDays)
			unknown = append(unknown, r.Name)
		}
	}
	var verr error
	switch {
	case len(doc.Removed) == 0:
		doc.Verdict, doc.ReasonCode = rrVerdictPass, rrReasonNothingRemoved
	case len(called) > 0:
		doc.Verdict, doc.ReasonCode = rrVerdictFail, rrReasonStillCalled
		verr = exitCodeError{code: exitWrong, verdict: true, msg: fmt.Sprintf("%s still calls rpcs this change removes: %s", env, strings.Join(called, "; "))}
		for _, r := range doc.Removed {
			if r.Verdict == rrCalled {
				doc.Suggested = obsout.Suggest(append(doc.Suggested, obsout.Command("forge", "obs", "traces", env, "--route", r.Name))...)
				break
			}
		}
	case len(unknown) > 0:
		doc.Verdict, doc.ReasonCode = rrVerdictCannotTell, first.ReasonCode
		verr = exitCodeError{code: exitUndetermined, verdict: true, msg: fmt.Sprintf("%s: cannot tell whether %s is still called — %s", env, strings.Join(unknown, ", "), first.Reason)}
		if days > 0 {
			argv := []string{"forge", "obs", "removed-rpcs", env, "--since", strconv.Itoa(days) + "d"}
			if o.base != "" {
				argv = append(argv, "--base", o.base)
			}
			if o.head != "" {
				argv = append(argv, "--head", o.head)
			}
			doc.Suggested = obsout.Suggest(append(doc.Suggested, obsout.Command(argv...))...)
		}
	default:
		doc.Verdict, doc.ReasonCode = rrVerdictPass, rrReasonNoCalls
	}
	if verr != nil && o.overrideSet {
		doc.Verdict = rrVerdictOverridden
		doc.Override = &rrOverrideDoc{Reason: strings.TrimSpace(o.override), By: removedRPCsOverrider()}
		return nil
	}
	return verr
}

// judgedFor is how long a period the verdict covers.
func (doc *obsRemovedRPCsDoc) judgedFor() time.Duration {
	if doc.FirstDeploy != nil {
		return doc.Scope.To.Sub(*doc.FirstDeploy)
	}
	return doc.Scope.To.Sub(doc.Scope.From)
}

// removedRPCsOverrider is who the override is recorded for: the GitHub user
// whose run it is, else the local one.
func removedRPCsOverrider() string {
	if a := os.Getenv("GITHUB_ACTOR"); a != "" {
		return a
	}
	return promoteActor("").User
}

// ── coverage ────────────────────────────────────────────────────────────

// rpcEvidence is what the env's metrics say over a window, indexed for
// judging.
type rpcEvidence struct {
	rng obsbackend.Range
	// young: rng starts at the env's first deploy, not at the window's start.
	young bool
	calls map[string][]obsquery.RPCCalls // op name -> per serving service
	// servers are the services that served each proto service in the window.
	servers      map[string]map[string]bool
	coverage     []obsquery.RPCCoverage
	hosts        []obsbackend.RPCHost
	rules        rpcHostRules
	inventoryErr error // no no-calls verdict without the base serving inventory
}

func newRPCEvidence(res obsbackend.RPCCallsResult, rng obsbackend.Range, hosts []obsbackend.RPCHost, rules rpcHostRules) rpcEvidence {
	ev := rpcEvidence{rng: rng, calls: map[string][]obsquery.RPCCalls{}, servers: map[string]map[string]bool{}, coverage: res.Coverage, hosts: hosts, rules: rules}
	for _, c := range res.Calls {
		name := obsquery.RPCOfProcedure(c.Procedure)
		ev.calls[name] = append(ev.calls[name], c)
		svc, _, _ := strings.Cut(name, "/")
		if ev.servers[svc] == nil {
			ev.servers[svc] = map[string]bool{}
		}
		ev.servers[svc][c.Service] = true
	}
	return ev
}

// controlPlaneRunsThem reports whether the control plane runs every service
// that could serve the project's rpcs, so its ledger says since when one could
// have been called. A service something else runs may be older than the ledger.
func (ev rpcEvidence) controlPlaneRunsThem() bool {
	return len(ev.hosts) > 0 && !slices.ContainsFunc(ev.hosts, func(h obsbackend.RPCHost) bool {
		return !h.Hosted && ev.rules.mayServe(h, "internal/handlers")
	})
}

// period names what must be covered, for a reason.
func (ev rpcEvidence) period() string {
	if ev.young {
		return "the time since the env was first deployed"
	}
	return "the window"
}

// callsOf is the calls to an rpc, when the last was, and the services that
// served them, busiest first.
func (ev rpcEvidence) callsOf(name string) (float64, *time.Time, []rrServiceDoc) {
	services := []rrServiceDoc{}
	var total float64
	var last *time.Time
	for _, c := range ev.calls[name] {
		if c.Calls <= 0 {
			continue
		}
		at := c.LastCall
		services = append(services, rrServiceDoc{Service: c.Service, Calls: c.Calls, LastCall: &at})
		total += c.Calls
		if last == nil || at.After(*last) {
			last = &at
		}
	}
	return total, last, services
}

// candidates are the services that could have served an rpc of the proto
// service: every workload the env declares whose image can hold the handler
// (rpcHostRules.servers), and whatever served the proto service in the window.
// When nothing did, also the rpc servers no declared workload accounts for.
func (ev rpcEvidence) candidates(rpcService, handlerPkg string) []string {
	var out []string
	declared := map[string]bool{}
	for _, h := range ev.hosts {
		declared[h.Service] = true
	}
	for _, h := range ev.rules.servers(ev.hosts, handlerPkg) {
		out = append(out, h.Service)
	}
	known := ev.servers[rpcService]
	for _, c := range ev.coverage {
		if known[c.Service] || (len(known) == 0 && c.RPCSamples > 0 && !declared[c.Service]) {
			out = append(out, c.Service)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// recordsCalls reports whether some service that runs the project's code
// recorded rpc.server.calls: one that never did may not be instrumented.
func (ev rpcEvidence) recordsCalls() bool {
	return slices.ContainsFunc(ev.coverage, func(c obsquery.RPCCoverage) bool {
		known, potential := false, false
		for _, h := range ev.hosts {
			if h.Service == c.Service {
				known = true
				potential = potential || ev.rules.mayServe(h, "internal/handlers")
			}
		}
		return c.RPCSamples > 0 && (!known || potential)
	})
}

func (ev rpcEvidence) coverageOf(service string) (obsquery.RPCCoverage, bool) {
	i := slices.IndexFunc(ev.coverage, func(c obsquery.RPCCoverage) bool { return c.Service == service })
	if i < 0 {
		return obsquery.RPCCoverage{}, false
	}
	return ev.coverage[i], true
}

// noneMade reports whether an rpc with no recorded call received none: "" when
// it did, else the reason code and why that cannot be told.
func (ev rpcEvidence) noneMade(name, rpcService, handlerPkg string) (code, why string) {
	if code, why := ev.covers(rpcService, handlerPkg); code != "" {
		return code, why
	}
	for _, c := range ev.calls[name] {
		if c.Unsettled > 0 {
			return rrReasonCallsUnsettled, fmt.Sprintf("%s had already counted calls when its metrics were first seen, minutes into the window, and nothing says whether they were made in it", c.Service)
		}
	}
	return "", ""
}

// covers reports whether a call to an rpc of the proto service would have been
// recorded: "" when it would, else the reason code and why not. Every service
// that could have served it must have exported metrics through the whole
// period: one that did not may have answered the call unseen, whichever other
// service is known to serve it.
func (ev rpcEvidence) covers(rpcService, handlerPkg string) (code, why string) {
	if ev.inventoryErr != nil {
		return rrReasonServerUnknown, ev.inventoryErr.Error()
	}
	candidates := ev.candidates(rpcService, handlerPkg)
	if !ev.recordsCalls() || len(candidates) == 0 {
		return rrReasonNoRPCMetrics, "no service of the env that could serve it recorded rpc.server.calls in the window, so no call would have been seen"
	}
	var silent []string
	var least *obsquery.RPCCoverage
	for _, name := range candidates {
		c, ok := ev.coverageOf(name)
		switch {
		case !ok:
			silent = append(silent, ev.nameOf(name))
		case !rrGapless(ev.rng.From, ev.rng.To, c.Hours) && (least == nil || c.Hours < least.Hours):
			least = &c
		}
	}
	if len(silent) > 0 {
		who, exports, runs, not := "it", "it exports", "it runs", "it does not"
		if len(silent) > 1 {
			who, exports, runs, not = "them", "they export", "they run", "they do not"
		}
		return rrReasonServerUnknown, fmt.Sprintf("%s could serve %s, and neither metric this check looks for (%s) was seen from %s in %s, so a call may have gone unseen. If %s this project's code, make sure %s them; if %s, pass --%s \"<reason>\"",
			rrList(silent), rpcService, rrMetrics, who, ev.period(), runs, exports, not, overrideRemovedRPCsFlag)
	}
	switch {
	case least == nil:
		return "", ""
	case rrGapless(least.FirstSeen, ev.rng.To, least.Hours):
		return rrReasonWindowNotCovered, fmt.Sprintf("the metrics of %s, which could serve it, start %s, %s into %s", least.Service,
			least.FirstSeen.Format(time.RFC3339), rrAge(least.FirstSeen.Sub(ev.rng.From)), ev.period())
	}
	return rrReasonWindowNotCovered, fmt.Sprintf("%s, which could serve it, exported metrics for %.0f of the %.0f hours of %s (%s to %s)",
		least.Service, least.Hours, ev.windowHours(), ev.period(), least.FirstSeen.Format(time.RFC3339), least.LastSeen.Format(time.RFC3339))
}

// nameOf is a service for a reason, with the raw object that runs it when that
// is not already its name.
func (ev rpcEvidence) nameOf(service string) string {
	for _, h := range ev.hosts {
		if h.Service == service && h.Object != "" && h.Object != service {
			return service + " (" + h.Object + ")"
		}
	}
	return service
}

// coveredDays is the longest window in whole days, up to now, that the metrics
// of every service that could serve the proto service cover; 0 for none.
func (ev rpcEvidence) coveredDays(rpcService, handlerPkg string) int {
	if ev.inventoryErr != nil {
		return 0
	}
	days := int(ev.windowHours() / 24)
	for _, name := range ev.candidates(rpcService, handlerPkg) {
		c, ok := ev.coverageOf(name)
		if !ok || !rrGapless(c.FirstSeen, ev.rng.To, c.Hours) {
			return 0
		}
		days = min(days, int(ev.rng.To.Sub(c.FirstSeen).Hours()/24))
	}
	return days
}

func (ev rpcEvidence) windowHours() float64 { return ev.rng.To.Sub(ev.rng.From).Hours() }

func (ev rpcEvidence) docs() []rrCoverageDoc {
	out := []rrCoverageDoc{}
	for _, c := range ev.coverage {
		out = append(out, rrCoverageDoc{Service: c.Service, Hours: c.Hours, WindowHours: ev.windowHours(),
			FirstSeen: c.FirstSeen, LastSeen: c.LastSeen, CoversWindow: rrGapless(ev.rng.From, ev.rng.To, c.Hours)})
	}
	return out
}

// rrGapless reports whether metrics exported in hours distinct clock hours
// cover from..to: at most 1% of it missing, or two hours, whichever is more,
// and never more than half of it.
func rrGapless(from, to time.Time, hours float64) bool {
	want := to.Sub(from).Hours()
	return want-hours <= min(max(2, want/100), want/2)
}

// ── text ────────────────────────────────────────────────────────────────

func printRemovedRPCs(w io.Writer, doc obsRemovedRPCsDoc, since time.Duration) {
	if len(doc.Removed) > 0 {
		rows := make([][]string, len(doc.Removed))
		for i, r := range doc.Removed {
			change := r.Change
			if r.RenamedTo != "" {
				change += " to " + r.RenamedTo
			}
			rows[i] = []string{r.Name, change, strings.ToUpper(strings.ReplaceAll(r.Verdict, "_", " ")), rrCallsText(r.Calls), rrTimeText(r.LastCall), rrServices(r.Services)}
		}
		obsout.Table(w, []string{"REMOVED RPC", "CHANGE", "VERDICT", "CALLS", "LAST CALL", "SERVED BY"}, rows, 90)
		for _, r := range doc.Removed {
			if len(r.Callers) > 0 {
				parts := make([]string, len(r.Callers))
				for i, c := range r.Callers {
					parts[i] = c.Service
					if c.Release != "" {
						parts[i] += "@" + c.Release
					}
					parts[i] += " (~" + rrCount(c.Calls) + ")"
				}
				fmt.Fprintf(w, "\n%s\n  called by, last 7d of sampled spans: %s\n", r.Name, strings.Join(parts, ", "))
			}
			if len(r.Releases) > 0 {
				parts := make([]string, len(r.Releases))
				for i, c := range r.Releases {
					parts[i] = c.Release + " (~" + rrCount(c.Calls) + ")"
				}
				fmt.Fprintf(w, "\n%s\n  client releases, last 7d of sampled spans: %s\n", r.Name, strings.Join(parts, ", "))
			}
			if r.Verdict == rrVerdictCannotTell {
				fmt.Fprintf(w, "\n%s\n  cannot tell (%s): %s\n", r.Name, r.ReasonCode, r.Reason)
			}
		}
		fmt.Fprintln(w)
	}
	if len(doc.Deprecated) > 0 {
		rows := make([][]string, len(doc.Deprecated))
		for i, r := range doc.Deprecated {
			next := "ready to remove"
			switch r.Verdict {
			case rrCalled:
				next = "still called"
			case rrVerdictCannotTell:
				next = "cannot tell"
			}
			rows[i] = []string{r.Name, rrCallsText(r.Calls), rrTimeText(r.LastCall), next}
		}
		obsout.Table(w, []string{"DEPRECATED RPC", "CALLS", "LAST CALL", ""}, rows, 90)
		fmt.Fprintln(w)
	}
	for _, warn := range doc.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
	head := fmt.Sprintf("%s: %s", doc.Scope.Env, strings.ToUpper(strings.ReplaceAll(doc.Verdict, "_", " ")))
	if len(doc.Removed) == 0 {
		fmt.Fprintf(w, "%s: %s..%s removes no rpc\n", head, doc.BaseRef, doc.HeadRef)
	} else if doc.FirstDeploy != nil {
		fmt.Fprintf(w, "%s (%s): %d removed by %s..%s, calls over the last %s, since the env was first deployed (%s)\n", head, doc.ReasonCode, len(doc.Removed), doc.BaseRef, doc.HeadRef,
			rrAge(doc.judgedFor()), doc.FirstDeploy.Format(time.RFC3339))
	} else {
		fmt.Fprintf(w, "%s (%s): %d removed by %s..%s, calls over the last %s (since %s)\n", head, doc.ReasonCode, len(doc.Removed), doc.BaseRef, doc.HeadRef,
			rrDays(since), doc.Scope.From.Format(time.RFC3339))
	}
	if doc.Override != nil {
		fmt.Fprintf(w, "overridden by %s: %s\n", emptyAs(doc.Override.By, "an unknown user"), doc.Override.Reason)
	}
	switch doc.Verdict {
	case rrVerdictFail:
		fmt.Fprintf(w, "To remove an rpc safely: keep it, mark it `option deprecated = true;`, move its callers, and remove it once its calls reach zero here.\nTo remove it anyway: --%s \"<reason>\"\n", overrideRemovedRPCsFlag)
	case rrVerdictCannotTell:
		fmt.Fprintf(w, "This is not a pass. To remove the rpc anyway: --%s \"<reason>\"\n", overrideRemovedRPCsFlag)
	}
	for _, s := range doc.Suggested {
		fmt.Fprintf(w, "next: %s\n", s)
	}
	if len(doc.NotConsidered) > 0 {
		fmt.Fprintf(w, "Not considered, because nothing ties them to a build of this env (raw manifests, Helm charts): %s. A call one of them answers is seen only if it exports rpc.server.calls.\n", strings.Join(doc.NotConsidered, ", "))
	}
	fmt.Fprintf(w, "Not checked: %s.\n", removedRPCsNotChecked)
}

func rrCallsText(n *float64) string {
	if n == nil {
		return "?"
	}
	return rrCount(*n)
}

// rrCount is a call count, whole, and never 0 for a part of one.
func rrCount(n float64) string { return strconv.FormatFloat(math.Ceil(n), 'f', 0, 64) }

func rrTimeText(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.Format(time.RFC3339)
}

func rrServices(ss []rrServiceDoc) string {
	names := make([]string, len(ss))
	for i, s := range ss {
		names[i] = s.Service
	}
	return orDash(strings.Join(names, ", "))
}

// rrList is names as prose: "a", "a and b", "a, b and c".
func rrList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// rrAge is a time that has passed: whole days, or hours and minutes in the
// first.
func rrAge(d time.Duration) string {
	if d >= 24*time.Hour {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	return strings.TrimSuffix(d.Round(time.Minute).String(), "0s")
}

// firstDeployOf asks env's release ledger when the control plane first
// deployed it (releasetimeline.FirstDeploy).
func firstDeployOf(ctx context.Context, env string, after time.Time) (time.Time, error) {
	b, err := openReleasesBackend(ctx, env)
	if err != nil || b.Cloud == nil {
		return time.Time{}, err
	}
	return releasetimeline.FirstDeploy(ctx, *b.Cloud, env, after)
}

// rrDays is a duration in whole days when it is one: 14d, 36h0m0s.
func rrDays(d time.Duration) string {
	if d >= 24*time.Hour && d%(24*time.Hour) == 0 {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	return d.String()
}
