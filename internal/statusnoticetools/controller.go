// Copyright (c) 2025 Reliant Labs
package statusnoticetools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/timestamppb"

	deployv1 "github.com/reliant-labs/reliant/gen/controlplane/services/deploy/v1"
	deployv1connect "github.com/reliant-labs/reliant/gen/controlplane/services/deploy/v1/controlplanev1connect"
	statusv1 "github.com/reliant-labs/reliant/gen/controlplane/services/status/v1"
	statusv1connect "github.com/reliant-labs/reliant/gen/controlplane/services/status/v1/controlplanev1connect"
	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// Controller is tools.StatusNoticeController for the worker: status page
// notices through the control plane's StatusService, with the owner's
// session. Every call is marked as Reliant's server acting for them
// (actingForUserHeader), so the control plane records an agent's draft and
// never takes the call for the person's own.
type Controller struct {
	projects Projects
	envs     environmentLister
	status   statusRPC
	// publisher changes what a page shows: only sendGranted calls it.
	publisher publishingRPC
	// statementSecret signs the statement a granted call carries; "" offers
	// no publishing.
	statementSecret string
	// session is the user's live session token (auth.SessionFor).
	session func(ctx context.Context, userID string) (string, bool)
}

// Projects is how the calling chat's project names its org and forge project.
type Projects interface {
	GetProject(ctx context.Context, id string) (*core.Project, error)
}

// environmentLister lists an org's deploy environments, to name an
// environment by the name a person uses for it.
type environmentLister interface {
	ListEnvironments(context.Context, *connect.Request[deployv1.ListDeployEnvironmentsRequest]) (*connect.Response[deployv1.ListDeployEnvironmentsResponse], error)
}

// statusRPC is StatusService's reads and drafts, and the preview of a card.
// Nothing that makes text or a page public is in it (publishingRPC).
type statusRPC interface {
	PreviewStatusNotice(context.Context, *connect.Request[statusv1.PreviewStatusNoticeRequest]) (*connect.Response[statusv1.PreviewStatusNoticeResponse], error)
	GetStatusPage(context.Context, *connect.Request[statusv1.GetStatusPageRequest]) (*connect.Response[statusv1.GetStatusPageResponse], error)
	ListStatusIncidents(context.Context, *connect.Request[statusv1.ListStatusIncidentsRequest]) (*connect.Response[statusv1.ListStatusIncidentsResponse], error)
	ListStatusMaintenance(context.Context, *connect.Request[statusv1.ListStatusMaintenanceRequest]) (*connect.Response[statusv1.ListStatusMaintenanceResponse], error)
	CreateStatusIncident(context.Context, *connect.Request[statusv1.CreateStatusIncidentRequest]) (*connect.Response[statusv1.CreateStatusIncidentResponse], error)
	ScheduleMaintenance(context.Context, *connect.Request[statusv1.ScheduleMaintenanceRequest]) (*connect.Response[statusv1.ScheduleMaintenanceResponse], error)
	DraftStatusUpdate(context.Context, *connect.Request[statusv1.DraftStatusUpdateRequest]) (*connect.Response[statusv1.DraftStatusUpdateResponse], error)
	DiscardStatusDraft(context.Context, *connect.Request[statusv1.DiscardStatusDraftRequest]) (*connect.Response[statusv1.DiscardStatusDraftResponse], error)
}

// Deps are what a Controller reaches the control plane through.
type Deps struct {
	Projects Projects
	// ControlPlane names the control plane; it must be hosted (the caller
	// decides that there is no controller when self-hosted).
	ControlPlane *configv1.ControlPlaneConfig
	// Session is the user's live session token; nil means auth.SessionFor.
	// forge:optional-dep
	Session func(ctx context.Context, userID string) (string, bool)
}

// New is the controller over the control plane d.ControlPlane names.
func New(d Deps) Service {
	httpClient := observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 30 * time.Second})
	endpoint := controlplane.EndpointFrom(d.ControlPlane)
	base := strings.TrimRight(endpoint.URL, "/")
	session := d.Session
	if session == nil {
		session = auth.SessionFor
	}
	status := statusv1connect.NewStatusServiceClient(httpClient, base)
	return &Controller{
		projects: d.Projects,
		envs:     deployv1connect.NewDeployServiceClient(httpClient, base),
		status:   status,
		session:  session,

		publisher:       status,
		statementSecret: endpoint.InternalServiceSecret,
	}
}

// actingForUserHeader marks a call as made by Reliant's server on a person's
// behalf (an agent's tool call), not by that person.
const (
	actingForUserHeader = "Reliant-Acting-For-User"
	actingForUserAgent  = "agent"
)

// asAgentFor is msg as a request made for the person whose session jwt is.
// Every call this package makes is built by it.
func asAgentFor[T any](jwt string, msg *T) *connect.Request[T] {
	r := connect.NewRequest(msg)
	r.Header().Set("Authorization", "Bearer "+jwt)
	r.Header().Set(actingForUserHeader, actingForUserAgent)
	return r
}

// refusal is err as a *tools.StatusNoticeAPIError when the control plane
// answered with one.
func refusal(err error) error {
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) {
		return err
	}
	return &tools.StatusNoticeAPIError{Code: rpcErr.Code().String(), Reason: rpcErr.Meta().Get(svcerr.ReasonHeader), Message: rpcErr.Message()}
}

// asUserSession is the user's live session token. No live session is the
// user's state to fix, so it is a svcerr user error (as in changetools).
func (c *Controller) asUserSession(ctx context.Context, userID string) (string, error) {
	jwt, ok := c.session(ctx, userID)
	if !ok || strings.TrimSpace(jwt) == "" {
		return "", svcerr.FailedPrecondition(`no live sign-in to act as the user: they can do this in the Reliant app (Observability, "Uptime & Status page"), or, signed in to Reliant, send a message in this chat or answer its question, which hands this run their current sign-in`)
	}
	return strings.TrimSpace(jwt), nil
}

// environment is the id and name of the environment env names: a name of the
// calling chat's project's environments, or one of their ids. A name more
// than one of them has is refused rather than guessed.
func (c *Controller) environment(ctx context.Context, jwt, projectID, env string) (string, string, error) {
	var orgID, forgeProject string
	if c.projects != nil && projectID != "" {
		p, err := c.projects.GetProject(ctx, projectID)
		if err != nil {
			return "", "", fmt.Errorf("could not read the calling chat's project: %w", err)
		}
		if p != nil && p.OrgID != nil {
			orgID = *p.OrgID
		}
		if p != nil && p.ForgeProjectName != nil {
			forgeProject = *p.ForgeProjectName
		}
	}
	if orgID == "" {
		return "", "", errors.New("the calling chat's project belongs to no org, so it has no environments")
	}
	req := &deployv1.ListDeployEnvironmentsRequest{OrgId: &orgID}
	where := "this org"
	if forgeProject != "" {
		req.Project, where = &forgeProject, "project "+forgeProject
	}
	resp, err := c.envs.ListEnvironments(ctx, asAgentFor(jwt, req))
	if connect.CodeOf(err) == connect.CodeUnauthenticated {
		return "", "", refusal(err) // the tool says how to sign in again
	}
	if err != nil {
		// Not a refusal of the notice: nothing was written yet.
		return "", "", fmt.Errorf("could not list the environments: %w", err)
	}
	var named, all []string
	for _, e := range resp.Msg.GetEnvironments() {
		if e.GetId() == env {
			return e.GetId(), e.GetName(), nil
		}
		if e.GetName() == env {
			named = append(named, e.GetId())
		}
		all = append(all, e.GetName())
	}
	switch len(named) {
	case 1:
		return named[0], env, nil
	case 0:
		return "", "", fmt.Errorf("%s has no environment %q (it has: %s)", where, env, strings.Join(all, ", "))
	}
	return "", "", fmt.Errorf("%s has more than one environment named %q: name one by id (%s)", where, env, strings.Join(named, ", "))
}

func (c *Controller) ReadStatusPage(ctx context.Context, userID, projectID string, q tools.StatusPageQuery) (tools.StatusPageView, error) {
	var out tools.StatusPageView
	jwt, err := c.asUserSession(ctx, userID)
	if err != nil {
		return out, err
	}
	envID, envName, err := c.environment(ctx, jwt, projectID, q.Environment)
	if err != nil {
		return out, err
	}
	page, err := c.status.GetStatusPage(ctx, asAgentFor(jwt, &statusv1.GetStatusPageRequest{EnvironmentId: envID}))
	if err != nil {
		return out, refusal(err)
	}
	out = tools.StatusPageView{
		EnvironmentID: envID, EnvironmentName: envName, Title: page.Msg.GetTitle(),
		Visibility: word(page.Msg.GetPublication().GetVisibility(), "STATUS_PAGE_VISIBILITY_"),
		CanDraft:   page.Msg.GetCanDraft(),
		Components: []tools.StatusPageComponent{},
	}
	for _, comp := range page.Msg.GetComponents() {
		out.Components = append(out.Components, tools.StatusPageComponent{ID: comp.GetId(), Name: comp.GetName(), State: word(comp.GetState(), "STATUS_COMPONENT_STATE_")})
	}
	// A cursor continues one list; the other is read only on its own cursor.
	if q.IncidentsPage != "" || q.MaintenancePage == "" {
		incidents, err := c.status.ListStatusIncidents(ctx, asAgentFor(jwt, &statusv1.ListStatusIncidentsRequest{
			EnvironmentId: envID, IncludeResolved: q.IncludePast, PageSize: int32(q.IncidentsSize), PageToken: q.IncidentsPage,
		}))
		if err != nil {
			return tools.StatusPageView{}, refusal(err)
		}
		out.Incidents, out.NextIncidentsPage = []tools.StatusNotice{}, incidents.Msg.GetNextPageToken()
		for _, inc := range incidents.Msg.GetIncidents() {
			out.Incidents = append(out.Incidents, incidentNotice(inc))
		}
	}
	if q.MaintenancePage != "" || q.IncidentsPage == "" {
		windows, err := c.status.ListStatusMaintenance(ctx, asAgentFor(jwt, &statusv1.ListStatusMaintenanceRequest{
			EnvironmentId: envID, IncludePast: q.IncludePast, PageSize: int32(q.MaintenanceSize), PageToken: q.MaintenancePage,
		}))
		if err != nil {
			return tools.StatusPageView{}, refusal(err)
		}
		out.Maintenance, out.NextMaintenancePage = []tools.StatusNotice{}, windows.Msg.GetNextPageToken()
		for _, w := range windows.Msg.GetMaintenance() {
			out.Maintenance = append(out.Maintenance, maintenanceNotice(w))
		}
	}
	return out, nil
}

func (c *Controller) DraftIncident(ctx context.Context, userID, projectID string, in tools.StatusIncidentDraft) (tools.StatusNotice, string, error) {
	var none tools.StatusNotice
	jwt, err := c.asUserSession(ctx, userID)
	if err != nil {
		return none, "", err
	}
	envID, _, err := c.environment(ctx, jwt, projectID, in.Environment)
	if err != nil {
		return none, "", err
	}
	req := &statusv1.CreateStatusIncidentRequest{
		EnvironmentId: envID, Title: in.Title, Body: in.Body, ComponentIds: in.ComponentIDs,
		Impact: statusv1.StatusIncidentImpact(enumValue(statusv1.StatusIncidentImpact_value, "STATUS_INCIDENT_IMPACT_", in.Impact)),
		Status: incidentStatus(in.Status),
	}
	if !in.StartedAt.IsZero() {
		req.StartedAt = timestamppb.New(in.StartedAt)
	}
	resp, err := c.status.CreateStatusIncident(ctx, asAgentFor(jwt, req))
	if err != nil {
		return none, "", refusal(err)
	}
	return incidentNotice(resp.Msg.GetIncident()), resp.Msg.GetUpdateId(), nil
}

func (c *Controller) DraftMaintenance(ctx context.Context, userID, projectID string, in tools.StatusMaintenanceDraft) (tools.StatusNotice, string, error) {
	var none tools.StatusNotice
	jwt, err := c.asUserSession(ctx, userID)
	if err != nil {
		return none, "", err
	}
	envID, _, err := c.environment(ctx, jwt, projectID, in.Environment)
	if err != nil {
		return none, "", err
	}
	resp, err := c.status.ScheduleMaintenance(ctx, asAgentFor(jwt, &statusv1.ScheduleMaintenanceRequest{
		EnvironmentId: envID, Title: in.Title, Body: in.Body, ComponentIds: in.ComponentIDs,
		StartsAt: timestamppb.New(in.StartsAt), EndsAt: timestamppb.New(in.EndsAt), SilenceAlerts: in.SilenceAlerts,
	}))
	if err != nil {
		return none, "", refusal(err)
	}
	return maintenanceNotice(resp.Msg.GetMaintenance()), resp.Msg.GetUpdateId(), nil
}

func (c *Controller) DraftUpdate(ctx context.Context, userID string, in tools.StatusUpdateDraft) (tools.StatusNotice, string, error) {
	var none tools.StatusNotice
	jwt, err := c.asUserSession(ctx, userID)
	if err != nil {
		return none, "", err
	}
	req := &statusv1.DraftStatusUpdateRequest{
		IncidentId: in.IncidentID, MaintenanceId: in.MaintenanceID, ExpectedRevision: in.ExpectedRevision,
		UpdateId: in.UpdateID, Body: in.Body,
	}
	if in.MaintenanceID != "" {
		req.MaintenanceStatus = statusv1.StatusMaintenanceStatus(enumValue(statusv1.StatusMaintenanceStatus_value, "STATUS_MAINTENANCE_STATUS_", in.Status))
	} else {
		req.Status = incidentStatus(in.Status)
	}
	resp, err := c.status.DraftStatusUpdate(ctx, asAgentFor(jwt, req))
	if err != nil {
		return none, "", refusal(err)
	}
	return notice(resp.Msg.GetIncident(), resp.Msg.GetMaintenance()), resp.Msg.GetUpdateId(), nil
}

func (c *Controller) DiscardDraft(ctx context.Context, userID string, ref tools.StatusNoticeRef, updateID string) (tools.StatusNotice, error) {
	var none tools.StatusNotice
	jwt, err := c.asUserSession(ctx, userID)
	if err != nil {
		return none, err
	}
	resp, err := c.status.DiscardStatusDraft(ctx, asAgentFor(jwt, &statusv1.DiscardStatusDraftRequest{
		IncidentId: ref.IncidentID, MaintenanceId: ref.MaintenanceID, ExpectedRevision: ref.ExpectedRevision, UpdateId: updateID,
	}))
	if err != nil {
		return none, refusal(err)
	}
	return notice(resp.Msg.GetIncident(), resp.Msg.GetMaintenance()), nil
}

// notice is whichever of an update rpc's incident and window it answered with.
func notice(inc *statusv1.StatusIncident, w *statusv1.StatusMaintenance) tools.StatusNotice {
	if w != nil {
		return maintenanceNotice(w)
	}
	return incidentNotice(inc)
}

func incidentNotice(i *statusv1.StatusIncident) tools.StatusNotice {
	out := tools.StatusNotice{
		ID: i.GetId(), Title: i.GetTitle(), Revision: i.GetRevision(), Public: i.GetPublic(),
		Status:       word(i.GetStatus(), "STATUS_INCIDENT_STATUS_"),
		Impact:       word(i.GetImpact(), "STATUS_INCIDENT_IMPACT_"),
		ComponentIDs: []string{},
		StartedAt:    stamp(i.GetStartedAt()), ResolvedAt: stamp(i.GetResolvedAt()),
		Updates: noticeUpdates(i.GetUpdates()),
	}
	for _, comp := range i.GetComponents() {
		out.ComponentIDs = append(out.ComponentIDs, comp.GetComponentId())
	}
	return out
}

func maintenanceNotice(w *statusv1.StatusMaintenance) tools.StatusNotice {
	return tools.StatusNotice{
		ID: w.GetId(), Title: w.GetTitle(), Revision: w.GetRevision(), Public: w.GetPublic(),
		Status:       word(w.GetStatus(), "STATUS_MAINTENANCE_STATUS_"),
		ComponentIDs: append([]string{}, w.GetComponentIds()...),
		StartsAt:     stamp(w.GetStartsAt()), EndsAt: stamp(w.GetEndsAt()),
		SilenceAlerts: w.GetSilenceAlerts(), SilenceError: w.GetSilenceError(),
		Updates: noticeUpdates(w.GetUpdates()),
	}
}

// noticeUpdates are a notice's drafts and published updates; discarded drafts
// stay in the control plane's ledger only. A hidden update keeps its id but
// not its text: a person hid it, perhaps because it held a secret.
func noticeUpdates(in []*statusv1.StatusUpdate) []tools.StatusNoticeUpdate {
	in = slices.DeleteFunc(slices.Clone(in), func(u *statusv1.StatusUpdate) bool {
		return u.GetState() == statusv1.StatusUpdateState_STATUS_UPDATE_STATE_DISCARDED
	})
	out := make([]tools.StatusNoticeUpdate, 0, len(in))
	for _, u := range in {
		state, body := word(u.GetState(), "STATUS_UPDATE_STATE_"), u.GetBody()
		if u.GetHiddenAt() != nil {
			state, body = "hidden", ""
		}
		step := word(u.GetStatus(), "STATUS_INCIDENT_STATUS_")
		if u.GetMaintenanceId() != "" {
			step = word(u.GetMaintenanceStatus(), "STATUS_MAINTENANCE_STATUS_")
		}
		out = append(out, tools.StatusNoticeUpdate{ID: u.GetId(), State: state, Status: step, Body: body,
			AuthorKind: u.GetAuthorKind(), PublishedAt: stamp(u.GetPublishedAt())})
	}
	return out
}

// word is a proto enum value as the tool spells it:
// STATUS_INCIDENT_STATUS_MONITORING → monitoring. UNSPECIFIED is "".
func word(v fmt.Stringer, prefix string) string {
	w := strings.ToLower(strings.TrimPrefix(v.String(), prefix))
	if w == "unspecified" {
		return ""
	}
	return w
}

// enumValue is the proto value the tool's word names; "" is UNSPECIFIED. The
// tool has validated the word.
func enumValue(values map[string]int32, prefix, w string) int32 {
	return values[prefix+strings.ToUpper(w)]
}

func incidentStatus(w string) statusv1.StatusIncidentStatus {
	return statusv1.StatusIncidentStatus(enumValue(statusv1.StatusIncidentStatus_value, "STATUS_INCIDENT_STATUS_", w))
}

func stamp(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return t.AsTime().UTC().Format(time.RFC3339)
}
