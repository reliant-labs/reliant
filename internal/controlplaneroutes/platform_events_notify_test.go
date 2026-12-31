package controlplaneroutes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

type fakeDoorbell struct {
	mu   sync.Mutex
	orgs []string
}

func (b *fakeDoorbell) Ring(orgID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.orgs = append(b.orgs, orgID)
}

// The doorbell takes only the internal-service JWT, and only the org from
// its body: a cursor (or any field control-plane adds later) is no reason to
// refuse it, and nothing in it is acted on.
func TestPlatformEventsNotify(t *testing.T) {
	t.Parallel()
	secret := "internal-secret"
	tests := []struct {
		name     string
		method   string
		auth     string
		secret   string
		body     string
		want     int
		wantRing []string
	}{
		{name: "rung", body: `{"org_id":"org-acme","cursor":"42"}`, want: http.StatusAccepted, wantRing: []string{"org-acme"}},
		{name: "a field added later", body: `{"org_id":"org-acme","seq":42,"types":["release.promoted"]}`, want: http.StatusAccepted, wantRing: []string{"org-acme"}},
		{name: "get refused", method: http.MethodGet, want: http.StatusMethodNotAllowed},
		{name: "no token", auth: "-", want: http.StatusUnauthorized},
		{name: "a user's token", auth: "Bearer not-a-jwt", want: http.StatusUnauthorized},
		{name: "wrong secret", auth: "Bearer " + sign(t, "other"), want: http.StatusUnauthorized},
		{name: "unset secret", secret: "-", want: http.StatusUnauthorized},
		{name: "bad json", body: `{`, want: http.StatusBadRequest},
		{name: "no org", body: `{"cursor":"42"}`, want: http.StatusBadRequest},
		{name: "an org with spaces", body: `{"org_id":"org acme"}`, want: http.StatusBadRequest},
		{name: "an org that is not an id", body: `{"org_id":"` + strings.Repeat("a", 300) + `"}`, want: http.StatusBadRequest},
		{name: "a body too large", body: `{"org_id":"org-acme","pad":"` + strings.Repeat("x", 8<<10) + `"}`, want: http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bell := &fakeDoorbell{}
			s := secret
			if tc.secret == "-" {
				s = ""
			}
			method := tc.method
			if method == "" {
				method = http.MethodPost
			}
			req := httptest.NewRequest(method, PlatformEventsNotifyPath, strings.NewReader(tc.body))
			switch tc.auth {
			case "":
				req.Header.Set("Authorization", "Bearer "+sign(t, secret))
			case "-":
			default:
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			NewPlatformEventsNotifyHandler(bell, oneKey(t, s)).ServeHTTP(rec, req)
			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantRing, bell.orgs)
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		})
	}
}
