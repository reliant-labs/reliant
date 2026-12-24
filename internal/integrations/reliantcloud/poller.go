// Copyright (c) 2025 Reliant Labs

package reliantcloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	cpcommon "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	"github.com/reliant-labs/reliant/gen/controlplane/services/platform_events/v1/controlplanev1connect"
	vulnv1 "github.com/reliant-labs/reliant/gen/controlplane/services/vulnerability/v1"
	vulnconnect "github.com/reliant-labs/reliant/gen/controlplane/services/vulnerability/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// The reliant_cloud triggers: vulnerability.found, polled from
// ListVulnerabilityEvents, and every platform event type, polled from
// ListPlatformEvents (platform.go). One trigger may follow both (`events:
// [vulnerability.*]`); its stored cursor holds each feed's position.
//
// vulnerability.found:
//
//   - The feed is read per forge project (the rpc requires one), so a
//     trigger following it must match project: a literal (`match: {project:
//     shop}`) or a workflow input (`match: {project: {input: ...}}`). The
//     projects are the union of the two, at most MaxProjects.
//   - The cursor is this package's: a JSON object holding the control
//     plane's opaque cursor per project (and the platform log's, platform.go).
//     Baseline (empty cursor): each project's head_cursor and no items, so
//     enabling a trigger never replays the feed. A project that joins the
//     match later is baselined on the poll that first sees it, alone.
//   - Poll: per project, the events after its cursor, following has_more for
//     at most maxPagesPerProject pages; the rest is read next poll.
//   - A cursor the control plane refuses (InvalidArgument), or a stored
//     cursor this package cannot parse, re-baselines and fires nothing for
//     the gap (PollResult.Gap): never a replay.
//   - Events are grouped per (environment, advisory): one advisory in several
//     packages of one environment is one item, the unit vuln-patch patches.
//     Its id is "<environment id>:<advisory id>", so a re-poll, or the same
//     advisory reported again later for that environment, can never fire it
//     twice (the trigger dedupes "<trigger id>:<item id>").
//   - A 401 or 403 is the token's: revoked, expired, or without the read
//     scope. It is reported as needs-reauth, which pauses the trigger's
//     polling until the connection is replaced.

// ID is the integration id.
const ID = "reliant_cloud"

// EventVulnerabilityFound is the hand-written trigger's event type
// (reliant_cloud/vulnerability.found@1), polled from the vulnerability feed.
const EventVulnerabilityFound = "vulnerability.found"

// deliveredEvents is every event type the poller delivers: vulnerability.found
// and every platform event type the vendored proto declares, the same list
// tools/integrationgen generates the manifest's triggers from. A trigger on a
// type missing here would be refused at activation (triggers.PartialDelivery),
// and its generated description would say it is not delivered yet.
var deliveredEvents = sync.OnceValue(func() []string {
	return append([]string{EventVulnerabilityFound}, platformTypes()...)
})

// DeliversEvent reports whether the poller delivers events of eventType.
func DeliversEvent(eventType string) bool { return slices.Contains(deliveredEvents(), eventType) }

func (p *poller) DeliveredEvents() []string { return slices.Clone(deliveredEvents()) }

// MaxProjects bounds the forge projects one trigger follows.
const MaxProjects = 20

const (
	// pageSize is the page_size of both feeds' reads (each maximum is 500).
	pageSize = 200
	// maxPagesPerProject bounds one poll's pages per project, and the
	// platform log's pages.
	maxPagesPerProject = 10
	// callTimeout bounds one call.
	callTimeout = 30 * time.Second
	// cursorVersion is the stored cursor's format.
	cursorVersion = 1
)

// sender is trigger.sender for every vulnerability.found item: Reliant
// Cloud's rescan, attested by the authenticated answer of the pinned origin.
var sender = core.TriggerSender{
	Kind: core.TriggerSenderKindWebhook, ID: ID, DisplayName: "Reliant Cloud vulnerability rescan", Verified: true,
}

// poller is the Service.
type poller struct {
	baseURL string
	runner  HTTPRunner
}

// New builds the poller over deps.BaseURL and the guarded runner whose client
// every call goes through.
func New(deps Deps) (Service, error) {
	if deps.Runner == nil {
		return nil, errors.New("reliantcloud: poller needs a runner")
	}
	u, err := url.Parse(strings.TrimRight(deps.BaseURL, "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("reliantcloud: base_url %q is not an https URL", deps.BaseURL)
	}
	return &poller{baseURL: u.String(), runner: deps.Runner}, nil
}

// cursorState is the stored cursor.
type cursorState struct {
	V int `json:"v"`
	// P is the vulnerability feed's cursor per forge project.
	P map[string]string `json:"p"`
	// E is the platform event log's cursor; nil until the trigger follows
	// a platform event type (a cursor written before it did has none).
	E *string `json:"e,omitempty"`
}

func (s cursorState) encode() string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func (p *poller) Poll(ctx context.Context, req triggers.PollRequest) (*triggers.PollResult, error) {
	if req.Credential == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "Reliant Cloud needs a connection"}
	}
	vulns := followsVulnerabilities(req.Config)
	platform, followsPlatform := platformQueryFor(req.Config)
	if !vulns && !followsPlatform {
		return nil, fmt.Errorf("the trigger follows no event Reliant Cloud delivers (it delivers %s)", strings.Join(deliveredEvents(), ", "))
	}
	projects := Projects(req.Config)
	if vulns && len(projects) == 0 {
		return nil, errors.New("the trigger names no forge project: match project, e.g. match: {project: shop}")
	}
	hc := p.httpClient(req.Credential)
	vulnClient := vulnconnect.NewVulnerabilityServiceClient(hc, p.baseURL)
	platformClient := controlplanev1connect.NewPlatformEventsServiceClient(hc, p.baseURL)

	var (
		state = cursorState{V: cursorVersion, P: map[string]string{}}
		gaps  []string
	)
	if req.Cursor != "" {
		var stored cursorState
		if err := json.Unmarshal([]byte(req.Cursor), &stored); err != nil || stored.V != cursorVersion || stored.P == nil {
			gaps = append(gaps, "the stored cursor is not one this poller wrote")
			req.Cursor = ""
		} else {
			state = stored
		}
	}
	if req.Cursor == "" {
		// Baseline (or a re-baseline): every followed position's head, no
		// items.
		if vulns {
			for _, project := range projects {
				head, err := p.head(ctx, vulnClient, project)
				if err != nil {
					return nil, err
				}
				state.P[project] = head
			}
		}
		if followsPlatform {
			head, err := p.platformHead(ctx, platformClient, platform)
			if err != nil {
				return nil, err
			}
			state.E = &head
		}
		return &triggers.PollResult{Cursor: state.encode(), Gap: strings.Join(gaps, "; ")}, nil
	}

	next := cursorState{V: cursorVersion, P: map[string]string{}}
	var items []triggers.PollItem
	if vulns {
		var events []*vulnv1.VulnerabilityEvent
		for _, project := range projects {
			cursor, known := state.P[project]
			if !known {
				// A project the match gained since the last poll: its baseline.
				head, err := p.head(ctx, vulnClient, project)
				if err != nil {
					return nil, err
				}
				next.P[project] = head
				continue
			}
			got, at, err := p.after(ctx, vulnClient, project, cursor)
			var ce *connect.Error
			if errors.As(err, &ce) && ce.Code() == connect.CodeInvalidArgument {
				head, herr := p.head(ctx, vulnClient, project)
				if herr != nil {
					return nil, herr
				}
				next.P[project] = head
				gaps = append(gaps, fmt.Sprintf("Reliant Cloud refused project %s's cursor (%s); its events until now were skipped", project, ce.Message()))
				continue
			}
			if err != nil {
				return nil, err
			}
			next.P[project] = at
			events = append(events, got...)
		}
		items = Items(events)
	}
	if followsPlatform {
		got, at, gap, err := p.followPlatform(ctx, platformClient, platform, state.E)
		if err != nil {
			return nil, err
		}
		next.E = &at
		if gap != "" {
			gaps = append(gaps, gap)
		}
		items = append(items, got...)
	}
	return &triggers.PollResult{Cursor: next.encode(), Items: items, Gap: strings.Join(gaps, "; ")}, nil
}

// followsVulnerabilities reports whether a trigger's events select
// vulnerability.found, the vulnerability feed's one type.
func followsVulnerabilities(cfg core.IntegrationConfig) bool {
	return slices.ContainsFunc(cfg.Events, func(p string) bool { return triggers.EventPatternMatches(p, EventVulnerabilityFound) })
}

// Projects is the forge projects a trigger's source follows: its literal
// project match and the values its input-scoped one resolved to, sorted,
// without duplicates, at most MaxProjects.
func Projects(cfg core.IntegrationConfig) []string {
	var out []string
	if p := strings.TrimSpace(cfg.Match["project"]); p != "" {
		out = append(out, p)
	}
	for _, p := range cfg.MatchAny["project"] {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	out = slices.Compact(out)
	return out[:min(len(out), MaxProjects)]
}

// head is a project's newest position.
func (p *poller) head(ctx context.Context, client vulnconnect.VulnerabilityServiceClient, project string) (string, error) {
	resp, err := p.list(ctx, client, &vulnv1.ListVulnerabilityEventsRequest{Project: project, PageSize: 1})
	if err != nil {
		return "", err
	}
	return resp.GetHeadCursor(), nil
}

// after reads a project's events after cursor, at most maxPagesPerProject
// pages, and the cursor to resume from.
func (p *poller) after(ctx context.Context, client vulnconnect.VulnerabilityServiceClient, project, cursor string) ([]*vulnv1.VulnerabilityEvent, string, error) {
	var out []*vulnv1.VulnerabilityEvent
	for range maxPagesPerProject {
		resp, err := p.list(ctx, client, &vulnv1.ListVulnerabilityEventsRequest{Project: project, Cursor: cursor, PageSize: pageSize})
		if err != nil {
			return nil, "", err
		}
		out = append(out, resp.GetEvents()...)
		if resp.GetNextCursor() != "" {
			cursor = resp.GetNextCursor()
		}
		if !resp.GetHasMore() {
			break
		}
	}
	return out, cursor, nil
}

func (p *poller) list(ctx context.Context, client vulnconnect.VulnerabilityServiceClient, req *vulnv1.ListVulnerabilityEventsRequest) (*vulnv1.ListVulnerabilityEventsResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := client.ListVulnerabilityEvents(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, classify(req.GetProject(), err)
	}
	return resp.Msg, nil
}

// classify words a refused vulnerability feed call. A refused token is the
// connection's to fix.
func classify(project string, err error) error {
	var ce *httpaction.CredentialError
	if errors.As(err, &ce) {
		return ce // the credential refused to be sent (host pin, https)
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated, connect.CodePermissionDenied:
		return &httpaction.CredentialError{
			Code:    httpaction.CodeNeedsReauth,
			Message: "Reliant Cloud refused the access token for project " + project + ": reconnect Reliant Cloud with a current token carrying vuln:read",
			Err:     err,
		}
	case connect.CodeUnimplemented:
		return fmt.Errorf("this Reliant Cloud does not serve the vulnerability event feed yet: %w", err)
	}
	return fmt.Errorf("reading project %s's vulnerability events from Reliant Cloud: %w", project, err)
}

// classifyPlatform words a refused platform log call. The log leaves out a
// family the token may not read, so a refusal means the token reads none:
// revoked, expired, or with no read scope at all.
func classifyPlatform(err error) error {
	var ce *httpaction.CredentialError
	if errors.As(err, &ce) {
		return ce
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated, connect.CodePermissionDenied:
		return &httpaction.CredentialError{
			Code:    httpaction.CodeNeedsReauth,
			Message: "Reliant Cloud refused the access token for its platform event log: reconnect Reliant Cloud with a current token carrying the read scope of the events the trigger follows (events:read, or deploy:read, obs:read, tests:read or vuln:read)",
			Err:     err,
		}
	case connect.CodeUnimplemented:
		return fmt.Errorf("this Reliant Cloud does not serve the platform event log yet: %w", err)
	}
	return fmt.Errorf("reading the platform event log from Reliant Cloud: %w", err)
}

// httpClient is the guarded runner's HTTP client for the generated Connect
// clients, every request carrying the connection's credential, and never
// following a redirect (a credential on a redirected request is what the
// host pin exists to prevent).
func (p *poller) httpClient(cred httpaction.Credential) *http.Client {
	base := p.runner.Client()
	return &http.Client{
		Transport:     credentialTransport{base: transportOf(base), cred: cred},
		Timeout:       base.Timeout,
		Jar:           base.Jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func transportOf(c *http.Client) http.RoundTripper {
	if c.Transport != nil {
		return c.Transport
	}
	return http.DefaultTransport
}

// credentialTransport applies the connection's credential to each request;
// Apply refuses a host outside the integration's.
type credentialTransport struct {
	base http.RoundTripper
	cred httpaction.Credential
}

func (t credentialTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	if err := t.cred.Apply(r); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(r)
}

// severityRank orders severities for merging; unknown is its own lowest.
var severityRank = map[string]int{"unknown": 0, "negligible": 1, "low": 2, "medium": 3, "high": 4, "critical": 5}

// Items groups events into one item per (environment, advisory), in the
// order each group's first event came.
func Items(events []*vulnv1.VulnerabilityEvent) []triggers.PollItem {
	type group struct {
		first    *vulnv1.VulnerabilityEvent
		severity string
		kev      bool
		fixable  bool
		fixed    []string
		packages []any
	}
	var order []string
	groups := map[string]*group{}
	for _, e := range events {
		if e.GetEnvironmentId() == "" || e.GetAdvisory().GetId() == "" {
			continue
		}
		key := e.GetEnvironmentId() + ":" + e.GetAdvisory().GetId()
		g, ok := groups[key]
		if !ok {
			g = &group{first: e, severity: "unknown"}
			groups[key] = g
			order = append(order, key)
		}
		if sev := severityName(e.GetAdvisory().GetSeverity()); severityRank[sev] > severityRank[g.severity] {
			g.severity = sev
		}
		g.kev = g.kev || e.GetAdvisory().GetKev()
		fixable := e.GetFixState() == cpcommon.VulnerabilityFixState_VULNERABILITY_FIX_STATE_FIXED && len(e.GetFixedVersions()) > 0
		g.fixable = g.fixable || fixable
		for _, v := range e.GetFixedVersions() {
			if !slices.Contains(g.fixed, v) {
				g.fixed = append(g.fixed, v)
			}
		}
		g.packages = append(g.packages, map[string]any{
			"name": e.GetPackage().GetName(), "version": e.GetPackage().GetVersion(), "purl": e.GetPackage().GetPurl(),
			"fixed_versions": toAny(e.GetFixedVersions()),
		})
	}
	out := make([]triggers.PollItem, 0, len(order))
	for _, key := range order {
		g := groups[key]
		e := g.first
		observed := e.GetObservedAt().AsTime().UTC()
		s := sender
		out = append(out, triggers.PollItem{
			// Unfixable observations cannot consume a fixable delivery's
			// identity, including across the bounded poll's page boundary.
			ID:         fmt.Sprintf("%s:%t", key, g.fixable),
			Type:       EventVulnerabilityFound,
			OccurredAt: observed,
			Attributes: map[string]string{
				"project": e.GetProject(), "environment": e.GetEnvironmentName(), "environment_id": e.GetEnvironmentId(),
				"advisory_id": e.GetAdvisory().GetId(), "severity": g.severity,
				"kev": fmt.Sprint(g.kev), "fixable": fmt.Sprint(g.fixable),
			},
			Data: map[string]any{
				"project": e.GetProject(), "environment": e.GetEnvironmentName(), "environment_id": e.GetEnvironmentId(),
				"release_id": e.GetReleaseId(), "advisory_id": e.GetAdvisory().GetId(), "severity": g.severity,
				"kev": g.kev, "fixable": g.fixable, "fixed_versions": toAny(g.fixed), "packages": g.packages,
				"observed_at": observed.Format(time.RFC3339), "cursor": e.GetCursor(),
			},
			Sender: &s,
		})
	}
	return out
}

func severityName(s cpcommon.VulnerabilitySeverity) string {
	switch s {
	case cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_CRITICAL:
		return "critical"
	case cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH:
		return "high"
	case cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_MEDIUM:
		return "medium"
	case cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_LOW:
		return "low"
	case cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_NEGLIGIBLE:
		return "negligible"
	}
	return "unknown"
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}
