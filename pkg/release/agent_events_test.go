package release

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func agentRule(events ...string) ShapeAgentEventsRule {
	return ShapeAgentEventsRule{Enabled: true, Events: events}
}

var agentEventsOff = ShapeAgentEventsRule{}

// agentEventsShape declares on every scope: dev-like narrowing on the env, a
// workload switched off, a frontend narrowed to issues, a database to its
// advisor, a user rule and a default rule with severity floors.
func agentEventsShape() Shape {
	return Shape{
		Alerts: []ShapeAlert{
			{Alert: "QueueDepthHigh", Labels: map[string]string{"severity": "warning"}, Source: AlertSourceUser},
			{Alert: "HighErrorRate", Labels: map[string]string{"severity": "critical"}, Source: AlertSourceDefault, DefaultID: "error-rate"},
			{Alert: "ServiceSilent", Labels: map[string]string{"severity": "info"}, Source: AlertSourceDefault, DefaultID: "service-silent"},
		},
		AgentEvents: &ShapeAgentEvents{
			Env:           &ShapeAgentEventsRule{Enabled: true, Events: []string{"release.*", "issue.*", "alert.firing", "db.advisor_finding"}},
			Workloads:     map[string]ShapeAgentEventsRule{"legacy": agentEventsOff},
			Frontends:     map[string]ShapeAgentEventsRule{"site": agentRule("issue.new")},
			Databases:     map[string]ShapeAgentEventsRule{"orders": agentRule("db.*")},
			Alerts:        map[string]ShapeAgentEventsRule{"QueueDepthHigh": {Enabled: true, MinSeverity: "critical"}},
			AlertDefaults: map[string]ShapeAgentEventsRule{"service-silent": {Enabled: true, MinSeverity: "warning"}},
		},
	}
}

// THE CONTRACT. An event passes only when every declaration on its path
// admits it; no declaration anywhere admits everything.
func TestAgentEventEligible(t *testing.T) {
	s := agentEventsShape()
	for name, tc := range map[string]struct {
		ev   AgentEvent
		want bool
	}{
		"an env-wide event the env lets through":          {AgentEvent{Type: "release.promoted"}, true},
		"an env-wide event the env leaves out":            {AgentEvent{Type: "test_run.recorded"}, false},
		"a domain glob does not match a longer domain":    {AgentEvent{Type: "releases.cut"}, false},
		"a workload nothing declares follows the env":     {AgentEvent{Type: "issue.regressed", Workload: "api"}, true},
		"a workload switched off holds over the env":      {AgentEvent{Type: "issue.new", Workload: "legacy"}, false},
		"a frontend narrows further":                      {AgentEvent{Type: "issue.regressed", Workload: "site"}, false},
		"a frontend admits what it and the env both do":   {AgentEvent{Type: "issue.new", Workload: "site"}, true},
		"a narrower scope never re-admits":                {AgentEvent{Type: "db.backup_failed", Workload: "orders"}, false},
		"a database admits what the env admits":           {AgentEvent{Type: "db.advisor_finding", Workload: "orders"}, true},
		"a user rule's floor refuses a lower severity":    {AgentEvent{Type: "alert.firing", Alert: "QueueDepthHigh"}, false},
		"the event's own severity wins over the rule's":   {AgentEvent{Type: "alert.firing", Alert: "QueueDepthHigh", Severity: "critical"}, true},
		"a default's floor is found by its alert name":    {AgentEvent{Type: "alert.firing", Alert: "ServiceSilent"}, false},
		"a default without a declaration follows the env": {AgentEvent{Type: "alert.firing", Alert: "HighErrorRate"}, true},
		"the env still holds an alert type it left out":   {AgentEvent{Type: "alert.resolved", Alert: "HighErrorRate"}, false},
		"an unknown severity is below every floor":        {AgentEvent{Type: "alert.firing", Alert: "QueueDepthHigh", Severity: "page"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := s.AgentEventEligible(tc.ev); got != tc.want {
				t.Errorf("AgentEventEligible(%+v) = %v, want %v", tc.ev, got, tc.want)
			}
		})
	}
}

// No declaration anywhere: every event is eligible, as before the field.
func TestAgentEventEligibleWithNoDeclaration(t *testing.T) {
	for _, ev := range []AgentEvent{{Type: "release.promoted"}, {Type: "alert.firing", Alert: "X", Severity: "info"}, {Type: "issue.new", Workload: "api"}} {
		if !(Shape{}).AgentEventEligible(ev) {
			t.Errorf("an env with no declaration refused %+v", ev)
		}
	}
}

// min_severity reads only alert events; with no severity anywhere an alert
// is forge's default severity, warning.
func TestAgentEventMinSeverity(t *testing.T) {
	s := Shape{AgentEvents: &ShapeAgentEvents{Env: &ShapeAgentEventsRule{Enabled: true, MinSeverity: "warning"}}}
	for ev, want := range map[AgentEvent]bool{
		{Type: "release.promoted"}:                   true,
		{Type: "issue.new"}:                          true,
		{Type: "alert.firing"}:                       true,
		{Type: "alert.firing", Severity: "info"}:     false,
		{Type: "alert.firing", Severity: "critical"}: true,
	} {
		if got := s.AgentEventEligible(ev); got != want {
			t.Errorf("AgentEventEligible(%+v) = %v, want %v", ev, got, want)
		}
	}
}

func TestAgentEventTypeMatches(t *testing.T) {
	for _, tc := range []struct {
		pattern, typ string
		want         bool
	}{
		{"release.*", "release.promoted", true},
		{"release.*", "release.health_verdict", true},
		{"release.*", "releases.cut", false},
		{"release.*", "release", false},
		{"issue.new", "issue.new", true},
		{"issue.new", "issue.new_thing", false},
	} {
		if got := AgentEventTypeMatches(tc.pattern, tc.typ); got != tc.want {
			t.Errorf("AgentEventTypeMatches(%q, %q) = %v, want %v", tc.pattern, tc.typ, got, tc.want)
		}
	}
}

// What KCL refuses, Validate refuses too, for a shape that did not come
// through the render.
func TestAgentEventsValidate(t *testing.T) {
	valid := agentEventsShape()
	valid.Alerts = nil // the rules' own validity is not under test
	if err := valid.Validate(); err != nil {
		t.Fatalf("a valid declaration: %v", err)
	}
	for name, tc := range map[string]struct {
		a    ShapeAgentEvents
		want string
	}{
		"a bare domain":         {ShapeAgentEvents{Env: &ShapeAgentEventsRule{Enabled: true, Events: []string{"release"}}}, "is not '<domain>.<event>'"},
		"an upper-case type":    {ShapeAgentEvents{Workloads: map[string]ShapeAgentEventsRule{"api": agentRule("Issue.New")}}, "workloads api"},
		"a type named twice":    {ShapeAgentEvents{Env: &ShapeAgentEventsRule{Enabled: true, Events: []string{"issue.new", "issue.new"}}}, "twice"},
		"an unknown severity":   {ShapeAgentEvents{Alerts: map[string]ShapeAgentEventsRule{"A": {Enabled: true, MinSeverity: "page"}}}, "min_severity"},
		"disabled with events":  {ShapeAgentEvents{Env: &ShapeAgentEventsRule{Events: []string{"issue.new"}}}, "lets nothing through"},
		"an entry with no name": {ShapeAgentEvents{Databases: map[string]ShapeAgentEventsRule{" ": agentEventsOff}}, "no name"},
	} {
		t.Run(name, func(t *testing.T) {
			a := tc.a
			err := (Shape{AgentEvents: &a}).Validate()
			if err == nil || !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want ErrInvalid naming %q", err, tc.want)
			}
		})
	}
}

// A declaration that narrows nothing hashes as no declaration; events are
// sorted; Canonical does not touch its input.
func TestAgentEventsCanonical(t *testing.T) {
	spelled := Shape{AgentEvents: &ShapeAgentEvents{
		Env:       &ShapeAgentEventsRule{Enabled: true},
		Workloads: map[string]ShapeAgentEventsRule{"api": {Enabled: true, Events: []string{}}},
	}}
	if got := spelled.Canonical().AgentEvents; got != nil {
		t.Errorf("a declaration of defaults canonicalised to %+v, want none", got)
	}
	in := &ShapeAgentEvents{
		Env:       &ShapeAgentEventsRule{Enabled: true, Events: []string{"release.*", "issue.new"}},
		Frontends: map[string]ShapeAgentEventsRule{"site": {Enabled: true}, "admin": agentEventsOff},
	}
	got := Shape{AgentEvents: in}.Canonical().AgentEvents
	if got == nil || !slices.Equal(got.Env.Events, []string{"issue.new", "release.*"}) {
		t.Fatalf("env events not sorted: %+v", got)
	}
	if len(got.Frontends) != 1 || got.Frontends["admin"].Enabled {
		t.Errorf("frontends = %+v, want only admin, off", got.Frontends)
	}
	if !slices.Equal(in.Env.Events, []string{"release.*", "issue.new"}) || len(in.Frontends) != 2 {
		t.Error("Canonical modified its input")
	}
	// Undeclared, the key is absent: a shape recorded before the field hashes
	// as it did.
	raw, err := json.Marshal(Shape{Kind: EnvPersistent}.Canonical())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "agent_events") {
		t.Errorf("an undeclared shape encodes agent_events: %s", raw)
	}
}

// A reader that predates the feature is sent the shape without it; one that
// decodes it gets it whole; LimitShape does not touch its input.
func TestLimitShapeAgentEvents(t *testing.T) {
	s := agentEventsShape()
	old := &BundleReader{Features: slices.DeleteFunc(BundleDocFeatures(), func(f string) bool { return f == BundleFeatureAgentEvents })}
	if got := old.LimitShape(s); got.AgentEvents != nil {
		t.Errorf("a reader that predates %s was sent agent_events", BundleFeatureAgentEvents)
	}
	if s.AgentEvents == nil {
		t.Fatal("LimitShape modified its input")
	}
	if got := (&BundleReader{Features: BundleDocFeatures()}).LimitShape(s); got.AgentEvents == nil {
		t.Error("a reader that decodes agent_events was sent none")
	}
}

// The warning names the capability a converging control plane advertises,
// and is silent with nothing to say.
func TestAgentEventsWarning(t *testing.T) {
	s := agentEventsShape()
	decodes := &BundleReader{Features: BundleDocFeatures()}
	msg := decodes.AgentEventsWarning("prod", s)
	if !strings.Contains(msg, CapabilityConvergesAgentEvents) || !strings.Contains(msg, "env prod") {
		t.Errorf("warning = %q, want it to name the env and %s", msg, CapabilityConvergesAgentEvents)
	}
	if slices.Contains(BundleDocFeatures(), CapabilityConvergesAgentEvents) {
		t.Errorf("%s is a capability a control plane adds by hand, not a decode feature", CapabilityConvergesAgentEvents)
	}
	converges := &BundleReader{Features: append(BundleDocFeatures(), CapabilityConvergesAgentEvents)}
	var machine *BundleReader
	for name, got := range map[string]string{
		"a converging control plane":   converges.AgentEventsWarning("prod", s),
		"the machine ledger":           machine.AgentEventsWarning("prod", s),
		"an env that declares nothing": decodes.AgentEventsWarning("prod", Shape{}),
	} {
		if got != "" {
			t.Errorf("%s: warned %q", name, got)
		}
	}
}
