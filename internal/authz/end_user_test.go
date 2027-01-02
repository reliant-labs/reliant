// Copyright (c) 2026 Reliant Labs

package authz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// everyone says yes to every question an org decision asks: a live member of
// every org, its owner, holding every grant, default org acme. Under it the
// only refusal left is the end-user binding.
type everyone struct{}

func (everyone) IsMember(context.Context, string, string) (bool, bool, error) { return true, true, nil }
func (everyone) DefaultOrg(context.Context, string) (string, error)           { return "acme", nil }
func (everyone) RoleFresh(context.Context, string, string) (string, bool, error) {
	return "owner", true, nil
}
func (everyone) ScopesFresh(context.Context, string, string) ([]string, bool, error) {
	return []string{"billing:read"}, true, nil
}

// endUserCtx is a context as the edge binds an app's credential: the app's
// service account svc, bound to org acme, and (euID != "") to one end user.
// It is classified a person and a viewer read site on purpose, so a refusal
// below is the binding's, never the credential kind's.
func endUserCtx(euID string) context.Context {
	ctx := WithGrants(WithMembership(context.Background(), everyone{}),
		grantTable{"c-shared": {"svc": core.ChatMemberManage}})
	ctx = WithCredentialOrg(person(ctx), "acme")
	return WithEndUser(ctx, euID)
}

func euStr(s string) *string { return &s }

// engineChat is a chat of the app's service account in acme, started for
// end user eu ("" for none: the app's own).
func engineChat(id, eu string) (*core.Chat, *core.ChatRow) {
	var euID *string
	if eu != "" {
		euID = euStr(eu)
	}
	return &core.Chat{ID: id, UserID: "svc", OrgID: euStr("acme"), EndUserID: euID},
		&core.ChatRow{ID: id, UserID: "svc", OrgID: euStr("acme"), EndUserID: euID}
}

// endUserChatDecisions is every chat decision for caller on both read shapes.
func endUserChatDecisions(ctx context.Context, caller string, c *core.Chat, r *core.ChatRow) map[string]bool {
	_, accErr := ReadChatAccess(ctx, caller, c)
	_, accRowErr := ReadChatAccess(ctx, caller, r)
	return map[string]bool{
		"CanReadChat":         CanReadChat(ctx, caller, c),
		"CanReadChat(row)":    CanReadChat(ctx, caller, r),
		"CanOwnChat":          CanOwnChat(ctx, caller, c),
		"CanOwnChat(row)":     CanOwnChat(ctx, caller, r),
		"CanStopOwnChat":      CanStopOwnChat(ctx, caller, c),
		"CanStopOwnChat(row)": CanStopOwnChat(ctx, caller, r),
		"CanReplyChat":        CanReplyChat(ctx, caller, c),
		"CanManageChat":       CanManageChat(ctx, caller, c),
		"ReadChatAccess":      accErr == nil,
		"ReadChatAccess(row)": accRowErr == nil,
		"SharedChatsFor":      len(SharedChatsFor(ctx, caller, []*core.Chat{c})) == 0, // never a viewer of its own
	}
}

// THE SLICE-1 EXIT CRITERION at the authz layer: end user A cannot read end
// user B's chats or runs (a run is decided through its chat), nor the app's
// own; B's binding admits exactly B's; the app key (unbound) reads all of
// them.
func TestEndUserACannotReadEndUserBsRuns(t *testing.T) {
	quietLogs(t)
	chatA, rowA := engineChat("c-a", "eu-a")
	chatB, rowB := engineChat("c-b", "eu-b")
	chatApp, rowApp := engineChat("c-app", "")

	cases := []struct {
		name    string
		binding string
		chat    *core.Chat
		row     *core.ChatRow
		want    bool
	}{
		{"A reads A's run", "eu-a", chatA, rowA, true},
		{"A cannot read B's run", "eu-a", chatB, rowB, false},
		{"A cannot read the app's own run", "eu-a", chatApp, rowApp, false},
		{"B reads B's run", "eu-b", chatB, rowB, true},
		{"B cannot read A's run", "eu-b", chatA, rowA, false},
		{"the app key reads A's run", "", chatA, rowA, true},
		{"the app key reads B's run", "", chatB, rowB, true},
		{"the app key reads its own run", "", chatApp, rowApp, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for decision, got := range endUserChatDecisions(endUserCtx(tc.binding), "svc", tc.chat, tc.row) {
				if decision == "SharedChatsFor" {
					if !got {
						t.Errorf("SharedChatsFor listed the caller's own chat as shared")
					}
					continue
				}
				if got != tc.want {
					t.Errorf("%s = %v, want %v", decision, got, tc.want)
				}
			}
		})
	}
}

// A bound credential is never a viewer and never a grant holder: a chat of
// the bound end user that someone else owns, shared with the org and with a
// manage grant to the caller, is refused, though the same caller unbound
// reads and manages it.
func TestEndUserSessionIsNeverAViewerOrGrantHolder(t *testing.T) {
	quietLogs(t)
	shared := &core.Chat{ID: "c-shared", UserID: "alice", OrgID: euStr("acme"), EndUserID: euStr("eu-a"),
		Visibility: core.VisibilityOrg}
	unbound := endUserCtx("")
	if !CanReadChat(unbound, "svc", shared) || !CanManageChat(unbound, "svc", shared) {
		t.Fatal("precondition: unbound, svc reads the shared chat and manages it by its grant")
	}
	bound := endUserCtx("eu-a")
	if CanReadChat(bound, "svc", shared) || CanReplyChat(bound, "svc", shared) || CanManageChat(bound, "svc", shared) {
		t.Fatal("an end-user session read or acted on a chat as a viewer or grant holder")
	}
	if _, err := ReadChatAccess(bound, "svc", shared); err == nil {
		t.Fatal("ReadChatAccess admitted an end-user session as a viewer")
	}
	if got := SharedChatsFor(bound, "svc", []*core.Chat{shared}); len(got) != 0 {
		t.Fatalf("SharedChatsFor listed %d chats to an end-user session", len(got))
	}
}

// Every exported decision about anything but the bound end user's chats
// refuses an end-user session, and admits the same caller unbound: the
// binding is what refuses. Kinds with no end user (projects, machines,
// triggers, saved workflows, project groups, run log rows), personal
// resources and every org decision.
func TestEveryOtherDecisionRefusesAnEndUserSession(t *testing.T) {
	quietLogs(t)
	project := &core.Project{ID: "p1", UserID: "svc", OrgID: euStr("acme")}
	sharedProject := &core.Project{ID: "p2", UserID: "alice", OrgID: euStr("acme"), Visibility: core.VisibilityOrg}
	draft := &core.WorkflowDraft{ID: "w1", UserID: "svc", OrgID: euStr("acme")}
	trigger := &core.Trigger{ID: "t1", UserID: "svc", OrgID: euStr("acme")}
	event := &core.TriggerEvent{ID: "e1", UserID: "svc"}
	machine := &core.Daemon{ID: "d1", UserID: "svc"}
	privateGroup := &core.ProjectGroup{ID: "g1", OrgID: euStr("acme"), CreatedBy: "svc", Visibility: core.ProjectGroupPrivate}
	orgGroup := &core.ProjectGroup{ID: "g2", OrgID: euStr("acme"), CreatedBy: "alice", Visibility: core.ProjectGroupOrg}
	ownChat, _ := engineChat("c-a", "eu-a")

	decisions := map[string]func(ctx context.Context) bool{
		"CanReadProject":         func(ctx context.Context) bool { return CanReadProject(ctx, "svc", project) },
		"CanReadProject(shared)": func(ctx context.Context) bool { return CanReadProject(ctx, "svc", sharedProject) },
		"CanWriteProject":        func(ctx context.Context) bool { return CanWriteProject(ctx, "svc", project) },
		"WriteProjectDenial":     func(ctx context.Context) bool { return WriteProjectDenial(ctx, "svc", project) == nil },
		"CanManageProject":       func(ctx context.Context) bool { return CanManageProject(ctx, "svc", project) },
		"ManageProjectDenial":    func(ctx context.Context) bool { return ManageProjectDenial(ctx, "svc", project) == nil },
		"ReadProjectAccess":      func(ctx context.Context) bool { _, err := ReadProjectAccess(ctx, "svc", project); return err == nil },
		"SharedProjectsFor": func(ctx context.Context) bool {
			return len(SharedProjectsFor(ctx, "svc", []*core.Project{sharedProject})) == 1
		},
		"ProjectDelete": func(ctx context.Context) bool { _, err := ProjectDelete(ctx, "svc", project); return err == nil },
		"ProjectOrgMove": func(ctx context.Context) bool {
			_, err := ProjectOrgMove(ctx, "svc", project, "globex")
			return err == nil
		},
		"ProjectTagsDenial": func(ctx context.Context) bool { return ProjectTagsDenial(ctx, "svc", project) == nil },
		"ProjectShareChange": func(ctx context.Context) bool {
			_, err := ProjectShareChange(ctx, "svc", project, core.VisibilityPrivate)
			return err == nil
		},
		"CanReadMachine":  func(ctx context.Context) bool { return CanReadMachine(ctx, "svc", machine) },
		"CanWriteMachine": func(ctx context.Context) bool { return CanWriteMachine(ctx, "svc", machine) },
		"MachineScopeFor": func(ctx context.Context) bool { _, _, err := MachineScopeFor(ctx, "svc", "acme"); return err == nil },
		"MachineProjectScope": func(ctx context.Context) bool {
			_, _, err := MachineProjectScope(ctx, "svc", machine)
			return err == nil
		},
		"OrgScopeFor":        func(ctx context.Context) bool { _, err := OrgScopeFor(ctx, "svc", "acme"); return err == nil },
		"CanReadWorkflow":    func(ctx context.Context) bool { return CanReadWorkflow(ctx, "svc", draft) },
		"CanWriteWorkflow":   func(ctx context.Context) bool { return CanWriteWorkflow(ctx, "svc", draft) },
		"ReadWorkflowAccess": func(ctx context.Context) bool { _, err := ReadWorkflowAccess(ctx, "svc", draft); return err == nil },
		"WorkflowShareChange": func(ctx context.Context) bool {
			_, err := WorkflowShareChange(ctx, "svc", draft, core.VisibilityPrivate)
			return err == nil
		},
		"CanReadTrigger":          func(ctx context.Context) bool { return CanReadTrigger(ctx, "svc", trigger) },
		"CanWriteTrigger":         func(ctx context.Context) bool { return CanWriteTrigger(ctx, "svc", trigger) },
		"WriteTriggerDenial":      func(ctx context.Context) bool { return WriteTriggerDenial(ctx, "svc", trigger) == nil },
		"CanReadTriggerEvent":     func(ctx context.Context) bool { return CanReadTriggerEvent(ctx, "svc", event) },
		"CanReadOwn":              func(ctx context.Context) bool { return CanReadOwn(ctx, "svc", euStr("acme")) },
		"CanReadOwn(no org)":      func(ctx context.Context) bool { return CanReadOwn(ctx, "svc", nil) },
		"CanAccessPersonal":       func(ctx context.Context) bool { return CanAccessPersonal(ctx, "svc", "svc") },
		"OrgMemberDenial":         func(ctx context.Context) bool { return OrgMemberDenial(ctx, "svc", "acme") == nil },
		"RequireOrgAdmin":         func(ctx context.Context) bool { return RequireOrgAdmin(ctx, "svc", "acme") == nil },
		"RequireOrgAdminRole":     func(ctx context.Context) bool { return RequireOrgAdminRole(ctx, "svc", "acme") == nil },
		"RequireOrgScope":         func(ctx context.Context) bool { return RequireOrgScope(ctx, "svc", "acme", "billing:read") == nil },
		"CanSeeProjectGroup":      func(ctx context.Context) bool { return CanSeeProjectGroup(ctx, "svc", privateGroup, true) },
		"CanSeeProjectGroup(org)": func(ctx context.Context) bool { return CanSeeProjectGroup(ctx, "svc", orgGroup, true) },
		"ProjectGroupEditDenial":  func(ctx context.Context) bool { return ProjectGroupEditDenial(ctx, "svc", privateGroup, true) == nil },
		"ProjectFolderChange": func(ctx context.Context) bool {
			return ProjectFolderChange(ctx, "svc", project, true, ErrDenied) == nil
		},
		"ProjectGroupCreateDenial": func(ctx context.Context) bool {
			return ProjectGroupCreateDenial(ctx, "svc", "acme", core.ProjectGroupPrivate) == nil
		},
		"ProjectGroupCreateDenial(no org)": func(ctx context.Context) bool {
			return ProjectGroupCreateDenial(ctx, "svc", "", core.ProjectGroupPrivate) == nil
		},
		// Its own end user's chat, for the acts that are never an end
		// user's: who reads it, and who is a member of it.
		"ChatShareChange(own chat)": func(ctx context.Context) bool {
			_, err := ChatShareChange(ctx, "svc", ownChat, ownChat.ID, core.VisibilityPrivate)
			return err == nil
		},
		"ChatMemberChange(own chat)": func(ctx context.Context) bool {
			_, err := ChatMemberChange(ctx, "svc", ownChat, "bob", core.ChatMemberView)
			return err == nil
		},
	}
	unbound, bound := endUserCtx(""), endUserCtx("eu-a")
	// Moving a project acts in two orgs, so its sanity check needs a
	// credential bound to neither.
	moveCtx := WithGrants(person(WithMembership(context.Background(), everyone{})), grantTable{})
	for name, decide := range decisions {
		t.Run(name, func(t *testing.T) {
			sanity := unbound
			if name == "ProjectOrgMove" {
				sanity = moveCtx
			}
			if !decide(sanity) {
				t.Fatalf("precondition: the unbound caller is admitted")
			}
			if decide(WithEndUser(sanity, "eu-a")) || (name != "ProjectOrgMove" && decide(bound)) {
				t.Fatalf("an end-user session was admitted")
			}
		})
	}
}

// WithEndUser with no id binds nothing.
func TestWithEndUserEmptyBindsNothing(t *testing.T) {
	if _, ok := boundEndUser(WithEndUser(context.Background(), "")); ok {
		t.Fatal("an empty end user bound the context")
	}
}

// WithoutEndUser drops the binding for the Engine gate's one question (is the
// app's service account a member of an org holding Engine) and nothing else:
// the credential's org binding stays, and the context it came from still
// refuses every org decision and every other end user's row.
func TestWithoutEndUserAnswersOnlyTheAppsMembership(t *testing.T) {
	bound := endUserCtx("eu-a")
	require.ErrorIs(t, OrgMemberDenial(bound, "svc", "acme"), ErrDenied)

	unbound := WithoutEndUser(bound)
	require.NoError(t, OrgMemberDenial(unbound, "svc", "acme"), "the app's own membership")
	require.ErrorIs(t, OrgMemberDenial(unbound, "svc", "globex"), ErrDenied, "the credential's org binding stays")

	require.ErrorIs(t, OrgMemberDenial(bound, "svc", "acme"), ErrDenied, "the original context keeps its binding")
	if _, ok := boundEndUser(bound); !ok {
		t.Fatal("WithoutEndUser changed the context it was given")
	}
	require.Equal(t, context.Background(), WithoutEndUser(context.Background()), "an unbound context is returned as is")
}

// SameChatOwner compares the owner and the Engine end user, of either read of
// a chat, and a chat whose project is being deleted keeps its owner.
func TestSameChatOwner(t *testing.T) {
	chatA, rowA := engineChat("c-a", "eu-a")
	againA, againRowA := engineChat("c-a2", "eu-a")
	chatB, rowB := engineChat("c-b", "eu-b")
	chatApp, _ := engineChat("c-app", "")
	other := &core.Chat{ID: "c-other", UserID: "alice", EndUserID: euStr("eu-a")}
	againA.ProjectDeleted = true
	if !SameChatOwner(chatA, againA) || !SameChatOwner(rowA, againRowA) {
		t.Error("two chats of one end user have one owner")
	}
	if SameChatOwner(chatA, chatB) || SameChatOwner(rowA, rowB) || SameChatOwner(chatA, chatApp) || SameChatOwner(chatA, other) {
		t.Error("another end user or another owner is not the same owner")
	}
	if SameChatOwner(chatA, nil) || SameChatOwner[*core.Chat](nil, nil) || SameChatOwner(&core.Chat{}, &core.Chat{}) {
		t.Error("a chat with no owner has the owner of none")
	}
}
