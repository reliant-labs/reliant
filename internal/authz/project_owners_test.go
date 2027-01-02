// Copyright (c) 2027 Reliant Labs

package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A project's owners besides its user_id (project_members, role owner). Here
// bob is project p's user_id, in acme; vic was added as an owner, rita as a
// viewer, and max holds a role this build does not know. olga (globex) and
// remi (removed) hold owner rows the decision must ignore.

// projectRoles is a Grants over user → role on p, and p's owners.
type projectRoles struct {
	roles     map[string]core.ProjectRole
	owners    []string
	err       error
	ownersErr error
	reads     *int
}

func ownersOfP() projectRoles {
	return projectRoles{
		roles: map[string]core.ProjectRole{
			// The store answers owner for the project's user_id.
			"bob": core.ProjectRoleOwner, "vic": core.ProjectRoleOwner, "rita": core.ProjectRoleViewer,
			"max": "editor", "olga": core.ProjectRoleOwner, "remi": core.ProjectRoleOwner,
		},
		owners: []string{"bob", "vic"},
		reads:  new(int),
	}
}

func (projectRoles) ChatMemberRole(context.Context, string, string) (core.ChatMemberRole, error) {
	return "", nil
}

func (g projectRoles) ProjectGrants(_ context.Context, userID string, projectIDs []string) (map[string]core.ProjectRole, error) {
	*g.reads++
	if g.err != nil {
		return nil, g.err
	}
	held := map[string]core.ProjectRole{}
	for _, id := range projectIDs {
		if role, ok := g.roles[userID]; ok && id == "p" {
			held[id] = role
		}
	}
	return held, nil
}

func (g projectRoles) ProjectOwners(context.Context, string) ([]string, error) {
	return g.owners, g.ownersErr
}

// signedInAs is a person's request as the API listener's edge makes it, at a
// site that serves no viewers.
func signedInAs(g Grants) context.Context {
	return WithCredentialKind(WithGrants(WithMembership(context.Background(), crew), g), CredentialKindPerson)
}

func ownedProject(visibility core.Visibility) *core.Project {
	p := namedProject()
	p.Visibility = visibility
	return p
}

// An added owner does with the project what its user_id does, through any
// credential and at any site, shared with the org or not.
func TestAddedOwnerOwnsTheProject(t *testing.T) {
	g := ownersOfP()
	software := WithCredentialKind(WithGrants(WithMembership(context.Background(), crew), g), CredentialKindSoftware)
	for name, ctx := range map[string]context.Context{
		"a person":                      signedInAs(g),
		"a person at a viewer's site":   viewing(g),
		"an agent or a command line":    software,
		"a credential bound to the org": WithCredentialOrg(signedInAs(g), "acme"),
	} {
		for _, visibility := range []core.Visibility{core.VisibilityPrivate, core.VisibilityOrg} {
			p := ownedProject(visibility)
			if !CanWriteProject(ctx, "vic", p) || !CanManageProject(ctx, "vic", p) {
				t.Errorf("%s, %q: an added owner may not work in or manage it", name, visibility)
			}
			if access, err := ReadProjectAccess(ctx, "vic", p); err != nil || access != AccessOwner {
				t.Errorf("%s, %q: reads as %v %v, want the owner", name, visibility, access, err)
			}
			if got := SharedProjectsFor(ctx, "vic", []*core.Project{p}); len(got) != 0 {
				t.Errorf("%s, %q: their own project is listed as shared with them", name, visibility)
			}
			if got, err := ProjectDelete(ctx, "vic", p); err != nil || got != ProjectDeleteOwner {
				t.Errorf("%s, %q: delete %v %v", name, visibility, got, err)
			}
			if err := ProjectTagsDenial(ctx, "vic", p); err != nil {
				t.Errorf("%s, %q: tags %v", name, visibility, err)
			}
			if err := ProjectFolderChange(ctx, "vic", p, true, ErrDenied); err != nil {
				t.Errorf("%s, %q: folder %v", name, visibility, err)
			}
		}
	}

	ctx := signedInAs(g)
	if c, err := ProjectShareChange(ctx, "vic", ownedProject(core.VisibilityPrivate), core.VisibilityOrg); err != nil ||
		c.Action != core.ShareActionShare || c.OwnerUserID != "bob" || c.ActorUserID != "vic" {
		t.Errorf("sharing: %+v %v", c, err)
	}
	if _, err := ProjectShareChange(software, "vic", ownedProject(core.VisibilityPrivate), core.VisibilityOrg); !errors.Is(err, ErrPersonRequired) {
		t.Errorf("an agent sharing: %v, want ErrPersonRequired", err)
	}
	if c, err := ProjectShareChange(software, "vic", ownedProject(core.VisibilityOrg), core.VisibilityPrivate); err != nil || c.Action != core.ShareActionUnshare {
		t.Errorf("unsharing: %+v %v", c, err)
	}

	// A scheduled deletion hides it from every owner but the delete's own
	// decision.
	deleted := ownedProject(core.VisibilityPrivate)
	when := deleted.CreatedAt
	deleted.DeleteAfter = &when
	if CanReadProject(ctx, "vic", deleted) || CanWriteProject(ctx, "vic", deleted) {
		t.Error("a project scheduled for deletion is hidden")
	}
	if got, err := ProjectDelete(ctx, "vic", deleted); err != nil || got != ProjectDeleteOwner {
		t.Errorf("restoring: %v %v", got, err)
	}
}

// A viewer, and a holder of a role this build does not know, read the project
// and do nothing else with it.
func TestViewerAndUnknownRoleOnlyRead(t *testing.T) {
	ctx := viewing(ownersOfP())
	for _, caller := range []string{"rita", "max"} {
		p := ownedProject(core.VisibilityPrivate)
		if access, err := ReadProjectAccess(ctx, caller, p); err != nil || access != AccessViewer {
			t.Errorf("%s reads %v %v, want a viewer", caller, access, err)
		}
		if err := WriteProjectDenial(ctx, caller, p); !errors.Is(err, ErrDenied) {
			t.Errorf("%s writes: %v, want ErrDenied", caller, err)
		}
		if CanManageProject(ctx, caller, p) {
			t.Errorf("%s manages", caller)
		}
		if got, err := ProjectDelete(ctx, caller, p); err == nil {
			t.Errorf("%s deletes: %v", caller, got)
		}
		if _, err := ProjectShareChange(ctx, caller, p, core.VisibilityOrg); !errors.Is(err, ErrOnlyOwnerShares) {
			t.Errorf("%s shares: %v", caller, err)
		}
		if err := ProjectTagsDenial(ctx, caller, p); !errors.Is(err, ErrDenied) {
			t.Errorf("%s tags: %v", caller, err)
		}
		if _, err := ProjectOrgMove(ctx, caller, p, "globex"); !errors.Is(err, ErrDenied) {
			t.Errorf("%s moves: %v", caller, err)
		}
	}
}

// Owning a project is not owning its chats: neither an added owner nor the
// project's user_id acts in another person's chat, or reads a private one.
func TestAProjectsOwnerOwnsNoChatInIt(t *testing.T) {
	for _, owner := range []string{"vic", "bob"} {
		ctx := viewing(ownersOfP())
		for _, project := range []core.Visibility{core.VisibilityPrivate, core.VisibilityOrg} {
			following := chatIn(core.VisibilityProject, project)
			following.UserID = "rita"
			row := &core.ChatRow{ID: "c", ProjectID: "p", UserID: "rita", OrgID: &acmeOrg,
				Visibility: core.VisibilityProject, ProjectVisibility: project, ProjectOrgID: &acmeOrg}
			private := chatIn(core.VisibilityPrivate, project)
			private.UserID = "rita"

			for name, got := range map[string]func() (Access, error){
				"the chat": func() (Access, error) { return ReadChatAccess(ctx, owner, following) },
				"its row":  func() (Access, error) { return ReadChatAccess(ctx, owner, row) },
			} {
				if access, err := got(); err != nil || access != AccessViewer {
					t.Errorf("%s, %q, %s: %v %v, want a viewer", owner, project, name, access, err)
				}
			}
			if CanOwnChat(ctx, owner, following) || CanOwnChat(ctx, owner, row) || IsChatOwner(owner, following) {
				t.Errorf("%s, %q: owns another person's chat", owner, project)
			}
			if CanReplyChat(ctx, owner, following) || CanReplyChat(ctx, owner, row) {
				t.Errorf("%s, %q: replies in another person's chat", owner, project)
			}
			if CanManageChat(ctx, owner, following) || CanManageChat(ctx, owner, row) || CanStopOwnChat(ctx, owner, following) {
				t.Errorf("%s, %q: manages another person's chat", owner, project)
			}
			for _, to := range []core.Visibility{core.VisibilityOrg, core.VisibilityPrivate} {
				if _, err := ChatShareChange(ctx, owner, following, "c", to); err == nil {
					t.Errorf("%s, %q: sets another person's chat %q", owner, project, to)
				}
			}
			if CanReadChat(ctx, owner, private) {
				t.Errorf("%s, %q: reads a private chat in the project", owner, project)
			}
		}
	}
}

// The owner's role admits no one the other owner rules would refuse.
func TestOwnerRoleNeedsLiveMembershipAndItsOrg(t *testing.T) {
	quietLogs(t)
	g := ownersOfP()
	with := func(m Membership) context.Context {
		return person(WithGrants(WithMembership(context.Background(), m), g))
	}
	for name, tc := range map[string]struct {
		ctx    context.Context
		caller string
		want   error
	}{
		"an end-user session":         {WithEndUser(signedInAs(g), "eu-1"), "vic", ErrDenied},
		"a credential of another org": {WithCredentialOrg(signedInAs(g), "globex"), "vic", ErrDenied},
		"a member of another org":     {viewing(g), "olga", ErrNotOrgMember},
		"removed from the org":        {viewing(g), "remi", ErrNotOrgMember},
		"no orgs":                     {with(NoOrgs{}), "vic", ErrDenied},
		"membership cannot be asked":  {with(failingMembership{}), "vic", ErrMembershipUnavailable},
		"no membership wired":         {person(WithGrants(context.Background(), g)), "vic", ErrMembershipUnavailable},
		"no grants wired":             {person(WithMembership(context.Background(), crew)), "vic", ErrDenied},
		"no caller":                   {viewing(g), "", ErrDenied},
	} {
		p := ownedProject(core.VisibilityPrivate)
		if err := WriteProjectDenial(tc.ctx, tc.caller, p); !errors.Is(err, tc.want) {
			t.Errorf("%s: write %v, want %v", name, err, tc.want)
		}
		if CanManageProject(tc.ctx, tc.caller, p) {
			t.Errorf("%s: manages", name)
		}
		if access, err := ReadProjectAccess(tc.ctx, tc.caller, p); err == nil {
			t.Errorf("%s: reads as %v", name, access)
		}
	}
	// A project of no org has no owners but its user_id.
	p := ownedProject(core.VisibilityPrivate)
	p.OrgID = nil
	if CanWriteProject(signedInAs(g), "vic", p) {
		t.Error("an owner row admits to a project of no org")
	}
}

// A role that cannot be read widens nothing and is not an answer: a project
// shared with the org still reads as a viewer's, and a write is unavailable.
// The project's user_id is never asked about.
func TestFailedRoleLookup(t *testing.T) {
	quietLogs(t)
	g := ownersOfP()
	g.err = errors.New("database down")
	ctx := viewing(g)

	shared, private := ownedProject(core.VisibilityOrg), ownedProject(core.VisibilityPrivate)
	if access, err := ReadProjectAccess(ctx, "vic", shared); err != nil || access != AccessViewer {
		t.Errorf("a shared project reads %v %v, want a viewer", access, err)
	}
	if _, err := ReadProjectAccess(ctx, "vic", private); !errors.Is(err, ErrMembershipUnavailable) {
		t.Errorf("a private project reads %v, want unavailable", err)
	}
	for _, p := range []*core.Project{shared, private} {
		if err := WriteProjectDenial(ctx, "vic", p); !errors.Is(err, ErrMembershipUnavailable) {
			t.Errorf("%q: write %v, want unavailable", p.Visibility, err)
		}
		if err := ManageProjectDenial(ctx, "vic", p); !errors.Is(err, ErrMembershipUnavailable) {
			t.Errorf("%q: manage %v, want unavailable", p.Visibility, err)
		}
		if err := ProjectTagsDenial(ctx, "vic", p); !errors.Is(err, ErrMembershipUnavailable) {
			t.Errorf("%q: tags %v, want unavailable", p.Visibility, err)
		}
		if _, err := ProjectShareChange(ctx, "vic", p, core.VisibilityPrivate); !errors.Is(err, ErrMembershipUnavailable) {
			t.Errorf("%q: share %v, want unavailable", p.Visibility, err)
		}
		if _, err := ProjectDelete(ctx, "vic", p); !errors.Is(err, ErrMembershipUnavailable) {
			t.Errorf("%q: delete %v, want unavailable", p.Visibility, err)
		}
	}

	*g.reads = 0
	if !CanWriteProject(ctx, "bob", private) || !CanManageProject(ctx, "bob", private) {
		t.Error("the project's user_id is refused during a grants outage")
	}
	if access, err := ReadProjectAccess(ctx, "bob", private); err != nil || access != AccessOwner {
		t.Errorf("the project's user_id reads %v %v", access, err)
	}
	if *g.reads != 0 {
		t.Errorf("%d role reads for the project's user_id, want none", *g.reads)
	}
}

// An org admin acts on a departed user_id's project only once every owner has
// left, and refuses while any of that cannot be read.
func TestOrgAdminDeleteNeedsEveryOwnerGone(t *testing.T) {
	quietLogs(t)
	admin := map[string]string{"acme": "admin"}
	member := map[string]string{"acme": "member"}
	decide := func(roles map[string]map[string]string, g Grants) (ProjectDeleteAuthority, error) {
		ctx := WithMembership(context.Background(), moveMembers{roles: roles})
		if g != nil {
			ctx = WithGrants(ctx, g)
		}
		return ProjectDelete(person(ctx), "adam", ownedProject(core.VisibilityPrivate))
	}
	g := ownersOfP()
	unreadable := ownersOfP()
	unreadable.ownersErr = errors.New("database down")

	for name, tc := range map[string]struct {
		roles map[string]map[string]string
		g     Grants
		want  ProjectDeleteAuthority
		err   error
	}{
		"the user_id is a member": {map[string]map[string]string{"adam": admin, "bob": member}, g, ProjectDeleteNone, ErrOwnerIsMember},
		"an added owner is":       {map[string]map[string]string{"adam": admin, "vic": member}, g, ProjectDeleteNone, ErrOwnerIsMember},
		"every owner has left":    {map[string]map[string]string{"adam": admin}, g, ProjectDeleteOrgAdmin, nil},
		"the owners are unread":   {map[string]map[string]string{"adam": admin}, unreadable, ProjectDeleteNone, ErrMembershipUnavailable},
		"no grants wired":         {map[string]map[string]string{"adam": admin}, nil, ProjectDeleteNone, ErrMembershipUnavailable},
		"the admin is a member":   {map[string]map[string]string{"adam": member}, g, ProjectDeleteNone, ErrDenied},
	} {
		got, err := decide(tc.roles, tc.g)
		if got != tc.want || !errors.Is(err, tc.err) || (tc.err == nil && err != nil) {
			t.Errorf("%s: %v %v, want %v %v", name, got, err, tc.want, tc.err)
		}
	}
}

// A project with a second owner does not move.
func TestProjectOrgMoveRefusesASecondOwner(t *testing.T) {
	quietLogs(t)
	m := moveMembers{roles: map[string]map[string]string{
		"bob": {"acme": "admin", "globex": "member"},
		"vic": {"acme": "admin", "globex": "member"},
	}}
	move := func(g Grants, caller string) error {
		_, err := ProjectOrgMove(person(WithGrants(WithMembership(context.Background(), m), g)), caller, ownedProject(core.VisibilityPrivate), "globex")
		return err
	}
	for _, caller := range []string{"bob", "vic"} {
		if err := move(ownersOfP(), caller); !errors.Is(err, ErrOtherOwners) {
			t.Errorf("%s: %v, want ErrOtherOwners", caller, err)
		}
	}
	one := ownersOfP()
	one.owners = []string{"bob"}
	if err := move(one, "bob"); err != nil {
		t.Errorf("one owner: %v", err)
	}
	one.ownersErr = errors.New("database down")
	if err := move(one, "bob"); !errors.Is(err, ErrMembershipUnavailable) {
		t.Errorf("owners unread: %v, want unavailable", err)
	}
}
