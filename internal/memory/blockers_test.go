// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/stretchr/testify/require"
)

func TestRevisionRespectsNoLearnAndNamespaces(t *testing.T) {
	w := newWorld(t)
	id := w.fact(fact{scope: "user", owner: "ada", ns: "gtm", subject: "private strategy"})
	_, err := w.svc.Revise(w.agent(), memory.ReviseRequest{ActorUserID: "ada", ID: id, Action: memory.ReviseSupersede, NewBody: "replacement"})
	require.Error(t, err)
	w.exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ('ada', 'no_learn')`)
	for _, action := range []memory.ReviseAction{memory.ReviseConfirm, memory.ReviseSupersede, memory.ReviseMove, memory.ReviseRetire} {
		_, err := w.svc.Revise(w.agent(), memory.ReviseRequest{ActorUserID: "ada", ID: id, Action: action, Namespace: "general", NewBody: "replacement"})
		require.ErrorIs(t, err, memory.ErrNotLearning)
	}
	_, err = w.svc.Revise(w.person(), memory.ReviseRequest{ActorUserID: "ada", ID: id, ByPerson: true, Action: memory.ReviseConfirm})
	require.NoError(t, err)
}

func TestPersonalCredentialConfinement(t *testing.T) {
	w := newWorld(t)
	w.fact(fact{scope: "user", owner: "ada", org: "other", subject: "other org"})
	w.fact(fact{scope: "user", owner: "ada", org: "acme", subject: "this org"})
	require.Equal(t, []string{"this org"}, w.list(authz.WithCredentialOrg(w.person(), "acme"), "ada", ""))
	end := authz.WithEndUser(w.person(), "customer")
	require.Empty(t, w.list(end, "ada", ""))
	scope, err := w.svc.ScopeFor(end, memory.ScopeRequest{ActorUserID: "ada", Review: true})
	require.NoError(t, err)
	require.False(t, scope.Personal())
	_, err = w.svc.Remember(end, memory.RememberRequest{ActorUserID: "ada", Subject: "secret", Body: "secret", ByPerson: true})
	require.Error(t, err)
}

func TestMovePreservesUnapprovedCandidates(t *testing.T) {
	w := newWorld(t)
	w.orgs.set("acme", "ada", "member")
	w.project("p", "ada", "acme", false, "")
	w.chat("c", "ada", "p", "acme", false)
	for _, sc := range []string{"org", "user"} {
		id := w.fact(fact{scope: sc, owner: "ada", org: "acme", subject: sc, status: "candidate"})
		moved, err := w.svc.Revise(w.person(), memory.ReviseRequest{ActorUserID: "ada", ChatID: "c", ID: id, ByPerson: true, Action: memory.ReviseMove, Namespace: "gtm"})
		require.NoError(t, err)
		require.Equal(t, memory.StatusCandidate, moved.Status)
		require.Empty(t, moved.ApprovedBy)
	}
}

func TestListMaximumPageHasSentinel(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < 201; i++ {
		w.fact(fact{scope: "user", owner: "ada", subject: "fact " + itoa(i)})
	}
	page, err := w.svc.ListMemories(w.person(), memory.ListRequest{ActorUserID: "ada", Limit: 200})
	require.NoError(t, err)
	require.Len(t, page.Memories, 200)
	require.Equal(t, 200, page.NextOffset)
}

func TestSharedFactRedactsPrivateSource(t *testing.T) {
	w := newWorld(t)
	w.orgs.set("acme", "ada", "member")
	w.orgs.set("acme", "bob", "member")
	w.project("p", "ada", "acme", true, "")
	w.chat("private", "ada", "p", "acme", false)
	w.chat("shared", "ada", "p", "acme", true)
	id := w.fact(fact{scope: "project", project: "p", owner: "ada", subject: "team fact"})
	w.exec(`INSERT INTO memory_sources (id, memory_id, source_kind, chat_id, thread_id, excerpt) VALUES ('src', $1, 'tool', 'private', 'private-t', 'private quote')`, id)
	for _, req := range []memory.ListRequest{{ActorUserID: "bob", ProjectID: "p"}, {ActorUserID: "ada", ChatID: "shared"}} {
		page, err := w.svc.ListMemories(w.person(), req)
		require.NoError(t, err)
		require.Len(t, page.Memories, 1)
		require.Len(t, page.Memories[0].Sources, 1)
		src := page.Memories[0].Sources[0]
		require.Empty(t, src.Excerpt)
		require.Empty(t, src.ChatID)
		require.Empty(t, src.ThreadID)
		require.Empty(t, src.MessageID)
		require.Empty(t, src.RunID)
	}
}
