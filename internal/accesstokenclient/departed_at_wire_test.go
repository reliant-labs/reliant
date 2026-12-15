package accesstokenclient

import (
	"context"
	"testing"
	"time"
)

// departed_at on the wire (control-plane#4547, for reliant#4153): a negative about
// a named org carries the user's most recent departure; a member's answer
// never does, whatever the server sent; an older server sends none, which
// reads as zero (decide from membership alone).
func TestResolveOrgMembership_DepartedAtDecode(t *testing.T) {
	srv := fakeCP(t, func(_ string, body map[string]any) (int, string) {
		switch body["orgId"] {
		case "org-left":
			return 200, `{"orgId":"org-left","departedAt":"2026-11-20T08:00:00Z"}`
		case "org-member":
			return 200, `{"orgId":"org-member","member":true,"role":"member","departedAt":"2026-11-20T08:00:00Z"}`
		case nil:
			return 200, `{"departedAt":"2026-11-20T08:00:00Z"}`
		default:
			return 200, `{"orgId":"org-old"}`
		}
	})
	defer srv.Close()
	c := New(Deps{BaseURL: srv.URL, Sign: sign})
	ctx := context.Background()

	got, err := c.ResolveOrgMembership(ctx, "u", "org-left")
	want := OrgMembership{OrgID: "org-left", DepartedAt: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)}
	if err != nil || got != want {
		t.Fatalf("a departed non-member: %+v, %v; want %+v", got, err, want)
	}
	got, err = c.ResolveOrgMembership(ctx, "u", "org-member")
	if err != nil || !got.Member || !got.DepartedAt.IsZero() {
		t.Fatalf("a member: %+v, %v; want no departure carried", got, err)
	}
	got, err = c.ResolveOrgMembership(ctx, "u", "")
	if err != nil || !got.DepartedAt.IsZero() {
		t.Fatalf("the default-org form: %+v, %v; want no departure carried", got, err)
	}
	got, err = c.ResolveOrgMembership(ctx, "u", "org-old")
	if err != nil || got != (OrgMembership{OrgID: "org-old"}) {
		t.Fatalf("an older server: %+v, %v; want nothing carried", got, err)
	}
}
