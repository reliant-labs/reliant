// Copyright (c) 2026 Reliant Labs
package groupworkspace

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNames_ProjectNamesAsPathElements(t *testing.T) {
	t.Parallel()
	got := Names([]Member{
		{ProjectID: "p1", Name: "reliant"},
		{ProjectID: "p2", Name: "control-plane"},
		{ProjectID: "p3", Name: "Landing Page"},
		{ProjectID: "p4", Name: "../../etc"},
		{ProjectID: "p5", Name: "   "},
	})
	assert.Equal(t, []string{"reliant", "control-plane", "Landing-Page", "etc", "project"}, got)
	for _, n := range got {
		assert.True(t, ValidName(n), n)
	}
}

// Two projects with one name, or names that differ only in case (one name on
// macOS and Windows), keep the first in the chat's order bare and suffix the
// next with its id: the same answer every time.
func TestNames_CollisionsGetADeterministicSuffix(t *testing.T) {
	t.Parallel()
	members := []Member{
		{ProjectID: "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", Name: "api"},
		{ProjectID: "11112222-3333-4444-5555-666677778888", Name: "api"},
		{ProjectID: "aaaabbbb-cccc-dddd-eeee-ffff00001111", Name: "API"},
	}
	want := []string{"api", "api-11112222", "API-aaaabbbb"}
	assert.Equal(t, want, Names(members))
	assert.Equal(t, want, Names(members), "deterministic")
}

// A member not checked out on the machine has no link, but keeps its name:
// cloning it later never renames another member's link.
func TestLinks_OnlyCheckedOutMembersAndNamesHoldAcrossCheckouts(t *testing.T) {
	t.Parallel()
	members := []Member{
		{ProjectID: "a", Name: "app", Checkout: "/w/app"},
		{ProjectID: "b", Name: "app"},
		{ProjectID: "c", Name: "docs", Checkout: "/w/docs"},
	}
	assert.Equal(t, []Link{{Name: "app", Target: "/w/app"}, {Name: "docs", Target: "/w/docs"}}, Links(members))

	members[1].Checkout = "/w/app-2"
	assert.Equal(t, []Link{{Name: "app", Target: "/w/app"}, {Name: "app-b", Target: "/w/app-2"}, {Name: "docs", Target: "/w/docs"}}, Links(members))
}

func TestValidName_RefusesAnythingThatLeavesTheFolder(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "a b", "x\x00"} {
		assert.False(t, ValidName(bad), "%q", bad)
	}
	for _, ok := range []string{"reliant", "control-plane", "v1.2", "A_b"} {
		assert.True(t, ValidName(ok), ok)
	}
}

func TestValidChatID(t *testing.T) {
	t.Parallel()
	assert.True(t, ValidChatID("6e81f2f7-327d-5645-a11b-399efe7e5c7f"))
	for _, bad := range []string{"", ".", "..", "a/b", "-x", "../c"} {
		assert.False(t, ValidChatID(bad), "%q", bad)
	}
}

func TestEnsureResponseReady(t *testing.T) {
	t.Parallel()
	r := &EnsureResponse{Links: []LinkResult{{Name: "a", Status: LinkReady}, {Name: "b", Status: LinkMissing}}}
	require.True(t, r.Ready("a"))
	assert.False(t, r.Ready("b"))
	assert.False(t, r.Ready("c"))
	assert.False(t, (*EnsureResponse)(nil).Ready("a"))
}
