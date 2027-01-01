package cli

// `forge obs slo list|show|check|suggest`: an env's SLOs (forge.Slo on its
// workloads, observability/slo) with their SLI, remaining error budget and
// burn rates, the verdict its delivery_policy.error_budget would reach, and
// targets proposed from what each rpc achieved.
//
// The objectives are the env's declaration in this checkout (its render). The
// budgets come from one of two sources, and every document names the one it
// read (`source`):
//
//   - control_plane: a hosted env whose control plane advertises
//     release.CapabilityServesSloStatus records every SLO's budget itself
//     (its SloService, from a rollup); that status is read while it is
//     fresh and describes the SLOs this checkout declares
//     (obs_slo_status.go);
//   - rpc_metrics: otherwise, the env's rpc.server.* metrics, read through
//     the backend's sql path (`forge obs query --sql`), the local
//     ClickStack's or the control plane's QueryPanel, with the arithmetic in
//     obs_slo_budget.go (sloCountSource).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	schemaObsSloList    = "forge.obs.slo.list/v1"
	schemaObsSloShow    = "forge.obs.slo.show/v1"
	schemaObsSloCheck   = "forge.obs.slo.check/v1"
	schemaObsSloSuggest = "forge.obs.slo.suggest/v1"
)

// The sources an SLO document's budgets are read from (`source`).
const (
	// sloSourceMetrics: the env's raw rpc.server.* metrics.
	sloSourceMetrics = "rpc_metrics"
	// sloSourceControlPlane: the control plane's recorded SLO status
	// (SloService).
	sloSourceControlPlane = "control_plane"
)

// sloDocFields are the --fields paths of an SLO under prefix.
func sloDocFields(prefix string) []string {
	out := []string{prefix}
	for _, f := range []string{"key", "workload", "name", "service", "kind", "target", "window", "latency_threshold", "procedures", "exclude_procedures",
		"min_requests", "description", "requests", "bad", "sli", "budget_remaining", "burn_rate_1h", "burn_rate_6h", "state", "gate",
		"burn_windows", "burn_windows.long", "burn_windows.short", "burn_windows.factor", "burn_windows.severity", "burn_windows.burn_rate",
		"burn_windows.short_burn_rate", "burn_windows.requests", "burn_windows.firing", "computed_at"} {
		out = append(out, prefix+"."+f)
	}
	return out
}

var obsSloScopeFields = []string{"scope", "scope.env", "scope.backend", "scope.from", "scope.to", "source", "source_detail", "statements", "statements.purpose", "statements.sql", "statements.params.*", "suggested"}

var (
	obsSloListSchema = obsout.Schema{Name: schemaObsSloList, Fields: append(slices.Clone(obsSloScopeFields), sloDocFields("slos")...)}
	obsSloShowSchema = obsout.Schema{Name: schemaObsSloShow, Fields: append(append(slices.Clone(obsSloScopeFields), sloDocFields("slo")...),
		"releases", "releases.version", "releases.requests", "releases.bad", "releases.bad_share")}
	obsSloCheckSchema = obsout.Schema{Name: schemaObsSloCheck, Fields: append(append(slices.Clone(obsSloScopeFields), sloDocFields("slos")...),
		"verdict", "reason_code", "policy", "policy.declared", "policy.mode", "policy.slos", "policy.min_remaining", "policy.block_on", "policy.on_thin",
		"slos.verdict", "slos.reason_code", "slos.summary")}
)

// sloDeclaration is what an env declares about its SLOs.
type sloDeclaration struct {
	Slos []SloEntity
	// ErrorBudget is delivery_policy.error_budget; nil when undeclared.
	ErrorBudget *release.ShapeErrorBudget
	// Workloads are the env's workload names, for suggest to place an rpc.
	Workloads []string
}

// sloDeclarationFunc reads env's SLO declaration.
type sloDeclarationFunc func(ctx context.Context, env string) (sloDeclaration, error)

// obsSloDeclarationOverride replaces the render in tests.
var obsSloDeclarationOverride sloDeclarationFunc

// renderedSloDeclaration renders env's declaration in this checkout.
func renderedSloDeclaration(ctx context.Context, env string) (sloDeclaration, error) {
	if obsSloDeclarationOverride != nil {
		return obsSloDeclarationOverride(ctx, env)
	}
	dir, err := requireProjectDir("obs slo")
	if err != nil {
		return sloDeclaration{}, err
	}
	e, err := RenderKCL(ctx, dir, env)
	if err != nil {
		return sloDeclaration{}, obsbackend.Undetermined("cannot read env %q's declaration: %v", env, err).With(obsbackend.Cmd("forge", "env", "render", env))
	}
	d := sloDeclaration{Slos: e.Slos}
	if e.DeliveryPolicy != nil {
		d.ErrorBudget = e.DeliveryPolicy.ErrorBudget
	}
	for _, w := range e.Workloads {
		d.Workloads = append(d.Workloads, w.Name)
	}
	return d, nil
}

// obsSloOpts are the flags every slo verb shares.
type obsSloOpts struct {
	obsCommon
	workload string
}

func (o *obsSloOpts) register(cmd *cobra.Command) {
	f := cmd.Flags()
	o.out.Register(f, 0)
	_ = f.MarkHidden("limit")
	f.StringVar(&o.backend, "backend", "", "local | cloud (default: from the env's declaration)")
	f.StringVar(&o.to, "to", "", "judge the windows ending at this time, RFC 3339 (default now)")
	f.BoolVar(&o.explain, "explain", false, "print the compiled SQL and its parameters instead of running it")
	f.StringVar(&o.workload, "workload", "", "only this workload's SLOs")
}

func newObsSloCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "slo",
		Short: "SLOs: attainment, remaining error budget and burn; the error-budget verdict; suggested targets",
		Long: `Read the env's service level objectives (forge.Slo on its workloads, the
observability/slo skill): each one's SLI over its rolling window, the error
budget left, how fast it burns, and the verdict the env's
delivery_policy.error_budget would reach on it.

  ` + Name() + ` obs slo list prod                     every SLO, budget left and burn
  ` + Name() + ` obs slo show prod api/checkout-availability
  ` + Name() + ` obs slo check prod                    exit 0 pass, 1 spent or burning, 2 cannot tell
  ` + Name() + ` obs slo suggest prod --workload api   targets from 28 days of traffic, as KCL

The objectives are the env's declaration in this checkout. A hosted env whose
control plane advertises serves-slo-status is read from the budgets it
records (its SloService) while they are fresh (computed in the last 10
minutes) and describe the SLOs this checkout declares; otherwise the counts
are the env's rpc.server.* metrics (never spans: they are sampled), read the
way ` + "`obs query --sql`" + ` reads: the local ClickStack, or the control plane's
QueryPanel. Every document's source says which (control_plane or
rpc_metrics), and source_detail why the control plane's was not read.
--explain prints the metrics statements.`,
	}
	cmd.AddCommand(newObsSloListCmd(), newObsSloShowCmd(), newObsSloCheckCmd(), newObsSloSuggestCmd())
	return cmdutil.StrictGroup(cmd)
}

// sloRead is one budget read: the env's SLOs judged as of the range's end.
type sloRead struct {
	decl  sloDeclaration
	scope obsout.Scope
	slos  []SloEntity
	// source is where the budgets were read (sloSource*); sourceDetail
	// says why the control plane's recorded status was not, when the env's
	// control plane could have served it.
	source, sourceDetail string
	// docs are the SLOs judged, by key; releases the window's split by
	// release of the SLO show names.
	docs       map[string]sloDoc
	releases   map[string][]sloRelease
	statements []obsbackend.Statement
}

// readSloBudgets resolves env's SLOs (narrowed to keep) and judges each over
// its windows: from the control plane's recorded status when it serves a
// fresh one, else by counting the metrics. show names the SLO whose window
// is split by release ("" for none).
func readSloBudgets(ctx context.Context, d obsDeps, env string, o *obsSloOpts, keep func(SloEntity) bool, show string) (sloRead, error) {
	var r sloRead
	decl, err := renderedSloDeclaration(ctx, env)
	if err != nil {
		return r, err
	}
	r.decl = decl
	if o.workload != "" && !slices.ContainsFunc(decl.Slos, func(s SloEntity) bool { return s.Workload == o.workload }) {
		return r, obsbackend.Wrong("env %s declares no SLO on workload %q (its SLOs: %s)", env, o.workload, sloKeys(decl.Slos))
	}
	for _, s := range decl.Slos {
		if (o.workload == "" || s.Workload == o.workload) && (keep == nil || keep(s)) {
			r.slos = append(r.slos, s)
		}
	}
	end, err := resolveRange(d.Now(), time.Hour, "", o.to)
	if err != nil {
		return r, err
	}
	windows := sloWindowsOf(r.slos)
	n := obsbackend.Narrow{Range: obsbackend.SloRange(end.To, windows), Explain: o.wantExplain(), Now: d.Now()}
	b, _, err := o.open(ctx, d, env, "slo")
	if err != nil {
		return r, err
	}
	r.scope = obsScope(b.Info(), n)
	r.source = sloSourceMetrics
	r.docs, r.releases = map[string]sloDoc{}, map[string][]sloRelease{}
	if len(r.slos) == 0 {
		return r, nil
	}
	status, detail := readSloStatus(ctx, b, o, r.slos, show, d.Now())
	if status != nil {
		r.source, r.docs, r.releases = sloSourceControlPlane, status.docs, status.releases
		return r, nil
	}
	r.sourceDetail = detail
	shapes := make([]release.ShapeSlo, len(r.slos))
	for i, s := range r.slos {
		shapes[i] = s.ShapeSlo
	}
	counts, err := sloCountSource(b)(ctx, b, obsbackend.SloCountsRequest{Narrow: n, Slos: shapes, Windows: windows})
	r.statements = counts.Statements
	if err != nil {
		return r, err
	}
	for _, s := range r.slos {
		r.docs[s.Key()] = sloDocOf(s, counts.Counts[s.Key()])
	}
	if show != "" {
		r.releases[show] = sloReleasesOf(r.slos[0], counts.Counts[show])
	}
	return r, nil
}

// sloCountSource is where an env's SLO counts come from when no control
// plane's recorded status is read (readSloStatus): the env's raw
// rpc.server.* metrics on every backend (sloSourceMetrics).
func sloCountSource(obsbackend.Backend) func(context.Context, obsbackend.Backend, obsbackend.SloCountsRequest) (obsbackend.SloCountsResult, error) {
	return obsbackend.SloCounts
}

func sloKeys(slos []SloEntity) string {
	if len(slos) == 0 {
		return "none"
	}
	var keys []string
	for _, s := range slos {
		keys = append(keys, s.Key())
	}
	return strings.Join(keys, ", ")
}

// gateOf is the gate the env's error budget records s under, "" when it
// selects s not.
func gateOf(p *release.ShapeErrorBudget, s SloEntity) string {
	if p == nil || p.Mode == release.DeliveryOff || !p.Selects(s.Key()) {
		return ""
	}
	return release.SloGateName(s.Key())
}

// ── list ────────────────────────────────────────────────────────────────

type obsSloListDoc struct {
	obsout.Head
	Scope  obsout.Scope `json:"scope"`
	Source string       `json:"source"`
	// SourceDetail says why the control plane's recorded status was not
	// read, when the env's control plane could have served it.
	SourceDetail string                 `json:"source_detail,omitempty"`
	Slos         []sloDoc               `json:"slos"`
	Statements   []obsbackend.Statement `json:"statements,omitempty"`
	Suggested    []string               `json:"suggested,omitempty"`
}

func newObsSloListCmd() *cobra.Command {
	var o obsSloOpts
	cmd := &cobra.Command{
		Use:   "list [env]",
		Short: "Every SLO of the env: SLI, error budget left, burn rates and state",
		Long: `One row per SLO the env declares: its SLI over its window against its target,
the fraction of the error budget left (below 0: overspent), the burn rate over
the last hour and six hours (1x spends exactly the budget over the window), and
its state:

  ok         budget left, no burn-rate alert firing
  burning    a burn-rate alert's condition holds (both its windows over its factor)
  exhausted  the window's bad requests spent the whole budget
  thin       fewer eligible requests than min_requests: not judged

GATE names the promotion gate the env's delivery_policy.error_budget records
the SLO under. [env] defaults to dev.

` + obsSloListSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsSloList(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), &o)
		},
	}
	o.register(cmd)
	return cmd
}

func runObsSloList(ctx context.Context, d obsDeps, env string, o *obsSloOpts) error {
	fields, err := o.out.Parsed(obsSloListSchema)
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsSloList, err) }
	if err != nil {
		return fail(err)
	}
	r, err := readSloBudgets(ctx, d, env, o, nil, "")
	if err != nil {
		return fail(err)
	}
	doc := obsSloListDoc{Scope: r.scope, Source: r.source, SourceDetail: r.sourceDetail, Slos: []sloDoc{}}
	if o.wantExplain() {
		doc.Statements = r.statements
	} else {
		for _, s := range r.slos {
			sd := r.docs[s.Key()]
			sd.Gate = gateOf(r.decl.ErrorBudget, s)
			doc.Slos = append(doc.Slos, sd)
		}
	}
	if len(r.slos) == 0 {
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "slo", "suggest", env))
	} else {
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "slo", "check", env))
	}
	doc.Stamp(schemaObsSloList, nil)
	if done, err := o.out.Emit(d.Stdout, obsSloListSchema, doc, fields); done || err != nil {
		return err
	}
	if o.wantExplain() {
		explainText(d.Stdout, r.statements)
		return nil
	}
	if len(doc.Slos) == 0 {
		fmt.Fprintf(d.Stdout, "env %s declares no SLO. Declare one on a workload (forge.Slo; the observability/slo skill), or see what its rpcs achieve:\n  %s\n", env, doc.Suggested[0])
		return nil
	}
	writeSloTable(d.Stdout, doc.Slos)
	writeSloSource(d.Stdout, doc.Source, doc.SourceDetail, doc.Slos)
	return nil
}

func writeSloTable(w io.Writer, slos []sloDoc) {
	rows := make([][]string, len(slos))
	for i, s := range slos {
		kind := s.Kind
		if s.LatencyThreshold != "" {
			kind += " ≤" + s.LatencyThreshold
		}
		gate := s.Gate
		if gate == "" {
			gate = "-"
		}
		rows[i] = []string{s.Key, kind, sloPct(s.Target) + "/" + s.Window, sloFracText(s.SLI), sloFracText(s.BudgetRemaining),
			sloBurnText(s.BurnRate1h), sloBurnText(s.BurnRate6h), s.State, gate}
	}
	obsout.Table(w, []string{"SLO", "KIND", "TARGET", "SLI", "BUDGET LEFT", "BURN 1H", "BURN 6H", "STATE", "GATE"}, rows, 60)
}

// ── show ────────────────────────────────────────────────────────────────

type obsSloShowDoc struct {
	obsout.Head
	Scope        obsout.Scope           `json:"scope"`
	Source       string                 `json:"source"`
	SourceDetail string                 `json:"source_detail,omitempty"`
	Slo          *sloDoc                `json:"slo,omitempty"`
	Releases     []sloRelease           `json:"releases"`
	Statements   []obsbackend.Statement `json:"statements,omitempty"`
	Suggested    []string               `json:"suggested,omitempty"`
}

func newObsSloShowCmd() *cobra.Command {
	var o obsSloOpts
	cmd := &cobra.Command{
		Use:   "show [env] <workload>/<slo>",
		Short: "One SLO: its definition, budget, every burn-rate window, and which releases spent the budget",
		Long: `One SLO in full: what it selects, its SLI and error budget over its window,
each burn-rate alert window (its long and short burn rate and whether it
fires), and the releases (service.version) that served the window with their
share of its bad requests: which release spent the budget. [env] defaults to
dev.

` + obsSloShowSchema.Help(),
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, key := "dev", args[0]
			if len(args) == 2 {
				env, key = args[0], args[1]
			}
			return runObsSloShow(cmd.Context(), defaultObsDeps(cmd), env, key, &o)
		},
	}
	o.register(cmd)
	_ = cmd.Flags().MarkHidden("workload")
	return cmd
}

func runObsSloShow(ctx context.Context, d obsDeps, env, key string, o *obsSloOpts) error {
	fields, err := o.out.Parsed(obsSloShowSchema)
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsSloShow, err) }
	if err != nil {
		return fail(err)
	}
	if _, _, ok := strings.Cut(key, "/"); !ok {
		return fail(obsbackend.Wrong("name the SLO as <workload>/<slo>, e.g. api/checkout-availability (forge obs slo list %s lists them)", env))
	}
	r, err := readSloBudgets(ctx, d, env, o, func(s SloEntity) bool { return s.Key() == key }, key)
	if err == nil && len(r.slos) == 0 {
		err = obsbackend.Wrong("env %s declares no SLO %s (its SLOs: %s)", env, key, sloKeys(r.decl.Slos)).With(obsbackend.Cmd("forge", "obs", "slo", "list", env))
	}
	if err != nil {
		return fail(err)
	}
	s := r.slos[0]
	doc := obsSloShowDoc{Scope: r.scope, Source: r.source, SourceDetail: r.sourceDetail, Releases: []sloRelease{}}
	if o.wantExplain() {
		doc.Statements = r.statements
	} else {
		sd := r.docs[key]
		sd.Gate = gateOf(r.decl.ErrorBudget, s)
		doc.Slo = &sd
		if rel := r.releases[key]; rel != nil {
			doc.Releases = rel
		}
		if len(doc.Releases) > 0 && doc.Releases[0].Bad > 0 {
			doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "issues", env, "--service", s.Service))
		}
	}
	doc.Stamp(schemaObsSloShow, nil)
	if done, err := o.out.Emit(d.Stdout, obsSloShowSchema, doc, fields); done || err != nil {
		return err
	}
	if o.wantExplain() {
		explainText(d.Stdout, r.statements)
		return nil
	}
	writeSloShow(d.Stdout, *doc.Slo, doc.Releases)
	writeSloSource(d.Stdout, doc.Source, doc.SourceDetail, []sloDoc{*doc.Slo})
	return nil
}

func writeSloShow(w io.Writer, s sloDoc, releases []sloRelease) {
	fmt.Fprintf(w, "%s  (%s, service %s)\n", s.Key, s.Kind, s.Service)
	if s.Description != "" {
		fmt.Fprintf(w, "  %s\n", s.Description)
	}
	what := "succeed (no server fault)"
	if s.LatencyThreshold != "" {
		what = "finish within " + s.LatencyThreshold
	}
	sel := "every rpc of the service"
	if len(s.Procedures) > 0 {
		sel = strings.Join(s.Procedures, ", ")
	}
	if len(s.Exclude) > 0 {
		sel += " except " + strings.Join(s.Exclude, ", ")
	}
	fmt.Fprintf(w, "  objective   %s of requests %s over %s\n  selects     %s\n", sloPct(s.Target), what, s.Window, sel)
	fmt.Fprintf(w, "  window      %.0f requests, %.0f bad, SLI %s\n", s.Requests, s.Bad, sloFracText(s.SLI))
	fmt.Fprintf(w, "  budget      %s left\n  state       %s\n", sloFracText(s.BudgetRemaining), s.State)
	if s.Gate != "" {
		fmt.Fprintf(w, "  gate        %s\n", s.Gate)
	}
	if len(s.BurnWindows) > 0 {
		fmt.Fprintln(w)
		rows := make([][]string, len(s.BurnWindows))
		for i, b := range s.BurnWindows {
			firing := "no"
			if b.Firing {
				firing = "FIRING"
			}
			rows[i] = []string{b.Long + "/" + b.Short, fmt.Sprintf("%vx", b.Factor), b.Severity, sloBurnText(b.BurnRate), sloBurnText(b.ShortBurnRate), fmt.Sprintf("%.0f", b.Requests), firing}
		}
		obsout.Table(w, []string{"BURN WINDOW", "FACTOR", "SEVERITY", "LONG", "SHORT", "REQUESTS", "ALERT"}, rows, 40)
	}
	if len(releases) > 0 {
		fmt.Fprintln(w)
		rows := make([][]string, len(releases))
		for i, r := range releases {
			rows[i] = []string{r.Version, fmt.Sprintf("%.0f", r.Requests), fmt.Sprintf("%.0f", r.Bad), sloPct(r.BadShare)}
		}
		obsout.Table(w, []string{"RELEASE", "REQUESTS", "BAD", "SHARE OF BAD"}, rows, 60)
	}
}

// ── check ───────────────────────────────────────────────────────────────

// sloCheckPolicyDoc is the error budget the check judged by.
type sloCheckPolicyDoc struct {
	// Declared is false when the env declares no error_budget: the check
	// then judges every SLO by the defaults.
	Declared     bool     `json:"declared"`
	Mode         string   `json:"mode"`
	Slos         []string `json:"slos"`
	MinRemaining float64  `json:"min_remaining"`
	BlockOn      []string `json:"block_on"`
	OnThin       string   `json:"on_thin"`
}

type sloCheckDoc struct {
	sloDoc
	Verdict    string `json:"verdict"`
	ReasonCode string `json:"reason_code,omitempty"`
	Summary    string `json:"summary"`
}

type obsSloCheckDoc struct {
	obsout.Head
	Scope        obsout.Scope `json:"scope"`
	Source       string       `json:"source"`
	SourceDetail string       `json:"source_detail,omitempty"`
	// Verdict is pass, fail, thin (some SLO too quiet to judge) or none
	// (no SLO to judge).
	Verdict    string                 `json:"verdict"`
	ReasonCode string                 `json:"reason_code,omitempty"`
	Policy     sloCheckPolicyDoc      `json:"policy"`
	Slos       []sloCheckDoc          `json:"slos"`
	Statements []obsbackend.Statement `json:"statements,omitempty"`
	Suggested  []string               `json:"suggested,omitempty"`
}

// The reason codes of a check that judged nothing or too little.
const (
	sloReasonLowTraffic = "low_traffic"
	sloReasonNoSlos     = "no_slos"
)

func newObsSloCheckCmd() *cobra.Command {
	var o obsSloOpts
	var only []string
	var allowThin bool
	cmd := &cobra.Command{
		Use:   "check [env]",
		Short: "The error-budget verdict on the env's SLOs, as an exit status: 0 pass, 1 spent or burning, 2 cannot tell",
		Long: `Judge the env's SLOs the way its delivery_policy.error_budget judges a
promotion into it, without promoting: each SLO the policy selects fails when
its budget left is at or under min_remaining (slo_budget_exhausted) or a
burn-rate alert of a block_on severity is firing (slo_burning). An env that
declares no error_budget is judged by its defaults: every SLO, a spent budget
or a firing critical burn fails.

Exit status (as obs check):
  0  every selected SLO passed
  1  an SLO failed: its budget is spent, or it burns fast (reason_code names
     which; with on_thin = "fail", a thin SLO too)
  2  cannot tell: an SLO had fewer eligible requests than its min_requests
     (reason_code low_traffic; --allow-thin exits 0 instead), the env declares
     no SLO (no_slos), or the metrics could not be read

The control plane records the same verdict on a promotion as the gate
@forge/slo/<workload>/<slo> once it advertises enforces-error-budget; this
command is the verdict, not the record. --slo narrows to named SLOs.

` + obsSloCheckSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsSloCheck(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), &o, only, allowThin)
		},
	}
	o.register(cmd)
	cmd.Flags().StringArrayVar(&only, "slo", nil, "only this SLO, <workload>/<slo> (repeatable)")
	cmd.Flags().BoolVar(&allowThin, "allow-thin", false, "exit 0 when the only SLOs not passing are too quiet to judge")
	return cmd
}

func runObsSloCheck(ctx context.Context, d obsDeps, env string, o *obsSloOpts, only []string, allowThin bool) error {
	fields, err := o.out.Parsed(obsSloCheckSchema)
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsSloCheck, err) }
	if err != nil {
		return fail(err)
	}
	var policy release.ShapeErrorBudget
	var declared bool
	r, err := readSloBudgets(ctx, d, env, o, func(s SloEntity) bool {
		return len(only) == 0 || slices.Contains(only, s.Key())
	}, "")
	if err != nil {
		return fail(err)
	}
	policy, declared = sloCheckPolicy(r.decl.ErrorBudget)
	for _, k := range only {
		if !slices.ContainsFunc(r.decl.Slos, func(s SloEntity) bool { return s.Key() == k }) {
			return fail(obsbackend.Wrong("--slo %s: env %s declares no such SLO (its SLOs: %s)", k, env, sloKeys(r.decl.Slos)))
		}
	}
	doc := obsSloCheckDoc{Scope: r.scope, Source: r.source, SourceDetail: r.sourceDetail, Slos: []sloCheckDoc{},
		Policy: sloCheckPolicyDoc{Declared: declared, Mode: string(policy.Mode), Slos: policy.Slos, MinRemaining: policy.MinRemaining, BlockOn: policy.BlockOn, OnThin: policy.OnThin}}
	if o.wantExplain() {
		doc.Statements = r.statements
		doc.Stamp(schemaObsSloCheck, nil)
		if done, err := o.out.Emit(d.Stdout, obsSloCheckSchema, doc, fields); done || err != nil {
			return err
		}
		explainText(d.Stdout, r.statements)
		return nil
	}
	var failed, thin []string
	for _, s := range r.slos {
		if !policy.Selects(s.Key()) {
			continue
		}
		c := sloCheckDoc{sloDoc: r.docs[s.Key()]}
		c.Gate = gateOf(r.decl.ErrorBudget, s)
		c.Verdict, c.ReasonCode, c.Summary = sloVerdict(policy, c.sloDoc)
		switch c.Verdict {
		case sloVerdictFail:
			failed = append(failed, s.Key()+" ("+c.ReasonCode+": "+c.Summary+")")
			if doc.ReasonCode == "" {
				doc.ReasonCode = c.ReasonCode
			}
		case sloVerdictThin:
			thin = append(thin, s.Key())
		}
		doc.Slos = append(doc.Slos, c)
	}
	var verr error
	switch {
	case len(failed) > 0:
		doc.Verdict = sloVerdictFail
		verr = exitCodeError{code: exitWrong, verdict: true, msg: fmt.Sprintf("%s: error budget FAILED — %s", env, strings.Join(failed, "; "))}
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "slo", "show", env, doc.Slos[slices.IndexFunc(doc.Slos, func(c sloCheckDoc) bool { return c.Verdict == sloVerdictFail })].Key))
	case len(doc.Slos) == 0:
		doc.Verdict, doc.ReasonCode = "none", sloReasonNoSlos
		verr = exitCodeError{code: exitUndetermined, verdict: true, msg: fmt.Sprintf("%s: no SLO to judge (it declares %s; the error budget selects %s)", env, sloKeys(r.decl.Slos), strings.Join(policy.Slos, ", "))}
		doc.Suggested = obsout.Suggest(obsout.Command("forge", "obs", "slo", "suggest", env))
	case len(thin) > 0:
		doc.Verdict, doc.ReasonCode = sloVerdictThin, sloReasonLowTraffic
		if !allowThin {
			verr = exitCodeError{code: exitUndetermined, verdict: true, msg: fmt.Sprintf("%s: cannot tell — too little traffic to judge %s", env, strings.Join(thin, ", "))}
		}
	default:
		doc.Verdict = sloVerdictPass
	}
	doc.Stamp(schemaObsSloCheck, verr)
	if done, err := o.out.Emit(d.Stdout, obsSloCheckSchema, doc, fields); done || err != nil {
		return errors.Join(verr, err)
	}
	rows := make([][]string, len(doc.Slos))
	for i, c := range doc.Slos {
		v := strings.ToUpper(c.Verdict)
		if c.ReasonCode != "" {
			v += " " + c.ReasonCode
		}
		rows[i] = []string{c.Key, v, c.Summary}
	}
	if len(rows) > 0 {
		obsout.Table(d.Stdout, []string{"SLO", "VERDICT", "WHY"}, rows, 100)
	}
	mode := "declared, mode " + doc.Policy.Mode
	if !declared {
		mode = "not declared: judged by the defaults"
	}
	fmt.Fprintf(d.Stdout, "\n%s: %s (error_budget %s)\n", env, strings.ToUpper(doc.Verdict), mode)
	sources := make([]sloDoc, len(doc.Slos))
	for i, c := range doc.Slos {
		sources[i] = c.sloDoc
	}
	writeSloSource(d.Stdout, doc.Source, doc.SourceDetail, sources)
	return verr
}
