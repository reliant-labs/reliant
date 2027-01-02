// Copyright (c) 2027 Reliant Labs

package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// People named on a project (project_members). Here bob owns project p and
// every chat, in acme; vic was named on it; rita is another member of acme;
// olga (globex) and remi (removed) hold rows the decision must ignore.

// projectNames is a Grants over user → projects they were named on. It counts
// its reads.
type projectNames struct {
	named map[string][]string
	reads *int
	err   error
}

func named(byUser map[string][]string) projectNames {
	return projectNames{named: byUser, reads: new(int)}
}

func (projectNames) ChatMemberRole(context.Context, string, string) (core.ChatMemberRole, error) {
	return "", nil
}

func (p projectNames) ProjectGrants(_ context.Context, userID string, projectIDs []string) (map[string]core.ProjectRole, error) {
	*p.reads++
	if p.err != nil {
		return nil, p.err
	}
	held := map[string]core.ProjectRole{}
	for _, id := range projectIDs {
		for _, mine := range p.named[userID] {
			if mine == id {
				held[id] = core.ProjectRoleViewer
			}
		}
	}
	return held, nil
}

func (projectNames) ProjectOwners(context.Context, string) ([]string, error) { return nil, nil }

var pNames = map[string][]string{"vic": {"p"}, "olga": {"p"}, "remi": {"p"}}

var acmeOrg, globexOrg = "acme", "globex"

func namedProject() *core.Project {
	return &core.Project{ID: "p", UserID: "bob", OrgID: &acmeOrg}
}

func chatIn(stored, project core.Visibility) *core.Chat {
	return &core.Chat{ID: "c", ProjectID: "p", UserID: "bob", OrgID: &acmeOrg, Visibility: stored,
		ProjectVisibility: project, ProjectOrgID: &acmeOrg}
}

// viewing is a person at a read site that serves viewers.
func viewing(g Grants) context.Context {
	return person(WithGrants(WithMembership(context.Background(), crew), g))
}

func TestNamedPersonReadsTheProjectAndItsFollowingChats(t *testing.T) {
	quietLogs(t)
	ctx := viewing(named(pNames))
	project := namedProject()
	following := chatIn(core.VisibilityProject, core.VisibilityPrivate)
	private := chatIn(core.VisibilityPrivate, core.VisibilityPrivate)

	for name, got := range map[string]func() (Access, error){
		"the project":      func() (Access, error) { return ReadProjectAccess(ctx, "vic", project) },
		"a following chat": func() (Access, error) { return ReadChatAccess(ctx, "vic", following) },
		"its row": func() (Access, error) {
			return ReadChatAccess(ctx, "vic", &core.ChatRow{ID: "c", ProjectID: "p", UserID: "bob", OrgID: &acmeOrg,
				Visibility: core.VisibilityProject, ProjectOrgID: &acmeOrg})
		},
	} {
		if access, err := got(); err != nil || access != AccessViewer {
			t.Errorf("%s: %v %v, want a viewer", name, access, err)
		}
	}

	// Nobody else, and nothing private.
	for _, caller := range []string{"rita", "olga", "remi", ""} {
		if CanReadProject(ctx, caller, project) || CanReadChat(ctx, caller, following) {
			t.Errorf("%q reads", caller)
		}
	}
	if CanReadChat(ctx, "vic", private) {
		t.Error("a named person reads a private chat in the project")
	}

	// Nothing but reads.
	if CanWriteProject(ctx, "vic", project) {
		t.Error("a named person writes the project")
	}
	if CanOwnChat(ctx, "vic", following) || CanReplyChat(ctx, "vic", following) || CanManageChat(ctx, "vic", following) || CanStopOwnChat(ctx, "vic", following) {
		t.Error("a named person acts in a following chat")
	}
	for _, to := range []core.Visibility{core.VisibilityOrg, core.VisibilityPrivate} {
		if _, err := ProjectShareChange(ctx, "vic", project, to); err == nil {
			t.Errorf("a named person sets the project %q", to)
		}
		if _, err := ChatShareChange(ctx, "vic", following, "c", to); err == nil {
			t.Errorf("a named person sets a following chat %q", to)
		}
	}
	if _, err := ProjectOrgMove(ctx, "vic", project, "globex"); !errors.Is(err, ErrDenied) {
		t.Errorf("a named person moves the project: %v", err)
	}
	if got, err := ProjectDelete(ctx, "vic", project); err == nil {
		t.Errorf("a named person deletes the project: %v", got)
	}

	// The org as a whole learns nothing of it.
	if ProjectVisibility(project) != core.VisibilityPrivate || ChatVisibility(following) != core.VisibilityPrivate {
		t.Error("a name on a project reads as shared with the org")
	}
	if access, verdict := OrgReaderChatAccess(following, "acme"); access != AccessNone || verdict != OrgReaderPrivate {
		t.Errorf("an org reader reads a chat shared with named people: %v %v", access, verdict)
	}
}

// Who is named is not enough: the read is a person's, at a site that serves
// viewers, by a live member of the project's org, through no credential of
// another org, while the project is live.
func TestNamedPersonIsRefused(t *testing.T) {
	quietLogs(t)
	g := named(pNames)
	base := WithGrants(WithMembership(context.Background(), crew), g)
	deleted := namedProject()
	when := core.Project{}.CreatedAt
	deleted.DeleteAfter = &when
	deletedChat := chatIn(core.VisibilityProject, core.VisibilityPrivate)
	deletedChat.ProjectDeleted = true
	otherOrgProject := chatIn(core.VisibilityProject, core.VisibilityPrivate)
	otherOrgProject.ProjectOrgID = &globexOrg
	unread := chatIn(core.VisibilityProject, core.VisibilityPrivate)
	unread.ProjectOrgID = nil

	follows := chatIn(core.VisibilityProject, core.VisibilityPrivate)
	// signedIn is a person's credential alone; person() also serves viewers.
	signedIn := WithCredentialKind(base, CredentialKindPerson)
	for name, tc := range map[string]struct {
		ctx     context.Context
		project *core.Project
		chat    *core.Chat
	}{
		"left the org":                  {person(WithGrants(WithMembership(context.Background(), shareMembers{}), g)), namedProject(), follows},
		"a software credential":         {WithViewerReads(WithCredentialKind(base, CredentialKindSoftware)), namedProject(), follows},
		"an unclassified credential":    {WithViewerReads(base), namedProject(), follows},
		"a credential of another org":   {WithCredentialOrg(person(base), "globex"), namedProject(), follows},
		"an end-user session":           {WithEndUser(person(base), "eu-1"), namedProject(), follows},
		"a site that serves no viewers": {signedIn, namedProject(), follows},
		"membership cannot be asked":    {person(WithGrants(WithMembership(context.Background(), failingMembership{}), g)), namedProject(), follows},
		"no orgs":                       {person(WithGrants(WithMembership(context.Background(), NoOrgs{}), g)), namedProject(), follows},
		"a grants read that fails":      {viewing(projectNames{named: pNames, reads: new(int), err: errors.New("database down")}), namedProject(), follows},
		"no grants wired":               {person(WithMembership(context.Background(), crew)), namedProject(), follows},
		"a deleted project":             {viewing(g), deleted, deletedChat},
		"the chat's project moved":      {viewing(g), nil, otherOrgProject},
		"the project's facts not read":  {viewing(g), nil, unread},
	} {
		if tc.project != nil && CanReadProject(tc.ctx, "vic", tc.project) {
			t.Errorf("%s: reads the project", name)
		}
		if CanReadChat(tc.ctx, "vic", tc.chat) {
			t.Errorf("%s: reads the following chat", name)
		}
		if ChatReadsProject(tc.ctx, "vic", tc.chat) {
			t.Errorf("%s: is told of the chat's project", name)
		}
	}
}

// A reader of a chat is told of its project when the project is shared with
// the org or they were named on it, and not otherwise.
func TestChatReadsProject(t *testing.T) {
	ctx := viewing(named(pNames))
	for _, stored := range []core.Visibility{core.VisibilityOrg, core.VisibilityPrivate, core.VisibilityProject} {
		private := chatIn(stored, core.VisibilityPrivate)
		if !ChatReadsProject(ctx, "vic", private) {
			t.Errorf("%q: the named person is not told of the project", stored)
		}
		if ChatReadsProject(ctx, "rita", private) {
			t.Errorf("%q: a person not named is told of a private project", stored)
		}
		if !ChatReadsProject(ctx, "rita", chatIn(stored, core.VisibilityOrg)) {
			t.Errorf("%q: a shared project is not told of", stored)
		}
	}
}

// A list reads its grants once, and its decisions are the ones each row would
// get alone.
func TestProjectGrantsAreReadOncePerList(t *testing.T) {
	quietLogs(t)
	var projects []*core.Project
	var chats []*core.Chat
	for _, id := range []string{"p", "q", "r"} {
		p := namedProject()
		p.ID = id
		projects = append(projects, p)
		c := chatIn(core.VisibilityProject, core.VisibilityPrivate)
		c.ID, c.ProjectID = "chat-"+id, id
		chats = append(chats, c)
	}

	g := named(map[string][]string{"vic": {"p", "r"}})
	ctx := PrefetchProjectGrants(viewing(g), "vic", projects)
	got := Visible(ctx, "vic", projects, CanReadProject)
	if len(got) != 2 || got[0].ID != "p" || got[1].ID != "r" || *g.reads != 1 {
		t.Errorf("projects %d read with %d grant reads, want p and r with one", len(got), *g.reads)
	}

	g = named(map[string][]string{"vic": {"p", "r"}})
	ctx = PrefetchChatProjectGrants(viewing(g), "vic", chats)
	seen := SharedChatsFor(ctx, "vic", chats)
	for _, c := range seen {
		if !ChatReadsProject(ctx, "vic", c) {
			t.Errorf("%s: not told of its project", c.ID)
		}
	}
	if len(seen) != 2 || *g.reads != 1 {
		t.Errorf("chats %d read with %d grant reads, want two with one", len(seen), *g.reads)
	}

	// One failed read hides every project it covered, and is not asked again.
	failing := projectNames{named: pNames, reads: new(int), err: errors.New("database down")}
	ctx = PrefetchProjectGrants(viewing(failing), "vic", projects)
	if got := Visible(ctx, "vic", projects, CanReadProject); len(got) != 0 || *failing.reads != 1 {
		t.Errorf("after a failed read: %d projects, %d reads", len(got), *failing.reads)
	}

	// Another person is not answered from this one's read.
	g = named(map[string][]string{"vic": {"p"}})
	ctx = PrefetchProjectGrants(viewing(g), "vic", projects)
	if CanReadProject(ctx, "rita", projects[0]) || !CanReadProject(ctx, "vic", projects[0]) || *g.reads != 2 {
		t.Errorf("rita answered from vic's read (%d reads)", *g.reads)
	}

	// A list of the caller's own projects reads no role.
	g = named(pNames)
	PrefetchProjectGrants(viewing(g), "bob", projects)
	if *g.reads != 0 {
		t.Errorf("%d reads for a list that needs none", *g.reads)
	}

	// A project shared with the org is asked about too, and so is a caller
	// who is no person at a viewer's site: either may own it.
	shared := namedProject()
	shared.ID, shared.Visibility = "s", core.VisibilityOrg
	for name, ctx := range map[string]context.Context{
		"a person":              viewing(g),
		"a software credential": WithCredentialKind(WithGrants(WithMembership(context.Background(), crew), g), CredentialKindSoftware),
	} {
		*g.reads = 0
		list := []*core.Project{projects[0], shared}
		prefetched := PrefetchProjectGrants(ctx, "vic", list)
		for _, p := range list {
			ReadProjectAccess(prefetched, "vic", p)
		}
		if *g.reads != 1 {
			t.Errorf("%s: %d reads for one list, want one", name, *g.reads)
		}
	}
}

// A named person stays a reader where a viewer of an org-shared project may do
// more than read it.
func TestReadsProjectByGrantOnly(t *testing.T) {
	private, shared := namedProject(), namedProject()
	shared.Visibility = core.VisibilityOrg
	if !ReadsProjectByGrantOnly(AccessViewer, private) {
		t.Error("a viewer of a private project reads it by a name alone")
	}
	if ReadsProjectByGrantOnly(AccessViewer, shared) || ReadsProjectByGrantOnly(AccessOwner, private) {
		t.Error("an owner or a viewer of a shared project is not grant-only")
	}
}
