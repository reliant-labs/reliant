package accesstokenclient

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// The wire contract of ResolveEntitledOrgs as control-plane serves it
// (internal/handlers/access_token_internal, wire_json_test.go there): the
// request names the feature; the answer is orgIds, omitted when empty.
func TestResolveEntitledOrgs_DecodesTheOrgs(t *testing.T) {
	t.Parallel()
	for _, feature := range []string{"gtm", "engine"} {
		t.Run(feature, func(t *testing.T) {
			srv := fakeCP(t, func(method string, body map[string]any) (int, string) {
				if method != "ResolveEntitledOrgs" || body["feature"] != feature {
					t.Fatalf("got %s %v", method, body)
				}
				return 200, `{"orgIds":["org-a"," ","org-b"]}`
			})
			defer srv.Close()
			got, err := New(Deps{BaseURL: srv.URL, Sign: sign, HTTPClient: srv.Client()}).ResolveEntitledOrgs(context.Background(), feature)
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"org-a", "org-b"}; !slices.Equal(got, want) {
				t.Fatalf("orgs = %v, want %v", got, want)
			}

			// No org granted: protojson omits the empty list.
			none := fakeCP(t, func(string, map[string]any) (int, string) { return 200, `{}` })
			defer none.Close()
			got, err = New(Deps{BaseURL: none.URL, Sign: sign, HTTPClient: none.Client()}).ResolveEntitledOrgs(context.Background(), feature)
			if err != nil || len(got) != 0 {
				t.Fatalf("no grants: %v, %v; want none and no error", got, err)
			}
		})
	}
}

// An older control plane (or one without entitlements) is ErrUnsupported; an
// unknown feature is ErrUnknownFeature. Outages and malformed answers are neither.
func TestResolveEntitledOrgs_UnsupportedOutageAndGarbage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		unsupported bool
		unknown     bool
	}{
		{"old control plane", 404, `404 page not found`, true, false},
		{"no entitlement store", 501, `{"code":"unimplemented","message":"no"}`, true, false},
		{"unknown feature", 400, `{"code":"invalid_argument","message":"unknown feature"}`, false, true},
		{"outage", 503, `{"code":"unavailable","message":"db down"}`, false, false},
		{"internal", 500, `{"code":"internal","message":"reading org entitlements"}`, false, false},
		{"not a list", 200, `{"orgIds":"org-a"}`, false, false},
	} {
		srv := fakeCP(t, func(string, map[string]any) (int, string) { return tc.status, tc.body })
		got, err := New(Deps{BaseURL: srv.URL, Sign: sign, HTTPClient: srv.Client()}).ResolveEntitledOrgs(context.Background(), "engine")
		srv.Close()
		if err == nil || errors.Is(err, ErrUnsupported) != tc.unsupported || errors.Is(err, ErrUnknownFeature) != tc.unknown || got != nil {
			t.Errorf("%s: %v, %v; want an error with unsupported=%v, unknown=%v", tc.name, got, err, tc.unsupported, tc.unknown)
		}
	}
}
