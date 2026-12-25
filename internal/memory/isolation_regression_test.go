// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/memory/memscope"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/require"
)

func TestEpisodeDestinationIsolation(t *testing.T) {
	w := newWorld(t)
	for _, org := range []string{"acme", "other"} {
		w.orgs.set(org, "ada", "member")
		w.project(org, "ada", org, true, "")
	}
	w.chat("private", "ada", "acme", "acme", false)
	w.chat("shared", "ada", "acme", "acme", true)
	w.chat("foreign", "ada", "other", "other", true)
	w.chat("granted", "ada", "acme", "acme", false)
	w.grant("granted", "bob", "view")
	for _, chat := range []string{"private", "shared", "foreign", "granted"} {
		org := "acme"
		if chat == "foreign" {
			org = "other"
		}
		w.exec(`INSERT INTO memory_episodes (id, chat_id, thread_id, owner_user_id, org_id, project_id, title, summary, ended_at) VALUES ($1, $1, $1 || '-t', 'ada', $2, $2, $1, 'digest', now())`, chat, org)
	}
	for _, dest := range []string{"shared", "private"} {
		res, err := w.svc.Recall(w.person(), memory.RecallRequest{ActorUserID: "ada", ChatID: dest, IncludeEpisodes: true})
		require.NoError(t, err)
		var titles []string
		for _, e := range res.Episodes {
			titles = append(titles, e.Title)
		}
		if dest == "shared" {
			require.Equal(t, []string{"shared"}, titles)
		} else {
			require.ElementsMatch(t, []string{"private", "shared", "granted"}, titles)
		}
	}
}

func TestExplicitConfirmRequiresWriteAuthority(t *testing.T) {
	w := newWorld(t)
	w.orgs.set("acme", "ada", "member")
	w.orgs.set("acme", "bob", "member")
	w.project("p", "ada", "acme", true, "")
	id := w.fact(fact{scope: "project", project: "p", owner: "ada", author: "user", subject: "team fact"})
	_, err := w.svc.Revise(w.person(), memory.ReviseRequest{ActorUserID: "bob", ID: id, ByPerson: true, Action: memory.ReviseConfirm})
	require.Error(t, err)
	id = w.fact(fact{scope: "user", owner: "ada", ns: "gtm", subject: "strategy"})
	_, err = w.svc.Revise(w.agent(), memory.ReviseRequest{ActorUserID: "ada", ID: id, Action: memory.ReviseConfirm})
	require.Error(t, err)
	var verified bool
	require.NoError(t, w.env.SQL.QueryRow(`SELECT last_verified_at IS NOT NULL FROM memory_items WHERE id = $1`, id).Scan(&verified))
	require.False(t, verified)
}

func TestReadOnlyTeammateCannotResolveFlag(t *testing.T) {
	w := newWorld(t)
	w.orgs.set("acme", "ada", "member")
	w.orgs.set("acme", "bob", "member")
	w.project("p", "ada", "acme", true, "")
	a := w.fact(fact{scope: "project", project: "p", owner: "ada", author: "user", subject: "A"})
	b := w.fact(fact{scope: "project", project: "p", owner: "ada", author: "user", subject: "B"})
	w.exec(`INSERT INTO memory_review_flags (id, kind, a_id, b_id, detected_by) VALUES ('flag', 'conflict', $1, $2, 'consolidator')`, a, b)
	_, err := w.svc.ResolveReview(w.person(), memory.ResolveReviewRequest{ActorUserID: "bob", ItemKey: "memrev:conflict:flag", Action: memory.ReviewKeepBoth})
	require.Error(t, err)
	var resolved bool
	require.NoError(t, w.env.SQL.QueryRow(`SELECT resolved_at IS NOT NULL FROM memory_review_flags WHERE id = 'flag'`).Scan(&resolved))
	require.False(t, resolved)
}

func TestRememberReplacesExpiredDuplicates(t *testing.T) {
	for _, status := range []string{"active", "candidate"} {
		t.Run(status, func(t *testing.T) {
			w := newWorld(t)
			req := memory.RememberRequest{ActorUserID: "ada", Kind: memory.KindFact, Subject: "database", Body: "Postgres", Untrusted: status == "candidate"}
			old, err := w.svc.Remember(w.agent(), req)
			require.NoError(t, err)
			require.Equal(t, memory.Status(status), old.Status)
			w.exec(`UPDATE memory_items SET expires_at = now() - interval '1 day' WHERE id = $1`, old.ID)
			fresh, err := w.svc.Remember(w.agent(), req)
			require.NoError(t, err)
			require.NotEqual(t, old.ID, fresh.ID)
			require.Equal(t, memory.Status(status), fresh.Status)
			require.Equal(t, []string{"database"}, w.recall(w.person(), "ada", "", "database"))
			var retired string
			require.NoError(t, w.env.SQL.QueryRow(`SELECT status FROM memory_items WHERE id = $1`, old.ID).Scan(&retired))
			require.Equal(t, "retired", retired)
		})
	}
}

func TestExpiryHonorsEntireScope(t *testing.T) {
	w := newWorld(t)
	for _, org := range []string{"acme", "other"} {
		w.orgs.set(org, "ada", "member")
		w.project(org, "ada", org, true, "")
		w.fact(fact{scope: "org", owner: "ada", org: org, subject: org, approvedBy: "ada"})
	}
	w.exec(`UPDATE memory_items SET expires_at = now() - interval '1 day'`)
	scope, err := w.svc.ScopeFor(authz.WithCredentialOrg(w.person(), "acme"), memory.ScopeRequest{ActorUserID: "ada", Review: true})
	require.NoError(t, err)
	n, err := store.ExpireDueMemoryItems(w.person(), w.env.ORM, scope)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	var other string
	require.NoError(t, w.env.SQL.QueryRow(`SELECT status FROM memory_items WHERE org_id = 'other'`).Scan(&other))
	require.Equal(t, "active", other)
	empty := memscope.Seal(memscope.Grant{Actor: "ada", Empty: true, OwnedOnly: true})
	n, err = store.ExpireDueMemoryItems(w.person(), w.env.ORM, empty)
	require.NoError(t, err)
	require.Zero(t, n)
}
