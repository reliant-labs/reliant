// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	followProject = reliantv1.ChatStartAccess_CHAT_START_ACCESS_FOLLOW_PROJECT
	followOrg     = "acme"
)

// followStartEnv is a person in acme starting chats in a project of theirs
// that is shared with acme, on a deployment with chat_follow on.
type followStartEnv struct{ *startDaemonEnv }

func newFollowStartEnv(t *testing.T) followStartEnv {
	t.Helper()
	e := followStartEnv{newStartDaemonEnv(t)}
	e.svc.deps.ChatFollow = &configv1.ChatFollowConfig{Enabled: true}
	e.svc.deps.Follow = store.NewShareEventExtStore(e.repo.ORM())
	resolver := orgs.New(moveOrgSource{})
	e.svc.deps.Orgs = resolver
	e.ctx = auth.WithCredential(authz.WithMembership(e.ctx, resolver), auth.CredentialSession)
	e.shared(t, e.projectID)
	return e
}

func (e followStartEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	_, err := e.repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
	require.NoError(t, err, q)
}

func (e followStartEnv) shared(t *testing.T, projectID string) {
	e.exec(t, `UPDATE projects SET org_id = ?, visibility = 'org', shared_at = NOW() WHERE id = ?`, followOrg, projectID)
}

// startWith starts a chat with no machine asking for access, and returns what
// is stored and what the response says.
func (e followStartEnv) startWith(t *testing.T, access reliantv1.ChatStartAccess, mutate ...func(*reliantv1.StartChatRequest)) (string, *reliantv1.Chat) {
	t.Helper()
	resp, err := e.start(t, func(r *reliantv1.StartChatRequest) {
		r.NoMachine = boolPtr(true)
		r.StartAccess = access
		for _, m := range mutate {
			m(r)
		}
	})
	require.NoError(t, err)
	return e.stored(t, resp.Msg.GetChat().GetId()), resp.Msg.GetChat()
}

func (e followStartEnv) stored(t *testing.T, chatID string) string {
	t.Helper()
	var v []string
	require.NoError(t, e.repo.ORM().Bun().NewRaw(`SELECT COALESCE(visibility, 'private') FROM chats WHERE id = ?`, chatID).
		Scan(context.Background(), &v))
	require.Len(t, v, 1)
	return v[0]
}

func TestStartChatFollowingItsProject(t *testing.T) {
	e := newFollowStartEnv(t)
	stored, chat := e.startWith(t, followProject)
	assert.Equal(t, "project", stored)
	assert.True(t, chat.GetFollowsProject())
	assert.Equal(t, reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_ORG, chat.GetVisibility())
	events, err := store.ListShareEvents(context.Background(), e.repo.ORM(), core.ShareKindChat, chat.GetId())
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, core.ShareActionShare, events[0].Action)
}

// An unset start_access, which is every old client, the CLI and the SDKs, is
// private.
func TestStartChatIsPrivateUnlessAsked(t *testing.T) {
	e := newFollowStartEnv(t)
	for _, access := range []reliantv1.ChatStartAccess{
		reliantv1.ChatStartAccess_CHAT_START_ACCESS_UNSPECIFIED,
		reliantv1.ChatStartAccess_CHAT_START_ACCESS_PRIVATE,
	} {
		stored, chat := e.startWith(t, access)
		assert.Equal(t, "private", stored, "%s", access)
		assert.False(t, chat.GetFollowsProject(), "%s", access)
		assert.Equal(t, reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE, chat.GetVisibility(), "%s", access)
	}
}

func TestStartChatAskingToFollowStaysPrivate(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, e *followStartEnv) func(*reliantv1.StartChatRequest){
		"the switch is off": func(_ *testing.T, e *followStartEnv) func(*reliantv1.StartChatRequest) {
			e.svc.deps.ChatFollow = nil
			return nil
		},
		// The worker's launchers have no follow locks: with the switch on
		// and the request asking, such a launcher still writes private.
		"the launcher has no follow locks": func(_ *testing.T, e *followStartEnv) func(*reliantv1.StartChatRequest) {
			e.svc.deps.Follow = nil
			return nil
		},
		"the project is private": func(t *testing.T, e *followStartEnv) func(*reliantv1.StartChatRequest) {
			e.exec(t, `UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, e.projectID)
			return nil
		},
		"an agent's login": func(_ *testing.T, e *followStartEnv) func(*reliantv1.StartChatRequest) {
			e.ctx = auth.WithCredential(e.ctx, auth.CredentialAccessToken)
			return nil
		},
		"a command-line run": func(*testing.T, *followStartEnv) func(*reliantv1.StartChatRequest) {
			return func(r *reliantv1.StartChatRequest) { r.CliRun = true }
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newFollowStartEnv(t)
			var mutate []func(*reliantv1.StartChatRequest)
			if m := setup(t, &e); m != nil {
				mutate = append(mutate, m)
			}
			stored, chat := e.startWith(t, followProject, mutate...)
			assert.Equal(t, "private", stored)
			assert.False(t, chat.GetFollowsProject())
		})
	}
}

// Every attached project must be shared too.
func TestStartChatFollowsOnlyWithEveryAttachedProjectShared(t *testing.T) {
	for _, attachedShared := range []bool{true, false} {
		e := newFollowStartEnv(t)
		f := &moveFixture{t: t, ctx: e.ctx, repo: e.repo, now: time.Now().UTC()}
		machine := f.machine("test-user", "box")
		f.install(e.projectID, machine, "/home/workspace/primary")
		other, _ := f.project("test-user", "other")
		f.install(other, machine, "/home/workspace/other")
		e.exec(t, `UPDATE projects SET org_id = ? WHERE id = ?`, followOrg, other)
		if attachedShared {
			e.shared(t, other)
		}
		resp, err := e.start(t, func(r *reliantv1.StartChatRequest) {
			r.DaemonId = &machine
			r.StartAccess = followProject
			r.AttachedProjectIds = []string{other}
		})
		require.NoError(t, err)
		want := "private"
		if attachedShared {
			want = "project"
		}
		assert.Equal(t, want, e.stored(t, resp.Msg.GetChat().GetId()), "attached shared: %v", attachedShared)
	}
}

// A start that races the project being unshared: the unshare has made its
// change and not committed. The start waits for it and stores a private chat;
// it cannot commit a following chat the unshare did not see.
func TestStartChatRacingAnUnshareIsPrivate(t *testing.T) {
	e := newFollowStartEnv(t)
	type started struct {
		resp *connect.Response[reliantv1.StartChatResponse]
		err  error
	}
	done := make(chan started, 1)
	require.NoError(t, e.repo.ORM().RunTx(context.Background(), orm.ReadCommitted, func(ctx context.Context) error {
		changed, err := store.ApplyShareChange(ctx, e.repo.ORM(), core.ShareChange{
			Kind: core.ShareKindProject, ResourceID: e.projectID, OrgID: followOrg,
			OwnerUserID: "test-user", ActorUserID: "test-user", Action: core.ShareActionUnshare,
		})
		if err != nil {
			return err
		}
		require.True(t, changed)
		go func() {
			resp, err := e.start(t, func(r *reliantv1.StartChatRequest) {
				r.NoMachine = boolPtr(true)
				r.StartAccess = followProject
			})
			done <- started{resp, err}
		}()
		testkit.Eventually(t, "the start waits on the project's row", func() bool {
			var n []int
			err := e.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock' AND query ILIKE '%FOR SHARE%'`).
				Scan(context.Background(), &n)
			return err == nil && len(n) == 1 && n[0] > 0
		})
		return nil
	}))
	got := testkit.Receive(t, done, "the start finishes once the unshare commits")
	require.NoError(t, got.err)
	assert.Equal(t, "private", e.stored(t, got.resp.Msg.GetChat().GetId()))
}

// Attaching a project that is not shared makes a following chat private, and
// the response says so.
func TestAttachingAPrivateProjectSaysTheChatBecamePrivate(t *testing.T) {
	for _, attachedShared := range []bool{true, false} {
		f := newChatProjectsFixture(t)
		f.withOrgs()
		other := f.installed("forge")
		f.exec(`UPDATE projects SET org_id = ? WHERE id IN (?, ?)`, followOrg, f.primary, other)
		f.exec(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = ?`, f.primary)
		if attachedShared {
			f.exec(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = ?`, other)
		}
		f.exec(`UPDATE chats SET org_id = ?, visibility = 'project' WHERE id = ?`, followOrg, f.chatID)

		resp, err := f.service.AttachProjectToChat(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToChatRequest{ChatId: f.chatID, ProjectId: other}))
		require.NoError(t, err)
		assert.Equal(t, !attachedShared, resp.Msg.GetBecamePrivate(), "attached shared: %v", attachedShared)
	}
}
