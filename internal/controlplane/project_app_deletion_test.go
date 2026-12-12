// Copyright (c) 2026 Reliant Labs
package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// The client speaks the contract control-plane built
// (testdata/project_app_deletion_internal.proto): each rpc's path, the
// internal-service bearer, exactly the request's protojson field names, the
// outcome enum's names, and the refusal reasons it branches on.
func TestProjectAppDeletion_SpeaksTheVendoredContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/project_app_deletion_internal.proto")
	require.NoError(t, err)
	src := string(raw)
	require.Contains(t, src, "package controlplane.v1;")
	require.Contains(t, src, "service ProjectAppDeletionInternalService {")

	var path, auth string
	var body map[string]any
	answer := `{"outcome":"PROJECT_APP_DELETION_OUTCOME_SCHEDULED","purgeAfter":"2030-01-08T00:00:00Z","stoppedDeploymentIds":["d1"]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s"), HTTPClient: srv.Client()})
	call := ProjectAppDeletionCall{OrgID: "org", App: "shop", ProjectID: "p1", RequestKey: "project-delete:p1:1", ActorUserID: "u1", ProjectName: "Shop"}

	for _, rpc := range []struct {
		name string
		do   func() (ProjectAppDeletionResult, error)
	}{
		{"ScheduleAppDeletionForProjectDelete", func() (ProjectAppDeletionResult, error) {
			return c.ScheduleAppDeletionForProjectDelete(context.Background(), call)
		}},
		{"CancelAppDeletionForProjectRestore", func() (ProjectAppDeletionResult, error) {
			return c.CancelAppDeletionForProjectRestore(context.Background(), call)
		}},
		{"AdvanceAppPurgeForProjectPurge", func() (ProjectAppDeletionResult, error) {
			return c.AdvanceAppPurgeForProjectPurge(context.Background(), call)
		}},
	} {
		require.Contains(t, src, "rpc "+rpc.name+"("+rpc.name+"Request) returns ("+rpc.name+"Response)")
		res, err := rpc.do()
		require.NoError(t, err)
		assert.Equal(t, "/controlplane.v1.ProjectAppDeletionInternalService/"+rpc.name, path)
		assert.Equal(t, "Bearer signed-s", auth)
		assert.Equal(t, protojsonNames(t, src, rpc.name+"Request"), keys(body))
		assert.Equal(t, AppDeletionScheduled, res.Outcome)
		require.NotNil(t, res.PurgeAfter)
		assert.True(t, res.PurgeAfter.Equal(time.Date(2030, 1, 8, 0, 0, 0, 0, time.UTC)))
		assert.Contains(t, protojsonNames(t, src, rpc.name+"Response"), "purgeAfter")
	}
	for _, o := range []ProjectAppDeletionOutcome{AppDeletionScheduled, AppDeletionAlreadyScheduled, AppDeletionCancelled, AppDeletionNotThisRequest, AppDeletionPurgeAdvanced} {
		assert.Contains(t, src, "PROJECT_APP_DELETION_OUTCOME_"+string(o)+" =")
	}
	for _, reason := range []string{ReasonAppDeletionAdminRequired, ReasonAppDeletionActorNotLive, ReasonAppDeletionAppNotFound,
		ReasonAppDeletionProtectedEnvironment, ReasonAppDeletionDisabled, ReasonAppDeletionPurgeStarted} {
		assert.Contains(t, src, reason, "the vendored contract names reason %s", reason)
	}
}

// A refusal carries its code and reason; a control plane that predates the
// service is ErrProjectAppDeletionUnsupported, which the caller retries.
func TestProjectAppDeletion_Refusals(t *testing.T) {
	status, code, reason := http.StatusForbidden, "permission_denied", ReasonAppDeletionAdminRequired
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if reason != "" {
			w.Header().Set("X-Forge-Error-Reason", reason)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"code":"` + code + `","message":"no"}`))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s"), HTTPClient: srv.Client()})

	_, err := c.ScheduleAppDeletionForProjectDelete(context.Background(), ProjectAppDeletionCall{App: "shop"})
	var refused *ProjectOrgMoveError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, ReasonAppDeletionAdminRequired, refused.Reason)
	assert.True(t, refused.Permanent())

	status, code, reason = http.StatusNotImplemented, "unimplemented", ""
	_, err = c.ScheduleAppDeletionForProjectDelete(context.Background(), ProjectAppDeletionCall{App: "shop"})
	assert.True(t, errors.Is(err, ErrProjectAppDeletionUnsupported), "got %v", err)
}

// protojsonNames is the protojson names of message's scalar and repeated
// fields in the vendored proto.
func protojsonNames(t *testing.T, src, message string) []string {
	t.Helper()
	body := regexp.MustCompile(`(?s)message ` + message + ` \{(.*?)\n\}`).FindStringSubmatch(src)
	require.NotNil(t, body, "the vendored contract declares %s", message)
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^\s+(?:repeated )?[\w.]+ (\w+) = \d+;`).FindAllStringSubmatch(body[1], -1) {
		parts := strings.Split(m[1], "_")
		for i := 1; i < len(parts); i++ {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
		out = append(out, strings.Join(parts, ""))
	}
	sort.Strings(out)
	return out
}
