package cli

import (
	"github.com/reliant-labs/forge/internal/obsdash"
	"github.com/reliant-labs/forge/pkg/release"
)

// SloEntity is one enabled forge.Slo as render.k projects it (_render_slos):
// the objective the release shape records, plus what its burn-rate alerts
// are derived from.
type SloEntity struct {
	release.ShapeSlo
	// Alerts are the SLO's burn windows (forge.SloAlerts.windows), empty
	// when its alerts are off.
	Alerts []SloBurnWindowEntity `json:"alerts"`
	// Labels are copied onto its burn-rate alerts.
	Labels map[string]string `json:"labels,omitempty"`
}

// SloBurnWindowEntity is one forge.SloBurnWindow.
type SloBurnWindowEntity struct {
	Long     string  `json:"long"`
	Short    string  `json:"short"`
	Factor   float64 `json:"factor"`
	Severity string  `json:"severity"`
}

// validateSloEntities holds the rendered SLOs to the shape's rules, and an
// error budget to selecting only SLOs the env declares.
func validateSloEntities(slos []SloEntity, policy *release.ShapeDeliveryPolicy) error {
	return release.ValidateSlos(shapeSlosOfEntities(slos), policy)
}

func shapeSlosOfEntities(slos []SloEntity) []release.ShapeSlo {
	var out []release.ShapeSlo
	for _, s := range slos {
		out = append(out, s.ShapeSlo)
	}
	return out
}

// shapeSlosOf projects the env's enabled SLOs into the release shape. Nil
// when it declares none.
func shapeSlosOf(e *KCLEntities) []release.ShapeSlo {
	if e == nil {
		return nil
	}
	return shapeSlosOfEntities(e.Slos)
}

// sloBurnAlerts is the burn-rate rules of the env's SLOs
// (obsdash.SloBurnRules), in shape vocabulary. They are the author's rules
// (Source user): the author declared the objective, and they are tuned on
// the forge.Slo, never through Alerts.defaults.
func sloBurnAlerts(envName string, e *KCLEntities) ([]release.ShapeAlert, error) {
	var in []obsdash.AlertSlo
	for _, s := range e.Slos {
		a := obsdash.AlertSlo{Slo: s.ShapeSlo, Labels: s.Labels}
		for _, w := range s.Alerts {
			a.Windows = append(a.Windows, obsdash.AlertSloWindow{Long: w.Long, Short: w.Short, Factor: w.Factor, Severity: w.Severity})
		}
		in = append(in, a)
	}
	rules, err := obsdash.SloBurnRules(envName, in)
	if err != nil {
		return nil, err
	}
	out := make([]release.ShapeAlert, 0, len(rules))
	for _, r := range rules {
		out = append(out, release.ShapeAlert{
			Alert: r.Alert, Expr: r.Expr, For: r.For, Interval: r.Interval,
			Labels: r.Labels, Annotations: r.Annotations, Source: release.AlertSourceUser,
		})
	}
	return out, nil
}
