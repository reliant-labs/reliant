package cli

// The arithmetic of `forge obs slo`: from an SLO's request counts over its
// windows to its SLI, remaining error budget, burn rates, state, and the
// verdict DeliveryPolicy.error_budget would reach on it. Pure functions of
// the counts, so the same judgement holds whichever source counted them.

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

// The states of an SLO (sloDoc.State).
const (
	// sloStateOK: budget left and no burn window firing.
	sloStateOK = "ok"
	// sloStateBurning: a burn-rate window is over its factor on both its
	// long and its short window: its alert is firing.
	sloStateBurning = "burning"
	// sloStateExhausted: the window's bad requests have spent the whole
	// budget (budget_remaining <= 0).
	sloStateExhausted = "exhausted"
	// sloStateThin: fewer eligible requests in the window than the SLO's
	// min_requests: it is not judged.
	sloStateThin = "thin"
)

// The display burn rates every SLO reports, whatever its alert windows.
var sloDisplayBurnWindows = []time.Duration{time.Hour, 6 * time.Hour}

// sloBurnDoc is one burn-rate window of an SLO (forge.SloBurnWindow) and
// whether its alert holds now.
type sloBurnDoc struct {
	Long     string  `json:"long"`
	Short    string  `json:"short"`
	Factor   float64 `json:"factor"`
	Severity string  `json:"severity"`
	// BurnRate and ShortBurnRate are the rate the budget burns at over the
	// long and the short window (1 spends exactly the budget over the SLO's
	// window); null when the window holds no request.
	BurnRate      *float64 `json:"burn_rate"`
	ShortBurnRate *float64 `json:"short_burn_rate"`
	// Requests counts the long window's eligible requests.
	Requests float64 `json:"requests"`
	// Firing is the alert's condition: both rates over Factor and the long
	// window holding at least min_requests.
	Firing bool `json:"firing"`
}

// sloDoc is one SLO with its budget, as every `forge obs slo` document
// carries it.
type sloDoc struct {
	Key              string   `json:"key"`
	Workload         string   `json:"workload"`
	Name             string   `json:"name"`
	Service          string   `json:"service"`
	Kind             string   `json:"kind"`
	Target           float64  `json:"target"`
	Window           string   `json:"window"`
	LatencyThreshold string   `json:"latency_threshold,omitempty"`
	Procedures       []string `json:"procedures,omitempty"`
	Exclude          []string `json:"exclude_procedures,omitempty"`
	MinRequests      int      `json:"min_requests"`
	Description      string   `json:"description,omitempty"`
	// Requests and Bad count the window's eligible and bad requests.
	Requests float64 `json:"requests"`
	Bad      float64 `json:"bad"`
	// SLI is the good fraction over the window; null with no request.
	SLI *float64 `json:"sli"`
	// BudgetRemaining is the fraction of the window's error budget left:
	// 1 untouched, 0 spent, below 0 overspent. Null with no request.
	BudgetRemaining *float64 `json:"budget_remaining"`
	// BurnRate1h and BurnRate6h are the burn rates over the last hour and
	// six hours, whatever the SLO's alert windows; null with no request.
	BurnRate1h *float64 `json:"burn_rate_1h"`
	BurnRate6h *float64 `json:"burn_rate_6h"`
	// State is ok, burning, exhausted or thin.
	State string `json:"state"`
	// BurnWindows are the SLO's burn-rate alert windows, evaluated now.
	BurnWindows []sloBurnDoc `json:"burn_windows"`
	// Gate is the promotion gate the env's error_budget records this SLO
	// under (@forge/slo/<workload>/<slo>); absent when it selects it not.
	Gate string `json:"gate,omitempty"`
	// ComputedAt is when the control plane's recorder computed the figures
	// (source control_plane); absent when they were counted on this read.
	ComputedAt *time.Time `json:"computed_at,omitempty"`
}

// sloWindowsOf is every window an SLO's budget needs counted: its own, the
// display burn windows and each alert window's long and short.
func sloWindowsOf(slos []SloEntity) []time.Duration {
	var out []time.Duration
	add := func(d time.Duration) {
		if d > 0 && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	for _, s := range slos {
		add(s.Window())
		for _, d := range sloDisplayBurnWindows {
			add(d)
		}
		for _, w := range s.Alerts {
			long, _ := time.ParseDuration(w.Long)
			short, _ := time.ParseDuration(w.Short)
			add(long)
			add(short)
		}
	}
	slices.Sort(out)
	return out
}

// sloTotals sums an SLO's counts per window, across the releases that served
// them.
func sloTotals(counts []obsquery.SloCount) map[time.Duration][2]float64 {
	out := map[time.Duration][2]float64{}
	for _, c := range counts {
		t := out[c.Window]
		t[0] += c.Total
		t[1] += c.Bad
		out[c.Window] = t
	}
	return out
}

// sloBurnRate is the rate a window burns s's budget at: its bad fraction over
// the budget's. Nil when the window holds no request.
func sloBurnRate(s release.ShapeSlo, total, bad float64) *float64 {
	if total <= 0 || sloBudget(s) <= 0 {
		return nil
	}
	v := round9((bad / total) / sloBudget(s))
	return &v
}

// sloBudget preserves the positive budget of every target below one. Rounding
// the budget itself can erase small budgets; round only the resulting ratios.
func sloBudget(s release.ShapeSlo) float64 { return s.Budget() }

// round9 rounds a reported ratio to nine decimals.
func round9(v float64) float64 { return math.Round(v*1e9) / 1e9 }

// sloDocOf judges one SLO from its counts.
func sloDocOf(s SloEntity, counts []obsquery.SloCount) sloDoc {
	d := sloDoc{
		Key: s.Key(), Workload: s.Workload, Name: s.Name, Service: s.Service, Kind: s.Kind,
		Target: s.Target, Window: strconv.Itoa(s.WindowDays) + "d", LatencyThreshold: s.LatencyThreshold,
		Procedures: s.Procedures, Exclude: s.ExcludeProcedures, MinRequests: s.MinRequests, Description: s.Description,
		BurnWindows: []sloBurnDoc{},
	}
	totals := sloTotals(counts)
	w := totals[s.Window()]
	d.Requests, d.Bad = w[0], w[1]
	if d.Requests > 0 {
		sli := round9(1 - d.Bad/d.Requests)
		remaining := round9(1 - (d.Bad/d.Requests)/sloBudget(s.ShapeSlo))
		d.SLI, d.BudgetRemaining = &sli, &remaining
	}
	h1, h6 := totals[time.Hour], totals[6*time.Hour]
	d.BurnRate1h, d.BurnRate6h = sloBurnRate(s.ShapeSlo, h1[0], h1[1]), sloBurnRate(s.ShapeSlo, h6[0], h6[1])
	firing := false
	for _, bw := range s.Alerts {
		long, _ := time.ParseDuration(bw.Long)
		short, _ := time.ParseDuration(bw.Short)
		lt, st := totals[long], totals[short]
		b := sloBurnDoc{Long: bw.Long, Short: bw.Short, Factor: bw.Factor, Severity: bw.Severity,
			BurnRate: sloBurnRate(s.ShapeSlo, lt[0], lt[1]), ShortBurnRate: sloBurnRate(s.ShapeSlo, st[0], st[1]), Requests: lt[0]}
		b.Firing = lt[0] >= float64(s.MinRequests) && b.BurnRate != nil && b.ShortBurnRate != nil &&
			*b.BurnRate > bw.Factor && *b.ShortBurnRate > bw.Factor
		firing = firing || b.Firing
		d.BurnWindows = append(d.BurnWindows, b)
	}
	switch {
	case d.Requests < float64(s.MinRequests) || d.Requests == 0:
		d.State = sloStateThin
	case *d.BudgetRemaining <= 0:
		d.State = sloStateExhausted
	case firing:
		d.State = sloStateBurning
	default:
		d.State = sloStateOK
	}
	return d
}

// sloRelease is one release's share of an SLO's window (`obs slo show`).
type sloRelease struct {
	Version  string  `json:"version"`
	Requests float64 `json:"requests"`
	Bad      float64 `json:"bad"`
	// BadShare is the release's fraction of the window's bad requests.
	BadShare float64 `json:"bad_share"`
}

// sloReleasesOf is each release's requests and bad requests over the SLO's
// window, the most bad first: which releases spent the budget.
func sloReleasesOf(s SloEntity, counts []obsquery.SloCount) []sloRelease {
	var bad float64
	var out []sloRelease
	for _, c := range counts {
		if c.Window != s.Window() || (c.Total == 0 && c.Bad == 0) {
			continue
		}
		bad += c.Bad
		v := c.Version
		if v == "" {
			v = "(unversioned)"
		}
		out = append(out, sloRelease{Version: v, Requests: c.Total, Bad: c.Bad})
	}
	for i := range out {
		if bad > 0 {
			out[i].BadShare = out[i].Bad / bad
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Bad != out[j].Bad {
			return out[i].Bad > out[j].Bad
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// The verdicts `forge obs slo check` reaches per SLO (sloCheckDoc.Verdict).
const (
	sloVerdictPass = "pass"
	sloVerdictFail = "fail"
	sloVerdictThin = "thin"
)

// sloReasonThin is the reason a thin SLO fails under on_thin = "fail".
const sloReasonThin = release.RefusalSloThin

// sloCheckPolicy is the error budget an env judges its SLOs by: its declared
// delivery_policy.error_budget, else the defaults (every SLO, nothing
// remaining is a failure, a critical burn blocks, a thin SLO passes).
func sloCheckPolicy(p *release.ShapeErrorBudget) (release.ShapeErrorBudget, bool) {
	if p != nil {
		return *p, true
	}
	return release.ShapeErrorBudget{
		Mode: release.DeliveryAudit, Slos: []string{"*"}, BlockOn: []string{"critical"},
		Freeze: release.ErrorBudgetFreezeFeatures, OnThin: release.ErrorBudgetOnThinPass,
	}, false
}

// sloVerdict is the error-budget control's verdict on one SLO: the gate the
// control plane records at promote, computed here from the same counts.
func sloVerdict(p release.ShapeErrorBudget, d sloDoc) (verdict, reason, summary string) {
	if d.State == sloStateThin || d.BudgetRemaining == nil {
		why := fmt.Sprintf("%.0f eligible requests in %s, under min_requests %d", d.Requests, d.Window, d.MinRequests)
		if p.OnThin == release.ErrorBudgetOnThinFail {
			return sloVerdictFail, sloReasonThin, why + " (on_thin = \"fail\")"
		}
		return sloVerdictThin, "", why
	}
	if *d.BudgetRemaining <= p.MinRemaining {
		return sloVerdictFail, release.RefusalSloBudgetExhausted,
			fmt.Sprintf("%s of the error budget left, at or under min_remaining %s", sloPct(*d.BudgetRemaining), sloPct(p.MinRemaining))
	}
	for _, b := range d.BurnWindows {
		if !b.Firing || !p.Blocks(b.Severity) {
			continue
		}
		if b.BurnRate == nil || b.ShortBurnRate == nil {
			// The control plane records which severities fire, not every
			// alert window's rates.
			return sloVerdictFail, release.RefusalSloBurning,
				fmt.Sprintf("its %s burn-rate alert is firing (%s/%s over %vx)", b.Severity, b.Long, b.Short, b.Factor)
		}
		return sloVerdictFail, release.RefusalSloBurning,
			fmt.Sprintf("burning %.1fx over %s (and %.1fx over %s), over the %s alert's %vx", *b.BurnRate, b.Long, *b.ShortBurnRate, b.Short, b.Severity, b.Factor)
	}
	return sloVerdictPass, "", fmt.Sprintf("%s of the error budget left", sloPct(*d.BudgetRemaining))
}

// pct renders a fraction as a percentage with up to three decimals.
func sloPct(v float64) string {
	return strconv.FormatFloat(math.Round(v*1e5)/1e3, 'f', -1, 64) + "%"
}

// burnText renders a burn rate, "-" when there is none.
func sloBurnText(v *float64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatFloat(*v, 'f', 1, 64) + "x"
}

// fracText renders an optional fraction, "-" when there is none.
func sloFracText(v *float64) string {
	if v == nil {
		return "-"
	}
	return sloPct(*v)
}
