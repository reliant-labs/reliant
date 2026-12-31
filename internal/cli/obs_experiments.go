package cli

// `forge obs experiments [env]` — how are the env's A/B tests doing? Each
// Forge Changes experiment run's readout: per variant the units exposed, those
// whose goal window has closed and the conversions among them, the rate and
// its interval, each treatment's lift against the control with its interval,
// p-value and significance, the sample-ratio check, the verdict and a
// decision hint. The readout is the control plane's GetChangeReadout, the one
// the console's Experiments screen draws (obsbackend/experiments.go), decided
// by pkg/experimentstats: this verb only presents it.

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/experimentstats"
)

const schemaObsExperiments = "forge.obs.experiments/v1"

// obsExperimentsSchema is the document `forge obs experiments --json` writes,
// a public surface: fields are added, never renamed or removed, within v1.
var obsExperimentsSchema = obsout.Schema{
	Name: schemaObsExperiments,
	Fields: []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.instance", "scope.instance.id", "scope.instance.label", "scope.instance.user",
		"query_mode", "changes", "never_experimented", "older",
		"experiments", "experiments.change_id", "experiments.key", "experiments.mode", "experiments.running",
		"experiments.run", "experiments.run.id", "experiments.run.unit", "experiments.run.started_at", "experiments.run.ended_at", "experiments.run.ended_reason",
		"experiments.metric", "experiments.metric.event", "experiments.metric.prop", "experiments.metric.prop_value", "experiments.metric.window_hours",
		"experiments.metric.min_sample_per_arm", "experiments.metric.control_variant",
		"experiments.alpha", "experiments.verdict", "experiments.reason", "experiments.best_variant",
		"experiments.assigned", "experiments.pending", "experiments.conflicted",
		"experiments.outcome_events", "experiments.outcome_events_without_unit",
		"experiments.arms", "experiments.arms.variant", "experiments.arms.weight_bp", "experiments.arms.assigned", "experiments.arms.window_complete",
		"experiments.arms.conversions", "experiments.arms.rate", "experiments.arms.ci_low", "experiments.arms.ci_high", "experiments.arms.pending",
		"experiments.arms.expected_assigned",
		"experiments.comparisons", "experiments.comparisons.treatment", "experiments.comparisons.control", "experiments.comparisons.abs_lift",
		"experiments.comparisons.rel_lift", "experiments.comparisons.diff_ci_low", "experiments.comparisons.diff_ci_high", "experiments.comparisons.p_value",
		"experiments.comparisons.alpha", "experiments.comparisons.significant", "experiments.comparisons.verdict", "experiments.comparisons.reason",
		"experiments.srm", "experiments.srm.p_value", "experiments.srm.chi_square", "experiments.srm.failed", "experiments.srm.skipped", "experiments.srm.unplanned_variants",
		"experiments.undeclared_variants", "experiments.readout_start", "experiments.readout_end", "experiments.readout_end_reason", "experiments.final",
		"experiments.truncated_by_retention", "experiments.retention_changed_during_run", "experiments.earlier_retention_days", "experiments.horizon_note",
		"experiments.unreadable", "experiments.unreadable.reason", "experiments.unreadable.message",
		"experiments.hint", "experiments.hint.action", "experiments.hint.variant", "experiments.hint.why",
		"suggested",
	},
}

// The decision hints, experiments.hint.action.
const (
	hintRollOut      = "roll_out"      // a treatment is better: roll it out
	hintStop         = "stop"          // every treatment is worse: keep the control
	hintNoDifference = "no_difference" // enough evidence, no detectable difference
	hintKeepRunning  = "keep_running"  // not enough evidence yet
	hintWait         = "wait"          // no one assigned yet
	hintInvestigate  = "investigate"   // the sample-ratio check failed
	hintRelaunch     = "relaunch"      // the run cannot be read, or ended short of its sample
)

// experimentHint is what the readout supports doing next. It is a reading of
// the control plane's verdict, never a second verdict.
type experimentHint struct {
	Action  string `json:"action"`
	Variant string `json:"variant,omitempty"`
	Why     string `json:"why"`
}

type obsExperiment struct {
	obsbackend.Experiment
	Hint experimentHint `json:"hint"`
}

// obsExperimentsDoc is forge.obs.experiments/v1. experiments is [] when the
// env has none in the range; changes counts the env's changes,
// never_experimented those read that never ran an experiment, older the runs
// that ended before the range.
type obsExperimentsDoc struct {
	obsout.Head
	Scope             obsout.Scope    `json:"scope"`
	QueryMode         string          `json:"query_mode"`
	Experiments       []obsExperiment `json:"experiments"`
	Changes           int             `json:"changes"`
	NeverExperimented int             `json:"never_experimented"`
	Older             int             `json:"older"`
	obsout.Page
	Suggested []string `json:"suggested,omitempty"`
}

type obsExperimentsOpts struct {
	obsCommon
	experiment, run string
}

func newObsExperimentsCmd() *cobra.Command {
	var o obsExperimentsOpts
	cmd := &cobra.Command{
		Use:   "experiments [env]",
		Short: "A/B test results: exposures, conversions, lift, significance and a decision hint per experiment",
		Long: `Read the results of [env]'s Forge Changes experiments (default dev): for each
experiment run, per variant the units exposed (assigned), those whose goal
window has closed and the conversions among them, the conversion rate with its
interval; each treatment's lift against the control with its interval,
p-value and significance; the sample-ratio check; the verdict; and a decision
hint. Running experiments come first, then the most recently started.

  ` + Name() + ` obs experiments prod
  ` + Name() + ` obs experiments prod --experiment new-checkout
  ` + Name() + ` obs experiments prod --experiment new-checkout --run r_abc123 --json

The numbers are the control plane's readout (ChangesService GetChangeReadout),
the one the console's Experiments screen shows, decided by pkg/experimentstats:
Wilson intervals per arm, a Newcombe interval and a pooled two-proportion
z-test per treatment (Bonferroni-corrected across treatments), and a
chi-square sample-ratio check. Counts are intent-to-treat, and a unit still
inside its goal window is pending, never a non-converter.

The hint reads the verdict: roll_out (a treatment is better), stop (every
treatment is worse), no_difference, keep_running (below the minimum sample, or
windows still closing), wait (no one assigned yet), investigate (the
sample-ratio check failed: assignment or its recording is broken, so no lift
can be trusted) and relaunch (no success metric, no control to compare, goal
events that carry no unit id, or the run ended short of its minimum sample).
An experiment whose goal events all lack the id of its unit (user, account or
visitor) is inconclusive with reason outcome_missing_unit: it cannot be
measured. outcome_events and outcome_events_without_unit count the goal events
behind that; some without an id are normal.
This is a fixed-horizon test: decide once, at the planned sample size, not at
the first significant look.

--experiment names one change (its changes.yaml key or its id): its open
experiment run, else its latest; --run names another of its runs. --from or
--since (default 30d) only selects runs: it omits runs that ended before the
cutoff; a running experiment is always listed. It does not restrict the
measurement window: each readout covers its run through now or its end.
--to is not supported. Results are environment-wide: --instance and --user
are not supported, even in hosted dev. Every readout is a query, so do not
poll. Experiments run on Reliant Cloud: a local env has none.

` + obsExperimentsSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsExperiments(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), o)
		},
	}
	o.register(cmd, 30*24*time.Hour, obsbackend.DefaultExperimentsLimit)
	for _, f := range []string{"explain", "print-sql", "filter", "service"} {
		_ = cmd.Flags().MarkHidden(f)
	}
	cmd.Flags().StringVar(&o.experiment, "experiment", "", "only this change (its key or id)")
	cmd.Flags().StringVar(&o.run, "run", "", "read this run of --experiment rather than its current or latest experiment run")
	return cmd
}

func (o obsExperimentsOpts) validate() error {
	switch {
	case o.to != "":
		return obsbackend.Wrong("--to does not apply to experiments: readouts cover the run through now or its end; --from/--since only select runs")
	case o.inst.instance != "" || o.inst.user != "":
		return obsbackend.Wrong("--instance and --user do not apply to experiments: readouts are environment-wide")
	case o.out.Limit < 1 || o.out.Limit > obsbackend.MaxExperimentsLimit:
		return obsbackend.Wrong("--limit must be 1-%d", obsbackend.MaxExperimentsLimit)
	case len(o.filters) > 0:
		return obsbackend.Wrong("--filter does not apply to experiments; name one with --experiment")
	case len(o.services) > 0:
		return obsbackend.Wrong("--service does not apply to experiments; name one with --experiment")
	case o.wantExplain():
		return obsbackend.Wrong("--explain does not apply to experiments: the control plane compiles each readout from the run it froze")
	case o.run != "" && o.experiment == "":
		return obsbackend.Wrong("--run needs --experiment: a run belongs to one change")
	}
	return nil
}

func runObsExperiments(ctx context.Context, d obsDeps, env string, o obsExperimentsOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsExperiments, err) }
	fields, err := o.out.Parsed(obsExperimentsSchema)
	if err != nil {
		return fail(err)
	}
	if err := o.validate(); err != nil {
		return fail(err)
	}
	n, err := o.narrow(d.Now())
	if err != nil {
		return fail(err)
	}
	// Experiments are env-wide, including on hosted dev where other verbs
	// default to this checkout's instance.
	o.inst.all = true
	b, _, err := o.open(ctx, d, env, "experiments")
	if err != nil {
		return fail(err)
	}
	er, ok := b.(obsbackend.ExperimentReader)
	if !ok {
		return fail(obsbackend.Undetermined("the %s backend has no experiments: Forge Changes runs are the control plane's, so read a hosted env (%s obs experiments prod)",
			b.Info().Backend, Name()).With(Name() + " skill load observability/changes"))
	}
	res, err := er.Experiments(ctx, obsbackend.ExperimentsRequest{Key: o.experiment, RunID: o.run, Since: n.Range.From, Limit: o.out.Limit})
	if err != nil {
		return fail(err)
	}
	doc := obsExperimentsDoc{Scope: obsScope(b.Info(), n), QueryMode: QueryModeStructured, Experiments: []obsExperiment{},
		Changes: res.Changes, NeverExperimented: res.NeverExperimented, Older: res.Older}
	for _, e := range res.Experiments {
		doc.Experiments = append(doc.Experiments, obsExperiment{Experiment: e, Hint: hintFor(e)})
	}
	doc.Page = obsout.Page{Truncated: res.Truncated}
	doc.Suggested = o.inst.carrySuggested(experimentSuggestions(env, o, doc))
	doc.Stamp(schemaObsExperiments, nil)
	if done, err := o.out.Emit(d.Stdout, obsExperimentsSchema, doc, fields); done || err != nil {
		return err
	}
	renderExperiments(d.Stdout, d.Now(), doc)
	return nil
}

// hintFor reads an experiment's verdict as what to do next.
func hintFor(e obsbackend.Experiment) experimentHint {
	if u := e.Unreadable; u != nil {
		why := "the run's split has no control and treatment to compare: fix the split and relaunch"
		if u.Reason == obsbackend.ReasonMetricMissing {
			why = "the run was launched with no success metric, so there is nothing to measure: pick one and relaunch"
		}
		return experimentHint{Action: hintRelaunch, Why: why}
	}
	switch e.Verdict {
	case experimentstats.VerdictTreatmentBetter:
		return experimentHint{Action: hintRollOut, Variant: e.BestVariant,
			Why: e.BestVariant + " converts better than " + controlOf(e) + " at the planned sample: roll it out"}
	case experimentstats.VerdictTreatmentWorse:
		return experimentHint{Action: hintStop, Variant: controlOf(e),
			Why: "every treatment converts worse than " + controlOf(e) + ": stop the experiment and keep the control"}
	case experimentstats.VerdictSRMFailed:
		return experimentHint{Action: hintInvestigate,
			Why: "the arms' sizes do not match the planned split, so assignment or its recording is broken: no lift here can be trusted"}
	case experimentstats.VerdictNoData:
		return experimentHint{Action: hintWait,
			Why: "no one has been assigned yet: the app records an assignment (flag_evaluated) when it evaluates the change"}
	case experimentstats.VerdictInconclusive:
		if e.Reason == experimentstats.ReasonOutcomeMissingUnit {
			return experimentHint{Action: hintRelaunch,
				Why: noGoalEventCarries(e) + ", so this run cannot be measured: send it on the event, then relaunch"}
		}
		if !e.Running && (e.Reason == experimentstats.ReasonBelowMinSample || e.Reason == experimentstats.ReasonWindowNotComplete) {
			return experimentHint{Action: hintRelaunch,
				Why: "the run ended before enough units completed their goal window, so it supports no decision: relaunch to measure"}
		}
		switch e.Reason {
		case experimentstats.ReasonBelowMinSample:
			return experimentHint{Action: hintKeepRunning, Why: "a variant has fewer units than the minimum sample: keep the experiment running"}
		case experimentstats.ReasonWindowNotComplete:
			return experimentHint{Action: hintKeepRunning, Why: "enough units are assigned, but too few have had their whole goal window: keep it running"}
		case experimentstats.ReasonIntervalSpansZero:
			why := "no detectable difference at the planned sample: keep the control"
			if e.Running {
				why += ", or end the run"
			}
			if n := e.OutcomeEvents; n != nil && *n == 0 {
				why = "no goal event was recorded during the test: check that your app sends it before reading this as no difference"
			}
			return experimentHint{Action: hintNoDifference, Variant: controlOf(e), Why: why}
		}
		return experimentHint{Action: hintKeepRunning, Why: "not enough evidence for a decision yet"}
	}
	return experimentHint{Action: hintKeepRunning, Why: "verdict " + string(e.Verdict) + " is not one forge knows; read the numbers"}
}

// controlOf is the arm the treatments are compared against.
func controlOf(e obsbackend.Experiment) string {
	if e.Metric.ControlVariant != "" {
		return e.Metric.ControlVariant
	}
	for _, c := range e.Comparisons {
		if c.Control != "" {
			return c.Control
		}
	}
	return "the control"
}

func experimentSuggestions(env string, o obsExperimentsOpts, doc obsExperimentsDoc) []string {
	if len(doc.Experiments) == 0 {
		cmds := []string{Name() + " skill load observability/changes"}
		if doc.Older > 0 {
			cmds = append([]string{Name() + " " + obsout.Command("obs", "experiments", env, "--since", "90d")}, cmds...)
		}
		return obsout.Suggest(cmds...)
	}
	var cmds []string
	if o.experiment == "" {
		cmds = append(cmds, Name()+" "+obsout.Command("obs", "experiments", env, "--experiment", doc.Experiments[0].Key, "--json"))
	}
	if doc.Truncated {
		cmds = append(cmds, Name()+" "+obsout.Command("obs", "experiments", env, "--limit", strconv.Itoa(obsbackend.MaxExperimentsLimit)))
	}
	return obsout.Suggest(cmds...)
}

func renderExperiments(w io.Writer, now time.Time, doc obsExperimentsDoc) {
	if len(doc.Experiments) == 0 {
		switch {
		case doc.Changes == 0:
			fmt.Fprintf(w, "env %s has no changes: declare one in changes.yaml and launch an experiment from the console (skill load observability/changes)\n", doc.Scope.Env)
		case doc.Older > 0:
			fmt.Fprintf(w, "no experiment ran in the range; %d ended before it (raise --since)\n", doc.Older)
		default:
			fmt.Fprintf(w, "none of env %s's %d change(s) has run an experiment\n", doc.Scope.Env, doc.Changes)
		}
		return
	}
	for i, e := range doc.Experiments {
		if i > 0 {
			fmt.Fprintln(w)
		}
		renderExperiment(w, now, e)
	}
	var notes []string
	if doc.NeverExperimented > 0 {
		notes = append(notes, fmt.Sprintf("%d change(s) never ran an experiment", doc.NeverExperimented))
	}
	if doc.Older > 0 {
		notes = append(notes, fmt.Sprintf("%d experiment(s) ended before the range (raise --since)", doc.Older))
	}
	if doc.Truncated {
		notes = append(notes, "more experiments not shown (raise --limit)")
	}
	if len(notes) > 0 {
		fmt.Fprintf(w, "\n(%s)\n", strings.Join(notes, "; "))
	}
}

var experimentVerdicts = map[experimentstats.Verdict]string{
	experimentstats.VerdictTreatmentBetter: "the new version is better",
	experimentstats.VerdictTreatmentWorse:  "the new version is worse",
	experimentstats.VerdictInconclusive:    "not enough evidence yet",
	experimentstats.VerdictNoData:          "no one has been counted yet",
	experimentstats.VerdictSRMFailed:       "these results can't be trusted (sample-ratio check failed)",
}

// experimentReasons say why an inconclusive verdict is.
var experimentReasons = map[experimentstats.Reason]string{
	experimentstats.ReasonBelowMinSample:    "a variant has fewer units than the minimum sample",
	experimentstats.ReasonWindowNotComplete: "too few units have had their whole goal window",
	experimentstats.ReasonIntervalSpansZero: "no clear difference between the variants",
}

func renderExperiment(w io.Writer, now time.Time, e obsExperiment) {
	fmt.Fprintln(w, experimentHeading(now, e))
	if u := e.Unreadable; u != nil {
		fmt.Fprintf(w, "  no readout (%s): %s\n", u.Reason, u.Message)
		fmt.Fprintf(w, "  hint: %s — %s\n", e.Hint.Action, e.Hint.Why)
		return
	}
	renderExperimentVerdict(w, e)
	renderExperimentTables(w, e)
	renderExperimentChecks(w, e)
}

// experimentHeading is the run's line: key, state, run, unit, start and end.
func experimentHeading(now time.Time, e obsExperiment) string {
	state := "ended"
	if e.Running {
		state = "running"
	}
	head := e.Key + "  " + state
	if e.Run.ID != "" {
		head += "  run " + e.Run.ID
	}
	if e.Run.Unit != "" {
		head += "  unit " + e.Run.Unit
	}
	if !e.Run.StartedAt.IsZero() {
		head += "  started " + e.Run.StartedAt.Format("2006-01-02 15:04Z") + " (" + ago(now, e.Run.StartedAt) + " ago)"
	}
	if !e.Run.EndedAt.IsZero() {
		head += "  ended " + e.Run.EndedAt.Format("2006-01-02 15:04Z")
		if e.Run.EndedReason != "" {
			head += " (" + e.Run.EndedReason + ")"
		}
	}
	return head
}

// renderExperimentVerdict writes the goal, the verdict and the hint.
func renderExperimentVerdict(w io.Writer, e obsExperiment) {
	if m := e.Metric; m.Event != "" {
		fmt.Fprintf(w, "  goal: %s within %dh · min %s per variant · control %s · alpha %s\n",
			goalOf(m), m.WindowHours, thousands(int(m.MinSamplePerArm)), controlOf(e.Experiment), expNum(e.Alpha))
	}
	verdict := experimentVerdicts[e.Verdict]
	if verdict == "" {
		verdict = string(e.Verdict)
	}
	if e.Verdict == experimentstats.VerdictTreatmentBetter && e.BestVariant != "" {
		verdict += " (" + e.BestVariant + ")"
	}
	if why := experimentReasons[e.Reason]; why != "" {
		verdict += ": " + why
	}
	if unmeasurable(e.Experiment) {
		verdict = "this test can't be measured: " + noGoalEventCarries(e.Experiment) +
			", so no conversion can be tied to who was assigned"
	}
	fmt.Fprintf(w, "  verdict: %s\n", verdict)
	hint := e.Hint.Action
	if e.Hint.Variant != "" {
		hint += " " + e.Hint.Variant
	}
	fmt.Fprintf(w, "  hint: %s — %s\n", hint, e.Hint.Why)
}

// renderExperimentTables writes the arms and the comparisons.
func renderExperimentTables(w io.Writer, e obsExperiment) {
	if len(e.Arms) > 0 {
		rows := make([][]string, len(e.Arms))
		for i, a := range e.Arms {
			split := "-"
			if a.WeightBP > 0 {
				split = strconv.FormatFloat(float64(a.WeightBP)/100, 'f', -1, 64) + "%"
			}
			rate, ci := "-", "-"
			if a.WindowComplete > 0 && !unmeasurable(e.Experiment) {
				rate, ci = expPct(a.Rate), "["+expPct(a.CILow)+", "+expPct(a.CIHigh)+"]"
			}
			rows[i] = []string{a.Variant, split, thousands(int(a.Assigned)), thousands(int(a.WindowComplete)), thousands(int(a.Conversions)), rate, ci, thousands(int(a.Pending))}
		}
		obsout.Table(w, []string{"  VARIANT", "SPLIT", "EXPOSED", "WINDOW DONE", "CONVERTED", "RATE", "CI", "PENDING"}, indentFirst(rows), 40)
	}
	if len(e.Comparisons) > 0 {
		rows := make([][]string, len(e.Comparisons))
		for i, c := range e.Comparisons {
			rel := "-"
			if c.RelLift != nil {
				rel = expPts(*c.RelLift) + "%"
			}
			sig := "no"
			if c.Significant {
				sig = "yes"
			}
			rows[i] = []string{c.Treatment + " vs " + c.Control, expPts(c.AbsLift), "[" + expPts(c.DiffCILow) + ", " + expPts(c.DiffCIHigh) + "]", rel, expNum(c.PValue), expNum(c.Alpha), sig}
		}
		obsout.Table(w, []string{"  COMPARISON", "LIFT (pts)", "CI (pts)", "RELATIVE", "P", "ALPHA", "SIGNIFICANT"}, indentFirst(rows), 60)
	}
}

// unmeasurable says the goal events cannot be tied to the run's units, so the
// readout's zeros are not rates.
func unmeasurable(e obsbackend.Experiment) bool {
	return e.Reason == experimentstats.ReasonOutcomeMissingUnit
}

// unitIDName names the id an event of e's unit must carry.
func unitIDName(e obsbackend.Experiment) string {
	if e.Run.Unit == "" {
		return "unit id"
	}
	return e.Run.Unit + " id"
}

// noGoalEventCarries is why a run is unmeasurable, with the number of events
// that says so: one early event is weaker evidence than thousands.
func noGoalEventCarries(e obsbackend.Experiment) string {
	id := "a " + unitIDName(e)
	if e.Run.Unit == "account" {
		id = "an " + unitIDName(e)
	}
	if n := e.OutcomeEvents; n != nil && *n == 1 {
		return "the one goal event so far carries no " + unitIDName(e)
	} else if n != nil && *n > 1 {
		return "none of the " + thousands(int(*n)) + " goal events carries " + id
	}
	return "no goal event carries " + id
}

// goalOf is the run's success event, with the property it is narrowed by.
func goalOf(m obsbackend.ExperimentMetric) string {
	if m.Prop == "" {
		return m.Event
	}
	return m.Event + " where " + m.Prop + "=" + m.PropValue
}

// renderOutcomeEvents says what the goal events could not count: that none was
// recorded though units are assigned, or how many name no unit. Nothing when
// the control plane did not count them, or the verdict already says it.
func renderOutcomeEvents(w io.Writer, e obsExperiment) {
	n, without := e.OutcomeEvents, e.OutcomeEventsWithoutUnit
	switch {
	case n == nil || unmeasurable(e.Experiment):
	case *n == 0 && e.Assigned > 0:
		fmt.Fprintf(w, "  no %s event was recorded during the test: check that your app sends it\n", goalOf(e.Metric))
	case without != nil && *without > 0:
		fmt.Fprintf(w, "  goal events with no %s: %s of %s, not counted\n", unitIDName(e.Experiment), thousands(int(*without)), thousands(int(*n)))
	}
}

// renderExperimentChecks writes the sample-ratio check, what no arm holds,
// and the window counted.
func renderExperimentChecks(w io.Writer, e obsExperiment) {
	switch s := e.SRM; {
	case s.Failed:
		line := "  sample ratio: FAILED (p=" + expNum(s.PValue) + ")"
		if len(s.UnplannedVariants) > 0 {
			line += "; unplanned variants: " + strings.Join(s.UnplannedVariants, ", ")
		}
		fmt.Fprintln(w, line)
	case s.Skipped:
		fmt.Fprintln(w, "  sample ratio: not checked yet (too few units)")
	default:
		fmt.Fprintf(w, "  sample ratio: ok (p=%s)\n", expNum(s.PValue))
	}
	if e.Conflicted > 0 {
		fmt.Fprintf(w, "  %d unit(s) were assigned more than one variant and are in no arm: a bug to find\n", e.Conflicted)
	}
	if len(e.UndeclaredVariants) > 0 {
		fmt.Fprintf(w, "  assigned variants the split does not have: %s\n", strings.Join(e.UndeclaredVariants, ", "))
	}
	renderOutcomeEvents(w, e)
	window := "  counted from " + expTime(e.ReadoutStart)
	switch {
	case e.Final && !e.ReadoutEnd.IsZero():
		window += " to " + expTime(e.ReadoutEnd) + " (final)"
	case e.Final:
		window += " to the run's end (final)"
	default:
		window += " to now (still collecting)"
	}
	fmt.Fprintln(w, window)
	if e.TruncatedByRetention {
		fmt.Fprintln(w, "  the readout starts later than the run: product events older than their retention are gone")
	}
	if e.RetentionChangedDuringRun {
		fmt.Fprintln(w, "  the env's product-event retention changed during the run: some events may be missing")
	}
}

// indentFirst indents each row's first cell to sit under its indented header.
func indentFirst(rows [][]string) [][]string {
	for _, r := range rows {
		if len(r) > 0 {
			r[0] = "  " + r[0]
		}
	}
	return rows
}

func expTime(t time.Time) string {
	if t.IsZero() {
		return "the run's start"
	}
	return t.UTC().Format(time.RFC3339)
}

// expNum is a p-value, chi-square or alpha to three significant digits.
func expNum(f float64) string { return strconv.FormatFloat(f, 'g', 3, 64) }

// expPct is a rate as a percentage: 0.1376 -> "13.8%".
func expPct(f float64) string { return strconv.FormatFloat(f*100, 'f', 1, 64) + "%" }

// expPts is a difference in percentage points, signed: 0.038 -> "+3.8".
func expPts(f float64) string {
	s := strconv.FormatFloat(f*100, 'f', 1, 64)
	if f >= 0 {
		s = "+" + s
	}
	return s
}
