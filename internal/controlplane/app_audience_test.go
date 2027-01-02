// Copyright (c) 2026 Reliant Labs
package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// audienceFields is the protojson names of message's fields in src, options and
// all.
func audienceFields(t *testing.T, src, message string) []string {
	t.Helper()
	body := regexp.MustCompile(`(?s)message ` + message + ` \{(.*?)\n\}`).FindStringSubmatch(src)
	require.NotNil(t, body, "the vendored contract declares %s", message)
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^  (?:repeated )?[\w.]+ (\w+) = \d+(?:;| \[)`).FindAllStringSubmatch(body[1], -1) {
		parts := strings.Split(m[1], "_")
		for i := 1; i < len(parts); i++ {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
		out = append(out, strings.Join(parts, ""))
	}
	sort.Strings(out)
	return out
}

// The client speaks the contract control-plane built
// (testdata/app_access_internal.proto): the path, the internal-service bearer,
// exactly the request's protojson field names and the enums' names.
func TestSetAppAudience_SpeaksTheVendoredContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/app_access_internal.proto")
	require.NoError(t, err)
	src := string(raw)
	require.Contains(t, src, "package controlplane.v1;")
	require.Contains(t, src, "service AppAccessInternalService {")
	require.Contains(t, src, "rpc SetAppAudience(SetAppAudienceRequest)")
	for _, a := range []AppAudience{AppAudiencePrivate, AppAudiencePeople, AppAudienceOrg} {
		assert.Contains(t, src, "  "+string(a)+" = ")
	}

	var path, auth string
	var body map[string]any
	var answer AppAudienceOutcome
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		_, _ = w.Write([]byte(`{"outcome":"SET_APP_AUDIENCE_OUTCOME_` + string(answer) + `"}`))
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s"), HTTPClient: srv.Client()})

	statement := AppAudienceStatement{
		OrgID: "org", AppID: "app-1", ProjectID: "p1", OwnerUserID: "u1", Audience: AppAudiencePeople,
		ReaderUserIDs: []string{"u2"}, Version: 1830000000000001, ChosenByPerson: true,
	}
	for _, answer = range []AppAudienceOutcome{AppAudienceApplied, AppAudienceStale, AppAudienceHeldPrivate} {
		assert.Contains(t, src, "SET_APP_AUDIENCE_OUTCOME_"+string(answer)+" = ")
		got, err := c.SetAppAudience(context.Background(), statement)
		require.NoError(t, err)
		assert.Equal(t, answer, got)
	}
	assert.Equal(t, "/controlplane.v1.AppAccessInternalService/SetAppAudience", path)
	assert.Equal(t, "Bearer signed-s", auth)

	keys := make([]string, 0, len(body))
	for k := range body {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	assert.Equal(t, audienceFields(t, src, "SetAppAudienceRequest"), keys)
	assert.Equal(t, []string{"outcome"}, audienceFields(t, src, "SetAppAudienceResponse"))
	assert.Equal(t, "1830000000000001", body["version"], "an int64 is a string in protojson")
	assert.Equal(t, []any{"u2"}, body["readerUserIds"])
}

// Only a 404 that says app_not_found is an app the org does not have. A 404
// with no code and UNIMPLEMENTED are a control plane without the service;
// anything else is a refusal to retry.
func TestSetAppAudience_TellsTheRefusalsApart(t *testing.T) {
	var status int
	var code, reason string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if reason != "" {
			w.Header().Set("X-Forge-Error-Reason", reason)
		}
		w.WriteHeader(status)
		if code != "" {
			_, _ = w.Write([]byte(`{"code":"` + code + `","message":"no"}`))
		}
	}))
	defer srv.Close()
	c := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}, Sign: signWith("s"), HTTPClient: srv.Client()})
	call := func() error {
		_, err := c.SetAppAudience(context.Background(), AppAudienceStatement{OrgID: "org", AppID: "app-1", Audience: AppAudiencePrivate, Version: 1})
		return err
	}

	status, code, reason = http.StatusNotFound, "not_found", "app_not_found"
	assert.ErrorIs(t, call(), ErrAppAudienceAppNotFound)

	status, code, reason = http.StatusNotFound, "not_found", ""
	err := call()
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrAppAudienceAppNotFound)
	assert.NotErrorIs(t, err, ErrAppAudienceUnsupported)
	assert.NotErrorIs(t, err, ErrAppAudienceUnreachable)

	status, code, reason = http.StatusNotFound, "", ""
	assert.ErrorIs(t, call(), ErrAppAudienceUnsupported)

	status, code, reason = http.StatusNotImplemented, "unimplemented", ""
	assert.ErrorIs(t, call(), ErrAppAudienceUnsupported)

	status, code, reason = http.StatusInternalServerError, "internal", ""
	err = call()
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrAppAudienceAppNotFound)
	assert.NotErrorIs(t, err, ErrAppAudienceUnreachable)

	status, code, reason = http.StatusOK, "", ""
	assert.Error(t, call(), "no outcome is not an answer")

	srv.Close()
	assert.ErrorIs(t, call(), ErrAppAudienceUnreachable)

	unsigned := New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: srv.URL}})
	_, err = unsigned.SetAppAudience(context.Background(), AppAudienceStatement{})
	assert.ErrorIs(t, err, ErrAppAudienceUnsupported)
}
