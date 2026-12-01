package accesstokenclient

import (
	"context"
	"errors"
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
