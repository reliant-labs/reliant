// Copyright (c) 2025 Reliant Labs
package changetools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	cpv1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	deployv1 "github.com/reliant-labs/reliant/gen/controlplane/services/deploy/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

type fakeChangeProjects struct {
	project *db.Project
	linked  []string
}

func (f fakeChangeProjects) GetProject(context.Context, string) (*db.Project, error) {
	return f.project, nil
}

func (f fakeChangeProjects) OrgAppProject(context.Context, string, string) (string, error) {
	return "", nil
}

func (f fakeChangeProjects) ListRepoForgeAppsByProject(context.Context, string) ([]core.RepoForgeApp, error) {
	return nil, nil
}

func (f fakeChangeProjects) ListProjectHostedAppLinks(context.Context, []string) ([]core.ProjectHostedAppLink, error) {
	var links []core.ProjectHostedAppLink
	for _, app := range f.linked {
		links = append(links, core.ProjectHostedAppLink{AppName: app})
	}
	return links, nil
}

type fakeChangeEnvs struct {
	asked []*deployv1.ListDeployEnvironmentsRequest
}

func (f *fakeChangeEnvs) ListEnvironments(_ context.Context, r *connect.Request[deployv1.ListDeployEnvironmentsRequest]) (*connect.Response[deployv1.ListDeployEnvironmentsResponse], error) {
	f.asked = append(f.asked, r.Msg)
	return connect.NewResponse(&deployv1.ListDeployEnvironmentsResponse{Environments: []*cpv1.DeployEnvironment{
		{Id: "env-prod", Name: "prod"}, {Id: "env-staging", Name: "staging"},
	}}), nil
}

// changesServer answers each ChangesService method with handle's reply and
// records the request bodies it got.
func changesServer(t *testing.T, handle func(method string, body map[string]any, w http.ResponseWriter)) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer user-jwt", r.Header.Get("Authorization"))
		// Every call is marked as Reliant's server acting for the person, so
		// the control plane never counts it as their console session.
		require.Equal(t, "agent", r.Header.Get("Reliant-Acting-For-User"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		body["_method"] = r.URL.Path
		got = append(got, body)
		handle(r.URL.Path[len(changesServicePath):], body, w)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func testChangeController(srv *httptest.Server, envs *fakeChangeEnvs) *Controller {
	org, forgeName := "org-1", "shop"
	return &Controller{
		projects: fakeChangeProjects{project: &db.Project{OrgID: &org, ForgeProjectName: &forgeName}},
		envs:     envs,
		rpc:      &changesHTTP{client: srv.Client(), baseURL: srv.URL},
		session:  func(context.Context, string) (string, bool) { return "user-jwt", true },
	}
}

const protoChange = `{"change":{"id":"chg-1","orgId":"org-1","environmentId":"env-prod","key":"new-checkout","mode":"CHANGE_MODE_EXPERIMENT","unit":"CHANGE_UNIT_ACCOUNT","percentBp":2500,"split":[{"variant":"control","weightBp":5000},{"variant":"treatment","weightBp":5000}],"preview":[{"unitHash":"1a2b3c4d","variant":"treatment","label":"alice"}],"metric":{"event":"checkout_completed","windowHours":48,"minSamplePerArm":"500"},"currentRun":{"id":"r_abcdefgh","kind":"experiment","startedAt":"2026-11-19T10:00:00Z"},"revision":"9","declaration":{"type":"bool","defaultVariant":"control","variants":[{"name":"control","valueJson":"false"}]},"approvalRequired":true}}`

func TestChangeControllerReadsProtojson(t *testing.T) {
	srv, _ := changesServer(t, func(_ string, _ map[string]any, w http.ResponseWriter) { _, _ = io.WriteString(w, protoChange) })
	c := testChangeController(srv, &fakeChangeEnvs{})
	got, _, err := c.GetChange(context.Background(), "owner", "chg-1", 0)
	require.NoError(t, err)
	require.Equal(t, "experiment", got.Mode)
	require.Equal(t, "account", got.Unit)
	require.Equal(t, int64(9), got.Revision)
	require.Equal(t, "prod", got.EnvironmentName)
	require.Equal(t, int64(500), got.Metric.MinSamplePerArm)
	require.Equal(t, []tools.ChangePreviewEntry{{UnitHash: "1a2b3c4d", Variant: "treatment", Label: "alice"}}, got.Preview)
	require.Equal(t, "r_abcdefgh", got.Run.ID)
	require.True(t, got.ApprovalRequired)
	require.Equal(t, "control", got.Declaration.DefaultVariant)
}

func TestChangeControllerSendsTheRevisionAndScope(t *testing.T) {
	srv, got := changesServer(t, func(_ string, _ map[string]any, w http.ResponseWriter) { _, _ = io.WriteString(w, protoChange) })
	envs := &fakeChangeEnvs{}
	c := testChangeController(srv, envs)

	_, err := c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "update_draft", ChangeID: "chg-1", ExpectedRevision: 9, Unit: "account"})
	require.NoError(t, err)
	_, err = c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "stop", ChangeID: "chg-1"})
	require.NoError(t, err)
	_, err = c.CreateChange(context.Background(), "owner", "proj", tools.ChangeCreate{Environment: "staging", Key: "new-checkout", Unit: "visitor"})
	require.NoError(t, err)

	require.Equal(t, map[string]any{"_method": changesServicePath + "UpdateChangeDraft", "changeId": "chg-1", "expectedRevision": "9", "unit": "CHANGE_UNIT_ACCOUNT"}, (*got)[0])
	require.Equal(t, map[string]any{"_method": changesServicePath + "StopChange", "changeId": "chg-1"}, (*got)[1], "stop sends no revision")
	require.Equal(t, map[string]any{"_method": changesServicePath + "CreateChange", "environmentId": "env-staging", "key": "new-checkout", "unit": "CHANGE_UNIT_VISITOR"}, (*got)[2])
	require.Equal(t, "shop", envs.asked[len(envs.asked)-1].GetProject(), "the chat's forge project scopes the environment names")
}

// Autopilot's arm stop (stop_change_arm) reads the change's opt-in and sends
// why it stopped; a control plane that predates either is read as not opted in.
func TestChangeControllerCarriesTheAutopilotOptInAndTheStopReason(t *testing.T) {
	optedIn := strings.Replace(protoChange, `"approvalRequired":true`, `"approvalRequired":true,"autopilotMayStop":true`, 1)
	srv, got := changesServer(t, func(method string, _ map[string]any, w http.ResponseWriter) {
		if method == "GetChange" {
			_, _ = io.WriteString(w, optedIn)
			return
		}
		_, _ = io.WriteString(w, protoChange)
	})
	c := testChangeController(srv, &fakeChangeEnvs{})

	read, _, err := c.GetChange(context.Background(), "owner", "chg-1", 0)
	require.NoError(t, err)
	require.True(t, read.AutopilotMayStop)
	stopped, err := c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "stop", ChangeID: "chg-1", ExpectedRevision: 9, Reason: "  AIErrorRateHigh: arm treatment  "})
	require.NoError(t, err)
	require.False(t, stopped.AutopilotMayStop, "a change without the field is not opted in")
	_, err = c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "update_draft", ChangeID: "chg-1", ExpectedRevision: 9, Reason: "ignored"})
	require.NoError(t, err)

	require.Equal(t, map[string]any{"_method": changesServicePath + "StopChange", "changeId": "chg-1", "expectedRevision": "9", "reason": "AIErrorRateHigh: arm treatment"}, (*got)[1])
	require.NotContains(t, (*got)[2], "reason", "only a stop records a reason")
	require.NotContains(t, (*got)[2], "autopilotMayStop", "an edit that does not name the opt-in leaves it")

	// false is a value, not an absence: opting out must reach the server.
	off := false
	_, err = c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "update_draft", ChangeID: "chg-1", ExpectedRevision: 9, AutopilotMayStop: &off})
	require.NoError(t, err)
	require.Equal(t, false, (*got)[3]["autopilotMayStop"])
}

func TestChangeControllerMapsRefusals(t *testing.T) {
	srv, _ := changesServer(t, func(method string, _ map[string]any, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Forge-Error-Reason", "approval_required")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"permission_denied","message":"a person must approve this launch"}`)
	})
	c := testChangeController(srv, &fakeChangeEnvs{})
	_, err := c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "update_draft", ChangeID: "chg-1", ExpectedRevision: 9})
	var apiErr *tools.ChangeAPIError
	require.True(t, errors.As(err, &apiErr))
	require.Equal(t, tools.ChangeAPIError{Code: "permission_denied", Reason: "approval_required", Message: "a person must approve this launch"}, *apiErr)
}

func TestChangeControllerTreatsAMissingServiceAsUnimplemented(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	c := testChangeController(srv, &fakeChangeEnvs{})
	_, _, err := c.GetChange(context.Background(), "owner", "chg-1", 0)
	var apiErr *tools.ChangeAPIError
	require.True(t, errors.As(err, &apiErr))
	require.Equal(t, "unimplemented", apiErr.Code)
}

// A launch or roll-out with neither the person's grant, a code nor an
// approved card never reaches the control plane.
func TestChangeControllerBlocksExposureWithoutTheirApproval(t *testing.T) {
	for _, action := range []string{"launch", "roll_out"} {
		t.Run(action, func(t *testing.T) {
			// Nil collaborators ensure rejection happens before session lookup,
			// environment resolution or any RPC.
			c := &Controller{}
			_, err := c.ApplyChange(context.Background(), "owner", tools.ChangeOp{
				Action: action, ChangeID: "chg-1", ExpectedRevision: 9,
				PercentBP: 10000, Everyone: true, StepUpCode: "  ",
			})
			var apiErr *tools.ChangeAPIError
			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, "permission_denied", apiErr.Code)
			require.Equal(t, "agent_credential_required", apiErr.Reason)
			require.Contains(t, apiErr.Message, "Reliant app")
			require.Contains(t, apiErr.Message, "step_up_code")
		})
	}
}

// changeAt is protoChange (at 25%) with approvalRequired as given.
func changeAt(approvalRequired bool) string {
	if approvalRequired {
		return protoChange
	}
	return strings.Replace(protoChange, `"approvalRequired":true`, `"approvalRequired":false`, 1)
}

// What may widen without the person's grant or code is judged on the change
// read again in the same call, never on what the caller says: in a protected
// environment nothing, elsewhere the approved card, and a ramp down always.
func TestChangeControllerWidensOnAnApprovedCardOnlyOutsideProtectedEnvironments(t *testing.T) {
	for _, tc := range []struct {
		name      string
		protected bool
		op        tools.ChangeOp
		sent      string // the rpc it reaches after GetChange, or "" when refused
	}{
		{"unprotected launch with its approved card", false, tools.ChangeOp{Action: "launch", PercentBP: 500, CardApproved: true}, "LaunchChange"},
		{"unprotected roll-out with its approved card", false, tools.ChangeOp{Action: "roll_out", Variant: "treatment", Everyone: true, CardApproved: true}, "RollOutChange"},
		{"unprotected ramp up with its approved card", false, tools.ChangeOp{Action: "ramp", PercentBP: 5000, CardApproved: true}, "RampChange"},
		{"unprotected ramp up without a card", false, tools.ChangeOp{Action: "ramp", PercentBP: 5000}, ""},
		{"unprotected ramp down without a card", false, tools.ChangeOp{Action: "ramp", PercentBP: 1000}, "RampChange"},
		{"protected launch with an approved card but no grant", true, tools.ChangeOp{Action: "launch", PercentBP: 500, CardApproved: true}, ""},
		{"protected ramp up with an approved card but no grant", true, tools.ChangeOp{Action: "ramp", PercentBP: 5000, CardApproved: true}, ""},
		// Reducing exposure never waits: no card, grant, code or probe.
		{"protected ramp down with nothing", true, tools.ChangeOp{Action: "ramp", PercentBP: 1000}, "RampChange"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, got := changesServer(t, func(_ string, _ map[string]any, w http.ResponseWriter) {
				_, _ = io.WriteString(w, changeAt(tc.protected))
			})
			c := testChangeController(srv, &fakeChangeEnvs{})
			op := tc.op
			op.ChangeID, op.ExpectedRevision = "chg-1", 9
			_, err := c.ApplyChange(context.Background(), "owner", op)
			require.Equal(t, changesServicePath+"GetChange", (*got)[0]["_method"], "the change is read again first")
			if tc.sent == "" {
				var apiErr *tools.ChangeAPIError
				require.ErrorAs(t, err, &apiErr)
				require.Equal(t, "agent_credential_required", apiErr.Reason)
				require.Len(t, *got, 1, "nothing is sent")
				return
			}
			require.NoError(t, err)
			require.Len(t, *got, 2)
			require.Equal(t, changesServicePath+tc.sent, (*got)[1]["_method"])
		})
	}
}

// Approval input permits unprotected widening, but does not establish server
// support for protected widening.
func TestChangeControllerWidensWithAGrantOrACodeOutsideProtectedEnvironments(t *testing.T) {
	srv, got := changesServer(t, func(_ string, _ map[string]any, w http.ResponseWriter) { _, _ = io.WriteString(w, changeAt(false)) })
	c := testChangeController(srv, &fakeChangeEnvs{})

	_, err := c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "launch", ChangeID: "chg-1", ExpectedRevision: 9, PercentBP: 500, ChangeApprovalGrantID: "grant-1"})
	require.NoError(t, err)
	_, err = c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "roll_out", ChangeID: "chg-1", ExpectedRevision: 9, Variant: "treatment", Everyone: true, StepUpCode: "123456"})
	require.NoError(t, err)

	require.Len(t, *got, 4)
	require.Equal(t, changesServicePath+"GetChange", (*got)[0]["_method"])
	require.Equal(t, map[string]any{"_method": changesServicePath + "LaunchChange", "changeId": "chg-1", "expectedRevision": "9", "percentBp": float64(500)}, (*got)[1])
	require.Equal(t, changesServicePath+"GetChange", (*got)[2]["_method"])
	require.Equal(t, map[string]any{"_method": changesServicePath + "RollOutChange", "changeId": "chg-1", "expectedRevision": "9", "stepUpCode": "123456", "variant": "treatment", "everyone": true}, (*got)[3])
}

// grantRefusal is how a v1.55.0+ control plane answers GrantChangeApproval
// from a caller that is not a person's browser (the agent's marked call).
func grantRefusal(w http.ResponseWriter) {
	w.Header().Set("X-Forge-Error-Reason", "person_session_required")
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, `{"code":"permission_denied","message":"approving a change needs the person signed in to the Reliant app"}`)
}

// A protected widening with the person's grant (or code) goes out to a
// control plane that verifies it: one that refuses the agent's marked
// GrantChangeApproval as no browser session. Its answer is cached, so the
// next widening does not ask again.
func TestChangeControllerWidensProtectedWithAGrantOnANewControlPlane(t *testing.T) {
	srv, got := changesServer(t, func(method string, _ map[string]any, w http.ResponseWriter) {
		if method == "GrantChangeApproval" {
			grantRefusal(w)
			return
		}
		_, _ = io.WriteString(w, protoChange)
	})
	c := testChangeController(srv, &fakeChangeEnvs{})

	_, err := c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "launch", ChangeID: "chg-1", ExpectedRevision: 9, PercentBP: 500, CardApproved: true, ChangeApprovalGrantID: "grant-1"})
	require.NoError(t, err)
	_, err = c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "roll_out", ChangeID: "chg-1", ExpectedRevision: 9, Variant: "treatment", Everyone: true, StepUpCode: "123456"})
	require.NoError(t, err)

	methods := make([]string, 0, len(*got))
	for _, b := range *got {
		methods = append(methods, strings.TrimPrefix(b["_method"].(string), changesServicePath))
	}
	require.Equal(t, []string{"GetChange", "GrantChangeApproval", "LaunchChange", "GetChange", "RollOutChange"}, methods, "asked once, then trusted for a while")
	require.Equal(t, map[string]any{"_method": changesServicePath + "GrantChangeApproval", "changeId": "chg-1", "action": "launch", "expectedRevision": "9", "percentBp": float64(500)}, (*got)[1], "the probe is a well-formed request for this call")
	require.Equal(t, map[string]any{"_method": changesServicePath + "LaunchChange", "changeId": "chg-1", "expectedRevision": "9", "percentBp": float64(500)}, (*got)[2])
	require.Equal(t, "123456", (*got)[4]["stepUpCode"])

	// Once the answer is older than capabilityTTL, it asks again.
	c.capMu.Lock()
	for k := range c.capVerified {
		c.capVerified[k] = time.Now().Add(-capabilityTTL - time.Second)
	}
	c.capMu.Unlock()
	_, err = c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "launch", ChangeID: "chg-1", ExpectedRevision: 9, PercentBP: 500, ChangeApprovalGrantID: "grant-2"})
	require.NoError(t, err)
	require.Equal(t, changesServicePath+"GrantChangeApproval", (*got)[6]["_method"])
}

// A control plane older than v1.55.0 ignores the acting-for-user marker and
// admits the agent's call as the person's browser session before it checks
// any code: an invented code or grant would launch. It has no
// GrantChangeApproval (Unimplemented), so the controller never sends it the
// widening, and says why.
func TestChangeControllerRefusesProtectedWideningOnAnOldControlPlane(t *testing.T) {
	for _, action := range []string{"launch", "ramp", "roll_out"} {
		for _, approval := range []string{"code", "grant"} {
			t.Run(action+"/"+approval, func(t *testing.T) {
				admitted := 0
				srv, got := changesServer(t, func(method string, _ map[string]any, w http.ResponseWriter) {
					switch method {
					case "GrantChangeApproval":
						w.WriteHeader(http.StatusNotFound) // no such rpc
						return
					case "GetChange":
					default:
						// Legacy admission: the bearer session is enough;
						// neither the marker nor approval input is checked.
						admitted++
					}
					_, _ = io.WriteString(w, protoChange)
				})
				c := testChangeController(srv, &fakeChangeEnvs{})
				op := tools.ChangeOp{Action: action, ChangeID: "chg-1", ExpectedRevision: 9,
					PercentBP: 5000, Variant: "treatment", Everyone: true, CardApproved: true}
				if approval == "code" {
					op.StepUpCode = "invented-code"
				} else {
					op.ChangeApprovalGrantID = "invented-grant"
				}
				// Prove the modeled server would admit this exact unsafe request.
				require.NoError(t, c.rpc.call(context.Background(), "user-jwt", changeMethods[action], changeOpRequest(op), nil))
				require.Equal(t, 1, admitted)

				_, err := c.ApplyChange(context.Background(), "owner", op)
				var apiErr *tools.ChangeAPIError
				require.ErrorAs(t, err, &apiErr)
				require.Equal(t, ReasonControlPlaneTooOld, apiErr.Reason)
				require.Contains(t, apiErr.Message, "older than v1.55.0 and can't verify an in-app approval; upgrade it, or have a person act in the Feature flags & experiments page")
				require.Contains(t, apiErr.Message, "unimplemented")
				require.Equal(t, 1, admitted, "the controller must not send a widening request")
				require.Len(t, *got, 3)
				require.Equal(t, changesServicePath+"GetChange", (*got)[1]["_method"])
				require.Equal(t, changesServicePath+"GrantChangeApproval", (*got)[2]["_method"])
				require.Empty(t, c.capVerified, "a negative answer is never cached")
			})
		}
	}
}

// Anything but that exact refusal fails closed: an error, an unreachable
// control plane, another refusal, or a grant it should never have made.
func TestChangeControllerRefusesProtectedWideningWhenTheProbeFails(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"internal error": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"code":"internal","message":"boom"}`)
		},
		"another refusal": func(w http.ResponseWriter) {
			w.Header().Set("X-Forge-Error-Reason", "scope_missing")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":"permission_denied","message":"no"}`)
		},
		"unauthenticated": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"expired"}`)
		},
		"a grant to the marked call": func(w http.ResponseWriter) {
			_, _ = io.WriteString(w, `{"grantId":"cag_1"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, got := changesServer(t, func(method string, _ map[string]any, w http.ResponseWriter) {
				if method == "GrantChangeApproval" {
					answer(w)
					return
				}
				_, _ = io.WriteString(w, protoChange)
			})
			c := testChangeController(srv, &fakeChangeEnvs{})
			_, err := c.ApplyChange(context.Background(), "owner", tools.ChangeOp{Action: "launch", ChangeID: "chg-1", ExpectedRevision: 9, PercentBP: 500, ChangeApprovalGrantID: "grant-1"})
			var apiErr *tools.ChangeAPIError
			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, ReasonControlPlaneTooOld, apiErr.Reason)
			require.Len(t, *got, 2, "nothing is sent after the probe")
			require.Empty(t, c.capVerified)
		})
	}
	// An unreachable control plane.
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	c := testChangeController(srv, &fakeChangeEnvs{})
	err := c.controlPlaneVerifiesApproval(context.Background(), "user-jwt", tools.ChangeOp{Action: "launch", ChangeID: "chg-1", ExpectedRevision: 9, PercentBP: 500})
	var apiErr *tools.ChangeAPIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, ReasonControlPlaneTooOld, apiErr.Reason)
	require.Contains(t, apiErr.Message, "could not be asked")
}

// A run held to its own session acts with that one, or not at all.
func TestChangeControllerActsWithTheRunsOwnSession(t *testing.T) {
	srv, got := changesServer(t, func(_ string, _ map[string]any, w http.ResponseWriter) { _, _ = io.WriteString(w, `{}`) })
	c := testChangeController(srv, &fakeChangeEnvs{})
	c.session = auth.SessionFor
	auth.SetUserJWT("own-session-owner", "left-by-another-run")
	t.Cleanup(func() { auth.SetUserJWT("own-session-owner", "") })

	_, err := c.ListChanges(auth.WithRunSession(context.Background(), "own-session-owner", ""), "own-session-owner", "proj", tools.ChangeFilter{})
	require.ErrorContains(t, err, "no live sign-in")
	require.Empty(t, *got)

	// changesServer asserts the bearer: it accepts "user-jwt" only.
	_, err = c.ListChanges(auth.WithRunSession(context.Background(), "own-session-owner", "user-jwt"), "own-session-owner", "proj", tools.ChangeFilter{})
	require.NoError(t, err)
	require.Len(t, *got, 1)
}

func TestChangeControllerNeedsALiveSession(t *testing.T) {
	c := &Controller{session: func(context.Context, string) (string, bool) { return "", false }}
	_, err := c.ListChanges(context.Background(), "owner", "proj", tools.ChangeFilter{})
	require.ErrorContains(t, err, "no live sign-in")
	// The user's state to fix, so INFO, not an ERROR issue (prod 0fb2d2a9).
	require.True(t, svcerr.IsUserError(err))
}

// A ChangesService refusal is graded by who must act on it: a change id that
// does not exist is the caller's, a reasonless permission refusal is ours.
func TestChangeAPIErrorClass(t *testing.T) {
	for _, tc := range []struct {
		err  *tools.ChangeAPIError
		want svcerr.Class
	}{
		{&tools.ChangeAPIError{Code: "not_found", Message: "change not found"}, svcerr.ClassUser},
		{&tools.ChangeAPIError{Code: "failed_precondition", Reason: "change_revision_conflict"}, svcerr.ClassUser},
		{&tools.ChangeAPIError{Code: "permission_denied", Reason: "agent_credential_required"}, svcerr.ClassUser},
		{&tools.ChangeAPIError{Code: "permission_denied"}, svcerr.ClassServer},
		{&tools.ChangeAPIError{Code: "internal"}, svcerr.ClassServer},
	} {
		require.Equal(t, tc.want, svcerr.Classify(tc.err), "%+v", tc.err)
	}
}

const protoReadout = `{"changeId":"chg-1","key":"new-checkout","run":{"id":"r_abcdefgh","kind":"experiment"},"verdict":"CHANGE_READOUT_VERDICT_INCONCLUSIVE","reason":"below_min_sample","arms":[{"variant":"control","weightBp":5000,"assigned":"40","windowComplete":"30","conversions":"3","rate":0.1,"ciLow":0.034,"ciHigh":0.256,"pending":"10","expectedAssigned":41.5},{"variant":"treatment","weightBp":5000,"assigned":"43","windowComplete":"31","rate":0,"ciHigh":0.11}],"comparisons":[{"treatment":"treatment","control":"control","absLift":-0.1,"diffCiLow":-0.25,"diffCiHigh":0.02,"pValue":0.07,"alpha":0.05,"verdict":"CHANGE_READOUT_VERDICT_INCONCLUSIVE","reason":"below_min_sample"}],"srm":{"skipped":true},"assigned":"83","pending":"22","readoutStart":"2026-11-19T10:00:00Z","readoutEnd":"2026-11-20T10:00:00Z","readoutEndReason":"now","metric":{"event":"checkout_completed","windowHours":168,"minSamplePerArm":"100","controlVariant":"control"},"alpha":0.05,"horizonNote":"Decide once."}`

func TestChangeControllerReadsTheReadout(t *testing.T) {
	srv, got := changesServer(t, func(_ string, _ map[string]any, w http.ResponseWriter) { _, _ = io.WriteString(w, protoReadout) })
	c := testChangeController(srv, &fakeChangeEnvs{})
	r, err := c.GetChangeReadout(context.Background(), "owner", "chg-1", "")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"_method": changesServicePath + "GetChangeReadout", "changeId": "chg-1"}, (*got)[0], "no run id lets the server pick")
	require.Equal(t, "inconclusive", r.Verdict)
	require.Equal(t, "r_abcdefgh", r.RunID)
	require.Equal(t, int64(40), r.Arms[0].Assigned)
	require.Equal(t, int64(0), r.Arms[1].Conversions, "a zero value protojson omits")
	require.InDelta(t, 0.256, r.Arms[0].CIHigh, 1e-9)
	require.Nil(t, r.Comparisons[0].RelLift)
	require.Equal(t, "inconclusive", r.Comparisons[0].Verdict)
	require.True(t, r.SRM.Skipped)
	require.Equal(t, int64(100), r.Metric.MinSamplePerArm)
	require.Equal(t, int64(83), r.Assigned)
}

// linkedChangeController is a controller for a chat whose project has no forge
// name and these apps linked to it. It records the ListChanges requests.
func linkedChangeController(t *testing.T, envs *fakeChangeEnvs, apps ...string) (*Controller, *[]map[string]any) {
	t.Helper()
	srv, got := changesServer(t, func(_ string, _ map[string]any, w http.ResponseWriter) { _, _ = io.WriteString(w, `{}`) })
	c := testChangeController(srv, envs)
	org := "org-1"
	c.projects = fakeChangeProjects{project: &db.Project{OrgID: &org}, linked: apps}
	return c, got
}

func TestChangeControllerDefaultsToTheOnlyLinkedApp(t *testing.T) {
	c, got := linkedChangeController(t, &fakeChangeEnvs{}, "shop")
	_, err := c.ListChanges(context.Background(), "owner", "proj", tools.ChangeFilter{})
	require.NoError(t, err)
	require.Equal(t, "shop", (*got)[0]["project"])

	// An environment named by its id is read whatever app it belongs to.
	_, err = c.ListChanges(context.Background(), "owner", "proj", tools.ChangeFilter{Environment: "env-prod"})
	require.NoError(t, err)
	require.NotContains(t, (*got)[1], "project")
	require.Equal(t, "env-prod", (*got)[1]["environmentId"])
}

func TestChangeControllerAsksWhichOfSeveralApps(t *testing.T) {
	c, got := linkedChangeController(t, &fakeChangeEnvs{}, "shop-admin", "shop")
	const ask = "This project has shop and shop-admin. Say which with project, or name the environment by its id"

	_, err := c.ListChanges(context.Background(), "owner", "proj", tools.ChangeFilter{})
	require.ErrorContains(t, err, ask)
	_, err = c.CreateChange(context.Background(), "owner", "proj", tools.ChangeCreate{Key: "new-checkout"})
	require.ErrorContains(t, err, ask)
	require.Empty(t, *got, "nothing reaches the control plane until the caller says which")

	_, err = c.ListChanges(context.Background(), "owner", "proj", tools.ChangeFilter{Project: "shop"})
	require.NoError(t, err)
	require.Equal(t, "shop", (*got)[0]["project"])

	// One environment, by its id or by a name only one of them has.
	for i, env := range []string{"env-prod", "prod"} {
		_, err = c.ListChanges(context.Background(), "owner", "proj", tools.ChangeFilter{Environment: env})
		require.NoError(t, err, env)
		require.Equal(t, "env-prod", (*got)[i+1]["environmentId"], env)
		require.NotContains(t, (*got)[i+1], "project", env)
	}
}

// A forge name stays the default however many apps the project has.
func TestChangeControllerKeepsTheForgeNameAsTheDefault(t *testing.T) {
	c, got := linkedChangeController(t, &fakeChangeEnvs{}, "admin", "blog")
	org, name := "org-1", "shop"
	c.projects = fakeChangeProjects{project: &db.Project{OrgID: &org, ForgeProjectName: &name}, linked: []string{"admin", "blog"}}
	_, err := c.ListChanges(context.Background(), "owner", "proj", tools.ChangeFilter{})
	require.NoError(t, err)
	require.Equal(t, "shop", (*got)[0]["project"])
}
