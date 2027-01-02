// Copyright (c) 2025 Reliant Labs
package statusnoticetools

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	cpv1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	deployv1 "github.com/reliant-labs/reliant/gen/controlplane/services/deploy/v1"
	deployv1connect "github.com/reliant-labs/reliant/gen/controlplane/services/deploy/v1/controlplanev1connect"
	statusv1 "github.com/reliant-labs/reliant/gen/controlplane/services/status/v1"
	statusv1connect "github.com/reliant-labs/reliant/gen/controlplane/services/status/v1/controlplanev1connect"
	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// cp is the control plane's StatusService and DeployService: it records every
// request it gets, its headers included, and refuses with err when set.
type cp struct {
	statusv1connect.UnimplementedStatusServiceHandler
	deployv1connect.UnimplementedDeployServiceHandler

	mu      sync.Mutex
	paths   []string
	headers []http.Header
	asked   []any
	err     error
	// The cursors the two lists answer with.
	nextIncidents, nextWindows string
}

func (f *cp) take(msg any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, msg)
	return f.err
}

// refuse is a Connect refusal with the reason header the control plane sets.
func refuse(code connect.Code, reason, message string) error {
	err := connect.NewError(code, errors.New(message))
	if reason != "" {
		err.Meta().Set(svcerr.ReasonHeader, reason)
	}
	return err
}

func (f *cp) ListEnvironments(_ context.Context, r *connect.Request[deployv1.ListDeployEnvironmentsRequest]) (*connect.Response[deployv1.ListDeployEnvironmentsResponse], error) {
	f.mu.Lock()
	f.asked = append(f.asked, r.Msg)
	f.mu.Unlock()
	return connect.NewResponse(&deployv1.ListDeployEnvironmentsResponse{Environments: []*cpv1.DeployEnvironment{
		{Id: "env-prod", Name: "prod"}, {Id: "env-staging", Name: "staging"},
	}}), nil
}

func incident(revision int64) *statusv1.StatusIncident {
	return &statusv1.StatusIncident{
		Id: "si_1", Title: "API errors", Revision: revision, Impact: statusv1.StatusIncidentImpact_STATUS_INCIDENT_IMPACT_MAJOR,
		Components: []*statusv1.StatusIncidentComponent{{ComponentId: "api"}},
		Updates: []*statusv1.StatusUpdate{
			{Id: "su_old", IncidentId: "si_1", State: statusv1.StatusUpdateState_STATUS_UPDATE_STATE_DISCARDED, Body: "thrown away"},
			{Id: "su_1", IncidentId: "si_1", State: statusv1.StatusUpdateState_STATUS_UPDATE_STATE_DRAFT,
				Status: statusv1.StatusIncidentStatus_STATUS_INCIDENT_STATUS_INVESTIGATING, Body: "Looking into it.", AuthorKind: "agent"},
			{Id: "su_hidden", IncidentId: "si_1", State: statusv1.StatusUpdateState_STATUS_UPDATE_STATE_PUBLISHED,
				HiddenAt: timestamppb.Now(), Body: "leaked token"},
		},
	}
}

func window(revision int64) *statusv1.StatusMaintenance {
	return &statusv1.StatusMaintenance{
		Id: "sm_1", Title: "Database upgrade", Revision: revision, ComponentIds: []string{"api"},
		StartsAt: timestamppb.New(time.Date(2027, 3, 1, 22, 0, 0, 0, time.UTC)),
		Status:   statusv1.StatusMaintenanceStatus_STATUS_MAINTENANCE_STATUS_SCHEDULED,
		Updates: []*statusv1.StatusUpdate{{Id: "su_w", MaintenanceId: "sm_1", State: statusv1.StatusUpdateState_STATUS_UPDATE_STATE_DRAFT,
			MaintenanceStatus: statusv1.StatusMaintenanceStatus_STATUS_MAINTENANCE_STATUS_SCHEDULED, Body: "Writes pause."}},
	}
}

func (f *cp) GetStatusPage(_ context.Context, r *connect.Request[statusv1.GetStatusPageRequest]) (*connect.Response[statusv1.GetStatusPageResponse], error) {
	if err := f.take(r.Msg); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.GetStatusPageResponse{
		Title: "Shop status", CanDraft: true,
		Components: []*statusv1.StatusPageComponent{{Id: "api", Name: "API", State: statusv1.StatusComponentState_STATUS_COMPONENT_STATE_DEGRADED}},
	}), nil
}

func (f *cp) ListStatusIncidents(_ context.Context, r *connect.Request[statusv1.ListStatusIncidentsRequest]) (*connect.Response[statusv1.ListStatusIncidentsResponse], error) {
	if err := f.take(r.Msg); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.ListStatusIncidentsResponse{Incidents: []*statusv1.StatusIncident{incident(4)}, NextPageToken: f.nextIncidents}), nil
}

func (f *cp) ListStatusMaintenance(_ context.Context, r *connect.Request[statusv1.ListStatusMaintenanceRequest]) (*connect.Response[statusv1.ListStatusMaintenanceResponse], error) {
	if err := f.take(r.Msg); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.ListStatusMaintenanceResponse{Maintenance: []*statusv1.StatusMaintenance{window(2)}, NextPageToken: f.nextWindows}), nil
}

func (f *cp) CreateStatusIncident(_ context.Context, r *connect.Request[statusv1.CreateStatusIncidentRequest]) (*connect.Response[statusv1.CreateStatusIncidentResponse], error) {
	if err := f.take(r.Msg); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.CreateStatusIncidentResponse{Incident: incident(1), UpdateId: "su_1"}), nil
}

func (f *cp) ScheduleMaintenance(_ context.Context, r *connect.Request[statusv1.ScheduleMaintenanceRequest]) (*connect.Response[statusv1.ScheduleMaintenanceResponse], error) {
	if err := f.take(r.Msg); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.ScheduleMaintenanceResponse{Maintenance: window(1), UpdateId: "su_w"}), nil
}

func (f *cp) DraftStatusUpdate(_ context.Context, r *connect.Request[statusv1.DraftStatusUpdateRequest]) (*connect.Response[statusv1.DraftStatusUpdateResponse], error) {
	if err := f.take(r.Msg); err != nil {
		return nil, err
	}
	resp := &statusv1.DraftStatusUpdateResponse{UpdateId: "su_2"}
	if r.Msg.GetMaintenanceId() != "" {
		resp.Maintenance = window(3)
	} else {
		resp.Incident = incident(5)
	}
	return connect.NewResponse(resp), nil
}

func (f *cp) DiscardStatusDraft(_ context.Context, r *connect.Request[statusv1.DiscardStatusDraftRequest]) (*connect.Response[statusv1.DiscardStatusDraftResponse], error) {
	if err := f.take(r.Msg); err != nil {
		return nil, err
	}
	resp := &statusv1.DiscardStatusDraftResponse{}
	if r.Msg.GetMaintenanceId() != "" {
		resp.Maintenance = window(3)
	} else {
		resp.Incident = incident(5)
	}
	return connect.NewResponse(resp), nil
}

type fakeProjects struct{}

func (fakeProjects) GetProject(context.Context, string) (*core.Project, error) {
	org, forgeName := "org-1", "shop"
	return &core.Project{OrgID: &org, ForgeProjectName: &forgeName}, nil
}

type fakeChats struct{}

func (fakeChats) GetChat(context.Context, string) (*core.Chat, error) {
	return &core.Chat{UserID: "owner", ProjectID: "proj"}, nil
}

// serve starts f and returns the tool over a real Controller that calls it,
// with session as the user's live sign-in ("" for none).
func serve(t *testing.T, f *cp, session string) tools.Tool {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(statusv1connect.NewStatusServiceHandler(f))
	mux.Handle(deployv1connect.NewDeployServiceHandler(f))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths, f.headers = append(f.paths, r.URL.Path), append(f.headers, r.Header.Clone())
		f.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	controller := New(Deps{
		Projects:     fakeProjects{},
		ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL},
		Session:      func(context.Context, string) (string, bool) { return session, session != "" },
	})
	return tools.NewManageStatusNoticeTool(fakeChats{}, controller)
}

func run(t *testing.T, tool tools.Tool, input string) tools.ToolResponse {
	t.Helper()
	resp, err := tool.Run(rctx.NewToolContext(context.Background(), "chat", "thread", nil, nil),
		tools.ToolCall{ID: "call", Name: tools.ToolManageStatusNotice, Input: input})
	require.NoError(t, err)
	return resp
}

// everyAction is one valid call per action, an incident's and a window's.
var everyAction = []string{
	`{"action":"list","environment":"prod","include_past":true}`,
	`{"action":"draft_incident","environment":"prod","title":"API errors","impact":"major","status":"identified","component_ids":["api"],"body":"Looking into it.","started_at":"2027-03-01T21:00:00Z"}`,
	`{"action":"draft_maintenance","environment":"env-staging","title":"Database upgrade","component_ids":["api"],"starts_at":"2027-03-01T22:00:00Z","ends_at":"2027-03-01T23:00:00Z","body":"Writes pause.","silence_alerts":true}`,
	`{"action":"draft_update","incident_id":"si_1","expected_revision":4,"status":"monitoring","body":"Fixed."}`,
	`{"action":"draft_update","maintenance_id":"sm_1","update_id":"su_w","expected_revision":2,"status":"scheduled","body":"Writes pause."}`,
	`{"action":"discard_draft","incident_id":"si_1","update_id":"su_1","expected_revision":4}`,
	`{"action":"discard_draft","maintenance_id":"sm_1","update_id":"su_w","expected_revision":2}`,
}

// last is the newest request of type M the control plane got.
func last[M any](t *testing.T, f *cp) M {
	t.Helper()
	for _, m := range slices.Backward(f.asked) {
		if msg, ok := m.(M); ok {
			return msg
		}
	}
	var none M
	require.Failf(t, "no request", "no %T reached the control plane", none)
	return none
}

func TestListShowsComponentsAndNoticesWithTheirDrafts(t *testing.T) {
	f := &cp{}
	resp := run(t, serve(t, f, "user-jwt"), everyAction[0])
	require.False(t, resp.IsError, resp.Content)
	for _, want := range []string{
		`"environment_id":"env-prod"`, `"environment_name":"prod"`, `"title":"Shop status"`, `"can_draft":true`,
		`{"id":"api","name":"API","state":"degraded"}`,
		`"id":"si_1","title":"API errors","revision":4,"public":false,"impact":"major","component_ids":["api"]`,
		`{"id":"su_1","state":"draft","status":"investigating","body":"Looking into it.","author_kind":"agent"}`,
		`"id":"sm_1","title":"Database upgrade","revision":2`, `"starts_at":"2027-03-01T22:00:00Z"`,
		`{"id":"su_w","state":"draft","status":"scheduled","body":"Writes pause."}`,
	} {
		assert.Contains(t, resp.Content, want)
	}
	assert.NotContains(t, resp.Content, "thrown away", "a discarded draft is not listed")
	assert.Contains(t, resp.Content, `{"id":"su_hidden","state":"hidden"}`)
	assert.NotContains(t, resp.Content, "leaked token", "a hidden update's text is not repeated")
	require.True(t, last[*statusv1.ListStatusIncidentsRequest](t, f).GetIncludeResolved())
	require.True(t, last[*statusv1.ListStatusMaintenanceRequest](t, f).GetIncludePast())
	require.Equal(t, "shop", last[*deployv1.ListDeployEnvironmentsRequest](t, f).GetProject(), "a name is resolved within the chat's project")
}

// The control plane's cursors reach the model, and go back unchanged to the
// list they came from and to no other.
func TestListHandsCursorsThrough(t *testing.T) {
	f := &cp{nextIncidents: "inc-2", nextWindows: "win-2"}
	tool := serve(t, f, "user-jwt")
	resp := run(t, tool, everyAction[0])
	require.Contains(t, resp.Content, `"next_incidents_page":"inc-2"`)
	require.Contains(t, resp.Content, `"next_maintenance_page":"win-2"`)

	f.asked, f.nextIncidents = nil, ""
	resp = run(t, tool, `{"action":"list","environment":"prod","include_past":true,"incidents_page":"inc-2"}`)
	require.False(t, resp.IsError, resp.Content)
	require.NotContains(t, resp.Content, "next_incidents_page")
	asked := last[*statusv1.ListStatusIncidentsRequest](t, f)
	require.Equal(t, "inc-2", asked.GetPageToken())
	require.True(t, asked.GetIncludeResolved())
	for _, m := range f.asked {
		_, other := m.(*statusv1.ListStatusMaintenanceRequest)
		require.False(t, other, "a cursor continues its own list only")
	}

	f.asked = nil
	resp = run(t, tool, `{"action":"list","environment":"prod","maintenance_page":"win-2"}`)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "win-2", last[*statusv1.ListStatusMaintenanceRequest](t, f).GetPageToken())
	for _, m := range f.asked {
		_, other := m.(*statusv1.ListStatusIncidentsRequest)
		require.False(t, other, "a cursor continues its own list only")
	}
}

// After a draft the result says it is a draft, that nothing in it is public
// and where a person publishes it.
func TestEachDraftSendsItsRequestAndSaysNothingIsPublic(t *testing.T) {
	const where = `It is a draft: nothing in it is public. A person publishes it in the Reliant app: Observability, "Uptime & Status page".`
	f := &cp{}
	tool := serve(t, f, "user-jwt")

	resp := run(t, tool, everyAction[1])
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, `Drafted incident "API errors" (id si_1, revision 1), update su_1. `+where, resp.Content)
	created := last[*statusv1.CreateStatusIncidentRequest](t, f)
	require.Equal(t, "env-prod", created.GetEnvironmentId())
	require.Equal(t, statusv1.StatusIncidentImpact_STATUS_INCIDENT_IMPACT_MAJOR, created.GetImpact())
	require.Equal(t, statusv1.StatusIncidentStatus_STATUS_INCIDENT_STATUS_IDENTIFIED, created.GetStatus())
	require.Equal(t, []string{"api"}, created.GetComponentIds())
	require.Equal(t, "2027-03-01T21:00:00Z", stamp(created.GetStartedAt()))

	resp = run(t, tool, everyAction[2])
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, `Drafted maintenance window "Database upgrade" (id sm_1, revision 1), update su_w. `+where+
		" No alerts are silenced yet: they are silenced only once a person publishes the window.", resp.Content)
	scheduled := last[*statusv1.ScheduleMaintenanceRequest](t, f)
	require.Equal(t, "env-staging", scheduled.GetEnvironmentId())
	require.True(t, scheduled.GetSilenceAlerts())
	require.Equal(t, "2027-03-01T22:00:00Z", stamp(scheduled.GetStartsAt()))
	require.Equal(t, "2027-03-01T23:00:00Z", stamp(scheduled.GetEndsAt()))

	resp = run(t, tool, everyAction[3])
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, `Drafted an update of "API errors" (id si_1, revision 5), update su_2. `+where, resp.Content)
	update := last[*statusv1.DraftStatusUpdateRequest](t, f)
	require.Equal(t, int64(4), update.GetExpectedRevision())
	require.Equal(t, statusv1.StatusIncidentStatus_STATUS_INCIDENT_STATUS_MONITORING, update.GetStatus())
	require.Zero(t, update.GetMaintenanceStatus())
	require.Empty(t, update.GetUpdateId())

	resp = run(t, tool, everyAction[4])
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, `Edited a draft update of "Database upgrade" (id sm_1, revision 3)`)
	require.Contains(t, resp.Content, where)
	update = last[*statusv1.DraftStatusUpdateRequest](t, f)
	require.Equal(t, "su_w", update.GetUpdateId())
	require.Equal(t, statusv1.StatusMaintenanceStatus_STATUS_MAINTENANCE_STATUS_SCHEDULED, update.GetMaintenanceStatus())
	require.Zero(t, update.GetStatus())
}

func TestDiscardDraftNamesTheRevision(t *testing.T) {
	for input, want := range map[string]string{
		everyAction[5]: `Discarded draft update su_1 of "API errors" (id si_1, revision 5).`,
		everyAction[6]: `Discarded draft update su_w of "Database upgrade" (id sm_1, revision 3).`,
	} {
		f := &cp{}
		resp := run(t, serve(t, f, "user-jwt"), input)
		require.False(t, resp.IsError, resp.Content)
		require.Contains(t, resp.Content, want)
		require.Positive(t, last[*statusv1.DiscardStatusDraftRequest](t, f).GetExpectedRevision())
	}
}

// Without the header the control plane would take the agent for the person, so
// every rpc the tool makes, the environment lookup included, carries it.
func TestEveryRPCIsMarkedAsActingForTheUser(t *testing.T) {
	f := &cp{}
	tool := serve(t, f, "user-jwt")
	for _, input := range everyAction {
		resp := run(t, tool, input)
		require.False(t, resp.IsError, resp.Content)
	}
	// The seven StatusService rpcs the tool makes, and the environment list.
	distinct := slices.Compact(slices.Sorted(slices.Values(f.paths)))
	require.Len(t, distinct, 8, distinct)
	for i, h := range f.headers {
		assert.Equal(t, "agent", h.Get("Reliant-Acting-For-User"), f.paths[i])
		assert.Equal(t, "Bearer user-jwt", h.Get("Authorization"), f.paths[i])
	}
}

// The tool reads and drafts. Publishing, hiding, overrides and changing or
// cancelling a window are out of its reach: its client has no such method and
// no call it makes, asked for or not, lands on one.
func TestPublishingRPCsAreUnreachable(t *testing.T) {
	var methods []string
	for i := range reflect.TypeOf((*statusRPC)(nil)).Elem().NumMethod() {
		methods = append(methods, reflect.TypeOf((*statusRPC)(nil)).Elem().Method(i).Name)
	}
	allowed := []string{"CreateStatusIncident", "DiscardStatusDraft", "DraftStatusUpdate", "GetStatusPage",
		"ListStatusIncidents", "ListStatusMaintenance", "ScheduleMaintenance"}
	require.ElementsMatch(t, allowed, methods)

	f := &cp{}
	tool := serve(t, f, "user-jwt")
	for _, input := range everyAction {
		run(t, tool, input)
	}
	for _, action := range []string{"publish", "publish_update", "publish_status_update", "hide_update", "set_component_override",
		"cancel_maintenance", "update_maintenance", "publish_status_page", "unpublish_status_page"} {
		resp := run(t, tool, `{"action":"`+action+`","incident_id":"si_1","update_id":"su_1","expected_revision":1}`)
		assert.True(t, resp.IsError, action)
		assert.Contains(t, resp.Content, "does not equal any of", action)
	}
	got := map[string]bool{}
	for _, path := range f.paths {
		if name, ok := strings.CutPrefix(path, "/controlplane.v1.StatusService/"); ok {
			got[name] = true
			continue
		}
		require.Equal(t, deployv1connect.DeployServiceListEnvironmentsProcedure, path)
	}
	for name := range got {
		assert.Contains(t, allowed, name)
	}
	require.Len(t, got, len(allowed))
}

// Every action is refused with a reason the model can act on, and says nothing
// changed.
func TestRefusalsSayWhatToDo(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		input string
		want  []string
	}{
		{"revision conflict", refuse(connect.CodeFailedPrecondition, "status_revision_conflict", "stale"), everyAction[3],
			[]string{"status_revision_conflict", "Run action=list again", "Nothing changed."}},
		{"revision conflict on discard", refuse(connect.CodeFailedPrecondition, "status_revision_conflict", "stale"), everyAction[6],
			[]string{"status_revision_conflict", "Nothing changed."}},
		{"missing permission", refuse(connect.CodePermissionDenied, "scope_missing", "you do not hold the status:write permission for this environment"), everyAction[1],
			[]string{"scope_missing", "you do not hold the status:write permission", "Nothing changed."}},
		{"no status page", refuse(connect.CodeNotFound, "status_page_not_declared", "this environment declares no status page"), everyAction[0],
			[]string{"status_page_not_declared", "forge.StatusPage"}},
		{"no status page on draft", refuse(connect.CodeNotFound, "status_page_not_declared", "none"), everyAction[2],
			[]string{"status_page_not_declared", "Nothing changed."}},
		{"unknown component", refuse(connect.CodeInvalidArgument, "component_not_declared", "no such component"), everyAction[1],
			[]string{"action=list shows the ids"}},
		{"old control plane", refuse(connect.CodeUnimplemented, "", "404"), everyAction[0], []string{"no status pages yet"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := run(t, serve(t, &cp{err: tc.err}, "user-jwt"), tc.input)
			require.True(t, resp.IsError, resp.Content)
			for _, want := range tc.want {
				assert.Contains(t, resp.Content, want)
			}
		})
	}
}

// A write whose answer was lost may have happened, so the model is told to
// look before it drafts the same notice again.
func TestALostAnswerToAWriteDoesNotClaimNothingChanged(t *testing.T) {
	for _, input := range everyAction[1:] {
		resp := run(t, serve(t, &cp{err: refuse(connect.CodeUnavailable, "", "connection reset")}, "user-jwt"), input)
		require.True(t, resp.IsError, resp.Content)
		assert.Contains(t, resp.Content, "may or may not have been saved: run action=list, every page of it,")
		assert.NotContains(t, resp.Content, "Nothing changed")
	}
}

// With no live sign-in nothing is called, and the error is the user's to fix,
// not a fault of ours.
func TestNoSessionCallsNothing(t *testing.T) {
	f := &cp{}
	tool := serve(t, f, "")
	for _, input := range everyAction {
		resp := run(t, tool, input)
		require.True(t, resp.IsError, input)
		require.Contains(t, resp.Content, "no live sign-in", input)
	}
	require.Empty(t, f.paths)

	c := &Controller{session: func(context.Context, string) (string, bool) { return "", false }}
	_, err := c.ReadStatusPage(context.Background(), "owner", "proj", tools.StatusPageQuery{Environment: "prod"})
	require.Equal(t, svcerr.ClassUser, svcerr.Classify(err))
}

func TestAnUnknownEnvironmentNamesTheProjectsOwn(t *testing.T) {
	f := &cp{}
	resp := run(t, serve(t, f, "user-jwt"), `{"action":"list","environment":"qa"}`)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, `project shop has no environment "qa" (it has: prod, staging)`)
	require.Len(t, f.paths, 1, "no status rpc for an environment that does not exist")
}
