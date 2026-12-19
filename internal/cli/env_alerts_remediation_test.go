package cli

import (
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

const remediationAlertNames = "MlRemediationFailed,MlRemediationProposed,MlRemediationStorm"

func withRemediation(e *KCLEntities, mode string, notify ...string) *KCLEntities {
	e.MLRemediation = append(e.MLRemediation, MLRemediationOutput{Schema: "forge.dev/ml-remediation/v1", Cluster: "gke_acme_h100", Mode: mode, Notify: notify})
	return e
}

func remediationOnly(got []release.ShapeAlert) []release.ShapeAlert {
	var out []release.ShapeAlert
	for _, a := range got {
		if strings.HasPrefix(a.Alert, "MlRemediation") {
			out = append(out, a)
		}
	}
	return out
}

// An env declaring forge.Remediation records the three remediation defaults
// over the control plane's log records, and routes them to its notify
// receivers ahead of its own routes.
func TestResolveShapeAlerts_RemediationDefaultsRouteToNotify(t *testing.T) {
	site := t.TempDir()
	got, routes, err := resolveShapeAlerts(context.Background(), io.Discard, site, "prod",
		withRemediation(obsEntities(nil), "recommend", "reliant-inapp", "training-oncall"))
	if err != nil {
		t.Fatal(err)
	}
	if names := siteAlertNames(got); names != remediationAlertNames {
		t.Fatalf("records %q, want the three remediation rules", names)
	}
	sev := map[string]string{"MlRemediationProposed": "info", "MlRemediationFailed": "warning", "MlRemediationStorm": "critical"}
	for _, a := range got {
		if a.Source != release.AlertSourceDefault || a.Labels["severity"] != sev[a.Alert] || !strings.Contains(a.Expr, "FROM otel_logs") {
			t.Errorf("%s = %+v", a.Alert, a)
		}
	}
	if !strings.Contains(got[2].Expr, "LogAttributes['reason'] = 'budget'") {
		t.Errorf("storm does not select budget suppressions:\n%s", got[2].Expr)
	}
	var want []release.ShapeAlertRoute
	for _, n := range []string{"MlRemediationProposed", "MlRemediationFailed", "MlRemediationStorm"} {
		want = append(want,
			release.ShapeAlertRoute{Match: map[string]string{"alertname": n, "cluster_id": "gke_acme_h100"}, Receiver: "reliant-inapp", Continue: true},
			release.ShapeAlertRoute{Match: map[string]string{"alertname": n, "cluster_id": "gke_acme_h100"}, Receiver: "training-oncall"})
	}
	want = append(want, defaultAlertRoutes()...)
	if !reflect.DeepEqual(routes, want) {
		t.Errorf("routes =\n%+v\nwant\n%+v", routes, want)
	}
}

func TestResolveShapeAlerts_RemediationClusterIsolation(t *testing.T) {
	for _, project := range []string{t.TempDir(), writeAlertDefaults(t, alertProject())} {
		for _, empty := range []bool{false, true} {
			e := obsEntities(&AlertsEntity{Routes: []AlertRouteEntity{{Receiver: "env-team"}}})
			bNotify := []string{"team-b"}
			if empty {
				bNotify = nil
			}
			e.MLRemediation = []MLRemediationOutput{
				{Cluster: "cluster-a", Mode: "recommend", Notify: []string{"team-a"}},
				{Cluster: "cluster-b", Mode: "act", Notify: bNotify},
				{Cluster: "cluster-off", Mode: "off", Notify: []string{"off-team"}},
			}
			alerts, routes, err := resolveShapeAlerts(context.Background(), io.Discard, project, "prod", e)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range remediationOnly(alerts) {
				if !strings.Contains(a.Expr, "LogAttributes['cluster_id'] IN ('cluster-a', 'cluster-b')") || strings.Contains(a.Expr, "cluster-off") {
					t.Errorf("query not scoped to active clusters: %s", a.Expr)
				}
				for cluster, want := range map[string]string{"cluster-a": "team-a", "cluster-b": "team-b", "cluster-off": "env-team"} {
					if empty && cluster == "cluster-b" {
						want = "env-team"
					}
					var receivers []string
					for _, r := range routes {
						if name := r.Match["alertname"]; name != "" && name != a.Alert {
							continue
						}
						if id := r.Match["cluster_id"]; id != "" && id != cluster {
							continue
						}
						receivers = append(receivers, r.Receiver)
						if !r.Continue {
							break
						}
					}
					if !reflect.DeepEqual(receivers, []string{want}) {
						t.Errorf("%s cluster %s (empty=%v): receivers %v, want %s", a.Alert, cluster, empty, receivers, want)
					}
				}
			}
		}
	}
}

// With no notify the remediation alerts take the env's routes; with its
// declared routes, those, unchanged.
func TestResolveShapeAlerts_RemediationWithoutNotifyUsesTheEnvRoutes(t *testing.T) {
	site := t.TempDir()
	_, routes, err := resolveShapeAlerts(context.Background(), io.Discard, site, "prod", withRemediation(obsEntities(nil), "recommend"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(routes, defaultAlertRoutes()) {
		t.Errorf("routes = %+v, want the default routes", routes)
	}
	declared := []AlertRouteEntity{{Match: map[string]string{}, Receiver: "pager"}}
	_, routes, err = resolveShapeAlerts(context.Background(), io.Discard, site, "prod", withRemediation(obsEntities(&AlertsEntity{Routes: declared}), "act"))
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 1 || routes[0].Receiver != "pager" {
		t.Errorf("routes = %+v, want the declared route only", routes)
	}
}

// Off, or no block at all, records nothing: the shape is what it was.
func TestResolveShapeAlerts_RemediationOffRecordsNothing(t *testing.T) {
	site := t.TempDir()
	for name, e := range map[string]*KCLEntities{
		"off":      withRemediation(obsEntities(nil), "off", "training-oncall"),
		"no block": obsEntities(nil),
	} {
		got, routes, err := resolveShapeAlerts(context.Background(), io.Discard, site, "prod", e)
		if err != nil || got != nil || routes != nil {
			t.Errorf("%s: got %+v routes %+v err %v, want nothing", name, got, routes, err)
		}
	}
	// A project with generated defaults records the same rules and routes
	// with the block off as without it.
	project := writeAlertDefaults(t, alertProject())
	base, baseRoutes, err := resolveShapeAlerts(context.Background(), io.Discard, project, "prod", obsEntities(nil))
	if err != nil {
		t.Fatal(err)
	}
	off, offRoutes, err := resolveShapeAlerts(context.Background(), io.Discard, project, "prod", withRemediation(obsEntities(nil), "off", "x"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(base, off) || !reflect.DeepEqual(baseRoutes, offRoutes) {
		t.Error("an env with remediation off records other alerts than one without the block")
	}
}

// Each default is tunable and disableable by id; a disabled one is not routed.
func TestResolveShapeAlerts_RemediationDefaultsAreTunable(t *testing.T) {
	site := t.TempDir()
	tuned := obsEntities(&AlertsEntity{Defaults: map[string]AlertDefaultEntity{
		"ml-remediation-proposed": {Enabled: false},
		"ml-remediation-storm":    {Enabled: true, Labels: map[string]string{"team": "training"}, For: "2m", Params: map[string]float64{"window_minutes": 120}},
	}})
	got, routes, err := resolveShapeAlerts(context.Background(), io.Discard, site, "prod", withRemediation(tuned, "recommend", "training-oncall"))
	if err != nil {
		t.Fatal(err)
	}
	got = remediationOnly(got)
	if names := siteAlertNames(got); names != "MlRemediationFailed,MlRemediationStorm" {
		t.Fatalf("records %q, want proposed disabled", names)
	}
	storm := got[1]
	if storm.Labels["team"] != "training" || storm.For != "2m" || !strings.Contains(storm.Expr, "INTERVAL 120 MINUTE") {
		t.Errorf("storm not tuned: %+v", storm)
	}
	for _, r := range routes {
		if r.Match["alertname"] == "MlRemediationProposed" {
			t.Errorf("a disabled default is routed: %+v", r)
		}
	}
}
