package accesstokenclient

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// The wire contract of ResolveEntitledOrgs as control-plane serves it
// (internal/handlers/access_token_internal): the request names the feature,
// the answer lists the granted orgs. An older control plane, and one that
// does not know the feature, are errors a gate reads as "no org", never an
// empty answer; an outage is neither.
func TestResolveEntitledOrgs(t *testing.T) {
	srv := fakeCP(t, func(method string, body map[string]any) (int, string) {
		if method != "ResolveEntitledOrgs" || body["feature"] != "engine" {
			t.Fatalf("got %s %v", method, body)
		}
		return 200, `{"orgIds":["org-a"," ","org-b"]}`
	})
	defer srv.Close()
	got, err := New(Deps{BaseURL: srv.URL, Sign: sign}).ResolveEntitledOrgs(context.Background(), "engine")
	if err != nil || len(got) != 2 || got[0] != "org-a" || got[1] != "org-b" {
		t.Fatalf("got %v, %v", got, err)
	}

	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"older control plane", 404, `404 page not found`, ErrUnsupported},
		{"unknown feature", 400, `{"code":"invalid_argument","message":"unknown feature"}`, ErrUnknownFeature},
	} {
		cp := fakeCP(t, func(string, map[string]any) (int, string) { return tc.status, tc.body })
		_, err := New(Deps{BaseURL: cp.URL, Sign: sign}).ResolveEntitledOrgs(context.Background(), "engine")
		cp.Close()
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: err=%v, want %v", tc.name, err, tc.want)
		}
	}
	down := fakeCP(t, func(string, map[string]any) (int, string) {
		return 503, `{"code":"unavailable","message":"db down"}`
	})
	defer down.Close()
	if _, err := New(Deps{BaseURL: down.URL, Sign: sign}).ResolveEntitledOrgs(context.Background(), "engine"); err == nil ||
		errors.Is(err, ErrUnsupported) || errors.Is(err, ErrUnknownFeature) {
		t.Fatalf("an outage: err=%v, want an error that is neither", err)
	}
}

// The wire contract of ResolveEntitledOrgs as control-plane serves it
// (internal/handlers/access_token_internal, wire_json_test.go there): the
// request names the feature; the answer is orgIds, omitted when empty.
func TestResolveEntitledOrgs_DecodesTheOrgsMain(t *testing.T) {
	t.Parallel()
	srv := fakeCP(t, func(method string, body map[string]any) (int, string) {
		if method != "ResolveEntitledOrgs" || body["feature"] != "gtm" {
			t.Fatalf("got %s %v", method, body)
		}
		return 200, `{"orgIds":["org-a"," ","org-b"]}`
	})
	defer srv.Close()
	got, err := New(Deps{BaseURL: srv.URL, Sign: sign, HTTPClient: srv.Client()}).ResolveEntitledOrgs(context.Background(), "gtm")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"org-a", "org-b"}; !slices.Equal(got, want) {
		t.Fatalf("orgs = %v, want %v", got, want)
	}

	// No org granted: protojson omits the empty list.
	none := fakeCP(t, func(string, map[string]any) (int, string) { return 200, `{}` })
	defer none.Close()
	got, err = New(Deps{BaseURL: none.URL, Sign: sign, HTTPClient: none.Client()}).ResolveEntitledOrgs(context.Background(), "gtm")
	if err != nil || len(got) != 0 {
		t.Fatalf("no grants: %v, %v; want none and no error", got, err)
	}
}

// An older control plane (or one without entitlements) is ErrUnsupported; an
// outage, and an answer that is not one, are errors that are not.
func TestResolveEntitledOrgs_UnsupportedOutageAndGarbageMain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		unsupported bool
	}{
		{"old control plane", 404, `404 page not found`, true},
		{"no entitlement store", 501, `{"code":"unimplemented","message":"no"}`, true},
		{"outage", 503, `{"code":"unavailable","message":"db down"}`, false},
		{"internal", 500, `{"code":"internal","message":"reading org entitlements"}`, false},
		{"not a list", 200, `{"orgIds":"org-a"}`, false},
	} {
		srv := fakeCP(t, func(string, map[string]any) (int, string) { return tc.status, tc.body })
		got, err := New(Deps{BaseURL: srv.URL, Sign: sign, HTTPClient: srv.Client()}).ResolveEntitledOrgs(context.Background(), "gtm")
		srv.Close()
		if err == nil || errors.Is(err, ErrUnsupported) != tc.unsupported || got != nil {
			t.Errorf("%s: %v, %v; want an error with unsupported=%v", tc.name, got, err, tc.unsupported)
		}
	}
}
