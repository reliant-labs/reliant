package release

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// ShapeAgentEvents is which platform events about an env may reach Reliant
// automations (forge.AgentEvents), every declaration keyed by the scope it
// attaches to. A control plane converges it and stamps each platform event it
// records eligible or not ([Shape.AgentEventEligible]); an ineligible event is
// still recorded, and no automation starts from it.
//
// IT ONLY NARROWS. No declaration anywhere (a nil value, no `agent_events`
// key) makes every event eligible, exactly as before the field. A declaration
// never turns an automation on: a person does that in Reliant, and the
// automation's own trigger filters further. KCL is repository content any
// pull request can change, so it may take events away from automations and
// never hand them new ones.
//
// An event must pass EVERY declaration on its path (the env's, the
// workload's, frontend's or database's it is about, its alert rule's), so a
// narrower scope can narrow further but never re-admit what a wider one
// excluded: `enabled = False` on an env holds whatever its workloads declare.
type ShapeAgentEvents struct {
	// Env is Bundle.agent_events, nil when the env declares none.
	Env *ShapeAgentEventsRule `json:"env,omitempty"`
	// Workloads are Workload.agent_events, keyed by workload name.
	Workloads map[string]ShapeAgentEventsRule `json:"workloads,omitempty"`
	// Frontends are Frontend.agent_events, keyed by frontend name.
	Frontends map[string]ShapeAgentEventsRule `json:"frontends,omitempty"`
	// Databases are Database.agent_events (managed, external or
	// schema-only), keyed by database name.
	Databases map[string]ShapeAgentEventsRule `json:"databases,omitempty"`
	// Alerts are AlertRule.agent_events, keyed by the rule's alert name. A
	// disabled rule's declaration is not recorded: it never fires.
	Alerts map[string]ShapeAgentEventsRule `json:"alerts,omitempty"`
	// AlertDefaults are AlertDefault.agent_events, keyed by the default's id
	// ("error-rate"): a [ShapeAlert] with that DefaultID carries it. A
	// disabled default's declaration is not recorded.
	AlertDefaults map[string]ShapeAgentEventsRule `json:"alert_defaults,omitempty"`
}

// ShapeAgentEventsRule is one forge.AgentEvents declaration.
type ShapeAgentEventsRule struct {
	// Enabled false lets no event of the scope through.
	Enabled bool `json:"enabled"`
	// Events are the event types the scope lets through, each
	// "<domain>.<event>" or "<domain>.*" ([AgentEventTypeMatches]). Empty
	// lets every type through.
	Events []string `json:"events,omitempty"`
	// MinSeverity is the lowest alert severity that reaches an agent:
	// critical, warning or info. Empty sets no floor. Events that are not
	// alerts are unaffected.
	MinSeverity string `json:"min_severity,omitempty"`
}

// AgentEvent is what eligibility reads of one platform event.
type AgentEvent struct {
	// Type is the event type ("release.promoted", "alert.firing").
	Type string
	// Workload names the workload, frontend or database the event is
	// about, "" for an env-wide event. A name declared under more than one
	// of those scopes must pass each.
	Workload string
	// Alert is the alert rule's name (alertname) of an alert event.
	Alert string
	// Severity is an alert event's severity label. Empty reads the rule's
	// severity from the shape, else "warning" (forge's default severity).
	Severity string
}

// agentEventAlertPrefix is the domain of the events min_severity applies to.
const agentEventAlertPrefix = "alert."

// agentEventTypeRE is kcl/schema.k _AGENT_EVENT_TYPE_RE.
var agentEventTypeRE = regexp.MustCompile(`^[a-z][a-z_]*\.([a-z][a-z_]*|\*)$`)

// agentEventSeverityRank orders the alert severities (kcl/schema.k
// _ALERT_SEVERITIES).
var agentEventSeverityRank = map[string]int{"info": 1, "warning": 2, "critical": 3}

// AgentEventTypeMatches reports whether an event type matches one pattern of
// [ShapeAgentEventsRule.Events]: exactly, or by its domain for
// "<domain>.*" ("release.*" matches "release.promoted").
func AgentEventTypeMatches(pattern, eventType string) bool {
	if domain, ok := strings.CutSuffix(pattern, ".*"); ok {
		return strings.HasPrefix(eventType, domain+".")
	}
	return pattern == eventType
}

// admits reports whether this declaration lets ev through. severity is the
// alert's resolved severity, read only for an alert event.
func (r ShapeAgentEventsRule) admits(ev AgentEvent, severity string) bool {
	if !r.Enabled {
		return false
	}
	if len(r.Events) > 0 && !slices.ContainsFunc(r.Events, func(p string) bool { return AgentEventTypeMatches(p, ev.Type) }) {
		return false
	}
	if r.MinSeverity != "" && strings.HasPrefix(ev.Type, agentEventAlertPrefix) {
		// An unknown severity ranks 0: below every floor, so a floor holds.
		return agentEventSeverityRank[severity] >= agentEventSeverityRank[r.MinSeverity]
	}
	return true
}

// IsDefault reports whether the declaration narrows nothing.
func (r ShapeAgentEventsRule) IsDefault() bool {
	return r.Enabled && len(r.Events) == 0 && r.MinSeverity == ""
}

// AgentEventEligible reports whether a platform event about this env may
// reach Reliant automations under the shape's [ShapeAgentEvents]: true when
// nothing on the event's path declares one, false as soon as one declaration
// on it refuses the event. It is the one evaluation, so every control plane
// and tool that stamps or explains eligibility reads a declaration the same
// way.
func (s Shape) AgentEventEligible(ev AgentEvent) bool {
	a := s.AgentEvents
	if a == nil {
		return true
	}
	severity := ev.Severity
	var rules []ShapeAgentEventsRule
	if a.Env != nil {
		rules = append(rules, *a.Env)
	}
	if ev.Workload != "" {
		for _, scope := range []map[string]ShapeAgentEventsRule{a.Workloads, a.Frontends, a.Databases} {
			if r, ok := scope[ev.Workload]; ok {
				rules = append(rules, r)
			}
		}
	}
	if ev.Alert != "" {
		if r, ok := a.Alerts[ev.Alert]; ok {
			rules = append(rules, r)
		}
		for _, al := range s.Alerts {
			if al.Alert != ev.Alert {
				continue
			}
			if severity == "" {
				severity = al.Labels["severity"]
			}
			if al.Source == AlertSourceDefault && al.DefaultID != "" {
				if r, ok := a.AlertDefaults[al.DefaultID]; ok {
					rules = append(rules, r)
				}
			}
		}
	}
	if severity == "" {
		severity = "warning"
	}
	for _, r := range rules {
		if !r.admits(ev, severity) {
			return false
		}
	}
	return true
}

func (r ShapeAgentEventsRule) validate(where string) error {
	seen := map[string]bool{}
	for _, e := range r.Events {
		if !agentEventTypeRE.MatchString(e) {
			return fmt.Errorf("%w: shape agent_events %s: event type %q is not '<domain>.<event>' or '<domain>.*'", ErrInvalid, where, e)
		}
		if seen[e] {
			return fmt.Errorf("%w: shape agent_events %s names event type %q twice", ErrInvalid, where, e)
		}
		seen[e] = true
	}
	if r.MinSeverity != "" {
		if _, ok := agentEventSeverityRank[r.MinSeverity]; !ok {
			return fmt.Errorf("%w: shape agent_events %s: min_severity %q is not critical, warning or info", ErrInvalid, where, r.MinSeverity)
		}
	}
	if !r.Enabled && (len(r.Events) > 0 || r.MinSeverity != "") {
		return fmt.Errorf("%w: shape agent_events %s: enabled = false lets nothing through, so events and min_severity must be empty", ErrInvalid, where)
	}
	return nil
}

func (a *ShapeAgentEvents) validate() error {
	if a == nil {
		return nil
	}
	if a.Env != nil {
		if err := a.Env.validate("env"); err != nil {
			return err
		}
	}
	for kind, scope := range a.scopes() {
		for _, name := range slices.Sorted(maps.Keys(scope)) {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("%w: shape agent_events %s has an entry with no name", ErrInvalid, kind)
			}
			if err := scope[name].validate(kind + " " + name); err != nil {
				return err
			}
		}
	}
	return nil
}

// scopes are the named scopes, by their key in the encoding.
func (a *ShapeAgentEvents) scopes() map[string]map[string]ShapeAgentEventsRule {
	return map[string]map[string]ShapeAgentEventsRule{
		"workloads": a.Workloads, "frontends": a.Frontends, "databases": a.Databases,
		"alerts": a.Alerts, "alert_defaults": a.AlertDefaults,
	}
}

// canonicalAgentEvents drops every declaration that narrows nothing, sorts
// each one's events, and is nil when nothing is left, so a producer that
// spells the default out hashes the same as one that declares nothing.
func canonicalAgentEvents(a *ShapeAgentEvents) *ShapeAgentEvents {
	if a == nil {
		return nil
	}
	rule := func(r ShapeAgentEventsRule) ShapeAgentEventsRule {
		if len(r.Events) == 0 {
			r.Events = nil
		} else {
			r.Events = slices.Clone(r.Events)
			sort.Strings(r.Events)
		}
		return r
	}
	scope := func(in map[string]ShapeAgentEventsRule) map[string]ShapeAgentEventsRule {
		var out map[string]ShapeAgentEventsRule
		for name, r := range in {
			if r.IsDefault() {
				continue
			}
			if out == nil {
				out = map[string]ShapeAgentEventsRule{}
			}
			out[name] = rule(r)
		}
		return out
	}
	out := ShapeAgentEvents{
		Workloads: scope(a.Workloads), Frontends: scope(a.Frontends), Databases: scope(a.Databases),
		Alerts: scope(a.Alerts), AlertDefaults: scope(a.AlertDefaults),
	}
	if a.Env != nil && !a.Env.IsDefault() {
		env := rule(*a.Env)
		out.Env = &env
	}
	if out.Env == nil && out.Workloads == nil && out.Frontends == nil && out.Databases == nil && out.Alerts == nil && out.AlertDefaults == nil {
		return nil
	}
	return &out
}

// CapabilityConvergesAgentEvents is advertised beside the bundle features by
// a control plane that CONVERGES [Shape.AgentEvents]: it stamps every platform
// event it records with [Shape.AgentEventEligible] under the env's current
// declaration, and starts no automation from an ineligible one. Like
// [CapabilityConvergesSeveralIdentities] it is deliberately not in
// [BundleDocFeatures]: that list means "decodes" and is advertised verbatim on
// every forge pin bump. A control plane adds it by hand, in the change that
// converges the declaration.
//
// A narrowing a control plane records but does not converge leaves every
// event eligible, which is what an env with no declaration gets, so forge
// does not refuse to send it: it warns ([BundleReader.AgentEventsWarning]).
const CapabilityConvergesAgentEvents = "converges-agent-events"

// AgentEventsWarning is the warning a deploy prints when the env declares
// forge.AgentEvents and reader's control plane does not converge them yet
// (it does not advertise [CapabilityConvergesAgentEvents]), or "" when there
// is nothing to say: no declaration, or the nil reader (this forge's own
// machine ledger, where no platform event is recorded).
func (r *BundleReader) AgentEventsWarning(env string, s Shape) string {
	if r == nil || s.AgentEvents == nil || r.Supports(CapabilityConvergesAgentEvents) {
		return ""
	}
	return fmt.Sprintf("env %s declares forge.AgentEvents, and this control plane does not apply them yet (it does not advertise %q): "+
		"the declaration is recorded, and until the control plane is upgraded every platform event of the env stays eligible to reach Reliant automations, as if it declared none. "+
		"The deploy continues.", env, CapabilityConvergesAgentEvents)
}
