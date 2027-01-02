// Copyright (c) 2027 Reliant Labs

package memory_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/store"
)

// A person named on a private project (project_members) reads its team memory,
// as one sharing an org-shared project does, and changes none of it.
func TestPersonNamedOnAProjectReadsItsTeamMemory(t *testing.T) {
	w := newWorld(t)
	for _, u := range []string{"ada", "bob", "cat"} {
		w.orgs.set("o1", u, "member")
		// The Memory page looks for projects in a person's default org.
		w.orgs.setDefault(u, "o1")
	}
	w.project("p", "ada", "o1", false, "")
	fact := w.fact(fact{scope: "project", owner: "ada", project: "p", subject: "Deploys go out on Tuesdays", author: "user"})
	person := authz.WithGrants(w.person(), store.NewGrants(w.env.ORM))

	unreadable := func(actor string) {
		t.Helper()
		_, err := w.svc.ListMemories(person, memory.ListRequest{ActorUserID: actor, ProjectID: "p"})
		require.Error(t, err, "%s asking for a project they cannot read", actor)
		require.Empty(t, w.list(person, actor, ""), actor)
	}
	unreadable("bob")
	w.exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES ('p', 'bob', 'ada')`)
	require.Equal(t, []string{"Deploys go out on Tuesdays"}, w.list(person, "bob", "p"))
	require.Equal(t, []string{"Deploys go out on Tuesdays"}, w.list(person, "bob", ""))
	unreadable("cat")

	for _, action := range []memory.ReviseAction{memory.ReviseConfirm, memory.ReviseRetire, memory.ReviseApprove} {
		_, err := w.svc.Revise(person, memory.ReviseRequest{ActorUserID: "bob", ID: fact, Action: action, ByPerson: true})
		require.ErrorIs(t, err, memory.ErrDenied, "%s", action)
	}
}
