package controlplaneroutes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

type fakeDeleteCreatedStore struct {
	calls []db.DeleteProjectCreatedForAppInput
	res   db.DeleteProjectCreatedForAppResult
	err   error
}

func (s *fakeDeleteCreatedStore) DeleteProjectCreatedForApp(_ context.Context, in db.DeleteProjectCreatedForAppInput) (db.DeleteProjectCreatedForAppResult, error) {
	s.calls = append(s.calls, in)
	return s.res, s.err
}

const deleteCreatedBody = `{"org_id":"o1","app_name":"shop","hosted_app_id":"a1","actor":"agent-sandbox-ttl"}`

func TestDeleteProjectCreatedForApp(t *testing.T) {
	t.Parallel()
	secret := "internal-secret"
	full := db.DeleteProjectCreatedForAppInput{OrgID: "o1", AppName: "shop", HostedAppID: "a1", By: "system:agent-sandbox-ttl"}
	tests := []struct {
		name      string
		method    string
		auth      string
		secret    string
		body      string
		res       db.DeleteProjectCreatedForAppResult
		storeErr  error
		want      int
		wantBody  string
		wantInput *db.DeleteProjectCreatedForAppInput
	}{
		{name: "deleted", res: db.DeleteProjectCreatedForAppResult{Outcome: "deleted", ProjectID: "p1", PausedTriggerIDs: []string{"t1"}},
			want: http.StatusOK, wantBody: `{"outcome":"deleted","project_id":"p1","reason":""}`, wantInput: &full},
		{name: "kept", res: db.DeleteProjectCreatedForAppResult{Outcome: "kept", ProjectID: "p1", Reason: "has_repository"},
			want: http.StatusOK, wantBody: `{"outcome":"kept","project_id":"p1","reason":"has_repository"}`, wantInput: &full},
		{name: "no link, no app id", body: `{"org_id":"o1","app_name":"shop","actor":"agent-sandbox-ttl"}`,
			res: db.DeleteProjectCreatedForAppResult{Outcome: "no_link"}, want: http.StatusOK,
			wantBody:  `{"outcome":"no_link","project_id":"","reason":""}`,
			wantInput: &db.DeleteProjectCreatedForAppInput{OrgID: "o1", AppName: "shop", By: "system:agent-sandbox-ttl"}},
		{name: "get refused", method: http.MethodGet, want: http.StatusMethodNotAllowed},
		{name: "no token", auth: "-", want: http.StatusUnauthorized},
		{name: "a user's token", auth: "Bearer not-a-jwt", want: http.StatusUnauthorized},
		{name: "wrong secret", auth: "Bearer " + sign(t, "other"), want: http.StatusUnauthorized},
		{name: "unset secret", secret: "-", want: http.StatusUnauthorized},
		{name: "bad json", body: `{`, want: http.StatusBadRequest},
		{name: "unknown field", body: strings.TrimSuffix(deleteCreatedBody, "}") + `,"project_id":"p1"}`, want: http.StatusBadRequest},
		{name: "trailing data", body: deleteCreatedBody + `{}`, want: http.StatusBadRequest},
		{name: "no org", body: `{"app_name":"shop","actor":"agent-sandbox-ttl"}`, want: http.StatusBadRequest},
		{name: "padded org", body: `{"org_id":" o1","app_name":"shop","actor":"agent-sandbox-ttl"}`, want: http.StatusBadRequest},
		{name: "blank app", body: `{"org_id":"o1","app_name":" ","actor":"agent-sandbox-ttl"}`, want: http.StatusBadRequest},
		{name: "padded app id", body: `{"org_id":"o1","app_name":"shop","hosted_app_id":"a1 ","actor":"agent-sandbox-ttl"}`, want: http.StatusBadRequest},
		{name: "no actor", body: `{"org_id":"o1","app_name":"shop"}`, want: http.StatusBadRequest},
		{name: "actor not a label", body: `{"org_id":"o1","app_name":"shop","actor":"sweeper bot"}`, want: http.StatusBadRequest},
		{name: "oversized actor", body: `{"org_id":"o1","app_name":"shop","actor":"` + strings.Repeat("x", deleteActorMax+1) + `"}`, want: http.StatusBadRequest},
		{name: "oversized field", body: `{"org_id":"o1","app_name":"` + strings.Repeat("x", 513) + `","actor":"agent-sandbox-ttl"}`, want: http.StatusBadRequest},
		{name: "newline in app", body: `{"org_id":"o1","app_name":"shop\n","actor":"agent-sandbox-ttl"}`, want: http.StatusBadRequest},
		{name: "store error", storeErr: errors.New("db"), want: http.StatusServiceUnavailable, wantInput: &full},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			method, body, sec := http.MethodPost, deleteCreatedBody, secret
			if tt.method != "" {
				method = tt.method
			}
			if tt.body != "" {
				body = tt.body
			}
			if tt.secret == "-" {
				sec = ""
			}
			auth := "Bearer " + sign(t, secret)
			if tt.auth == "-" {
				auth = ""
			} else if tt.auth != "" {
				auth = tt.auth
			}
			store := &fakeDeleteCreatedStore{res: tt.res, err: tt.storeErr}
			req := httptest.NewRequest(method, DeleteProjectCreatedForAppPath, strings.NewReader(body))
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			w := httptest.NewRecorder()
			before := time.Now()
			NewDeleteProjectCreatedForAppHandler(store, oneKey(t, sec)).ServeHTTP(w, req)
			require.Equal(t, tt.want, w.Code, w.Body.String())
			assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			if tt.wantBody != "" {
				assert.JSONEq(t, tt.wantBody, w.Body.String())
			}
			if tt.wantInput != nil {
				require.Len(t, store.calls, 1)
				got := store.calls[0]
				assert.False(t, got.DeleteAfter.Before(before), "due now: the app's grace is control-plane's")
				got.DeleteAfter = time.Time{}
				assert.Equal(t, *tt.wantInput, got)
			} else {
				assert.Empty(t, store.calls, "nothing is written")
			}
		})
	}
}

func TestDeleteProjectCreatedForAppNilStoreFailsClosed(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodPost, DeleteProjectCreatedForAppPath, strings.NewReader(deleteCreatedBody))
	req.Header.Set("Authorization", "Bearer "+sign(t, "s"))
	w := httptest.NewRecorder()
	NewDeleteProjectCreatedForAppHandler(nil, oneKey(t, "s")).ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
