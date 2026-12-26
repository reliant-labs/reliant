// Copyright (c) 2025 Reliant Labs

package amconfig

import (
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/dispatch"
	"github.com/prometheus/common/model"
)

// routeKeys is the key of each route that delivers ls, by receiver. A group key
// is this plus the grouping labels, which a receiver change does not touch.
func routeKeys(t *testing.T, in Input, ls model.LabelSet) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, rt := range mustTree(t, mustRender(t, in)).Match(ls) {
		if r := rt.RouteOpts.Receiver; r != Blackhole {
			out[r] = append(out[r], rt.Key())
		}
	}
	return out
}

// A group key identifies an incident to whoever receives it: the in-app inbox
// closes its entry by it, and PagerDuty's dedup key is its hash. When it changes
// while an alert fires, the receiver is told of a second incident and never that
// the first one ended. So no receiver an org adds, edits or removes may change
// the key under which its other receivers get an alert.
func TestAReceiverChangeKeepsTheGroupKeysOfTheOthers(t *testing.T) {
	base := func() Input {
		return Input{Settings: baseSettings(), Receivers: []Receiver{
			{OrgID: "o", Name: DefaultReceiverName, Type: TypeInApp},
			{OrgID: "o", Name: "pager", Type: TypePagerDuty, SecretRef: "o.pager"},
		}, Routes: []Route{
			{OrgID: "o", EnvID: "e1", Position: 0, Matchers: map[string]string{"severity": "critical"}, Receivers: []string{"pager"}},
		}}
	}
	add := func(rs ...Receiver) Input {
		in := base()
		in.Receivers = append(in.Receivers, rs...)
		return in
	}
	hook := Receiver{OrgID: "o", Name: "hook", Type: TypeWebhook, Settings: map[string]string{"url": "https://o.test/1"}}
	hookEdited := hook
	hookEdited.Settings = map[string]string{"url": "https://o.test/2"}
	allSeverities := autopilotReceiver("o", "autopilot-1", "e1")
	allSeverities.Autopilot.Severities = []string{"*"}

	changes := []struct {
		name          string
		before, after Input
	}{
		{"an ordinary receiver is created", base(), add(hook)},
		{"an ordinary receiver is edited", add(hook), add(hookEdited)},
		{"the first autopilot receiver is created", base(), add(autopilotReceiver("o", "autopilot-1", "e1"))},
		{"the first autopilot receiver gets its first environment", add(autopilotReceiver("o", "autopilot-1")), add(autopilotReceiver("o", "autopilot-1", "e1"))},
		{"a second autopilot receiver is created", add(autopilotReceiver("o", "autopilot-1", "e1")), add(autopilotReceiver("o", "autopilot-1", "e1"), autopilotReceiver("o", "autopilot-2", "e1"))},
		{"an autopilot receiver's filter is edited", add(autopilotReceiver("o", "autopilot-1", "e1")), add(allSeverities)},
		{"an environment joins an autopilot receiver's scope", add(autopilotReceiver("o", "autopilot-1", "e1")), add(autopilotReceiver("o", "autopilot-1", "e1", "e2"))},
		{"the last autopilot receiver is removed", add(autopilotReceiver("o", "autopilot-1", "e1")), base()},
	}
	for _, c := range changes {
		t.Run(c.name, func(t *testing.T) {
			// critical takes the env route to the pager, warning the org's default.
			for _, sev := range []model.LabelValue{"critical", "warning"} {
				ls := model.LabelSet{"reliant_org_id": "o", "reliant_env_id": "e1", "severity": sev, "alertname": "x"}
				before, after := routeKeys(t, c.before, ls), routeKeys(t, c.after, ls)
				if len(before[RecvName("o", DefaultReceiverName)])+len(before[RecvName("o", "pager")]) != 1 {
					t.Fatalf("severity %s: delivered by %v, want one of the org's own two receivers", sev, before)
				}
				for recv, keys := range before {
					if recv == "o/autopilot-1" {
						continue // its own route: what changes there is its own filter
					}
					if !slices.Equal(after[recv], keys) {
						t.Errorf("severity %s: %s gets the alert under %v, before the change under %v", sev, recv, after[recv], keys)
					}
				}
			}
		})
	}
}

// wrappedTree is in's routing as it was rendered before the autopilot routes
// stood beside an org's own route: inside it, after the test routes, with the
// org's own routing in a catch-all child below them. It returns how many orgs
// have autopilot routes.
func wrappedTree(t *testing.T, in Input) (*dispatch.Route, int) {
	t.Helper()
	cfg, err := config.Load(string(mustRender(t, in).YAML))
	if err != nil {
		t.Fatal(err)
	}
	var (
		routes    []*config.Route
		autopilot *config.Route
		wrapped   int
	)
	for _, org := range cfg.Route.Routes {
		if org.Continue {
			autopilot = org
			continue
		}
		if autopilot != nil {
			tests := 0
			for tests < len(org.Routes) && org.Routes[tests].Matchers[0].Name == TestLabel {
				tests++
			}
			own := &config.Route{Receiver: org.Receiver, Routes: org.Routes[tests:]}
			org.Routes = slices.Concat(org.Routes[:tests], autopilot.Routes, []*config.Route{own})
			autopilot = nil
			wrapped++
		}
		routes = append(routes, org)
	}
	cfg.Route.Routes = routes
	return dispatch.NewRoute(cfg.Route, nil), wrapped
}

// eachAlert calls f with the label sets that tell the routes of the fixtures
// apart, test alerts for receivers the org has and has not among them.
func eachAlert(f func(model.LabelSet)) {
	for _, org := range []model.LabelValue{"org-a", "org-b", "org-z"} {
		for _, env := range []model.LabelValue{"prod", "staging", "dev", ""} {
			for _, sev := range []model.LabelValue{"critical", "error", "warning", "info", ""} {
				for _, name := range []model.LabelValue{"x", "NewIssue"} {
					for _, test := range []model.LabelValue{"", "oncall", "mail", "autopilot-a1", "autopilot-b1", "gone"} {
						ls := model.LabelSet{OrgLabel: org, "alertname": name}
						for k, v := range map[model.LabelName]model.LabelValue{"reliant_env_id": env, "severity": sev, TestLabel: test} {
							if v != "" {
								ls[k] = v
							}
						}
						f(ls)
					}
				}
			}
		}
	}
}

// Standing beside the org's route, the autopilot routes deliver every alert to
// the receivers it reached when they stood inside it. One case differs, on
// purpose: a test alert that names a receiver the org does not have no longer
// reaches an autopilot receiver, whose automation it would have started.
func TestAutopilotBesideTheOrgsRouteDeliversAsInsideIt(t *testing.T) {
	all := autopilotReceiver("org-a", "autopilot-a1", "prod")
	all.Autopilot.Severities = []string{"*"}
	two := autopilotFixture()
	two.Receivers = append(two.Receivers, autopilotReceiver("org-a", "autopilot-a2", "prod", "staging"))

	for _, c := range []struct {
		name    string
		in      Input
		wrapped int
	}{
		{"no autopilot", fixture(), 0},
		{"autopilot beside env routes", autopilotFixture(), 2},
		{"two autopilot receivers in one org", two, 2},
		{"every severity, in-app default", Input{Settings: baseSettings(), Receivers: []Receiver{
			{OrgID: "org-a", Name: DefaultReceiverName, Type: TypeInApp}, all,
		}}, 1},
		{"nothing but autopilot, so no default", Input{Settings: baseSettings(), Receivers: []Receiver{all}}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			before, wrapped := wrappedTree(t, c.in)
			if wrapped != c.wrapped {
				t.Fatalf("%d orgs have autopilot routes, want %d", wrapped, c.wrapped)
			}
			has := map[string]bool{}
			for _, r := range c.in.Receivers {
				has[RecvName(r.OrgID, r.Name)] = true
			}
			after := mustTree(t, mustRender(t, c.in))
			delivered, kept := 0, 0
			eachAlert(func(ls model.LabelSet) {
				want := without(receiversFor(before, ls), Blackhole)
				if test := ls[TestLabel]; test != "" && !has[RecvName(string(ls[OrgLabel]), string(test))] {
					n := len(want)
					want = slices.DeleteFunc(want, func(r string) bool { return strings.Contains(r, "/autopilot-") })
					kept += n - len(want)
				}
				got := without(receiversFor(after, ls), Blackhole)
				if !slices.Equal(got, want) {
					t.Errorf("%v: delivered to %v, want %v", ls, got, want)
				}
				delivered += len(got)
			})
			if delivered == 0 || (kept > 0) != (c.wrapped > 0) {
				t.Fatalf("%d deliveries, %d test alerts kept from autopilot: the comparison is not exercised", delivered, kept)
			}
		})
	}
}

// Route.Key does not identify a route uniquely, and Alertmanager's notification
// log goes by group key and receiver. The autopilot routes and the org's own
// match the same alerts, so none of the one may have the key of one of the other.
func TestAutopilotRoutesShareNoKeyWithTheOrgsOwn(t *testing.T) {
	tree := mustTree(t, mustRender(t, autopilotFixture()))
	orgs := 0
	for i, observer := range tree.Routes {
		if !observer.Continue {
			continue
		}
		orgs++
		own := tree.Routes[i+1]
		if observer.Matchers[0].String() != own.Matchers[0].String() {
			t.Fatalf("%s is followed by %s, want the same org's route", observer.Key(), own.Key())
		}
		keys := map[string]bool{}
		own.Walk(func(r *dispatch.Route) { keys[r.Key()] = true })
		observer.Walk(func(r *dispatch.Route) {
			if keys[r.Key()] {
				t.Errorf("an autopilot route and one of the org's own share the key %s", r.Key())
			}
		})
	}
	if orgs != 2 {
		t.Fatalf("%d orgs have autopilot routes, want 2", orgs)
	}
}
