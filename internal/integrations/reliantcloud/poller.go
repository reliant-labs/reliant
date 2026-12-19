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
	"time"

	"connectrpc.com/connect"

	cpcommon "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	vulnv1 "github.com/reliant-labs/reliant/gen/controlplane/services/vulnerability/v1"
	"github.com/reliant-labs/reliant/gen/controlplane/services/vulnerability/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// The vulnerability.found trigger, polled from ListVulnerabilityEvents.
//
//   - The feed is read per forge project (the rpc requires one), so the
//     trigger's source must match project: a literal (`match: {project:
//     shop}`) or a workflow input (`match: {project: {input: ...}}`). The
//     projects are the union of the two, at most MaxProjects.
//   - The cursor is this package's: a JSON object holding the control
//     plane's opaque cursor per project. Baseline (empty cursor): each
//     project's head_cursor and no items, so enabling a trigger never
//     replays the feed. A project that joins the match later is baselined
//     on the poll that first sees it, alone.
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
//   - A 401 or 403 is the token's: revoked, expired, or without vuln:read.
//     It is reported as needs-reauth, which pauses the trigger's polling
//     until the connection is replaced.

// ID is the integration id.
const ID = "reliant_cloud"

// EventVulnerabilityFound is the one event type the poller emits; it is the
// manifest trigger's (reliant_cloud/vulnerability.found@1) only event.
const EventVulnerabilityFound = "vulnerability.found"

// deliveredEvents is every event type the poller delivers. The manifest
// declares more: each control-plane platform event type is a trigger,
// generated from the vendored platform_events.proto (tools/integrationgen),
// and none of those is delivered until the poller follows
// ListPlatformEvents. Activating a trigger on a type missing here is refused
// (triggers.PartialDelivery), and the generated trigger's description says
// it is not delivered yet.
var deliveredEvents = []string{EventVulnerabilityFound}

// DeliversEvent reports whether the poller delivers events of eventType.
func DeliversEvent(eventType string) bool { return slices.Contains(deliveredEvents, eventType) }

func (p *poller) DeliveredEvents() []string { return slices.Clone(deliveredEvents) }

// MaxProjects bounds the forge projects one trigger follows.
const MaxProjects = 20

const (
	// pageSize is ListVulnerabilityEvents' page_size (its maximum is 500).
	pageSize = 200
	// maxPagesPerProject bounds one poll's pages per project.
	maxPagesPerProject = 10
	// callTimeout bounds one call.
	callTimeout = 30 * time.Second
	// cursorVersion is the stored cursor's format.
	cursorVersion = 1
)

// sender is trigger.sender for every item: Reliant Cloud's rescan, attested by
// the authenticated answer of the pinned origin.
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
	// P is the control plane's cursor per forge project.
	P map[string]string `json:"p"`
}

func (s cursorState) encode() string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func (p *poller) Poll(ctx context.Context, req triggers.PollRequest) (*triggers.PollResult, error) {
	if req.Credential == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "Reliant Cloud needs a connection"}
	}
	projects := Projects(req.Config)
	if len(projects) == 0 {
		return nil, errors.New("the trigger names no forge project: match project, e.g. match: {project: shop}")
	}
	client := p.client(req.Credential)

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
			state.P = stored.P
		}
	}
	if req.Cursor == "" {
		// Baseline (or a re-baseline): every project's head, no items.
		for _, project := range projects {
			head, err := p.head(ctx, client, project)
			if err != nil {
				return nil, err
			}
			state.P[project] = head
		}
		return &triggers.PollResult{Cursor: state.encode(), Gap: strings.Join(gaps, "; ")}, nil
	}

	next := cursorState{V: cursorVersion, P: map[string]string{}}
	var events []*vulnv1.VulnerabilityEvent
	for _, project := range projects {
		cursor, known := state.P[project]
		if !known {
			// A project the match gained since the last poll: its baseline.
			head, err := p.head(ctx, client, project)
			if err != nil {
				return nil, err
			}
			next.P[project] = head
			continue
		}
		got, at, err := p.after(ctx, client, project, cursor)
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() == connect.CodeInvalidArgument {
			head, herr := p.head(ctx, client, project)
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
	return &triggers.PollResult{Cursor: next.encode(), Items: Items(events), Gap: strings.Join(gaps, "; ")}, nil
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
func (p *poller) head(ctx context.Context, client controlplanev1connect.VulnerabilityServiceClient, project string) (string, error) {
	resp, err := p.list(ctx, client, &vulnv1.ListVulnerabilityEventsRequest{Project: project, PageSize: 1})
	if err != nil {
		return "", err
	}
	return resp.GetHeadCursor(), nil
}

// after reads a project's events after cursor, at most maxPagesPerProject
// pages, and the cursor to resume from.
func (p *poller) after(ctx context.Context, client controlplanev1connect.VulnerabilityServiceClient, project, cursor string) ([]*vulnv1.VulnerabilityEvent, string, error) {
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

func (p *poller) list(ctx context.Context, client controlplanev1connect.VulnerabilityServiceClient, req *vulnv1.ListVulnerabilityEventsRequest) (*vulnv1.ListVulnerabilityEventsResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := client.ListVulnerabilityEvents(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, classify(req.GetProject(), err)
	}
	return resp.Msg, nil
}

// classify words a refused call. A refused token is the connection's to fix.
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

// client is the generated Connect client over the guarded runner's HTTP
// client, every request carrying the connection's credential, and never
// following a redirect (a credential on a redirected request is what the
// host pin exists to prevent).
func (p *poller) client(cred httpaction.Credential) controlplanev1connect.VulnerabilityServiceClient {
	base := p.runner.Client()
	hc := &http.Client{
		Transport:     credentialTransport{base: transportOf(base), cred: cred},
		Timeout:       base.Timeout,
		Jar:           base.Jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return controlplanev1connect.NewVulnerabilityServiceClient(hc, p.baseURL)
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
