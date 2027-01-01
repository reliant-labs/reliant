// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/store"
)

// TestLeakAndIsolationMatrix is MEMORY_DESIGN.md §4.4's matrix: who may read
// which fact where, row by row, on a real database through ScopeFor and the
// store's one predicate. Each row has its own people, orgs and projects.
func TestLeakAndIsolationMatrix(t *testing.T) {
	w := newWorld(t)
	person := w.person()

	t.Run("1 personal fact, teammate in the owner's org-shared chat: invisible", func(t *testing.T) {
		w.orgs.set("o1", "ada1", "member")
		w.orgs.set("o1", "bob1", "member")
		w.project("p1", "ada1", "o1", true, "")
		w.chat("c1-shared", "ada1", "p1", "o1", true)
		w.chat("c1-private", "ada1", "p1", "o1", false)
		w.fact(fact{scope: "user", owner: "ada1", kind: "preference", subject: "Timezone is UTC+1"})
		require.Empty(t, w.recall(person, "bob1", "c1-shared", "timezone"))
		require.Empty(t, w.recall(person, "ada1", "c1-shared", "timezone"), "not even its owner, in a chat others read")
		require.Equal(t, []string{"Timezone is UTC+1"}, w.recall(person, "ada1", "c1-private", "timezone"))
	})

	t.Run("2 personal fact, owner's chat with a member: invisible", func(t *testing.T) {
		w.orgs.set("o2", "ada2", "member")
		w.orgs.set("o2", "bob2", "member")
		w.project("p2", "ada2", "o2", false, "")
		w.chat("c2", "ada2", "p2", "o2", false)
		w.grant("c2", "bob2", "view")
		w.fact(fact{scope: "user", owner: "ada2", kind: "preference", subject: "Prefers terse answers"})
		require.Empty(t, w.recall(person, "ada2", "c2", "terse"))
	})

	t.Run("3 personal fact learned in another org: invisible; an org-less preference travels", func(t *testing.T) {
		w.orgs.set("o3a", "ada3", "member")
		w.orgs.set("o3b", "ada3", "member")
		w.project("p3", "ada3", "o3b", false, "")
		w.chat("c3", "ada3", "p3", "o3b", false)
		w.fact(fact{scope: "user", owner: "ada3", org: "o3a", subject: "Deploy window is Friday"})
		w.fact(fact{scope: "user", owner: "ada3", kind: "preference", subject: "Deploy reviews terse"})
		require.Equal(t, []string{"Deploy reviews terse"}, w.recall(person, "ada3", "c3", "deploy"))
	})

	t.Run("4 personal fact, same-org teammate on the Memory page: invisible", func(t *testing.T) {
		w.orgs.set("o4", "ada4", "member")
		w.orgs.set("o4", "bob4", "member")
		w.project("p4", "ada4", "o4", true, "")
		w.fact(fact{scope: "user", owner: "ada4", subject: "Ada4 secret preference"})
		require.Empty(t, w.list(person, "bob4", ""))
		require.Equal(t, []string{"Ada4 secret preference"}, w.list(person, "ada4", ""))
	})

	t.Run("5 repo fact of a private project: invisible, even through the same repo key", func(t *testing.T) {
		w.orgs.set("o5", "ada5", "member")
		w.orgs.set("o5", "bob5", "member")
		w.project("p5a", "ada5", "o5", false, "https://github.com/acme/api.git")
		w.project("p5b", "bob5", "o5", false, "git@github.com:acme/api.git")
		w.chat("c5", "bob5", "p5b", "o5", false)
		w.fact(fact{scope: "repo", owner: "ada5", project: "p5a", repo: "github.com/acme/api", author: "user", subject: "API tests need tags integration"})
		require.Empty(t, w.recall(person, "bob5", "c5", "integration tests"))
		require.Empty(t, w.list(person, "bob5", ""))
		// Once the origin project is shared, the same repository fans it out.
		w.exec(`UPDATE projects SET visibility = 'org' WHERE id = 'p5a'`)
		require.Equal(t, []string{"API tests need tags integration"}, w.recall(person, "bob5", "c5", "integration tests"))
	})

	t.Run("6 agent-learned project fact, sharing ON, reader with project read: visible", func(t *testing.T) {
		w.orgs.set("o6", "ada6", "member")
		w.orgs.set("o6", "bob6", "member")
		w.project("p6", "ada6", "o6", true, "")
		w.fact(fact{scope: "project", owner: "ada6", project: "p6", subject: "Migrations run in CI"})
		require.Equal(t, []string{"Migrations run in CI"}, w.list(person, "bob6", "p6"))
	})

	t.Run("7 sharing OFF: author only, until promoted; restored without a promote", func(t *testing.T) {
		w.orgs.set("o7", "ada7", "member")
		w.orgs.set("o7", "bob7", "member")
		w.project("p7", "ada7", "o7", true, "")
		require.NoError(t, store.SetMemoryShareLearnedFacts(person, w.env.ORM, "o7", false, "admin7"))
		promoted := w.fact(fact{scope: "project", owner: "ada7", project: "p7", subject: "Seven promoted"})
		w.fact(fact{scope: "project", owner: "ada7", project: "p7", subject: "Seven unpromoted"})
		require.Empty(t, w.list(person, "bob7", "p7"))
		require.Equal(t, []string{"Seven promoted", "Seven unpromoted"}, w.list(person, "ada7", "p7"))
		_, err := w.svc.Revise(person, memory.ReviseRequest{ActorUserID: "ada7", ID: promoted, Action: memory.ReviseApprove, ByPerson: true})
		require.NoError(t, err)
		require.Equal(t, []string{"Seven promoted"}, w.list(person, "bob7", "p7"))
		require.NoError(t, store.SetMemoryShareLearnedFacts(person, w.env.ORM, "o7", true, "admin7"))
		w.clock.advance(memory.ShareSettingCacheTTL + time.Second)
		require.Equal(t, []string{"Seven promoted", "Seven unpromoted"}, w.list(person, "bob7", "p7"))
	})

	t.Run("8 person-written project fact, sharing OFF: visible", func(t *testing.T) {
		w.orgs.set("o8", "ada8", "member")
		w.orgs.set("o8", "bob8", "member")
		w.project("p8", "ada8", "o8", true, "")
		require.NoError(t, store.SetMemoryShareLearnedFacts(person, w.env.ORM, "o8", false, "admin8"))
		w.fact(fact{scope: "project", owner: "ada8", project: "p8", author: "user", subject: "Eight by a person"})
		require.Equal(t, []string{"Eight by a person"}, w.list(person, "bob8", "p8"))
	})

	t.Run("9 org proposal: invisible to members; in the review of its owner and admins only", func(t *testing.T) {
		w.orgs.set("o9", "ada9", "member")
		w.orgs.set("o9", "bob9", "member")
		w.orgs.set("o9", "cy9", "admin")
		w.project("p9", "bob9", "o9", false, "")
		w.chat("c9", "bob9", "p9", "o9", false)
		w.fact(fact{scope: "org", owner: "ada9", org: "o9", status: "candidate", subject: "ICP is platform teams"})
		require.Empty(t, w.recall(person, "bob9", "c9", "platform teams"))
		review := func(actor string) []string {
			set, err := w.svc.ListReviewCandidates(person, memory.ReviewRequest{ActorUserID: actor, LocalDate: memory.DateOf(time.Now()), Force: true})
			require.NoError(t, err)
			var out []string
			for _, it := range set.Items {
				if it.Kind == memory.ReviewProposal {
					out = append(out, it.Facts[0].Subject)
				}
			}
			return out
		}
		require.Equal(t, []string{"ICP is platform teams"}, review("ada9"))
		require.Equal(t, []string{"ICP is platform teams"}, review("cy9"))
		require.Empty(t, review("bob9"))
	})

	t.Run("10 approved org fact, member of another org: invisible", func(t *testing.T) {
		w.orgs.set("o10", "ada10", "member")
		w.orgs.set("o10", "bob10", "member")
		w.orgs.set("o10b", "dan10", "member")
		w.project("p10", "bob10", "o10", false, "")
		w.project("p10b", "dan10", "o10b", false, "")
		w.chat("c10", "bob10", "p10", "o10", false)
		w.chat("c10b", "dan10", "p10b", "o10b", false)
		w.fact(fact{scope: "org", owner: "ada10", org: "o10", approvedBy: "ada10", subject: "Org ten ships on Tuesdays"})
		require.Equal(t, []string{"Org ten ships on Tuesdays"}, w.recall(person, "bob10", "c10", "ships"))
		require.Empty(t, w.recall(person, "dan10", "c10b", "ships"))
	})

	t.Run("11 an agent's org write is stored as a proposal", func(t *testing.T) {
		w.orgs.set("o11", "ada11", "member")
		w.project("p11", "ada11", "o11", false, "")
		w.chat("c11", "ada11", "p11", "o11", false)
		m, err := w.svc.Remember(w.agent(), memory.RememberRequest{ActorUserID: "ada11", ChatID: "c11", ThreadID: "c11-t",
			Source: memory.SourceTool, Scope: memory.ScopeOrg, Kind: memory.KindDecision, Subject: "Eleven", Body: "We use Postgres"})
		require.NoError(t, err)
		require.Equal(t, memory.StatusCandidate, m.Status)
		require.Empty(t, m.ApprovedBy)
	})

	t.Run("12 a member who neither owns nor administers cannot approve an org fact", func(t *testing.T) {
		w.orgs.set("o12", "ada12", "member")
		w.orgs.set("o12", "bob12", "member")
		w.orgs.set("o12", "cy12", "admin")
		w.project("p12", "bob12", "o12", false, "")
		id := w.fact(fact{scope: "org", owner: "ada12", org: "o12", status: "candidate", subject: "Twelve"})
		_, err := w.svc.Revise(person, memory.ReviseRequest{ActorUserID: "bob12", ID: id, Action: memory.ReviseApprove, ByPerson: true})
		require.Error(t, err)
		require.True(t, svcerr.IsNotFound(err) || svcerr.Code(err) == svcerr.Code(memory.ErrDenied), "got %v", err)
		m, err := w.svc.Revise(person, memory.ReviseRequest{ActorUserID: "cy12", ID: id, Action: memory.ReviseApprove, ByPerson: true})
		require.NoError(t, err)
		require.Equal(t, memory.StatusActive, m.Status)
		require.Equal(t, "cy12", m.ApprovedBy)
		// An agent never approves, even the fact's owner's.
		id2 := w.fact(fact{scope: "org", owner: "ada12", org: "o12", status: "candidate", subject: "Twelve b"})
		_, err = w.svc.Revise(w.agent(), memory.ReviseRequest{ActorUserID: "ada12", ID: id2, Action: memory.ReviseApprove})
		require.Error(t, err)
	})

	t.Run("13 a GTM fact stays out of a general chat unless named, and scope still applies", func(t *testing.T) {
		w.orgs.set("o13", "ada13", "member")
		w.orgs.set("o13", "bob13", "member")
		w.project("p13", "ada13", "o13", true, "")
		w.chat("c13", "ada13", "p13", "o13", false)
		w.chat("c13-shared", "ada13", "p13", "o13", true)
		w.fact(fact{scope: "user", owner: "ada13", ns: "gtm", subject: "Cold emails are terse"})
		require.Empty(t, w.recall(person, "ada13", "c13", "emails"))
		require.Equal(t, []string{"Cold emails are terse"}, w.recall(person, "ada13", "c13", "emails", "gtm"))
		require.Empty(t, w.recall(person, "bob13", "c13-shared", "emails", "gtm"), "purpose is not security")
	})

	t.Run("14 a move supersedes into the new namespace with its provenance; dedupe holds", func(t *testing.T) {
		w.orgs.set("o14", "ada14", "member")
		w.project("p14", "ada14", "o14", false, "")
		w.chat("c14", "ada14", "p14", "o14", false)
		m, err := w.svc.Remember(person, memory.RememberRequest{ActorUserID: "ada14", ChatID: "c14", ThreadID: "c14-t", ByPerson: true,
			Scope: memory.ScopeUser, Kind: memory.KindPreference, Subject: "Fourteen tone", Body: "Friendly but brief",
			Citations: []memory.Citation{{Kind: memory.CiteURL, Ref: map[string]any{"url": "https://example.com/tone"}}}})
		require.NoError(t, err)
		moved, err := w.svc.Revise(person, memory.ReviseRequest{ActorUserID: "ada14", ID: m.ID, Action: memory.ReviseMove, Namespace: "gtm", ByPerson: true})
		require.NoError(t, err)
		require.Equal(t, "gtm", moved.Namespace)
		require.Equal(t, memory.ScopeUser, moved.Scope)
		require.Len(t, moved.Sources, 1)
		require.Len(t, moved.Citations, 1)
		old, err := w.svc.ListMemories(person, memory.ListRequest{ActorUserID: "ada14", Statuses: []memory.Status{memory.StatusSuperseded}})
		require.NoError(t, err)
		require.Len(t, old.Memories, 1)
		require.Equal(t, moved.ID, old.Memories[0].SupersededBy)
		again, err := w.svc.Remember(person, memory.RememberRequest{ActorUserID: "ada14", ChatID: "c14", ByPerson: true, Namespace: "gtm",
			Scope: memory.ScopeUser, Kind: memory.KindPreference, Subject: "Fourteen tone", Body: "Friendly but brief"})
		require.NoError(t, err)
		require.Equal(t, moved.ID, again.ID, "the moved copy dedupes a second write")
	})

	t.Run("15 an episode is as visible as its chat", func(t *testing.T) {
		w.orgs.set("o15", "ada15", "member")
		w.orgs.set("o15", "bob15", "member")
		w.project("p15", "ada15", "o15", true, "")
		w.project("p15b", "bob15", "o15", false, "") // how bob's own surfaces know his org
		w.chat("c15", "ada15", "p15", "o15", false)
		w.exec(`INSERT INTO memory_episodes (id, chat_id, thread_id, owner_user_id, org_id, project_id, title, summary, ended_at)
			VALUES ('ep15', 'c15', 'c15-t', 'ada15', 'o15', 'p15', 'Fixed the flaky checkout test', 'Retried the payment mock', now())`)
		episodes := func(actor string) int {
			res, err := w.svc.Recall(person, memory.RecallRequest{ActorUserID: actor, Query: "flaky checkout", IncludeEpisodes: true})
			require.NoError(t, err)
			return len(res.Episodes)
		}
		require.Equal(t, 1, episodes("ada15"))
		require.Zero(t, episodes("bob15"))
		w.share("c15")
		require.Equal(t, 1, episodes("bob15"))
	})

	t.Run("16 memory off reads nothing; don't-learn refuses agents, not the person", func(t *testing.T) {
		w.project("p16", "ada16", "", false, "")
		w.chat("c16", "ada16", "p16", "", false)
		w.fact(fact{scope: "user", owner: "ada16", subject: "Sixteen fact"})
		w.exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ('ada16', 'off')`)
		require.Empty(t, w.recall(person, "ada16", "c16", "sixteen"))
		w.exec(`UPDATE memory_user_settings SET mode = 'no_learn' WHERE user_id = 'ada16'`)
		require.Equal(t, []string{"Sixteen fact"}, w.recall(person, "ada16", "c16", "sixteen"))
		_, err := w.svc.Remember(w.agent(), memory.RememberRequest{ActorUserID: "ada16", ChatID: "c16", Kind: memory.KindFact,
			Scope: memory.ScopeUser, Subject: "Agent", Body: "learned"})
		require.ErrorIs(t, err, memory.ErrNotLearning)
		_, err = w.svc.Remember(person, memory.RememberRequest{ActorUserID: "ada16", ChatID: "c16", ByPerson: true, Kind: memory.KindFact,
			Scope: memory.ScopeUser, Subject: "Person", Body: "wrote this"})
		require.NoError(t, err)
	})

	t.Run("17 a project moved to another org takes its facts; the new org's setting applies", func(t *testing.T) {
		w.orgs.set("o17", "ada17", "member")
		w.orgs.set("o17", "carol17", "member")
		w.orgs.set("o17b", "ada17", "member")
		w.orgs.set("o17b", "bob17", "member")
		w.project("p17", "ada17", "o17", true, "")
		w.fact(fact{scope: "project", owner: "ada17", project: "p17", subject: "Seventeen learned"})
		require.Equal(t, []string{"Seventeen learned"}, w.list(person, "carol17", "p17"))
		require.NoError(t, store.SetMemoryShareLearnedFacts(person, w.env.ORM, "o17b", false, "admin17"))
		w.exec(`UPDATE projects SET org_id = 'o17b' WHERE id = 'p17'`)
		_, err := w.svc.ListMemories(person, memory.ListRequest{ActorUserID: "carol17", ProjectID: "p17"})
		require.True(t, svcerr.IsNotFound(err), "the old org's member no longer reads the project: %v", err)
		require.Empty(t, w.list(person, "bob17", "p17"), "o17b does not share learned facts")
		require.Equal(t, []string{"Seventeen learned"}, w.list(person, "ada17", "p17"))
		require.NoError(t, store.SetMemoryShareLearnedFacts(person, w.env.ORM, "o17b", true, "admin17"))
		w.clock.advance(memory.ShareSettingCacheTTL + time.Second)
		require.Equal(t, []string{"Seventeen learned"}, w.list(person, "bob17", "p17"))
	})

	t.Run("18 approved org fact, a member who owns nothing in the org: visible; a non-member never", func(t *testing.T) {
		w.orgs.set("o18", "ada18", "admin")
		w.orgs.set("o18", "bob18", "member")
		w.orgs.set("o18", "cy18", "member")
		w.orgs.set("o18x", "cy18", "member")
		w.orgs.set("o18x", "eve18", "member")
		w.orgs.setDefault("bob18", "o18")
		w.orgs.setDefault("cy18", "o18x")
		w.orgs.setDefault("eve18", "o18x")
		w.orgs.setDefault("mal18", "o18") // a stale default: no longer a member
		w.project("p18", "ada18", "o18", false, "")
		w.fact(fact{scope: "org", owner: "ada18", org: "o18", author: "user", approvedBy: "ada18", subject: "Eighteen org rule"})
		w.fact(fact{scope: "org", owner: "ada18", org: "o18", status: "candidate", subject: "Eighteen proposal"})
		w.fact(fact{scope: "user", owner: "ada18", subject: "Ada18 own preference"})
		w.fact(fact{scope: "user", owner: "bob18", subject: "Bob18 own preference"})
		// bob18 owns no project and no fact in o18; his default org names it.
		require.Equal(t, []string{"Bob18 own preference", "Eighteen org rule"}, w.list(person, "bob18", ""))
		// cy18 acts in o18 through a credential bound to it.
		require.Equal(t, []string{"Eighteen org rule"}, w.list(authz.WithCredentialOrg(person, "o18"), "cy18", ""))
		// Non-members never: another org's member, a stale default, a
		// credential bound to an org its user has left.
		require.Empty(t, w.list(person, "eve18", ""))
		require.Empty(t, w.list(person, "mal18", ""))
		require.Empty(t, w.list(authz.WithCredentialOrg(person, "o18"), "eve18", ""))
		// Personal facts stay their owner's.
		require.Equal(t, []string{"Ada18 own preference", "Eighteen org rule", "Eighteen proposal"}, w.list(person, "ada18", ""))
	})

	// A chat whose access is "the same as its project" (visibility 'project')
	// may be read by others, whether its project is shared now or not, so its
	// owner's personal facts stay out of it. Team facts follow who reads it.
	t.Run("19 personal fact in a chat that follows its project: invisible", func(t *testing.T) {
		w.orgs.set("o19", "ada19", "member")
		w.orgs.set("o19", "bob19", "member")
		w.project("p19-shared", "ada19", "o19", true, "")
		w.project("p19-own", "ada19", "o19", false, "")
		w.fact(fact{scope: "user", owner: "ada19", kind: "preference", subject: "Nineteen timezone is UTC+1"})
		w.fact(fact{scope: "project", owner: "ada19", project: "p19-shared", author: "user", subject: "Nineteen timezone of releases is UTC"})
		for chat, project := range map[string]string{"c19-shared": "p19-shared", "c19-own": "p19-own"} {
			w.chat(chat, "ada19", project, "o19", false)
			require.Contains(t, w.recall(person, "ada19", chat, "nineteen timezone"), "Nineteen timezone is UTC+1", "a private chat reads personal facts")
			w.exec(`UPDATE chats SET visibility = 'project' WHERE id = $1`, chat)
			require.NotContains(t, w.recall(person, "ada19", chat, "nineteen timezone"), "Nineteen timezone is UTC+1", "%s: others may read it", chat)
		}
		require.Equal(t, []string{"Nineteen timezone of releases is UTC"}, w.recall(person, "bob19", "c19-shared", "nineteen timezone"))
	})
}

// A chat the actor may not read is refused, never answered empty: the caller
// learns nothing about the chat's memory.
func TestScopeForRefusesAnUnreadableChat(t *testing.T) {
	w := newWorld(t)
	w.project("px", "ada", "", false, "")
	w.chat("cx", "ada", "px", "", false)
	_, err := w.svc.ScopeFor(w.person(), memory.ScopeRequest{ActorUserID: "bob", ChatID: "cx"})
	require.True(t, svcerr.IsNotFound(err), "got %v", err)
	_, err = w.svc.ScopeFor(w.person(), memory.ScopeRequest{ActorUserID: "ada", ChatID: "nope"})
	require.True(t, svcerr.IsNotFound(err), "got %v", err)
}
