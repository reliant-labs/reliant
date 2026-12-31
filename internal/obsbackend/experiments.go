package obsbackend

// Experiment results (`forge obs experiments`): the readout of each Forge
// Changes experiment run of an env, as the control plane's
// ChangesService/GetChangeReadout computes it, so this verb, the console's
// Experiments screen and a Reliant agent's change_results tool read one
// answer. The control plane counts the run's arms with pkg/obsquery's
// ExperimentReadoutQuery and decides with pkg/experimentstats.Analyze; forge
// re-derives none of it. The run, its frozen metric and split, the readout
// window and the retention checks live in the control plane's Postgres, so
// there is no local reader. The wire shapes are declared locally (protojson:
// camelCase, int64 as a string, enums by name); the field names are those of
// control-plane proto/services/changes/v1.

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/experimentstats"
)

const (
	procListChanges      = "controlplane.v1.ChangesService/ListChanges"
	procGetChangeReadout = "controlplane.v1.ChangesService/GetChangeReadout"
)

// The control plane's refusal reasons for a readout (ChangesService
// GetChangeReadout).
const (
	// ReasonNoExperimentRun: the change never ran an experiment.
	ReasonNoExperimentRun = "no_experiment_run"
	// ReasonRunNotExperiment: the run named was a rollout.
	ReasonRunNotExperiment = "run_not_experiment"
	// ReasonMetricMissing: the run was launched with no success metric.
	ReasonMetricMissing = "metric_missing"
	// ReasonReadoutPlanInvalid: the run's frozen split has no control and
	// treatment to compare.
	ReasonReadoutPlanInvalid = "readout_plan_invalid"
)

// Experiment-listing limits.
const (
	// DefaultExperimentsLimit is how many experiments a listing reads.
	DefaultExperimentsLimit = 20
	// MaxExperimentsLimit bounds it: every readout is a ClickHouse query.
	MaxExperimentsLimit = 100
	// listChangesPageSize is one ListChanges page, its maximum. An env
	// declares at most 200 changes.
	listChangesPageSize = 500
)

// ExperimentsRequest reads the env's experiment readouts.
type ExperimentsRequest struct {
	// Key narrows to one change (its changes.yaml key, or its id); "" reads
	// every change of the env.
	Key string
	// RunID reads that run of the Key change rather than its current or
	// latest experiment run. Needs Key.
	RunID string
	// Since omits a run that ended before it; a running experiment, and the
	// one Key names, are always read. Zero omits nothing.
	Since time.Time
	// Limit bounds how many experiments are read (1..MaxExperimentsLimit).
	Limit int
}

// ExperimentRun is the run a readout read: its frozen unit and when it
// started and ended.
type ExperimentRun struct {
	ID          string    `json:"id"`
	Unit        string    `json:"unit,omitempty"`
	StartedAt   time.Time `json:"started_at,omitzero"`
	EndedAt     time.Time `json:"ended_at,omitzero"`
	EndedReason string    `json:"ended_reason,omitempty"`
}

// ExperimentMetric is the run's one success metric (the goal), with the
// defaults the readout applied filled in.
type ExperimentMetric struct {
	Event           string `json:"event"`
	Prop            string `json:"prop,omitempty"`
	PropValue       string `json:"prop_value,omitempty"`
	WindowHours     int    `json:"window_hours"`
	MinSamplePerArm int64  `json:"min_sample_per_arm"`
	ControlVariant  string `json:"control_variant,omitempty"`
}

// ExperimentArm is one variant's exposures and conversions (intent-to-treat).
type ExperimentArm struct {
	Variant string `json:"variant"`
	// WeightBP is the planned share in basis points; 0 for a variant the
	// split does not have.
	WeightBP int `json:"weight_bp"`
	// Assigned are the units exposed to the arm; WindowComplete those whose
	// whole window has elapsed, the only ones Rate reads; Conversions those
	// of them that converted.
	Assigned       int64 `json:"assigned"`
	WindowComplete int64 `json:"window_complete"`
	Conversions    int64 `json:"conversions"`
	// Rate is Conversions / WindowComplete, with its Wilson interval at
	// 1 - alpha.
	Rate   float64 `json:"rate"`
	CILow  float64 `json:"ci_low"`
	CIHigh float64 `json:"ci_high"`
	// Pending are assigned units still inside their window.
	Pending          int64   `json:"pending"`
	ExpectedAssigned float64 `json:"expected_assigned"`
}

// ExperimentComparison is one treatment against the control.
type ExperimentComparison struct {
	Treatment string  `json:"treatment"`
	Control   string  `json:"control"`
	AbsLift   float64 `json:"abs_lift"`
	// RelLift is unset when the control's rate is 0.
	RelLift     *float64                `json:"rel_lift,omitempty"`
	DiffCILow   float64                 `json:"diff_ci_low"`
	DiffCIHigh  float64                 `json:"diff_ci_high"`
	PValue      float64                 `json:"p_value"`
	Alpha       float64                 `json:"alpha"`
	Significant bool                    `json:"significant"`
	Verdict     experimentstats.Verdict `json:"verdict"`
	Reason      experimentstats.Reason  `json:"reason,omitempty"`
}

// ExperimentSRM is the sample-ratio mismatch check.
type ExperimentSRM struct {
	PValue            float64  `json:"p_value"`
	ChiSquare         float64  `json:"chi_square"`
	Failed            bool     `json:"failed"`
	Skipped           bool     `json:"skipped"`
	UnplannedVariants []string `json:"unplanned_variants,omitempty"`
}

// ExperimentUnreadable is why the control plane has no readout for a run it
// knows is an experiment (ReasonMetricMissing, ReasonReadoutPlanInvalid).
type ExperimentUnreadable struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// Experiment is one change's experiment run and its readout.
type Experiment struct {
	ChangeID string `json:"change_id"`
	Key      string `json:"key"`
	// Mode is the change's delivery mode now: off, preview, everyone,
	// rollout or experiment.
	Mode string `json:"mode"`
	// Running is true while the readout still collects (readout_end_reason
	// "now").
	Running bool             `json:"running"`
	Run     ExperimentRun    `json:"run"`
	Metric  ExperimentMetric `json:"metric,omitzero"`
	Alpha   float64          `json:"alpha,omitempty"`
	// Verdict is pkg/experimentstats's: no_data, srm_failed, inconclusive,
	// treatment_better or treatment_worse; Reason says why an inconclusive
	// one is; BestVariant names the better treatment.
	Verdict     experimentstats.Verdict `json:"verdict,omitempty"`
	Reason      experimentstats.Reason  `json:"reason,omitempty"`
	BestVariant string                  `json:"best_variant,omitempty"`
	Assigned    int64                   `json:"assigned"`
	Pending     int64                   `json:"pending"`
	// Conflicted units were assigned more than one variant and are in no arm.
	Conflicted int64 `json:"conflicted"`
	// OutcomeEvents are the goal events recorded in the readout window, and
	// OutcomeEventsWithoutUnit those of them that name no unit, so they
	// convert nobody. Unset when the control plane does not count them, which
	// is not the same as zero.
	OutcomeEvents            *int64                 `json:"outcome_events,omitempty"`
	OutcomeEventsWithoutUnit *int64                 `json:"outcome_events_without_unit,omitempty"`
	Arms                     []ExperimentArm        `json:"arms"`
	Comparisons              []ExperimentComparison `json:"comparisons"`
	SRM                      ExperimentSRM          `json:"srm"`
	UndeclaredVariants       []string               `json:"undeclared_variants,omitempty"`
	// The window counted: assignments in [ReadoutStart, ReadoutEnd).
	ReadoutStart     time.Time `json:"readout_start,omitzero"`
	ReadoutEnd       time.Time `json:"readout_end,omitzero"`
	ReadoutEndReason string    `json:"readout_end_reason,omitempty"`
	// Final: the window is closed and the numbers no longer move.
	Final                     bool   `json:"final"`
	TruncatedByRetention      bool   `json:"truncated_by_retention,omitempty"`
	RetentionChangedDuringRun bool   `json:"retention_changed_during_run,omitempty"`
	EarlierRetentionDays      []int  `json:"earlier_retention_days,omitempty"`
	HorizonNote               string `json:"horizon_note,omitempty"`
	// Unreadable is set, and the readout fields empty, when the control
	// plane refused the run's readout.
	Unreadable *ExperimentUnreadable `json:"unreadable,omitempty"`
}

// ExperimentsResult is the env's experiments, running ones first, then the
// most recently started.
type ExperimentsResult struct {
	Experiments []Experiment
	// Changes is how many changes the env has; NeverExperimented how many of
	// those read had never run an experiment; Older how many runs ended
	// before Since.
	Changes, NeverExperimented, Older int
	// Truncated: changes were left unread at Limit.
	Truncated bool
}

// ── wire shapes ─────────────────────────────────────────────────────────

type wireChangeMetric struct {
	Event           string  `json:"event"`
	Prop            string  `json:"prop"`
	PropValue       string  `json:"propValue"`
	WindowHours     int     `json:"windowHours"`
	MinSamplePerArm jsonInt `json:"minSamplePerArm"`
	ControlVariant  string  `json:"controlVariant"`
}

type wireChangeRun struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"`
	Unit        string     `json:"unit"`
	StartedAt   *time.Time `json:"startedAt"`
	EndedAt     *time.Time `json:"endedAt"`
	EndedReason string     `json:"endedReason"`
}

type wireChange struct {
	ID         string         `json:"id"`
	Key        string         `json:"key"`
	Mode       string         `json:"mode"`
	CurrentRun *wireChangeRun `json:"currentRun"`
}

// jsonFloat reads a double, which protojson writes as a number or, for a
// non-finite value, as "NaN" / "Infinity" / "-Infinity". A non-finite value
// reads as 0: forge's documents are JSON, which cannot carry one, and the
// readout never computes one for a figure it reports.
type jsonFloat float64

func (j *jsonFloat) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	switch s {
	case "", "null", "NaN", "Infinity", "-Infinity":
		*j = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		f = 0
	}
	*j = jsonFloat(f)
	return nil
}

type wireReadoutArm struct {
	Variant          string    `json:"variant"`
	WeightBp         int       `json:"weightBp"`
	Assigned         jsonInt   `json:"assigned"`
	WindowComplete   jsonInt   `json:"windowComplete"`
	Conversions      jsonInt   `json:"conversions"`
	Rate             jsonFloat `json:"rate"`
	CiLow            jsonFloat `json:"ciLow"`
	CiHigh           jsonFloat `json:"ciHigh"`
	Pending          jsonInt   `json:"pending"`
	ExpectedAssigned jsonFloat `json:"expectedAssigned"`
}

type wireReadoutComparison struct {
	Treatment   string     `json:"treatment"`
	Control     string     `json:"control"`
	AbsLift     jsonFloat  `json:"absLift"`
	RelLift     *jsonFloat `json:"relLift"`
	DiffCiLow   jsonFloat  `json:"diffCiLow"`
	DiffCiHigh  jsonFloat  `json:"diffCiHigh"`
	PValue      jsonFloat  `json:"pValue"`
	Alpha       jsonFloat  `json:"alpha"`
	Significant bool       `json:"significant"`
	Verdict     string     `json:"verdict"`
	Reason      string     `json:"reason"`
}

type wireReadout struct {
	ChangeID    string                  `json:"changeId"`
	Key         string                  `json:"key"`
	Run         wireChangeRun           `json:"run"`
	Verdict     string                  `json:"verdict"`
	Reason      string                  `json:"reason"`
	BestVariant string                  `json:"bestVariant"`
	Arms        []wireReadoutArm        `json:"arms"`
	Comparisons []wireReadoutComparison `json:"comparisons"`
	Srm         struct {
		PValue            jsonFloat `json:"pValue"`
		ChiSquare         jsonFloat `json:"chiSquare"`
		Failed            bool      `json:"failed"`
		Skipped           bool      `json:"skipped"`
		UnplannedVariants []string  `json:"unplannedVariants"`
	} `json:"srm"`
	Conflicted                jsonInt          `json:"conflicted"`
	Assigned                  jsonInt          `json:"assigned"`
	Pending                   jsonInt          `json:"pending"`
	OutcomeEvents             *jsonInt         `json:"outcomeEvents"`
	OutcomeEventsWithoutUnit  *jsonInt         `json:"outcomeEventsWithoutUnit"`
	UndeclaredVariants        []string         `json:"undeclaredVariants"`
	ReadoutStart              *time.Time       `json:"readoutStart"`
	ReadoutEnd                *time.Time       `json:"readoutEnd"`
	ReadoutEndReason          string           `json:"readoutEndReason"`
	Final                     bool             `json:"final"`
	Metric                    wireChangeMetric `json:"metric"`
	Alpha                     jsonFloat        `json:"alpha"`
	HorizonNote               string           `json:"horizonNote"`
	TruncatedByRetention      bool             `json:"truncatedByRetention"`
	RetentionChangedDuringRun bool             `json:"retentionChangedDuringRun"`
	EarlierRetentionDays      []int            `json:"earlierRetentionDays"`
}

// protoEnum is an enum value lower case and without its prefix
// ("CHANGE_MODE_EXPERIMENT" -> "experiment"); "" for UNSPECIFIED.
func protoEnum(v, prefix string) string {
	v = strings.ToLower(strings.TrimPrefix(v, prefix))
	if v == "unspecified" {
		return ""
	}
	return v
}

func utcOf(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

func (r wireChangeRun) run() ExperimentRun {
	return ExperimentRun{ID: r.ID, Unit: protoEnum(r.Unit, "CHANGE_UNIT_"), StartedAt: utcOf(r.StartedAt),
		EndedAt: utcOf(r.EndedAt), EndedReason: r.EndedReason}
}

func (w wireReadout) experiment(mode string) Experiment {
	e := Experiment{
		ChangeID: w.ChangeID, Key: w.Key, Mode: mode, Running: w.ReadoutEndReason == "now", Run: w.Run.run(),
		Metric: ExperimentMetric{Event: w.Metric.Event, Prop: w.Metric.Prop, PropValue: w.Metric.PropValue,
			WindowHours: w.Metric.WindowHours, MinSamplePerArm: int64(w.Metric.MinSamplePerArm), ControlVariant: w.Metric.ControlVariant},
		Alpha:       float64(w.Alpha),
		Verdict:     experimentstats.Verdict(protoEnum(w.Verdict, "CHANGE_READOUT_VERDICT_")),
		Reason:      experimentstats.Reason(w.Reason),
		BestVariant: w.BestVariant, Assigned: int64(w.Assigned), Pending: int64(w.Pending), Conflicted: int64(w.Conflicted),
		OutcomeEvents: (*int64)(w.OutcomeEvents), OutcomeEventsWithoutUnit: (*int64)(w.OutcomeEventsWithoutUnit),
		Arms: []ExperimentArm{}, Comparisons: []ExperimentComparison{},
		SRM: ExperimentSRM{PValue: float64(w.Srm.PValue), ChiSquare: float64(w.Srm.ChiSquare), Failed: w.Srm.Failed,
			Skipped: w.Srm.Skipped, UnplannedVariants: w.Srm.UnplannedVariants},
		UndeclaredVariants: w.UndeclaredVariants,
		ReadoutStart:       utcOf(w.ReadoutStart), ReadoutEnd: utcOf(w.ReadoutEnd), ReadoutEndReason: w.ReadoutEndReason,
		Final: w.Final, TruncatedByRetention: w.TruncatedByRetention, RetentionChangedDuringRun: w.RetentionChangedDuringRun,
		EarlierRetentionDays: w.EarlierRetentionDays, HorizonNote: w.HorizonNote,
	}
	for _, a := range w.Arms {
		e.Arms = append(e.Arms, ExperimentArm{Variant: a.Variant, WeightBP: a.WeightBp, Assigned: int64(a.Assigned),
			WindowComplete: int64(a.WindowComplete), Conversions: int64(a.Conversions), Rate: float64(a.Rate),
			CILow: float64(a.CiLow), CIHigh: float64(a.CiHigh), Pending: int64(a.Pending), ExpectedAssigned: float64(a.ExpectedAssigned)})
	}
	for _, c := range w.Comparisons {
		out := ExperimentComparison{Treatment: c.Treatment, Control: c.Control, AbsLift: float64(c.AbsLift),
			DiffCILow: float64(c.DiffCiLow), DiffCIHigh: float64(c.DiffCiHigh), PValue: float64(c.PValue), Alpha: float64(c.Alpha),
			Significant: c.Significant, Verdict: experimentstats.Verdict(protoEnum(c.Verdict, "CHANGE_READOUT_VERDICT_")),
			Reason: experimentstats.Reason(c.Reason)}
		if c.RelLift != nil {
			v := float64(*c.RelLift)
			out.RelLift = &v
		}
		e.Comparisons = append(e.Comparisons, out)
	}
	return e
}

// Experiments implements ExperimentReader: ListChanges for the env, then
// GetChangeReadout per change, the changes running an experiment first. A
// readout is about the env as a whole (product events are not narrowed to a
// dev instance), so it is read env-wide.
func (c Cloud) Experiments(ctx context.Context, req ExperimentsRequest) (ExperimentsResult, error) {
	if c.EnvID == "" {
		return ExperimentsResult{}, Undetermined("env %s has no control-plane environment id, so its changes cannot be listed", c.Env)
	}
	if req.RunID != "" && req.Key == "" {
		return ExperimentsResult{}, Wrong("--run needs --experiment: a run belongs to one change")
	}
	if req.Limit < 1 || req.Limit > MaxExperimentsLimit {
		return ExperimentsResult{}, Wrong("--limit must be 1-%d", MaxExperimentsLimit)
	}
	in := struct {
		OrgID         string `json:"orgId"`
		EnvironmentID string `json:"environmentId"`
		PageSize      int    `json:"pageSize"`
		PageToken     string `json:"pageToken,omitempty"`
	}{OrgID: c.OrgID, EnvironmentID: c.EnvID, PageSize: listChangesPageSize}
	var changes []wireChange
	for {
		var out struct {
			Changes       []wireChange `json:"changes"`
			NextPageToken string       `json:"nextPageToken"`
		}
		if err := c.callEnvWide(ctx, procListChanges, in, &out); err != nil {
			return ExperimentsResult{}, err
		}
		changes = append(changes, out.Changes...)
		if out.NextPageToken == "" || out.NextPageToken == in.PageToken {
			break
		}
		in.PageToken = out.NextPageToken
	}
	res := ExperimentsResult{Changes: len(changes)}
	if req.Key != "" {
		var one []wireChange
		for _, ch := range changes {
			if ch.Key == req.Key || ch.ID == req.Key {
				one = append(one, ch)
			}
		}
		if len(one) == 0 {
			return res, Wrong("env %s has no change %q", c.Env, req.Key)
		}
		changes = one
	}
	// The changes running an experiment first: those are the ones being
	// decided. Then the rest by key, whose latest experiment run (if any)
	// has ended.
	inExperiment := func(ch wireChange) bool {
		return ch.CurrentRun != nil && ch.CurrentRun.Kind == "experiment"
	}
	sort.SliceStable(changes, func(i, j int) bool {
		if a, b := inExperiment(changes[i]), inExperiment(changes[j]); a != b {
			return a
		}
		return changes[i].Key < changes[j].Key
	})
	// Read every candidate before limiting: ended runs' start times are only
	// available in their readouts, not in ListChanges.
	for _, ch := range changes {
		rin := struct {
			ChangeID string  `json:"changeId"`
			RunID    *string `json:"runId,omitempty"`
		}{ChangeID: ch.ID}
		if req.RunID != "" {
			rin.RunID = &req.RunID
		}
		mode := protoEnum(ch.Mode, "CHANGE_MODE_")
		var w wireReadout
		if err := c.callEnvWide(ctx, procGetChangeReadout, rin, &w); err != nil {
			f := FailureOf(err)
			switch f.Reason {
			case ReasonNoExperimentRun, ReasonRunNotExperiment:
				if req.Key != "" {
					return res, (&Error{Code: ExitWrong, Msg: "change " + ch.Key + " has no experiment run to read"}).Cause(err)
				}
				res.NeverExperimented++
				continue
			case ReasonMetricMissing, ReasonReadoutPlanInvalid:
				e := Experiment{ChangeID: ch.ID, Key: ch.Key, Mode: mode, Arms: []ExperimentArm{}, Comparisons: []ExperimentComparison{},
					Unreadable: &ExperimentUnreadable{Reason: f.Reason, Message: f.Message}}
				if r := ch.CurrentRun; r != nil && inExperiment(ch) && req.RunID == "" {
					e.Run, e.Running = r.run(), true
				}
				res.Experiments = append(res.Experiments, e)
				continue
			}
			return res, err
		}
		e := w.experiment(mode)
		if req.Key == "" && !e.Running && !req.Since.IsZero() && !e.Run.EndedAt.IsZero() && e.Run.EndedAt.Before(req.Since) {
			res.Older++
			continue
		}
		res.Experiments = append(res.Experiments, e)
	}
	sort.SliceStable(res.Experiments, func(i, j int) bool {
		a, b := res.Experiments[i], res.Experiments[j]
		if a.Running != b.Running {
			return a.Running
		}
		return a.Run.StartedAt.After(b.Run.StartedAt)
	})
	if len(res.Experiments) > req.Limit {
		res.Experiments = res.Experiments[:req.Limit]
		res.Truncated = true
	}
	return res, nil
}
