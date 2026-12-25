// Copyright (c) 2025 Reliant Labs
package interceptors

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/golang-jwt/jwt/v5"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	enginev1 "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/middleware"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// scopeRow is one rpc and the scope a narrow token needs for it. need == ""
// means no narrow scope covers the rpc: it needs reliant:api.
type scopeRow struct {
	procedure string
	need      fat.Scope
}

// decisionProcedures are the four rpcs that decide an approval. They need
// approvals:decide GRANTED: reliant:api does not satisfy them.
var decisionProcedures = []string{
	reliantv1connect.ApprovalServiceApproveProcedure, reliantv1connect.ApprovalServiceDenyProcedure,
	reliantv1connect.ApprovalServiceBatchApproveProcedure, reliantv1connect.ApprovalServiceBatchDenyProcedure,
}

func isDecision(procedure string) bool {
	for _, p := range decisionProcedures {
		if p == procedure {
			return true
		}
	}
	return false
}

var runTriggerRows = []scopeRow{
	{reliantv1connect.RunServiceStartRunProcedure, fat.ScopeRunsStart},
	{reliantv1connect.RunServiceGetRunProcedure, fat.ScopeRunsRead},
	{reliantv1connect.RunServiceListRunsProcedure, fat.ScopeRunsRead},
	{reliantv1connect.RunServiceLastRunPerWorkflowProcedure, fat.ScopeRunsRead},
	{reliantv1connect.RunServiceSignalRunProcedure, fat.ScopeRunsControl},
	{reliantv1connect.RunServicePauseRunProcedure, fat.ScopeRunsControl},
	{reliantv1connect.RunServiceResumeRunProcedure, fat.ScopeRunsControl},
	{reliantv1connect.RunServiceCancelRunProcedure, fat.ScopeRunsControl},
	{reliantv1connect.RunServiceInterruptRunProcedure, fat.ScopeRunsControl},

	{reliantv1connect.TriggerServiceFireTriggerProcedure, fat.ScopeTriggersFire},
	{reliantv1connect.TriggerServiceCreateTriggerProcedure, fat.ScopeTriggersManage},
	{reliantv1connect.TriggerServiceUpdateTriggerProcedure, fat.ScopeTriggersManage},
	{reliantv1connect.TriggerServiceDeleteTriggerProcedure, fat.ScopeTriggersManage},
	{reliantv1connect.TriggerServiceSetTriggerEnabledProcedure, fat.ScopeTriggersManage},
	{reliantv1connect.TriggerServiceRotateWebhookTokenProcedure, fat.ScopeTriggersManage},
	{reliantv1connect.TriggerServiceEnableWorkflowProcedure, fat.ScopeTriggersManage},
	{reliantv1connect.TriggerServiceDisableWorkflowProcedure, fat.ScopeTriggersManage},

	// No narrow scope yet (forge's mapping): reliant:api only.
	{reliantv1connect.TriggerServiceGetTriggerProcedure, ""},
	// The caller's own daily brief choice: reliant:api, like their settings.
	{reliantv1connect.TriggerServiceChooseDailyBriefProcedure, ""},
	{reliantv1connect.TriggerServiceListTriggersProcedure, ""},
	{reliantv1connect.TriggerServiceListTriggerEventsProcedure, ""},
	{reliantv1connect.TriggerServiceGetLaunchEventProcedure, ""},
	{reliantv1connect.TriggerServiceResolveTriggerSendersProcedure, ""},
	{reliantv1connect.TriggerServiceListReplayEventsProcedure, ""},
	{reliantv1connect.TriggerServicePreviewReplayProcedure, ""},
	{reliantv1connect.TriggerServicePreviewTriggerMatchesProcedure, ""},
	{reliantv1connect.TriggerServiceDraftAutomationProcedure, ""},
	// The activation carry: a person reads and resets it with the full API;
	// a narrow token reaches neither.
	{reliantv1connect.TriggerServiceGetActivationCarryProcedure, ""},
	{reliantv1connect.TriggerServiceResetActivationCarryProcedure, ""},
}

// inboxRows is the inbox slice. The approval decisions need approvals:decide,
// granted explicitly (enforceRows treats them apart: reliant:api is refused).
// engineRows is Reliant Engine's runs (reliant.engine.v1): the same scopes
// as reliant.v1's, so an app's key reaches either API with one grant.
var engineRows = []scopeRow{
	{enginev1connect.EngineRunServiceStartRunProcedure, fat.ScopeRunsStart},
	{enginev1connect.EngineRunServiceGetRunProcedure, fat.ScopeRunsRead},
	{enginev1connect.EngineRunServiceListRunsProcedure, fat.ScopeRunsRead},
	{enginev1connect.EngineRunServiceStreamRunEventsProcedure, fat.ScopeRunsRead},
	{enginev1connect.EngineRunServiceCancelRunProcedure, fat.ScopeRunsControl},
	// Engine's human in the loop: the end user's session token holds
	// approvals:decide and questions:answer, granted explicitly.
	{enginev1connect.EngineApprovalServiceListPendingProcedure, fat.ScopeRunsRead},
	{enginev1connect.EngineApprovalServiceDecideProcedure, fat.ScopeApprovalsDecide},
	{enginev1connect.EngineApprovalServiceAnswerProcedure, fat.ScopeQuestionsAnswer},
	// The published workflow catalog: reads are runs:read, changes to what
	// runs are triggers:manage.
	{enginev1connect.EngineWorkflowServiceListWorkflowsProcedure, fat.ScopeRunsRead},
	{enginev1connect.EngineWorkflowServiceGetWorkflowProcedure, fat.ScopeRunsRead},
	{enginev1connect.EngineWorkflowServiceValidateWorkflowProcedure, fat.ScopeRunsRead},
	{enginev1connect.EngineWorkflowServicePublishWorkflowProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWorkflowServiceDeprecateWorkflowVersionProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWorkflowServicePromoteWorkflowVersionProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWebhookEndpointServiceCreateWebhookEndpointProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWebhookEndpointServiceListWebhookEndpointsProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWebhookEndpointServiceGetWebhookEndpointProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWebhookEndpointServiceUpdateWebhookEndpointProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWebhookEndpointServiceDeleteWebhookEndpointProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWebhookEndpointServiceRotateWebhookEndpointSecretProcedure, fat.ScopeTriggersManage},
	{enginev1connect.EngineWebhookEndpointServiceListWebhookDeliveriesProcedure, fat.ScopeRunsRead},
	{enginev1connect.EngineWebhookEndpointServiceRedeliverWebhookDeliveryProcedure, fat.ScopeTriggersManage},
}

var inboxRows = []scopeRow{
	{reliantv1connect.InboxServiceListInboxProcedure, fat.ScopeInboxRead},
	{reliantv1connect.InboxServiceDismissInboxItemProcedure, fat.ScopeInboxManage},
	{reliantv1connect.InboxServiceRestoreInboxItemProcedure, fat.ScopeInboxManage},
	{reliantv1connect.InboxServiceCleanupStorageProcedure, ""},
	{reliantv1connect.InboxServiceForgetStorageWorktreeProcedure, ""},
	{reliantv1connect.InboxServiceKeepMarkedWorktreeProcedure, ""},
	{reliantv1connect.InboxServiceReclaimMarkedWorktreeNowProcedure, ""},

	{reliantv1connect.QuestionServiceResolveQuestionProcedure, fat.ScopeQuestionsAnswer},
	{reliantv1connect.QuestionServiceListPendingQuestionsProcedure, ""},
	{reliantv1connect.QuestionServiceListAsyncQuestionsProcedure, ""},

	{reliantv1connect.ApprovalServiceListApprovalsByChatProcedure, ""},
	{reliantv1connect.ApprovalServiceApproveProcedure, fat.ScopeApprovalsDecide},
	{reliantv1connect.ApprovalServiceDenyProcedure, fat.ScopeApprovalsDecide},
	{reliantv1connect.ApprovalServiceBatchApproveProcedure, fat.ScopeApprovalsDecide},
	{reliantv1connect.ApprovalServiceBatchDenyProcedure, fat.ScopeApprovalsDecide},
}

// engineUsageRows is Engine's usage read: billing:read, the scope that gates
// the org's spend.
var engineUsageRows = []scopeRow{
	{enginev1connect.EngineUsageServiceGetUsageProcedure, fat.ScopeBillingRead},
	{enginev1connect.EngineUsageServiceExportUsageProcedure, fat.ScopeBillingRead},
}

// wrongScope is a scope that does not permit need, nor satisfy an unmapped rpc.
func wrongScope(need fat.Scope) fat.Scope {
	if need == fat.ScopeRunsRead {
		return fat.ScopeTriggersFire
	}
	return fat.ScopeRunsRead
}

func mintResource(t *testing.T, authority *tokenauthority.Memory, res *fat.Resource, scopes ...fat.Scope) string {
	t.Helper()
	m, err := authority.MintForUser(context.Background(), tokenauthority.MintRequest{
		UserID: "user-tok", Name: "bound", Scopes: scopes, Resource: res,
	})
	require.NoError(t, err)
	return m.Plaintext
}

type scopeHarness struct {
	interceptor *AuthInterceptor
	url         string
	authority   *tokenauthority.Memory
	session     string
}

// newScopeHarness serves every RunService, TriggerService and ChatService rpc
// as Unimplemented behind the real AuthInterceptor, so the status says how far
// a credential got: Unimplemented is "admitted", PermissionDenied is "refused
// by the scope check". The session is a real signed app-session JWT, the path
// the web app uses.
func newScopeHarness(t *testing.T) *scopeHarness {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))

	interceptor, err := NewAuthInterceptor(auth.Settings{PublicKeyPEM: pubPEM}, nil)
	require.NoError(t, err)
	authority := tokenauthority.NewMemory()
	interceptor.SetAccessTokenIntrospector(authority)

	session, err := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"sub": "user-web", "session_id": "s1", "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(key)
	require.NoError(t, err)

	mux := http.NewServeMux()
	opts := connect.WithInterceptors(interceptor)
	for _, mount := range []func() (string, http.Handler){
		func() (string, http.Handler) {
			return reliantv1connect.NewRunServiceHandler(reliantv1connect.UnimplementedRunServiceHandler{}, opts)
		},
		func() (string, http.Handler) {
			return reliantv1connect.NewTriggerServiceHandler(reliantv1connect.UnimplementedTriggerServiceHandler{}, opts)
		},
		func() (string, http.Handler) {
			return reliantv1connect.NewChatServiceHandler(reliantv1connect.UnimplementedChatServiceHandler{}, opts)
		},
		func() (string, http.Handler) {
			return reliantv1connect.NewInboxServiceHandler(reliantv1connect.UnimplementedInboxServiceHandler{}, opts)
		},
		func() (string, http.Handler) {
			return reliantv1connect.NewQuestionServiceHandler(reliantv1connect.UnimplementedQuestionServiceHandler{}, opts)
		},
		func() (string, http.Handler) {
			return reliantv1connect.NewApprovalServiceHandler(reliantv1connect.UnimplementedApprovalServiceHandler{}, opts)
		},
	} {
		path, h := mount()
		mux.Handle(path, h)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &scopeHarness{interceptor: interceptor, url: srv.URL, authority: authority, session: session}
}

func (h *scopeHarness) mint(t *testing.T, scopes ...fat.Scope) string {
	t.Helper()
	return mintFor(t, h.authority, "user-tok", scopes...).Plaintext
}

type scopeResult struct {
	code   string
	reason string
	scopes string
}

func (h *scopeHarness) call(t *testing.T, procedure, bearer string) scopeResult {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, h.url+procedure, strings.NewReader("{}"))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var e struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(body, &e), string(body))
	return scopeResult{
		code:   e.Code,
		reason: resp.Header.Get(svcerr.ReasonHeader),
		scopes: resp.Header.Get(fat.ScopesHeader),
	}
}

func (r scopeResult) admitted() bool { return r.code == "unimplemented" }

func TestRunAndTriggerRPCsEnforceTokenScopes(t *testing.T) {
	enforceRows(t, runTriggerRows, fat.RunsAndTriggersScopes)
}

func TestInboxRPCsEnforceTokenScopes(t *testing.T) {
	enforceRows(t, inboxRows, fat.InboxScopes)
}

func enforceRows(t *testing.T, rows []scopeRow, every []fat.Scope) {
	h := newScopeHarness(t)
	reliantAPI := h.mint(t, fat.ScopeReliantAPI)

	for _, row := range rows {
		t.Run(strings.TrimPrefix(row.procedure, "/reliant.v1."), func(t *testing.T) {
			t.Run("web session is admitted", func(t *testing.T) {
				require.True(t, h.call(t, row.procedure, h.session).admitted())
			})
			if isDecision(row.procedure) {
				t.Run("reliant:api token is refused scope_missing", func(t *testing.T) {
					res := h.call(t, row.procedure, reliantAPI)
					require.Equal(t, "permission_denied", res.code)
					require.Equal(t, fat.ReasonScopeMissing, res.reason)
					require.Equal(t, string(fat.ScopeApprovalsDecide), res.scopes)
				})
			} else {
				t.Run("reliant:api token is admitted", func(t *testing.T) {
					require.True(t, h.call(t, row.procedure, reliantAPI).admitted())
				})
			}

			wanted := row.need
			if wanted == "" {
				wanted = fat.ScopeReliantAPI
			} else {
				t.Run("narrow token with the right scope is admitted", func(t *testing.T) {
					require.True(t, h.call(t, row.procedure, h.mint(t, row.need)).admitted())
				})
			}

			t.Run("narrow token with the wrong scope is refused scope_missing", func(t *testing.T) {
				wrong := []fat.Scope{wrongScope(row.need)}
				if row.need == "" {
					wrong = every // every narrow scope together still is not reliant:api
				}
				res := h.call(t, row.procedure, h.mint(t, wrong...))
				require.Equal(t, "permission_denied", res.code)
				require.Equal(t, fat.ReasonScopeMissing, res.reason)
				require.Equal(t, string(wanted), res.scopes, "the missing scope is named")
			})
		})
	}
}

// Every rpc of the two services is in the table above, so a new rpc cannot ship
// without a decision about its scope.
func TestRunAndTriggerTableCoversEveryRPC(t *testing.T) {
	declared := map[string]bool{}
	for _, svc := range []struct{ name, prefix string }{{"RunService", "/reliant.v1.RunService/"}, {"TriggerService", "/reliant.v1.TriggerService/"}} {
		var methods []string
		switch svc.name {
		case "RunService":
			sd := reliantv1.File_reliant_v1_run_proto.Services().ByName("RunService")
			for i := 0; i < sd.Methods().Len(); i++ {
				methods = append(methods, string(sd.Methods().Get(i).Name()))
			}
		case "TriggerService":
			sd := reliantv1.File_reliant_v1_trigger_proto.Services().ByName("TriggerService")
			for i := 0; i < sd.Methods().Len(); i++ {
				methods = append(methods, string(sd.Methods().Get(i).Name()))
			}
		}
		require.NotEmpty(t, methods)
		for _, m := range methods {
			declared[svc.prefix+m] = false
		}
	}
	for _, row := range runTriggerRows {
		_, ok := declared[row.procedure]
		require.True(t, ok, "%s is in the table but not in the service", row.procedure)
		declared[row.procedure] = true
	}
	for procedure, covered := range declared {
		require.True(t, covered, "%s has no row in runTriggerRows: decide its scope", procedure)
	}
}

// The table in the test and the shipped map must agree.
func TestScopeForProcedureMatchesTable(t *testing.T) {
	for _, row := range runTriggerRows {
		want := row.need
		if want == "" {
			want = fat.ScopeReliantAPI
		}
		require.Equal(t, want, ScopeForProcedure(row.procedure), row.procedure)
	}
	for _, row := range inboxRows {
		want := row.need
		if want == "" {
			want = fat.ScopeReliantAPI
		}
		require.Equal(t, want, ScopeForProcedure(row.procedure), row.procedure)
	}
	for _, row := range engineRows {
		require.Equal(t, row.need, ScopeForProcedure(row.procedure), row.procedure)
	}
	for procedure, want := range engineEndUserScopes {
		require.Equal(t, want, ScopeForProcedure(procedure), procedure)
	}
	for _, row := range engineUsageRows {
		require.Equal(t, row.need, ScopeForProcedure(row.procedure), row.procedure)
	}
	narrow := 0
	for _, scope := range procedureScopes {
		if scope != fat.ScopeReliantAPI {
			narrow++
		}
	}
	require.Equal(t, 49+len(engineEndUserScopes), narrow,
		"a narrow row beyond the 49 documented rpcs and Engine's end-user management widens what a narrow token reaches")
}

// declaredProcedures is every procedure of every reliant service, read from
// the generated connect code (gen/reliant/**/*.connect.go) rather than from
// the packages this test links, so a service in a new package is covered
// the day it is generated.
func declaredProcedures(t *testing.T) map[string]bool {
	t.Helper()
	constant := regexp.MustCompile(`(?m)^\t\w+Procedure = "(/reliant\.[\w.]+/\w+)"$`)
	out := map[string]bool{}
	root := filepath.Join("..", "..", "..", "gen", "reliant")
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".connect.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range constant.FindAllStringSubmatch(string(src), -1) {
			out[m[1]] = true
		}
		return nil
	}))
	require.Greater(t, len(out), 500, "the generated connect code holds the app's rpcs")
	return out
}

// The table is total (reliant#1831): every authenticated rpc has a row, so a
// new rpc cannot ship until someone decides the scope it needs, and a public
// one has none, since it is never authenticated. A row for an rpc that no
// longer exists would fail to compile (the rows are connect's constants), so
// this only has to look one way.
func TestEveryProcedureHasAScopeRow(t *testing.T) {
	declared := declaredProcedures(t)
	var missing []string
	for procedure := range declared {
		_, public := middleware.UnauthenticatedProcedures[procedure]
		_, row := procedureScopes[procedure]
		switch {
		case public:
			require.False(t, row, "%s is public (auth_required: false): it is never authenticated, so a scope row would never be read", procedure)
		case !row:
			missing = append(missing, procedure)
		}
	}
	sort.Strings(missing)
	require.Empty(t, missing,
		"every authenticated rpc needs a row in procedureScopes (internal/grpc/interceptors/procedure_scopes.go): "+
			"fat.ScopeReliantAPI, unless a narrow scope forge defines covers exactly what the call does")
	for procedure := range procedureScopes {
		require.True(t, declared[procedure], "%s has a row but no reliant service declares it", procedure)
	}
}

// What has no row — a plain-HTTP route — needs reliant:api, as every rpc
// without a narrow scope always has: the default is unchanged.
func TestProcedureWithoutARowNeedsReliantAPI(t *testing.T) {
	require.Equal(t, fat.ScopeReliantAPI, ScopeForProcedure("http:/api/v1/files"))
	require.Equal(t, fat.ScopeReliantAPI, ScopeForProcedure("/reliant.v1.NoSuchService/NoSuchRPC"))
}

// Every rpc that needs reliant:api in the table admits a reliant:api token and
// a session, and refuses a token that holds every narrow scope but not
// reliant:api: the rows the table gained (reliant#1831) change nothing for any
// credential that works today.
func TestReliantAPIRowsAdmitWhatTheyAlwaysDid(t *testing.T) {
	h := newScopeHarness(t)
	reliantAPI := h.mint(t, fat.ScopeReliantAPI)
	everyNarrow := h.mint(t, append(append([]fat.Scope{}, fat.RunsAndTriggersScopes...), fat.InboxScopes...)...)
	for _, p := range []string{
		reliantv1connect.ChatServiceGetChatProcedure,
		reliantv1connect.ChatServiceListChatsProcedure,
		reliantv1connect.TriggerServiceListTriggersProcedure,
		reliantv1connect.InboxServiceCleanupStorageProcedure,
	} {
		require.Equal(t, fat.ScopeReliantAPI, procedureScopes[p], p)
		require.True(t, h.call(t, p, h.session).admitted(), p)
		require.True(t, h.call(t, p, reliantAPI).admitted(), p)
		res := h.call(t, p, everyNarrow)
		require.Equal(t, "permission_denied", res.code, p)
		require.Equal(t, fat.ReasonScopeMissing, res.reason, p)
		require.Equal(t, string(fat.ScopeReliantAPI), res.scopes, p)
	}
}

// engineEndUserScopes are Reliant Engine's end-user management rpcs: the app
// key's (a service-account key), under the scopes it holds. Managing end users
// and minting their session tokens is starting runs; reading them is reading
// runs.
var engineEndUserScopes = map[string]fat.Scope{
	enginev1connect.EngineEndUserServiceUpsertEndUserProcedure:      fat.ScopeRunsStart,
	enginev1connect.EngineEndUserServiceDeleteEndUserProcedure:      fat.ScopeRunsStart,
	enginev1connect.EngineEndUserServiceCreateSessionTokenProcedure: fat.ScopeRunsStart,
	enginev1connect.EngineEndUserServiceGetEndUserProcedure:         fat.ScopeRunsRead,
	enginev1connect.EngineEndUserServiceListEndUsersProcedure:       fat.ScopeRunsRead,
}

// Every rpc of every Engine service has a row, so a new one cannot ship
// without a decision about its scope.
func TestEngineTableCoversEveryRPC(t *testing.T) {
	rows := map[string]bool{}
	for _, row := range engineRows {
		rows[row.procedure] = true
	}
	methods := 0
	for _, sd := range []protoreflect.ServiceDescriptor{
		enginev1.File_reliant_engine_v1_run_proto.Services().ByName("EngineRunService"),
		enginev1.File_reliant_engine_v1_approval_proto.Services().ByName("EngineApprovalService"),
		enginev1.File_reliant_engine_v1_workflow_proto.Services().ByName("EngineWorkflowService"),
		enginev1.File_reliant_engine_v1_webhook_proto.Services().ByName("EngineWebhookEndpointService"),
	} {
		require.NotNil(t, sd)
		for i := 0; i < sd.Methods().Len(); i++ {
			p := "/" + string(sd.FullName()) + "/" + string(sd.Methods().Get(i).Name())
			require.True(t, rows[p], "%s has no row in engineRows: decide its scope", p)
			methods++
		}
	}
	require.Len(t, rows, methods)
}

// Deciding and answering through Engine need their scope GRANTED on the end
// user's session token: reliant:api never stands in for it.
func TestEngineDecisionsNeedTheirScopeExplicitly(t *testing.T) {
	for _, p := range []string{enginev1connect.EngineApprovalServiceDecideProcedure, enginev1connect.EngineApprovalServiceAnswerProcedure} {
		require.True(t, explicitScopeProcedures[p], p)
	}
}

// Every EngineUsageService rpc has a row, so a new one cannot ship without a
// decision about its scope.
func TestEngineUsageTableCoversEveryRPC(t *testing.T) {
	sd := enginev1.File_reliant_engine_v1_usage_proto.Services().ByName("EngineUsageService")
	require.NotNil(t, sd)
	declared := map[string]bool{}
	for i := 0; i < sd.Methods().Len(); i++ {
		declared["/reliant.engine.v1.EngineUsageService/"+string(sd.Methods().Get(i).Name())] = false
	}
	for _, row := range engineUsageRows {
		_, ok := declared[row.procedure]
		require.True(t, ok, "%s is in the table but not in the service", row.procedure)
		declared[row.procedure] = true
	}
	for procedure, covered := range declared {
		require.True(t, covered, "%s has no row in engineUsageRows: decide its scope", procedure)
	}
}

// Every rpc of the inbox, question and approval services has a row, so a new
// rpc cannot ship without a decision about its scope.
func TestInboxTableCoversEveryRPC(t *testing.T) {
	declared := map[string]bool{}
	for _, sd := range []protoreflect.ServiceDescriptor{
		reliantv1.File_reliant_v1_inbox_proto.Services().ByName("InboxService"),
		reliantv1.File_reliant_v1_question_proto.Services().ByName("QuestionService"),
		reliantv1.File_reliant_v1_approval_proto.Services().ByName("ApprovalService"),
	} {
		for i := 0; i < sd.Methods().Len(); i++ {
			declared["/reliant.v1."+string(sd.Name())+"/"+string(sd.Methods().Get(i).Name())] = false
		}
	}
	for _, row := range inboxRows {
		_, ok := declared[row.procedure]
		require.True(t, ok, "%s is in the table but not in the service", row.procedure)
		declared[row.procedure] = true
	}
	for procedure, covered := range declared {
		require.True(t, covered, "%s has no row in inboxRows: decide its scope", procedure)
	}
}

// The credential matrix of the four decision rpcs at the interceptor, the first
// gate (the handler is the authority: approval_person_test.go).
func TestApprovalDecisionsNeedExplicitApprovalsDecide(t *testing.T) {
	h := newScopeHarness(t)
	daemon := &fat.Resource{Kind: fat.ResourceDaemon, ID: "daemon-1"}
	mintBound := func(scopes ...fat.Scope) string {
		return mintResource(t, h.authority, daemon, scopes...)
	}

	for _, p := range decisionProcedures {
		t.Run(strings.TrimPrefix(p, "/reliant.v1."), func(t *testing.T) {
			for name, tc := range map[string]struct {
				bearer string
				code   string // "" = admitted
				reason string
			}{
				"session":                           {bearer: h.session},
				"approvals:decide":                  {bearer: h.mint(t, fat.ScopeApprovalsDecide)},
				"approvals:decide with the inbox":   {bearer: h.mint(t, fat.ScopeApprovalsDecide, fat.ScopeInboxManage, fat.ScopeQuestionsAnswer)},
				"reliant:api":                       {bearer: h.mint(t, fat.ScopeReliantAPI), code: "permission_denied", reason: fat.ReasonScopeMissing},
				"reliant:api with approvals:decide": {bearer: h.mint(t, fat.ScopeReliantAPI, fat.ScopeApprovalsDecide)},
				"wrong scope":                       {bearer: h.mint(t, fat.ScopeInboxManage, fat.ScopeQuestionsAnswer, fat.ScopeRunsControl), code: "permission_denied", reason: fat.ReasonScopeMissing},
				"daemon-bound reliant:api":          {bearer: mintBound(fat.ScopeReliantAPI), code: "permission_denied", reason: auth.ReasonMachineCredentialCannotDecide},
				"daemon-bound approvals:decide":     {bearer: mintBound(fat.ScopeApprovalsDecide), code: "permission_denied", reason: auth.ReasonMachineCredentialCannotDecide},
				"daemon credential, every scope":    {bearer: mintBound(fat.ScopeDaemonConnect, fat.ScopeReliantAPI, fat.ScopeApprovalsDecide), code: "permission_denied", reason: auth.ReasonMachineCredentialCannotDecide},
				"daemon PAT (daemon:connect)":       {bearer: h.mint(t, fat.ScopeDaemonConnect, fat.ScopeApprovalsDecide), code: "permission_denied", reason: auth.ReasonMachineCredentialCannotDecide},
				"daemon PAT, no API scope":          {bearer: mintBound(fat.ScopeDaemonConnect), code: "unauthenticated"},
			} {
				t.Run(name, func(t *testing.T) {
					res := h.call(t, p, tc.bearer)
					if tc.code == "" {
						require.True(t, res.admitted(), "got %+v", res)
						return
					}
					require.Equal(t, tc.code, res.code, "%+v", res)
					require.Equal(t, tc.reason, res.reason)
				})
			}
		})
	}
}

// inbox:manage implies inbox:read (forge's Permits); read does not manage; the
// scopes of the inbox do not reach runs.
func TestInboxScopeImplications(t *testing.T) {
	h := newScopeHarness(t)
	require.True(t, h.call(t, reliantv1connect.InboxServiceListInboxProcedure, h.mint(t, fat.ScopeInboxManage)).admitted())
	require.Equal(t, "permission_denied", h.call(t, reliantv1connect.InboxServiceDismissInboxItemProcedure, h.mint(t, fat.ScopeInboxRead)).code)
	for _, s := range fat.InboxScopes {
		require.Equal(t, "permission_denied", h.call(t, reliantv1connect.RunServiceGetRunProcedure, h.mint(t, s)).code, s)
	}
}

// A narrow token is limited to its slice: every rpc outside it needs reliant:api.
func TestNarrowTokenCannotReachOtherServices(t *testing.T) {
	h := newScopeHarness(t)
	all := h.mint(t, fat.RunsAndTriggersScopes...)
	res := h.call(t, reliantv1connect.ChatServiceGetChatProcedure, all)
	require.Equal(t, "permission_denied", res.code)
	require.Equal(t, fat.ReasonScopeMissing, res.reason)
	require.Equal(t, string(fat.ScopeReliantAPI), res.scopes)
}

// Regression: the web app's session and a pre-existing reliant:api token reach
// everything they did before, including rpcs outside runs and triggers.
func TestSessionAndReliantAPIUnaffectedByScopes(t *testing.T) {
	h := newScopeHarness(t)
	reliantAPI := h.mint(t, fat.ScopeReliantAPI)
	for _, bearer := range []string{h.session, reliantAPI} {
		require.True(t, h.call(t, reliantv1connect.ChatServiceGetChatProcedure, bearer).admitted())
	}
	// A session that is not a token carries no principal and no scope.
	ctx, _, err := h.interceptor.authenticateRequest(context.Background(), reliantv1connect.RunServiceCancelRunProcedure, bearerHeader(h.session))
	require.NoError(t, err)
	_, isMachine := auth.MachineTokenFromContext(ctx)
	require.False(t, isMachine)
}

// runs:start and runs:control imply runs:read (forge's Permits); neither
// implies the other.
func TestScopeImplicationsAreHonoured(t *testing.T) {
	h := newScopeHarness(t)
	for _, scope := range []fat.Scope{fat.ScopeRunsStart, fat.ScopeRunsControl} {
		require.True(t, h.call(t, reliantv1connect.RunServiceGetRunProcedure, h.mint(t, scope)).admitted(), scope)
	}
	require.Equal(t, "permission_denied", h.call(t, reliantv1connect.RunServiceCancelRunProcedure, h.mint(t, fat.ScopeRunsStart)).code)
	require.Equal(t, "permission_denied", h.call(t, reliantv1connect.RunServiceStartRunProcedure, h.mint(t, fat.ScopeRunsControl)).code)
	// triggers:fire starts a run through the trigger, not through runs:start.
	require.Equal(t, "permission_denied", h.call(t, reliantv1connect.RunServiceStartRunProcedure, h.mint(t, fat.ScopeTriggersFire)).code)
}
