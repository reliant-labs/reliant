package controlplaneroutes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

type fakeLinkStore struct {
	calls []db.LinkAppToProjectInput
	res   db.LinkAppToProjectResult
	err   error
}

func (s *fakeLinkStore) LinkAppToProject(_ context.Context, in db.LinkAppToProjectInput) (db.LinkAppToProjectResult, error) {
	s.calls = append(s.calls, in)
	return s.res, s.err
}

const linkBody = `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer",` +
	`"remote":"github.com/acme/shop","subpath":"apps/web","project_hint":"p-hint","dry_run":false}`

// linkSubpath is a relative subpath of exactly n bytes.
func linkSubpath(n int) string { return strings.Repeat("a/", n/2) + strings.Repeat("b", n%2) }

// linkSubpathBody is a valid request whose subpath is exactly n bytes.
func linkSubpathBody(n int) string {
	return `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer","subpath":"` + linkSubpath(n) + `"}`
}

func TestLinkAppToProject(t *testing.T) {
	t.Parallel()
	secret := "internal-secret"
	member := fakeMembership{member: true, ok: true}
	created := db.LinkAppToProjectResult{Outcome: "created", ProjectID: "p1", LinkedBy: "created"}
	full := db.LinkAppToProjectInput{OrgID: "o1", AppID: "a1", AppName: "shop", OwnerUserID: "u1",
		Remote: "github.com/acme/shop", Subpath: "apps/web", ProjectHint: "p-hint"}
	minimal := db.LinkAppToProjectInput{OrgID: "o1", AppID: "a1", AppName: "shop", OwnerUserID: "u1"}
	tests := []struct {
		name      string
		method    string
		auth      string
		secret    string
		body      string
		members   OrgMembership
		res       db.LinkAppToProjectResult
		storeErr  error
		want      int
		wantBody  string
		wantInput *db.LinkAppToProjectInput
	}{
		{name: "created", res: created, want: http.StatusOK,
			wantBody: `{"outcome":"created","project_id":"p1","linked_by":"created","dry_run":false}`, wantInput: &full},
		{name: "no remote, org owner", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"org_owner","remote":""}`,
			res: created, want: http.StatusOK, wantInput: &minimal},
		{name: "dry run, held", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"org_owner","dry_run":true}`,
			res: db.LinkAppToProjectResult{Outcome: "held_by_deleted_project", DryRun: true}, want: http.StatusOK,
			wantBody:  `{"outcome":"held_by_deleted_project","project_id":"","linked_by":"","dry_run":true}`,
			wantInput: &db.LinkAppToProjectInput{OrgID: "o1", AppID: "a1", AppName: "shop", OwnerUserID: "u1", DryRun: true}},
		{name: "get refused", method: http.MethodGet, want: http.StatusMethodNotAllowed},
		{name: "no token", auth: "-", want: http.StatusUnauthorized},
		{name: "a user's token", auth: "Bearer not-a-jwt", want: http.StatusUnauthorized},
		{name: "wrong secret", auth: "Bearer " + sign(t, "other"), want: http.StatusUnauthorized},
		{name: "unset secret", secret: "-", want: http.StatusUnauthorized},
		{name: "bad json", body: `{`, want: http.StatusBadRequest},
		{name: "unknown field", body: strings.TrimSuffix(linkBody, "}") + `,"user_id":"u1"}`, want: http.StatusBadRequest},
		{name: "trailing data", body: linkBody + `{}`, want: http.StatusBadRequest},
		{name: "no app id", body: `{"org_id":"o1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer"}`, want: http.StatusBadRequest},
		{name: "no owner", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_reason":"deployer"}`, want: http.StatusBadRequest},
		{name: "blank app", body: `{"org_id":"o1","app_id":"a1","app_name":" ","owner_user_id":"u1","owner_reason":"deployer"}`, want: http.StatusBadRequest},
		{name: "padded org", body: `{"org_id":" o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer"}`, want: http.StatusBadRequest},
		{name: "unknown owner reason", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"agent"}`, want: http.StatusBadRequest},
		{name: "remote not canonical", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer","remote":"https://github.com/acme/shop.git"}`, want: http.StatusBadRequest},
		{name: "local remote", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer","remote":"/home/me/shop"}`, want: http.StatusBadRequest},
		{name: "escaping subpath", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer","subpath":"../x"}`, want: http.StatusBadRequest},
		{name: "newline in hint", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer","project_hint":"p\n"}`, want: http.StatusBadRequest},
		{name: "oversized field", body: `{"org_id":"o1","app_id":"a1","app_name":"` + strings.Repeat("x", 513) + `","owner_user_id":"u1","owner_reason":"deployer"}`, want: http.StatusBadRequest},
		{name: "subpath at the bound", body: linkSubpathBody(appSubpathMax), res: created, want: http.StatusOK,
			wantInput: &db.LinkAppToProjectInput{OrgID: "o1", AppID: "a1", AppName: "shop", OwnerUserID: "u1", Subpath: linkSubpath(appSubpathMax)}},
		{name: "subpath over the bound", body: linkSubpathBody(appSubpathMax + 1), want: http.StatusBadRequest},
		{name: "oversized body", body: `{"org_id":"o1","app_id":"a1","app_name":"shop","owner_user_id":"u1","owner_reason":"deployer","project_hint":"` + strings.Repeat("x", ensureProjectBodyMax) + `"}`, want: http.StatusBadRequest},
		{name: "not member", members: fakeMembership{ok: true}, want: http.StatusForbidden, wantBody: `{"code":"not_member"}`},
		{name: "no orgs", members: fakeMembership{}, want: http.StatusForbidden, wantBody: `{"code":"not_member"}`},
		{name: "membership outage", members: fakeMembership{ok: true, err: errors.New("down")}, want: http.StatusServiceUnavailable},
		{name: "store error", storeErr: errors.New("db"), want: http.StatusServiceUnavailable, wantInput: &full},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			method, body, sec, members := http.MethodPost, linkBody, secret, OrgMembership(member)
			if tt.method != "" {
				method = tt.method
			}
			if tt.body != "" {
				body = tt.body
			}
			if tt.secret == "-" {
				sec = ""
			}
			if tt.members != nil {
				members = tt.members
			}
			auth := "Bearer " + sign(t, secret)
			if tt.auth == "-" {
				auth = ""
			} else if tt.auth != "" {
				auth = tt.auth
			}
			store := &fakeLinkStore{res: tt.res, err: tt.storeErr}
			req := httptest.NewRequest(method, LinkAppToProjectPath, strings.NewReader(body))
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			w := httptest.NewRecorder()
			NewLinkAppToProjectHandler(store, members, oneKey(t, sec)).ServeHTTP(w, req)
			require.Equal(t, tt.want, w.Code, w.Body.String())
			if tt.wantBody != "" {
				assert.JSONEq(t, tt.wantBody, w.Body.String())
			}
			if tt.wantInput != nil {
				require.Len(t, store.calls, 1)
				assert.Equal(t, *tt.wantInput, store.calls[0])
			} else {
				assert.Empty(t, store.calls, "nothing is written")
			}
		})
	}
}

func TestLinkAppToProjectNilMembershipFailsClosed(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodPost, LinkAppToProjectPath, strings.NewReader(linkBody))
	req.Header.Set("Authorization", "Bearer "+sign(t, "s"))
	w := httptest.NewRecorder()
	NewLinkAppToProjectHandler(&fakeLinkStore{}, nil, oneKey(t, "s")).ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
