// Copyright (c) 2026 Reliant Labs

package authz

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A chat stored as "the same as its project" is its org's only while its
// project is shared with that org; anything else about the project, including
// not having read it, is private. Here bob owns the chat, in acme, and alice is
// another member of acme.
func TestFollowingChatVisibility(t *testing.T) {
	acme, globex := "acme", "globex"
	for name, tc := range map[string]struct {
		stored     core.Visibility
		chatOrg    *string
		project    core.Visibility
		projectOrg *string
		deleted    bool

		shared, projectShared bool
	}{
		"follows a project shared with the org": {core.VisibilityProject, &acme, core.VisibilityOrg, &acme, false, true, true},
		"follows a private project":             {core.VisibilityProject, &acme, core.VisibilityPrivate, &acme, false, false, false},
		"follows another org's shared project":  {core.VisibilityProject, &acme, core.VisibilityOrg, &globex, false, false, false},
		"follows a project with no org":         {core.VisibilityProject, &acme, core.VisibilityOrg, nil, false, false, false},
		"no org of its own":                     {core.VisibilityProject, nil, core.VisibilityOrg, nil, false, false, false},
		"follows a deleted project":             {core.VisibilityProject, &acme, core.VisibilityOrg, &acme, true, false, false},
		"the project's facts were not read":     {core.VisibilityProject, &acme, "", nil, false, false, false},
		"a project value this build lacks":      {core.VisibilityProject, &acme, "members", &acme, false, false, false},
		"a chat value this build lacks":         {"members", &acme, core.VisibilityOrg, &acme, false, false, true},
		"shared on its own, private project":    {core.VisibilityOrg, &acme, core.VisibilityPrivate, &acme, false, true, false},
		"private, shared project":               {core.VisibilityPrivate, &acme, core.VisibilityOrg, &acme, false, false, true},
	} {
		chat := &core.Chat{ID: "c", UserID: "bob", OrgID: tc.chatOrg, Visibility: tc.stored,
			ProjectVisibility: tc.project, ProjectOrgID: tc.projectOrg, ProjectDeleted: tc.deleted}
		row := &core.ChatRow{ID: "c", UserID: "bob", OrgID: tc.chatOrg, Visibility: tc.stored,
			ProjectVisibility: tc.project, ProjectOrgID: tc.projectOrg, ProjectDeleted: tc.deleted}
		ctx := person(WithMembership(context.Background(), live))
		want := core.VisibilityPrivate
		if tc.shared {
			want = core.VisibilityOrg
		}
		if got, gotRow := ChatVisibility(chat), ChatVisibility(row); got != want || gotRow != want {
			t.Errorf("%s: visibility %q / row %q, want %q", name, got, gotRow, want)
		}
		if got, gotRow := CanReadChat(ctx, "alice", chat), CanReadChat(ctx, "alice", row); got != tc.shared || gotRow != tc.shared {
			t.Errorf("%s: a colleague reads %v / row %v, want %v", name, got, gotRow, tc.shared)
		}
		if CanOwnChat(ctx, "alice", chat) || CanReplyChat(ctx, "alice", chat) {
			t.Errorf("%s: a viewer acts in the chat", name)
		}
		if got, gotRow := ChatProjectShared(chat), ChatProjectShared(row); got != tc.projectShared || gotRow != tc.projectShared {
			t.Errorf("%s: ChatProjectShared %v / row %v, want %v", name, got, gotRow, tc.projectShared)
		}
		// The owner reads their own chat whatever it follows, unless its
		// project is deleted.
		if got := CanReadChat(ctx, "bob", chat); got == tc.deleted {
			t.Errorf("%s: the owner reads %v", name, got)
		}
		if got := ChatFollowsProject(chat); got != (tc.stored == core.VisibilityProject) {
			t.Errorf("%s: ChatFollowsProject %v", name, got)
		}
		if access, verdict := OrgReaderChatAccess(row, "acme"); (access == AccessViewer) != tc.shared {
			t.Errorf("%s: an org reader reads %v (verdict %v), want %v", name, access, verdict, tc.shared)
		}
	}
}

// No share rpc may set "same as its project": it is read here and written
// nowhere yet.
func TestFollowingIsNotASettableVisibility(t *testing.T) {
	if core.VisibilityProject.Valid() {
		t.Fatal("VisibilityProject.Valid() is true: the share rpcs would accept it")
	}
	acme := "acme"
	ctx := person(WithMembership(context.Background(), live))
	c := &core.Chat{ID: "c", UserID: "bob", OrgID: &acme}
	if _, err := ChatShareChange(ctx, "bob", c, "c", core.VisibilityProject); err != ErrInvalidVisibility {
		t.Fatalf("ChatShareChange to 'project': %v, want ErrInvalidVisibility", err)
	}
}
