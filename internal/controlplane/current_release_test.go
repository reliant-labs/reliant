// Copyright (c) 2026 Reliant Labs
package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// The client speaks the contract control-plane serves: the path of
// DeployInternalService.GetCurrentRelease, the internal-service bearer, the
// request's protojson names, and the release's commits with their states.
func TestGetCurrentRelease_SpeaksTheVendoredContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/deploy_internal.proto")
	require.NoError(t, err)
	src := string(raw)
	require.Contains(t, src, "package controlplane.v1;")
	require.Contains(t, src, "rpc GetCurrentRelease(GetCurrentReleaseRequest) returns (GetCurrentReleaseResponse)")
	assert.Equal(t, []string{"environment", "orgId", "project"}, protoFields(t, src, "GetCurrentReleaseRequest"))
	assert.Equal(t, []string{"environmentId", "release"}, protoFields(t, src, "GetCurrentReleaseResponse"))
	assert.Subset(t, protoFields(t, src, "CurrentRelease"),
		[]string{"components", "forge", "forgeVersion", "head", "promotedAt", "promotionId", "releaseId", "version"})
	assert.Equal(t, []string{"commit", "repo", "state", "tag"}, protoFields(t, src, "ReleaseSourceCommit"))
	assert.Subset(t, protoFields(t, src, "ReleaseComponentCommit"), []string{"commit", "name", "repo", "state"})
	for _, v := range []string{"RELEASE_COMMIT_STATE_CLEAN = 1;", "RELEASE_COMMIT_STATE_DIRTY = 2;", "RELEASE_COMMIT_STATE_UNKNOWN = 3;"} {
		require.Contains(t, src, v)
	}

	var path, bearer string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, bearer = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		_, _ = w.Write([]byte(`{"environmentId":"env-1","release":{
			"releaseId":"rel-1","version":"v1.58.1","promotionId":"pro-1","promotedAt":"2026-12-16T10:00:00Z",
			"head":{"repo":"github.com/reliant-labs/control-plane","commit":"c0ffee","tag":"v1.58.1","state":"RELEASE_COMMIT_STATE_CLEAN"},
			"components":[
				{"name":"reliant-web","repo":"github.com/reliant-labs/reliant","ref":"abc","commit":"abc123","state":"RELEASE_COMMIT_STATE_DIRTY"},
				{"name":"other","repo":"github.com/o/x","state":3}],
			"forgeVersion":"v1.33.1-0.20261215025819-516f76b8ce92",
			"forge":{"commit":"516f76b8ce92","state":1},
			"targets":["api"],
			"recordedGates":[{"name":"apply","status":"passed","summary":"applied","finishedAt":"2026-12-16T10:00:00Z"}]}}`))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s")})

	got, err := c.GetCurrentRelease(context.Background(), "org-1", "control-plane", "prod")
	require.NoError(t, err)
	assert.Equal(t, "/controlplane.v1.DeployInternalService/GetCurrentRelease", path)
	assert.Equal(t, "Bearer signed-s", bearer)
	assert.Equal(t, map[string]any{"orgId": "org-1", "project": "control-plane", "environment": "prod"}, body)
	assert.Equal(t, &CurrentRelease{
		EnvironmentID: "env-1", ReleaseID: "rel-1", Version: "v1.58.1", PromotionID: "pro-1",
		PromotedAt:    time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC),
		Targets:       []string{"api"},
		RecordedGates: []ReleaseRecordedGate{{Name: "apply", Status: "passed", Summary: "applied", FinishedAt: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}},
		Head:          ReleaseCommit{Repo: "github.com/reliant-labs/control-plane", Commit: "c0ffee", Tag: "v1.58.1", State: ReleaseCommitClean},
		Components: []ReleaseComponent{
			{Name: "reliant-web", ReleaseCommit: ReleaseCommit{Repo: "github.com/reliant-labs/reliant", Commit: "abc123", State: ReleaseCommitDirty}},
			{Name: "other", ReleaseCommit: ReleaseCommit{Repo: "github.com/o/x", State: ReleaseCommitUnknown}},
		},
		ForgeVersion: "v1.33.1-0.20261215025819-516f76b8ce92",
		Forge:        ReleaseCommit{Commit: "516f76b8ce92", State: ReleaseCommitClean},
	}, got)
}

// An environment never promoted to is no release; one not the org's is
// ErrEnvironmentNotFound; a control plane without the service, or no
// identity to sign with, is ErrCurrentReleaseUnsupported; an unspecified
// state is never clean.
func TestGetCurrentRelease_Answers(t *testing.T) {
	answer, status := `{"environmentId":"env-1"}`, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s")})
	ctx := context.Background()

	got, err := c.GetCurrentRelease(ctx, "org-1", "cp", "prod")
	require.NoError(t, err)
	assert.Nil(t, got, "never promoted")

	answer = `{"release":{"version":"v1","head":{"commit":"c1"}}}`
	got, err = c.GetCurrentRelease(ctx, "org-1", "cp", "prod")
	require.NoError(t, err)
	assert.Equal(t, ReleaseCommitUnknown, got.Head.State, "UNSPECIFIED is not clean")

	status, answer = http.StatusNotFound, `{"code":"not_found","message":"environment not found"}`
	_, err = c.GetCurrentRelease(ctx, "org-1", "cp", "prod")
	require.ErrorIs(t, err, ErrEnvironmentNotFound)

	status, answer = http.StatusServiceUnavailable, `{"code":"unavailable","message":"database"}`
	_, err = c.GetCurrentRelease(ctx, "org-1", "cp", "prod")
	var refusal *ProjectOrgMoveError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "unavailable", refusal.Code)

	status, answer = http.StatusNotFound, ""
	_, err = c.GetCurrentRelease(ctx, "org-1", "cp", "prod")
	require.ErrorIs(t, err, ErrCurrentReleaseUnsupported)

	status, answer = http.StatusNotImplemented, `{"code":"unimplemented"}`
	_, err = c.GetCurrentRelease(ctx, "org-1", "cp", "prod")
	require.ErrorIs(t, err, ErrCurrentReleaseUnsupported)

	unsigned := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}})
	_, err = unsigned.GetCurrentRelease(ctx, "org-1", "cp", "prod")
	require.ErrorIs(t, err, ErrCurrentReleaseUnsupported)
}
