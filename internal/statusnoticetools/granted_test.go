// Copyright (c) 2025 Reliant Labs
package statusnoticetools

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	statusv1 "github.com/reliant-labs/reliant/gen/controlplane/services/status/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

const noticeSecret = "internal-service-secret-for-status-notice-tool-tests"

// previewContent is a window as the control plane describes it, its
// components in the order given.
func previewContent(componentIDs ...string) *statusv1.StatusNoticeContent {
	out := &statusv1.StatusNoticeContent{
		EnvironmentId: "env-prod", PageTitle: "Shop status", PagePublic: true, PageUrl: "https://status.example.com",
		Title: "Database upgrade", Body: "Writes pause.",
	}
	for _, id := range componentIDs {
		out.Components = append(out.Components, &statusv1.StatusNoticeComponent{Id: id, Name: strings.ToUpper(id)})
	}
	return out
}

func (f *cp) PreviewStatusNotice(_ context.Context, r *connect.Request[statusv1.PreviewStatusNoticeRequest]) (*connect.Response[statusv1.PreviewStatusNoticeResponse], error) {
	if err := f.take(r.Msg); err != nil {
		return nil, err
	}
	content := f.content
	if content == nil {
		content = previewContent("web", "api")
	}
	return connect.NewResponse(&statusv1.PreviewStatusNoticeResponse{
		Content: content, ExpectedRevision: r.Msg.GetExpectedRevision(), Grantable: len(f.hidden) == 0, HiddenCharacters: f.hidden,
	}), nil
}

func (f *cp) granted(msg any, statement string) error {
	f.mu.Lock()
	f.statements = append(f.statements, statement)
	f.mu.Unlock()
	return f.take(msg)
}

func (f *cp) PublishStatusUpdate(_ context.Context, r *connect.Request[statusv1.PublishStatusUpdateRequest]) (*connect.Response[statusv1.PublishStatusUpdateResponse], error) {
	if err := f.granted(r.Msg, r.Header().Get(auth.StatusNoticeRunHeader)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.PublishStatusUpdateResponse{Incident: incident(5)}), nil
}

func (f *cp) HideStatusUpdate(_ context.Context, r *connect.Request[statusv1.HideStatusUpdateRequest]) (*connect.Response[statusv1.HideStatusUpdateResponse], error) {
	if err := f.granted(r.Msg, r.Header().Get(auth.StatusNoticeRunHeader)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.HideStatusUpdateResponse{Incident: incident(5)}), nil
}

func (f *cp) CancelMaintenance(_ context.Context, r *connect.Request[statusv1.CancelMaintenanceRequest]) (*connect.Response[statusv1.CancelMaintenanceResponse], error) {
	if err := f.granted(r.Msg, r.Header().Get(auth.StatusNoticeRunHeader)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.CancelMaintenanceResponse{Maintenance: window(3)}), nil
}

func (f *cp) UpdateMaintenance(_ context.Context, r *connect.Request[statusv1.UpdateMaintenanceRequest]) (*connect.Response[statusv1.UpdateMaintenanceResponse], error) {
	if err := f.granted(r.Msg, r.Header().Get(auth.StatusNoticeRunHeader)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&statusv1.UpdateMaintenanceResponse{Maintenance: window(3)}), nil
}

func noticeControlPlane() *cp {
	return &cp{features: []string{"status_notice_grants", featureStatusNoticePermission}}
}

func noticeController(t *testing.T, f *cp) tools.StatusNoticeController {
	t.Helper()
	return controllerOver(t, f, "user-jwt", noticeSecret)
}

var ends = time.Date(2027, 3, 1, 23, 30, 0, 500_000_000, time.UTC)

func changes() map[string]tools.StatusNoticeChange {
	no := false
	incidentRef := tools.StatusNoticeRef{IncidentID: "si_1", ExpectedRevision: 4}
	windowRef := tools.StatusNoticeRef{MaintenanceID: "sm_1", ExpectedRevision: 2}
	return map[string]tools.StatusNoticeChange{
		"publish": {Environment: "prod", Action: "publish", StatusNoticeRef: incidentRef, UpdateID: "su_2"},
		"hide":    {Environment: "prod", Action: "hide", StatusNoticeRef: incidentRef, UpdateID: "su_2", Reason: "wrong component"},
		"cancel":  {Environment: "prod", Action: "cancel", StatusNoticeRef: windowRef},
		"change": {Environment: "prod", Action: "change", StatusNoticeRef: windowRef, Title: "DB <move> & café",
			EndsAt: ends, ComponentIDs: []string{"web", "api"}, SilenceAlerts: &no},
	}
}

// statementClaims verifies a statement as the control plane does.
func statementClaims(t *testing.T, statement string) jwt.MapClaims {
	t.Helper()
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(statement, claims, func(*jwt.Token) (any, error) { return []byte(noticeSecret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithSubject("status-notice-run"), jwt.WithExpirationRequired())
	require.NoError(t, err)
	return claims
}

// Each action sends exactly its rpc, with the grant, as an agent acting for
// the person, and a statement of the server's chat and run over that request.
// A publish sends no body.
func TestEachGrantedActionSendsItsRequestAndStatement(t *testing.T) {
	grantID, stamp := "grant-1", "2027-03-01T23:30:00.5Z"
	title, no := "DB <move> & café", false
	rpc := func(name string) string { return "/controlplane.v1.StatusService/" + name }
	want := map[string]struct {
		sent proto.Message
		call auth.StatusNoticeCall
	}{
		"publish": {
			&statusv1.PublishStatusUpdateRequest{IncidentId: "si_1", ExpectedRevision: 4, UpdateId: "su_2", GrantId: grantID},
			auth.StatusNoticeCall{RPC: rpc("PublishStatusUpdate"), IncidentID: "si_1", ExpectedRevision: 4, UpdateID: "su_2", GrantID: grantID},
		},
		"hide": {
			&statusv1.HideStatusUpdateRequest{IncidentId: "si_1", ExpectedRevision: 4, UpdateId: "su_2", Reason: "wrong component", GrantId: grantID},
			auth.StatusNoticeCall{RPC: rpc("HideStatusUpdate"), IncidentID: "si_1", ExpectedRevision: 4, UpdateID: "su_2", Reason: "wrong component", GrantID: grantID},
		},
		"cancel": {
			&statusv1.CancelMaintenanceRequest{MaintenanceId: "sm_1", ExpectedRevision: 2, GrantId: grantID},
			auth.StatusNoticeCall{RPC: rpc("CancelMaintenance"), MaintenanceID: "sm_1", ExpectedRevision: 2, GrantID: grantID},
		},
		"change": {
			&statusv1.UpdateMaintenanceRequest{MaintenanceId: "sm_1", ExpectedRevision: 2, Title: &title, EndsAt: timestamppb.New(ends),
				ComponentIds: []string{"web", "api"}, SilenceAlerts: &no, GrantId: grantID},
			auth.StatusNoticeCall{RPC: rpc("UpdateMaintenance"), MaintenanceID: "sm_1", ExpectedRevision: 2, Title: &title, EndsAt: &stamp,
				ComponentIDs: []string{"web", "api"}, SilenceAlerts: &no, GrantID: grantID},
		},
	}
	for action, change := range changes() {
		f := noticeControlPlane()
		controller := noticeController(t, f)
		preview, err := controller.PreviewStatusNotice(context.Background(), "owner", "proj", change)
		require.NoError(t, err, action)
		_, err = controller.ApplyStatusNotice(context.Background(), "owner", tools.StatusNoticeGranted{
			OrgID: preview.OrgID, GrantRequestJSON: preview.GrantRequestJSON, GrantID: grantID, ChatID: "root-chat", RunID: "root-run",
		})
		require.NoError(t, err, action)

		sent := f.asked[len(f.asked)-1].(proto.Message)
		assert.True(t, proto.Equal(want[action].sent, sent), "%s sent %v", action, sent)
		require.Len(t, f.statements, 1, action)
		claims := statementClaims(t, f.statements[0])
		hash, err := want[action].call.SHA256()
		require.NoError(t, err)
		assert.Equal(t, hash, claims["request_sha256"], action)
		assert.Equal(t, []any{"org-1", "owner", "root-chat", "root-run"},
			[]any{claims["org_id"], claims["user_id"], claims["chat_id"], claims["run_id"]}, action)
		for i, h := range f.headers {
			assert.Equal(t, "agent", h.Get("Reliant-Acting-For-User"), f.paths[i])
			assert.Equal(t, "Bearer user-jwt", h.Get("Authorization"), f.paths[i])
		}
	}
}

// The card carries the whole grant request; its hash covers the target,
// revision, action, change and content, and not the order of the components.
func TestPreviewBuildsTheCard(t *testing.T) {
	preview := func(content *statusv1.StatusNoticeContent, change tools.StatusNoticeChange) tools.StatusNoticePreview {
		f := noticeControlPlane()
		f.content = content
		out, err := noticeController(t, f).PreviewStatusNotice(context.Background(), "owner", "proj", change)
		require.NoError(t, err)
		return out
	}
	publish := changes()["publish"]
	first := preview(previewContent("web", "api"), publish)
	var req statusv1.GrantStatusNoticeRequest
	require.NoError(t, protojson.Unmarshal([]byte(first.GrantRequestJSON), &req))
	assert.True(t, proto.Equal(&statusv1.GrantStatusNoticeRequest{
		IncidentId: "si_1", ExpectedRevision: 4, UpdateId: "su_2",
		Action: statusv1.StatusNoticeAction_STATUS_NOTICE_ACTION_PUBLISH_UPDATE,
		Shown:  previewContent("api", "web"),
	}, &req), "%v", &req)
	assert.Equal(t, "prod", first.EnvironmentName)
	assert.Equal(t, "org-1", first.OrgID)

	assert.Equal(t, first.Hash, preview(previewContent("api", "web"), publish).Hash)

	other := previewContent("web", "api")
	other.Body = "Writes pause for an hour."
	assert.NotEqual(t, first.Hash, preview(other, publish).Hash, "another text")
	later := publish
	later.ExpectedRevision = 5
	assert.NotEqual(t, first.Hash, preview(previewContent("web", "api"), later).Hash, "another revision")
	hide := changes()["hide"]
	assert.NotEqual(t, first.Hash, preview(previewContent("web", "api"), hide).Hash, "another action")
}

// Only a control plane that takes the chat and run, from a server that can
// sign them, is asked anything.
func TestPublishingIsOfferedOnlyWithTheFeatureAndTheSecret(t *testing.T) {
	change := changes()["publish"]
	for name, features := range map[string][]string{"no feature": nil, "grants only": {"status_notice_grants"}} {
		f := &cp{features: features}
		_, err := noticeController(t, f).PreviewStatusNotice(context.Background(), "owner", "proj", change)
		assert.ErrorIs(t, err, tools.ErrStatusNoticeNotOffered, name)
		for _, path := range f.paths {
			assert.NotContains(t, path, "PreviewStatusNotice", name)
		}
	}
	f := noticeControlPlane()
	_, err := controllerOver(t, f, "user-jwt", "").PreviewStatusNotice(context.Background(), "owner", "proj", change)
	assert.ErrorIs(t, err, tools.ErrStatusNoticeNotOffered, "no secret")
	assert.Empty(t, f.paths)
}

func TestPreviewRefusesANoticeOfAnotherEnvironment(t *testing.T) {
	f := noticeControlPlane()
	f.content = previewContent("api")
	f.content.EnvironmentId = "env-staging"
	_, err := noticeController(t, f).PreviewStatusNotice(context.Background(), "owner", "proj", changes()["publish"])
	require.ErrorContains(t, err, "not on the status page of prod")
}

func TestPreviewWithHiddenCharactersIsNoCard(t *testing.T) {
	f := noticeControlPlane()
	f.hidden = []string{"U+202E"}
	preview, err := noticeController(t, f).PreviewStatusNotice(context.Background(), "owner", "proj", changes()["publish"])
	require.NoError(t, err)
	assert.Equal(t, []string{"U+202E"}, preview.HiddenCharacters)
	assert.Empty(t, preview.GrantRequestJSON)
	assert.Empty(t, preview.Hash)
}

// A made-up or another person's grant approves the card, and the control plane
// refuses the call: nothing is published and the refusal is passed on.
func TestARefusedGrantIsARefusal(t *testing.T) {
	f := noticeControlPlane()
	controller := noticeController(t, f)
	preview, err := controller.PreviewStatusNotice(context.Background(), "owner", "proj", changes()["publish"])
	require.NoError(t, err)
	f.err = refuse(connect.CodeFailedPrecondition, "status_grant_missing", "you hold no such grant")
	_, err = controller.ApplyStatusNotice(context.Background(), "owner", tools.StatusNoticeGranted{
		OrgID: "org-1", GrantRequestJSON: preview.GrantRequestJSON, GrantID: "made-up", ChatID: "chat", RunID: "run",
	})
	var apiErr *tools.StatusNoticeAPIError
	require.True(t, errors.As(err, &apiErr), "%v", err)
	assert.Equal(t, "status_grant_missing", apiErr.Reason)
}

// Nothing without a grant, and a card this build cannot read whole is not
// acted on.
func TestApplySendsNothingWithoutAGrantOrAReadableCard(t *testing.T) {
	f := noticeControlPlane()
	controller := noticeController(t, f)
	preview, err := controller.PreviewStatusNotice(context.Background(), "owner", "proj", changes()["publish"])
	require.NoError(t, err)
	calls := len(f.paths)
	for name, granted := range map[string]tools.StatusNoticeGranted{
		"no grant":         {OrgID: "org-1", GrantRequestJSON: preview.GrantRequestJSON, ChatID: "chat", RunID: "run"},
		"an unknown field": {OrgID: "org-1", GrantRequestJSON: `{"incidentId":"si_1","somethingNew":true}`, GrantID: "g", ChatID: "chat", RunID: "run"},
		"no run":           {OrgID: "org-1", GrantRequestJSON: preview.GrantRequestJSON, GrantID: "g", ChatID: "chat"},
	} {
		_, err := controller.ApplyStatusNotice(context.Background(), "owner", granted)
		assert.Error(t, err, name)
		assert.Len(t, f.paths, calls, name)
	}
}

// Publishing rpcs are reachable only through sendGranted, which takes a grant
// and signs a statement.
func TestPublishingRPCsAreReachableOnlyThroughSendGranted(t *testing.T) {
	methods := func(iface reflect.Type) []string {
		var out []string
		for i := range iface.NumMethod() {
			out = append(out, iface.Method(i).Name)
		}
		return out
	}
	publishing := []string{"CancelMaintenance", "HideStatusUpdate", "PublishStatusUpdate", "UpdateMaintenance"}
	require.ElementsMatch(t, publishing, methods(reflect.TypeOf((*publishingRPC)(nil)).Elem()))
	require.ElementsMatch(t, []string{"CreateStatusIncident", "DiscardStatusDraft", "DraftStatusUpdate", "GetStatusPage",
		"ListStatusIncidents", "ListStatusMaintenance", "PreviewStatusNotice", "ScheduleMaintenance"},
		methods(reflect.TypeOf((*statusRPC)(nil)).Elem()))

	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	used := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "publisher" {
					return true
				}
				used++
				assert.Equal(t, "sendGranted", fn.Name.Name, "%s uses the publishing client", name)
				return true
			})
		}
	}
	assert.Equal(t, len(publishing), used)
}
