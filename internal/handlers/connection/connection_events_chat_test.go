// Copyright (c) 2026 Reliant Labs
package connection

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	ormstore "github.com/reliant-labs/reliant/internal/store"
)

// chatHistory is an organization's connection of org-1, used from chats.
type chatHistory struct {
	*connectionFixture
	t      *testing.T
	connID string
	roles  orgRoleMembership
}

func newChatHistory(t *testing.T) *chatHistory {
	t.Helper()
	h := &chatHistory{connectionFixture: newConnectionFixture(t), t: t,
		roles: orgRoleMembership{"org-1": {"ada": "admin", "dana": "member", "erin": "member"}}}
	org := "org-1"
	made, err := h.svc.CreateApiKeyConnection(h.as("ada", h.roles), connect.NewRequest(&reliantv1.CreateApiKeyConnectionRequest{
		IntegrationId: "http", Name: "org-bot", Kind: reliantv1.ApiKeyConnectionKind_API_KEY_CONNECTION_KIND_API_KEY,
		Fields: map[string]string{"api_key": "sk-org-secret-4"}, OwnerOrgId: &org, AllowedHosts: []string{"api.example.com"},
	}))
	require.NoError(t, err)
	h.connID = made.Msg.Connection.Id
	h.exec(`INSERT INTO projects (id, name, path, user_id, org_id, created_at, updated_at, last_active)
		VALUES ('proj', 'proj', '/srv/proj', 'dana', 'org-1', now(), now(), now())`)
	return h
}

func (h *chatHistory) exec(query string, args ...any) {
	h.t.Helper()
	_, err := h.raw.Exec(query, args...)
	require.NoError(h.t, err)
}

// as is a request of user, signed in to the app, whose grants are the stored
// ones.
func (h *chatHistory) as(user string, m authz.Membership) context.Context {
	ctx := authz.WithGrants(authz.WithMembership(asConnUser(user), m), ormstore.NewGrants(h.repo.ORM()))
	return auth.WithCredential(ctx, auth.CredentialSession)
}

// chat stores a chat of org-1 owned by owner, with visibility as stored, and a
// use of the connection by owner from it.
func (h *chatHistory) chat(id, owner, visibility string) {
	h.t.Helper()
	h.exec(`INSERT INTO chats (id, title, project_id, user_id, org_id, visibility, created_at, updated_at, last_active)
		VALUES ($1, 'title of ' || $1, 'proj', $2, 'org-1', NULLIF($3, 'private'), now(), now(), now())`, id, owner, visibility)
	h.use(id, owner)
}

func (h *chatHistory) use(chat, user string) {
	h.t.Helper()
	h.exec(`INSERT INTO connection_events (connection_id, user_id, kind, run_id, chat_id, actor) VALUES ($1, $2, 'used', $3, $3, 'worker')`,
		h.connID, user, chat)
}

func (h *chatHistory) grant(chat, user string) {
	h.t.Helper()
	h.exec(`INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES ($1, $2, 'view', 'dana')`, chat, user)
}

func (h *chatHistory) page(ctx context.Context, req *reliantv1.ListConnectionEventsRequest) *reliantv1.ListConnectionEventsResponse {
	h.t.Helper()
	org := "org-1"
	req.Id, req.OwnerOrgId = h.connID, &org
	if len(req.Kinds) == 0 {
		req.Kinds = []string{"used"}
	}
	return listEvents(h.t, h.connectionFixture, ctx, req)
}

// shownChat is what an answer says about a chat.
type shownChat struct {
	id, title string
	hidden    bool
}

// shown is what ctx's caller is told about each chat, by the run of the use.
func (h *chatHistory) shown(ctx context.Context) map[string]shownChat {
	h.t.Helper()
	out := map[string]shownChat{}
	for _, e := range h.page(ctx, &reliantv1.ListConnectionEventsRequest{}).Events {
		out[e.RunId] = shownChat{e.ChatId, e.ChatTitle, e.ChatHidden}
	}
	return out
}

func open(id string) shownChat { return shownChat{id: id, title: "title of " + id} }

var hiddenChat = shownChat{hidden: true}

// Reading a connection's history opens no chat: a chat is named only to who
// may open it, and everyone else who sees the use is told there is one.
func TestListConnectionEvents_ChatsAreShownOnlyToWhoMayOpenThem(t *testing.T) {
	h := newChatHistory(t)
	h.chat("c-private", "dana", "private")
	h.chat("c-shared", "dana", "org")
	h.chat("c-granted", "erin", "private")
	h.grant("c-granted", "ada")
	h.chat("c-adas", "ada", "private")

	require.Equal(t, map[string]shownChat{
		"c-private": hiddenChat, "c-shared": open("c-shared"), "c-granted": open("c-granted"), "c-adas": open("c-adas"),
	}, h.shown(h.as("ada", h.roles)), "an admin sees every use, and only the chats they may open")
	require.Equal(t, map[string]shownChat{"c-private": open("c-private"), "c-shared": open("c-shared")},
		h.shown(h.as("dana", h.roles)), "a member sees their own uses")

	// The title is the chat's now, not the one it had at the use.
	h.exec(`UPDATE chats SET title = 'renamed' WHERE id = 'c-shared'`)
	require.Equal(t, shownChat{id: "c-shared", title: "renamed"}, h.shown(h.as("ada", h.roles))["c-shared"])

	// Chats nobody can open any more: gone, and of a project being deleted.
	h.exec(`UPDATE connection_events SET chat_id = 'c-gone' WHERE run_id = 'c-shared'`)
	require.Equal(t, shownChat{}, h.shown(h.as("ada", h.roles))["c-shared"])
	h.exec(`UPDATE projects SET delete_after = now() WHERE id = 'proj'`)
	require.Equal(t, hiddenChat, h.shown(h.as("ada", h.roles))["c-granted"])
}

// Access is decided for every page: what ends between two pages is hidden on
// the next one.
func TestListConnectionEvents_LostAccessHidesTheChatOnTheVeryNextPage(t *testing.T) {
	for name, lose := range map[string]func(h *chatHistory){
		"a grant is taken away": func(h *chatHistory) { h.exec(`DELETE FROM chat_members`) },
		"a chat is unshared":    func(h *chatHistory) { h.exec(`UPDATE chats SET visibility = NULL`) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newChatHistory(t)
			if name == "a grant is taken away" {
				h.chat("c-1", "dana", "private")
				h.grant("c-1", "ada")
			} else {
				h.chat("c-1", "dana", "org")
			}
			h.use("c-1", "dana")
			ada := h.as("ada", h.roles)

			first := h.page(ada, &reliantv1.ListConnectionEventsRequest{Limit: 1})
			require.Len(t, first.Events, 1)
			require.Equal(t, "c-1", first.Events[0].ChatId)
			require.NotEmpty(t, first.NextPageToken)
			lose(h)
			second := h.page(ada, &reliantv1.ListConnectionEventsRequest{Limit: 1, PageToken: &first.NextPageToken})
			require.Len(t, second.Events, 1)
			require.True(t, second.Events[0].ChatHidden)
			require.Empty(t, second.Events[0].ChatId+second.Events[0].ChatTitle)
		})
	}
}

// failingGrants cannot read a grant.
type failingGrants struct{}

func (failingGrants) ChatMemberRole(context.Context, string, string) (core.ChatMemberRole, error) {
	return "", errors.New("the database is down")
}

func (failingGrants) ProjectGrants(context.Context, string, []string) (map[string]core.ProjectRole, error) {
	return nil, errors.New("the database is down")
}

func (failingGrants) ProjectOwners(context.Context, string) ([]string, error) {
	return nil, errors.New("the database is down")
}

// chatMembershipOutage answers the history's own checks, the first membership
// question and the role, and then nothing.
type chatMembershipOutage struct {
	orgRoleMembership
	asked *int
}

func (m chatMembershipOutage) IsMember(ctx context.Context, userID, orgID string) (bool, bool, error) {
	if *m.asked++; *m.asked > 1 {
		return false, false, errors.New("control plane unreachable")
	}
	return m.orgRoleMembership.IsMember(ctx, userID, orgID)
}

// A check that cannot be made hides the chat; the history itself is still
// answered.
func TestListConnectionEvents_ACheckThatFailsHidesTheChat(t *testing.T) {
	h := newChatHistory(t)
	h.chat("c-granted", "dana", "private")
	h.grant("c-granted", "ada")
	h.chat("c-shared", "dana", "org")

	got := h.shown(authz.WithGrants(h.as("ada", h.roles), failingGrants{}))
	require.Equal(t, hiddenChat, got["c-granted"], "the grant could not be read")

	asked := 0
	got = h.shown(h.as("ada", chatMembershipOutage{h.roles, &asked}))
	require.Greater(t, asked, 1, "the chats ask membership themselves")
	require.Equal(t, map[string]shownChat{"c-granted": hiddenChat, "c-shared": hiddenChat}, got)
}

// A use by someone who deleted their account reads as one by nobody, and is
// only for who sees the whole history.
func TestListConnectionEvents_AUseByADeletedAccount(t *testing.T) {
	h := newChatHistory(t)
	h.exec(`INSERT INTO connection_events (connection_id, user_id, kind, actor, host, method, outcome, http_status, person_deleted)
		VALUES ($1, '', 'sent', 'user', 'api.example.com', 'GET', 'sent', 200, true)`, h.connID)
	sent := &reliantv1.ListConnectionEventsRequest{Kinds: []string{"sent"}}

	evs := h.page(h.as("ada", h.roles), sent).Events
	require.Len(t, evs, 1)
	require.True(t, evs[0].PersonDeleted)
	require.Equal(t, []string{"", "user", "", "", "api.example.com"}, []string{evs[0].UserId, evs[0].Actor, evs[0].RunId, evs[0].ChatId, evs[0].Host})
	require.False(t, evs[0].ChatHidden)
	require.Empty(t, h.page(h.as("dana", h.roles), sent).Events)
}

// countingChats counts the reads and the ids asked for.
type countingChats struct {
	Chats
	asked [][]string
}

func (c *countingChats) ListChatRowsByID(ctx context.Context, ids []string) (map[string]*core.ChatRow, error) {
	c.asked = append(c.asked, slices.Clone(ids))
	return c.Chats.ListChatRowsByID(ctx, ids)
}

func TestListConnectionEvents_ReadsEachChatOfAPageOnce(t *testing.T) {
	h := newChatHistory(t)
	chats := &countingChats{Chats: ormstore.NewChatExtStore(h.repo.ORM())}
	h.svc = NewTestConnection(t, WithConnectionDeps(Deps{Logger: testkit.DiscardLogger(), Config: &config.Config{}, Connections: h.conns, Chats: chats}))
	h.insertEvents(t, h.connID, "dana", "r", 2, time.Now())
	h.page(h.as("ada", h.roles), &reliantv1.ListConnectionEventsRequest{Kinds: []string{"sent"}})
	require.Empty(t, chats.asked, "a page that names no chat reads none")

	h.chat("c-1", "dana", "org")
	h.chat("c-2", "erin", "private")
	for range 5 {
		h.use("c-1", "dana")
		h.use("c-2", "erin")
	}
	require.Len(t, h.page(h.as("ada", h.roles), &reliantv1.ListConnectionEventsRequest{}).Events, 12)
	require.Len(t, chats.asked, 1)
	require.ElementsMatch(t, []string{"c-1", "c-2"}, chats.asked[0])
}
