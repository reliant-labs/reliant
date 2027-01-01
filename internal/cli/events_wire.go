package cli

// The control plane's PlatformEventsService, as forge speaks it: the org's
// typed platform event log (a release cut or promoted, a health verdict, a
// gate, an alert firing, an issue, a test run, a scan) that Reliant
// automations trigger on and `forge events` reads.
//
// Like every hosted call (hosted_tests.go, hosted_vuln.go), the request shape
// is declared HERE in proto3 JSON, from control-plane's
// proto/services/platform_events/v1/platform_events.proto (control-plane#5326),
// and carried by cloud.Client.Call. forge does not vendor control-plane's
// protos. An event is kept as the control plane sent it (json.RawMessage) and
// only the envelope and the payload fields a summary names are decoded, so a
// type or field this forge has never heard of is passed through, not dropped.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	procListPlatformEvents = "controlplane.v1.PlatformEventsService/ListPlatformEvents"
	procGetPlatformEvent   = "controlplane.v1.PlatformEventsService/GetPlatformEvent"

	// maxEventsPageSize is ListPlatformEventsRequest.page_size's limit.
	maxEventsPageSize = 500
)

// wireListPlatformEventsRequest is ListPlatformEventsRequest.
type wireListPlatformEventsRequest struct {
	Cursor            string   `json:"cursor,omitempty"`
	PageSize          int      `json:"pageSize,omitempty"`
	Types             []string `json:"types,omitempty"`
	Projects          []string `json:"projects,omitempty"`
	Environments      []string `json:"environments,omitempty"`
	Workloads         []string `json:"workloads,omitempty"`
	IncludeIneligible bool     `json:"includeIneligible,omitempty"`
	OrgID             string   `json:"orgId,omitempty"`
}

// wireListPlatformEventsResponse is ListPlatformEventsResponse, each event
// left in its wire form.
type wireListPlatformEventsResponse struct {
	Events     []json.RawMessage `json:"events"`
	NextCursor string            `json:"nextCursor"`
	HasMore    bool              `json:"hasMore"`
	HeadCursor string            `json:"headCursor"`
}

// platformEvent is PlatformEvent's envelope, decoded, beside the event as the
// control plane sent it (Raw) and its payload arm.
type platformEvent struct {
	ID            string                `json:"id"`
	Cursor        string                `json:"cursor"`
	Type          string                `json:"type"`
	OccurredAt    time.Time             `json:"occurredAt"`
	RecordedAt    time.Time             `json:"recordedAt"`
	OrgID         string                `json:"orgId"`
	Project       string                `json:"project"`
	Environment   *platformEventEnv     `json:"environment"`
	Workload      string                `json:"workload"`
	Release       *platformEventRelease `json:"release"`
	Actor         *platformEventActor   `json:"actor"`
	Subject       *platformEventSubject `json:"subject"`
	DedupeKey     string                `json:"dedupeKey"`
	AgentEligible bool                  `json:"agentEligible"`

	// Raw is the event as the control plane sent it; PayloadArm and
	// Payload are its payload arm's name and value.
	Raw        json.RawMessage `json:"-"`
	PayloadArm string          `json:"-"`
	Payload    json.RawMessage `json:"-"`
}

type platformEventEnv struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type platformEventRelease struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

type platformEventActor struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Via  string `json:"via"`
}

type platformEventSubject struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url"`
}

// envelopeKeys are PlatformEvent's non-payload fields in proto3 JSON. Any
// other top-level key is the payload arm.
var envelopeKeys = map[string]bool{
	"id": true, "cursor": true, "type": true, "occurredAt": true, "recordedAt": true, "orgId": true,
	"project": true, "environment": true, "workload": true, "release": true, "actor": true,
	"subject": true, "dedupeKey": true, "agentEligible": true,
}

// decodePlatformEvent reads one event. The payload arm is the one named
// after the type ("release.promoted" → releasePromoted, the proto's
// convention), else the one key the envelope does not name.
func decodePlatformEvent(raw json.RawMessage) (platformEvent, error) {
	var ev platformEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return platformEvent{}, fmt.Errorf("decode platform event: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return platformEvent{}, fmt.Errorf("decode platform event: %w", err)
	}
	ev.Raw = raw
	if arm := payloadArmName(ev.Type); fields[arm] != nil {
		ev.PayloadArm, ev.Payload = arm, fields[arm]
		return ev, nil
	}
	var others []string
	for k := range fields {
		if !envelopeKeys[k] {
			others = append(others, k)
		}
	}
	if len(others) == 1 {
		ev.PayloadArm, ev.Payload = others[0], fields[others[0]]
	}
	return ev, nil
}

// payloadArmName is the proto3 JSON name of the arm carrying typ:
// "test_run.recorded" → "testRunRecorded".
func payloadArmName(typ string) string {
	var b strings.Builder
	upper := false
	for _, r := range typ {
		if r == '.' || r == '_' {
			upper = true
			continue
		}
		if upper && b.Len() > 0 {
			r = unicode.ToUpper(r)
		}
		upper = false
		b.WriteRune(r)
	}
	return b.String()
}

// when is the time an event is shown at: when the change happened, else when
// it was recorded.
func (e platformEvent) when() time.Time {
	if !e.OccurredAt.IsZero() {
		return e.OccurredAt
	}
	return e.RecordedAt
}

// windowTime is the time a --since window judges an event by: when it was
// recorded, the order the log is numbered in.
func (e platformEvent) windowTime() time.Time {
	if !e.RecordedAt.IsZero() {
		return e.RecordedAt
	}
	return e.OccurredAt
}

// where is the event's env and workload, "env/workload", for a list line.
func (e platformEvent) where(withProject bool) string {
	var parts []string
	if e.Environment != nil {
		parts = append(parts, firstNonEmpty(e.Environment.Name, e.Environment.ID))
	}
	if e.Workload != "" {
		parts = append(parts, e.Workload)
	}
	w := strings.Join(parts, "/")
	if withProject && e.Project != "" {
		if w == "" {
			return e.Project
		}
		return e.Project + ":" + w
	}
	if w == "" {
		return "-"
	}
	return w
}

func (e platformEvent) version() string {
	if e.Release == nil {
		return ""
	}
	return e.Release.Version
}

// eventFamily is a type's family: "release.promoted" → "release".
func eventFamily(typ string) string {
	f, _, _ := strings.Cut(typ, ".")
	return f
}

// eventFamilyScopes is the scope a machine credential needs to read each
// family in the hosted events API. A person reads alert and issue as a member,
// test families with deploy:read,
// and the rest with the same scope as a token. A family a caller cannot read
// is left out of every answer, never refused.
var eventFamilyScopes = []struct {
	Scope    string
	Families []string
}{
	{"deploy:read", []string{"release", "promotion", "gate", "deploy", "preview", "site_audit"}},
	{"obs:read", []string{"alert", "issue"}},
	{"tests:read", []string{"test_run", "test"}},
	{"vuln:read", []string{"vulnerability", "sbom"}},
}

// eventScopeFor is the read scope of family, "" for one forge does not know.
func eventScopeFor(family string) string {
	for _, s := range eventFamilyScopes {
		if slices.Contains(s.Families, family) {
			return s.Scope
		}
	}
	return ""
}

// eventScopeHint names the read scope each family of types needs, or every
// family's when types is empty: "release.* needs deploy:read; issue.* needs
// obs:read".
func eventScopeHint(types []string) string {
	var parts []string
	if len(types) == 0 {
		for _, s := range eventFamilyScopes {
			parts = append(parts, fmt.Sprintf("%s.* need %s", strings.Join(s.Families, ".*, "), s.Scope))
		}
		return strings.Join(parts, "; ")
	}
	seen := map[string]bool{}
	for _, t := range types {
		f := eventFamily(t)
		if seen[f] {
			continue
		}
		seen[f] = true
		scope := eventScopeFor(f)
		if scope == "" {
			scope = "its family's read scope"
		}
		parts = append(parts, fmt.Sprintf("%s.* needs %s", f, scope))
	}
	return strings.Join(parts, "; ")
}

// ---------------------------------------------------------------------------
// One-line summaries, per type. Each payload struct names only the fields its
// summary reads; the event's full payload is `forge events show <id>`.

type evReleaseCut struct {
	GitRef     string   `json:"gitRef"`
	Workloads  []string `json:"workloads"`
	Migrations []string `json:"migrations"`
}

type evPromotion struct {
	FromEnvironment  string                `json:"fromEnvironment"`
	PreviousRelease  *platformEventRelease `json:"previousRelease"`
	ChangedWorkloads []string              `json:"changedWorkloads"`
	Migrations       []string              `json:"migrations"`
}

type evPromotionRefused struct {
	ReasonCode   string   `json:"reasonCode"`
	Reason       string   `json:"reason"`
	FailingGates []string `json:"failingGates"`
}

type evVerdict struct {
	Verdict      string `json:"verdict"`
	FailingCount int    `json:"failingCount"`
	ReasonCode   string `json:"reasonCode"`
}

type evGate struct {
	Gate     string `json:"gate"`
	Result   string `json:"result"`
	Required bool   `json:"required"`
	Summary  string `json:"summary"`
}

type evDeployFailed struct {
	Phase string `json:"phase"`
	Error string `json:"error"`
}

type evPreview struct {
	SourceEnvironment string `json:"sourceEnvironment"`
	Branch            string `json:"branch"`
	PullRequest       int    `json:"pullRequest"`
	URL               string `json:"url"`
	Reason            string `json:"reason"`
}

type evAlert struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
	Silenced bool   `json:"silenced"`
}

type evIssue struct {
	Title        string  `json:"title"`
	Service      string  `json:"service"`
	RegressedIn  string  `json:"regressedIn"`
	SpikeFactor  float64 `json:"spikeFactor"`
	ResolvedBy   string  `json:"resolvedBy"`
	AssigneeName string  `json:"assigneeName"`
}

type evTestRun struct {
	Lane          string   `json:"lane"`
	Branch        string   `json:"branch"`
	PullRequest   int      `json:"pullRequest"`
	Passed        int      `json:"passed"`
	Failed        int      `json:"failed"`
	Skipped       int      `json:"skipped"`
	Coverage      *float64 `json:"coverage"`
	CoverageDelta *float64 `json:"coverageDelta"`
}

type evFlake struct {
	TestKey   string  `json:"testKey"`
	TestName  string  `json:"testName"`
	FlakeRate float64 `json:"flakeRate"`
	Runs      int     `json:"runs"`
	State     string  `json:"state"`
}

type evScan struct {
	NewBySeverity *struct {
		Critical int `json:"critical"`
		High     int `json:"high"`
		Medium   int `json:"medium"`
		Low      int `json:"low"`
	} `json:"newBySeverity"`
	NewKEV    int `json:"newKev"`
	OpenTotal int `json:"openTotal"`
	Resolved  int `json:"resolved"`
}

type evSBOM struct {
	Kind       string `json:"kind"`
	Artifact   string `json:"artifact"`
	Ref        string `json:"ref"`
	Commit     string `json:"commit"`
	Components int    `json:"components"`
}

type evSiteAudit struct {
	Frontend       string `json:"frontend"`
	Status         string `json:"status"`
	SEOScore       *int   `json:"seoScore"`
	A11yScore      *int   `json:"a11yScore"`
	SEOScoreDelta  *int   `json:"seoScoreDelta"`
	A11yScoreDelta *int   `json:"a11yScoreDelta"`
	NewFindings    int    `json:"newFindings"`
}

// maxSummary bounds a list line's summary: a title or an error can quote a
// whole stack.
const maxSummary = 160

// eventSummary is one line saying what the event is, for a type forge knows;
// for any other, the subject's label (or kind and id). Untrusted text is
// reduced to its first line and bounded.
func eventSummary(e platformEvent) string {
	s := knownEventSummary(e)
	if s == "" && e.Subject != nil {
		s = firstNonEmpty(e.Subject.Label, strings.TrimSpace(e.Subject.Kind+" "+e.Subject.ID))
	}
	return summaryLine(s, maxSummary)
}

// eventSummarizers maps each type forge summarizes to its summary. A type
// with no row (or a payload that does not decode) falls back to the subject.
var eventSummarizers = map[string]func(platformEvent) string{
	"release.cut":                  summarizeWith(evReleaseCutSummary),
	"release.promoted":             summarizeWith(evPromotionSummary),
	"release.rolled_back":          summarizeWith(evPromotionSummary),
	"promotion.refused":            summarizeWith(evPromotionRefusedSummary),
	"release.health_verdict":       summarizeWith(evVerdictSummary),
	"gate.recorded":                summarizeWith(evGateSummary),
	"deploy.failed":                summarizeWith(evDeployFailedSummary),
	"preview.created":              summarizeWith(evPreviewSummary),
	"preview.deleted":              summarizeWith(evPreviewSummary),
	"alert.firing":                 summarizeWith(evAlertSummary),
	"alert.resolved":               summarizeWith(evAlertSummary),
	"issue.new":                    summarizeWith(evIssueSummary),
	"issue.regressed":              summarizeWith(evIssueSummary),
	"issue.spiking":                summarizeWith(evIssueSummary),
	"issue.resolved":               summarizeWith(evIssueSummary),
	"issue.assigned":               summarizeWith(evIssueSummary),
	"test_run.recorded":            summarizeWith(evTestRunSummary),
	"test.flake_detected":          summarizeWith(evFlakeSummary),
	"vulnerability.scan_completed": summarizeWith(evScanSummary),
	"sbom.recorded":                summarizeWith(evSbomSummary),
	"site_audit.completed":         summarizeWith(evSiteAuditSummary),
}

func knownEventSummary(e platformEvent) string {
	if f, ok := eventSummarizers[e.Type]; ok {
		return f(e)
	}
	return ""
}

// summarizeWith decodes the event's payload into P for f; "" when there is
// no payload or it does not decode.
func summarizeWith[P any](f func(platformEvent, P) string) func(platformEvent) string {
	return func(e platformEvent) string {
		var p P
		if len(e.Payload) == 0 || json.Unmarshal(e.Payload, &p) != nil {
			return ""
		}
		return f(e, p)
	}
}

func evReleaseCutSummary(e platformEvent, p evReleaseCut) string {
	s := e.version() + " cut"
	if p.GitRef != "" {
		s += " from " + p.GitRef
	}
	return s + countSuffix(len(p.Workloads), "artifact", len(p.Migrations), "migration")
}

func evPromotionSummary(e platformEvent, p evPromotion) string {
	s := e.version() + " promoted"
	if e.Type == "release.rolled_back" {
		s = "rolled back to " + e.version()
	} else if p.FromEnvironment != "" {
		s += " from " + p.FromEnvironment
	}
	if p.PreviousRelease != nil && p.PreviousRelease.Version != "" {
		s += " (was " + p.PreviousRelease.Version + ")"
	}
	if n := len(p.ChangedWorkloads); n > 0 {
		s += fmt.Sprintf("; %d changed", n)
	}
	if n := len(p.Migrations); n > 0 {
		s += fmt.Sprintf(", %d migration(s)", n)
	}
	return s
}

func evPromotionRefusedSummary(e platformEvent, p evPromotionRefused) string {
	s := e.version() + " refused: " + firstNonEmpty(p.ReasonCode, p.Reason)
	if len(p.FailingGates) > 0 {
		s += " (" + strings.Join(p.FailingGates, ", ") + ")"
	}
	return s
}

func evVerdictSummary(e platformEvent, p evVerdict) string {
	s := e.version() + " health verdict: " + p.Verdict
	if p.FailingCount > 0 {
		s += fmt.Sprintf(", %d failing", p.FailingCount)
	}
	return s + parenIf(p.ReasonCode)
}

func evGateSummary(e platformEvent, p evGate) string {
	s := "gate " + p.Gate + " " + p.Result + suffixIf(" on ", e.version())
	if p.Required {
		s += " (required)"
	}
	return s + suffixIf(": ", p.Summary)
}

func evDeployFailedSummary(_ platformEvent, p evDeployFailed) string {
	return "deploy failed in " + firstNonEmpty(p.Phase, "an unknown phase") + suffixIf(": ", p.Error)
}

func evPreviewSummary(e platformEvent, p evPreview) string {
	if e.Type == "preview.deleted" {
		return "preview deleted" + parenIf(p.Reason)
	}
	s := "preview created" + suffixIf(" from ", p.SourceEnvironment)
	if p.PullRequest > 0 {
		s += fmt.Sprintf(" for PR #%d", p.PullRequest)
	} else if p.Branch != "" {
		s += " for " + p.Branch
	}
	return s + suffixIf(" ", p.URL)
}

func evAlertSummary(e platformEvent, p evAlert) string {
	if e.Type == "alert.resolved" {
		return "alert " + p.Rule + " resolved"
	}
	s := strings.TrimSpace(p.Severity+" alert "+p.Rule) + " firing" + suffixIf(": ", p.Summary)
	if p.Silenced {
		s += " (silenced)"
	}
	return s
}

func evIssueSummary(e platformEvent, p evIssue) string {
	var lead string
	switch e.Type {
	case "issue.new":
		lead = "new issue"
	case "issue.regressed":
		lead = "issue regressed" + suffixIf(" in ", p.RegressedIn)
	case "issue.spiking":
		lead = "issue spiking"
		if p.SpikeFactor > 0 {
			lead += fmt.Sprintf(" x%.1f", p.SpikeFactor)
		}
	case "issue.resolved":
		lead = "issue resolved" + suffixIf(" by ", p.ResolvedBy)
	case "issue.assigned":
		lead = "issue assigned" + suffixIf(" to ", p.AssigneeName)
	}
	return lead + suffixIf(": ", p.Title)
}

func evTestRunSummary(_ platformEvent, p evTestRun) string {
	verdict := "passed"
	if p.Failed > 0 {
		verdict = "FAILED"
	}
	s := fmt.Sprintf("%s tests %s: %d passed, %d failed", firstNonEmpty(p.Lane, "test"), verdict, p.Passed, p.Failed)
	if p.Skipped > 0 {
		s += fmt.Sprintf(", %d skipped", p.Skipped)
	}
	if p.Coverage != nil {
		s += fmt.Sprintf("; coverage %.1f%%", *p.Coverage)
		if p.CoverageDelta != nil {
			s += fmt.Sprintf(" (%+.1f)", *p.CoverageDelta)
		}
	}
	if p.PullRequest > 0 {
		return s + fmt.Sprintf(" on PR #%d", p.PullRequest)
	}
	return s + suffixIf(" on ", p.Branch)
}

func evFlakeSummary(_ platformEvent, p evFlake) string {
	s := "flaky test " + firstNonEmpty(p.TestName, p.TestKey)
	if p.Runs > 0 {
		s += fmt.Sprintf(" (%.0f%% of %d runs)", p.FlakeRate*100, p.Runs)
	}
	if p.State == "quarantined" {
		s += ", quarantined"
	}
	return s
}

func evScanSummary(_ platformEvent, p evScan) string {
	s := "scan: nothing new"
	if n := p.NewBySeverity; n != nil {
		s = fmt.Sprintf("scan: new %d critical, %d high, %d medium, %d low", n.Critical, n.High, n.Medium, n.Low)
	}
	if p.NewKEV > 0 {
		s += fmt.Sprintf(" (%d known exploited)", p.NewKEV)
	}
	if p.Resolved > 0 {
		s += fmt.Sprintf(", %d resolved", p.Resolved)
	}
	return s + fmt.Sprintf("; %d open", p.OpenTotal)
}

func evSbomSummary(e platformEvent, p evSBOM) string {
	s := "SBOM recorded for " + firstNonEmpty(p.Artifact, e.version())
	if p.Kind == "source" {
		s = "source SBOM recorded for " + p.Ref + suffixIf("@", shortCommit(p.Commit))
	}
	if p.Components > 0 {
		s += fmt.Sprintf(" (%d components)", p.Components)
	}
	return s
}

func evSiteAuditSummary(e platformEvent, p evSiteAudit) string {
	s := "site audit of " + firstNonEmpty(p.Frontend, e.Workload) + " " + firstNonEmpty(p.Status, "done")
	if p.SEOScore != nil {
		s += fmt.Sprintf(": SEO %d%s", *p.SEOScore, deltaText(p.SEOScoreDelta))
	}
	if p.A11yScore != nil {
		s += fmt.Sprintf(", a11y %d%s", *p.A11yScore, deltaText(p.A11yScoreDelta))
	}
	if p.NewFindings > 0 {
		s += fmt.Sprintf("; %d new finding(s)", p.NewFindings)
	}
	return s
}

func countSuffix(n int, noun string, m int, noun2 string) string {
	var parts []string
	if n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, plural(n, noun, noun+"s")))
	}
	if m > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", m, plural(m, noun2, noun2+"s")))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func deltaText(d *int) string {
	if d == nil || *d == 0 {
		return ""
	}
	return fmt.Sprintf(" (%+d)", *d)
}

func suffixIf(sep, s string) string {
	if s == "" {
		return ""
	}
	return sep + s
}

func parenIf(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

// summaryLine is s's first line (marked "…" when more followed), with tabs as
// spaces, bounded to limit runes.
func summaryLine(s string, limit int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	s = strings.ReplaceAll(s, "\t", " ")
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit-1]) + "…"
	}
	return s
}
