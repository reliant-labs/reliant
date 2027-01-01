// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llmusage"
	"github.com/reliant-labs/reliant/internal/llmusage/llmusagetest"
	"github.com/reliant-labs/reliant/internal/store"
)

// Which run worked on which pull request and what it cost
// (change_contributions): derived from the links, frozen from the per-call
// rows before those are pruned, and gone with the chat.

type contributionFixture struct {
	*linkFixture
	ledger llmusage.Service
}

// newContributionFixture has two people in two orgs, each with a chat whose
// workflows row every run of the chat shares, as in production.
func newContributionFixture(t *testing.T) *contributionFixture {
	t.Helper()
	f := &contributionFixture{linkFixture: newLinkFixture(t)}
	f.ledger = llmusagetest.New(t, f.env.Repo)
	for _, who := range []string{"alice", "bob"} {
		f.project("proj-"+who, who, "https://github.com/acme/widgets")
		f.chat("chat-"+who, who, "proj-"+who, "")
		execOrFatal(t, f.env, `UPDATE chats SET org_id = 'org-' || $1::text WHERE id = 'chat-' || $1::text`, who)
		execOrFatal(t, f.env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at)
			VALUES ('chat-' || $1::text, 'chat-' || $1::text, 'agent', 'main', $2)`, who, linkAt)
	}
	return f
}

// call records one successful call who's chat made, minutes after linkAt, in
// root's run: by the run itself, or by its sub-agent sub when not "".
func (f *contributionFixture) call(id, who, root, sub string, minutes int, set func(*store.LLMCallUsageRecord)) {
	f.t.Helper()
	rec := store.LLMCallUsageRecord{
		ID: id, Attempt: 1, UserID: who, OrgID: "org-" + who, ChatID: "chat-" + who, ProjectID: "proj-" + who,
		WorkflowID: "chat-" + who, AIRunID: root, AIRootRunID: root, WorkflowName: "fix-bug", Preset: "implementer", ThreadID: "main",
		Provider: "reliant", Model: "opus", AuthMode: store.LLMAuthModeManaged, Purpose: store.LLMPurposeChat, Outcome: store.LLMOutcomeSuccess,
		InputTokens: 100, OutputTokens: 10, CacheReadTokens: 7, CacheWriteTokens: 3,
		CreatedAt: linkAt.Add(time.Duration(minutes) * time.Minute),
	}
	if sub != "" {
		rec.WorkflowID, rec.AIRunID = sub, sub
	}
	if set != nil {
		set(&rec)
	}
	if ok, err := f.ledger.RecordLLMCallUsage(f.ctx, rec); err != nil || !ok {
		f.t.Fatalf("record call %s: written=%v err=%v", id, ok, err)
	}
}

func costing(nanos int64, basis string) func(*store.LLMCallUsageRecord) {
	return func(r *store.LLMCallUsageRecord) { r.CostUSDNanos, r.CostBasis = &nanos, basis }
}

func unpriced(r *store.LLMCallUsageRecord) {
	r.Model, r.AuthMode, r.CostBasis = "sonnet", store.LLMAuthModeSubscription, store.LLMCostBasisUnpriced
}

// freeze runs the freeze as of minutes after linkAt, the hour it leaves
// alone already added.
func (f *contributionFixture) freeze(minutes int) int {
	f.t.Helper()
	n, err := f.ledger.FreezeContributions(f.ctx, linkAt.Add(time.Duration(minutes)*time.Minute+time.Hour))
	if err != nil {
		f.t.Fatalf("freeze: %v", err)
	}
	return n
}

func (f *contributionFixture) column(query string, args ...any) []string {
	f.t.Helper()
	var out []string
	if err := f.env.ORM.Bun().NewRaw(query, args...).Scan(f.ctx, &out); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return out
}

// contributions is every contribution as "chat org root evidence lost".
func (f *contributionFixture) contributions() []string {
	f.t.Helper()
	return f.column(`SELECT concat_ws(' ', l.chat_id, cc.org_id, coalesce(cc.root_run_id, '-'), cc.evidence, cc.cost_lost_calls)
		FROM change_contributions cc JOIN chat_pr_links l ON l.id = cc.link_id ORDER BY 1`)
}

// frozen is the frozen cost of chat's contributions, a line per model.
func (f *contributionFixture) frozen(chat string) []string {
	f.t.Helper()
	return f.column(`SELECT concat_ws(' ', m.provider, m.model, m.paid_by_org, m.calls, m.input_tokens, m.output_tokens, m.cache_read_tokens,
			m.cache_write_tokens, coalesce(m.reported_cost_usd_nanos::text, 'NULL'), coalesce(m.estimated_cost_usd_nanos::text, 'NULL'),
			m.unpriced_calls, m.unknown_cost_calls)
		FROM change_contribution_models m JOIN change_contributions cc ON cc.id = m.contribution_id
		JOIN chat_pr_links l ON l.id = cc.link_id WHERE l.chat_id = ?0 ORDER BY 1`, chat)
}

// direct is the same lines summed from the per-call rows of root's run.
func (f *contributionFixture) direct(root, org string) []string {
	f.t.Helper()
	return f.column(`SELECT concat_ws(' ', provider, model, by_org, count(*), sum(input_tokens), sum(output_tokens), sum(cache_read_tokens),
			sum(cache_write_tokens), coalesce((sum(cost_usd_nanos) FILTER (WHERE cost_basis = 'reported'))::text, 'NULL'),
			coalesce((sum(cost_usd_nanos) FILTER (WHERE cost_basis = 'estimated'))::text, 'NULL'),
			count(*) FILTER (WHERE cost_basis = 'unpriced'), count(*) FILTER (WHERE cost_basis IS NULL))
		FROM (SELECT provider, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd_nanos, cost_basis,
			coalesce(funding_org_id = ?1, false) AS by_org FROM llm_call_usage WHERE ai_root_run_id = ?0) u
		GROUP BY provider, model, by_org ORDER BY 1`, root, org)
}

func requireLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s:\n got %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

// The frozen cost is the sum of the run's calls, its sub-agents' included,
// however many passes it took and however long the run went on after the pull
// request opened. Another run of the same chat never counts, and a pass with
// nothing new, the backfill run twice, changes nothing.
func TestFrozenContributionCostEqualsTheDirectSum(t *testing.T) {
	t.Parallel()
	f := newContributionFixture(t)
	f.call("earlier-run", "alice", "run-0", "", -60, costing(9_000, "reported"))
	f.call("own", "alice", "run-1", "", -5, costing(1_000, "reported"))
	f.call("sub", "alice", "run-1", "sub-1", -4, costing(200, "reported"))
	f.call("org-paid", "alice", "run-1", "", -3, func(r *store.LLMCallUsageRecord) {
		costing(30, "reported")(r)
		r.Funding, r.FundingOrgID = "org_wallet", "org-alice"
	})
	f.call("other-org-paid", "alice", "run-1", "", -3, func(r *store.LLMCallUsageRecord) {
		costing(40, "estimated")(r)
		r.Funding, r.FundingOrgID = "org_wallet", "org-bob"
	})
	f.call("seat", "alice", "run-1", "", -2, unpriced)
	f.call("own-key", "alice", "run-1", "", -1, func(r *store.LLMCallUsageRecord) { r.Model = "haiku" })
	f.write(7, core.ChatPRLinkIntegration, "chat-alice", "chat-alice")

	if n := f.freeze(10); n != 1 {
		t.Fatalf("first pass froze %d contributions, want 1", n)
	}
	first := f.frozen("chat-alice")
	requireLines(t, "after the first pass", first, f.direct("run-1", "org-alice"))
	requireLines(t, "a seat's calls and an unreported cost are counted, never zero cost", first, []string{
		"reliant haiku f 1 100 10 7 3 NULL NULL 0 1",
		"reliant opus f 3 300 30 21 9 1200 40 0 0",
		"reliant opus t 1 100 10 7 3 30 NULL 0 0",
		"reliant sonnet f 1 100 10 7 3 NULL NULL 1 0",
	})
	id := f.column(`SELECT id FROM change_contributions`)
	if n := f.freeze(10); n != 0 {
		t.Fatalf("the same pass again froze %d contributions, want 0", n)
	}
	requireLines(t, "after the same pass again", f.frozen("chat-alice"), first)
	requireLines(t, "the contribution", f.column(`SELECT id FROM change_contributions`), id)

	// The run goes on, a model gets its first price, and another run starts.
	f.call("follow-up", "alice", "run-1", "sub-1", 30, costing(5, "reported"))
	f.call("priced-later", "alice", "run-1", "", 31, func(r *store.LLMCallUsageRecord) {
		costing(6, "reported")(r)
		r.Model = "haiku"
	})
	f.call("next-run", "alice", "run-2", "", 32, costing(7_000, "reported"))
	f.freeze(40)
	requireLines(t, "after the run went on", f.frozen("chat-alice"), f.direct("run-1", "org-alice"))
	requireLines(t, "contributions", f.contributions(), []string{"chat-alice org-alice run-1 integration 0"})
	requireLines(t, "the run's names", f.column(`SELECT concat_ws(' ', run_id, thread_id, workflow_name, preset, role) FROM change_contributions`),
		[]string{"run-1 main fix-bug implementer opened"})
}

// Every run of a chat shares its workflows row, so the run is the one whose
// step was executing when the link was written, not the last to make a call.
func TestContributionNamesTheRunWhoseStepWroteTheLink(t *testing.T) {
	t.Parallel()
	f := newContributionFixture(t)
	f.call("a", "alice", "run-1", "", -10, nil)
	f.call("b", "alice", "run-0", "", -1, nil)
	for _, s := range []struct {
		run        string
		end        time.Duration
		durationMs int
	}{{"run-0", -time.Second, 60_000}, {"run-1", 2 * time.Second, 5_000}, {"run-2", 10 * time.Second, 1_000}} {
		execOrFatal(t, f.env, `INSERT INTO step_executions (id, workflow_id, step_id, activity_name, run_id, duration_ms, created_at)
			VALUES ($1 || '-step', 'chat-alice', 'open', 'Action', $1, $2, $3)`, s.run, s.durationMs, linkAt.Add(s.end))
	}
	f.write(7, core.ChatPRLinkIntegration, "chat-alice", "chat-alice")
	f.freeze(10)
	requireLines(t, "contributions", f.contributions(), []string{"chat-alice org-alice run-1 integration 0"})
	requireLines(t, "frozen", f.frozen("chat-alice"), f.direct("run-1", "org-alice"))
}

// A link that names no run (the Create PR button, a branch match) takes the
// chat's cost up to the link, not what the chat did later. When a stronger
// link then names the run, the cost is that run's; an evidence change alone
// keeps the row.
func TestContributionFollowsItsLink(t *testing.T) {
	t.Parallel()
	f := newContributionFixture(t)
	f.call("before-1", "alice", "run-0", "", -50, costing(1, "reported"))
	f.call("before-2", "alice", "run-1", "", -5, costing(2, "reported"))
	f.call("later", "alice", "run-1", "", 5, costing(4, "reported"))
	f.write(7, core.ChatPRLinkWorktreePR, "", "chat-alice")
	f.write(8, core.ChatPRLinkShim, "chat-alice", "chat-alice")
	f.freeze(10)
	f.freeze(20)
	evidence := `SELECT concat_ws(' ', l.pr_number, cc.evidence, coalesce(cc.role, '-'), coalesce(cc.root_run_id, '-'), m.reported_cost_usd_nanos)
		FROM change_contributions cc JOIN chat_pr_links l ON l.id = cc.link_id
		JOIN change_contribution_models m ON m.contribution_id = cc.id ORDER BY 1`
	requireLines(t, "contributions", f.column(evidence), []string{"7 worktree_pr - - 3", "8 shim opened run-1 6"})

	f.write(7, core.ChatPRLinkIntegration, "chat-alice", "chat-alice")
	f.write(8, core.ChatPRLinkIntegration, "chat-alice", "chat-alice")
	f.freeze(20)
	requireLines(t, "after stronger links", f.column(evidence), []string{"7 worktree_pr opened run-1 6", "8 integration opened run-1 6"})
}

// Learning a workflow is a different event from first linking the PR. Both
// step lookup and the last-call fallback must use that event, even after
// further writes to the link.
func TestContributionUsesTheWriteThatFirstNamesTheRun(t *testing.T) {
	t.Parallel()
	for _, steps := range []bool{false, true} {
		t.Run(map[bool]string{false: "last-call", true: "step"}[steps], func(t *testing.T) {
			t.Parallel()
			f := newContributionFixture(t)
			f.call("a", "alice", "run-a", "", -5, costing(100, "reported"))
			f.call("b", "alice", "run-b", "", 15, costing(200, "reported"))
			f.call("c", "alice", "run-c", "", 35, costing(300, "reported"))
			if steps {
				for i, run := range []string{"run-a", "run-b", "run-c"} {
					execOrFatal(t, f.env, `INSERT INTO step_executions (id, workflow_id, step_id, activity_name, run_id, duration_ms, created_at)
						VALUES ($1, 'chat-alice', 'open', 'Action', $1, 5000, $2)`, run, linkAt.Add(time.Duration(i*20)*time.Minute+time.Second))
				}
			}
			f.write(7, core.ChatPRLinkWorktreePR, "", "chat-alice")
			f.freeze(10)
			writeAt := func(minutes int) {
				t.Helper()
				if _, err := store.WriteChatPRLinks(f.ctx, f.env.ORM, core.ChatPRLinkWrite{
					PRRef:   core.PRRef{Provider: core.ChatPRLinkGitHub, Repository: "acme/widgets", Number: 7},
					ChatIDs: []string{"chat-alice"}, RunID: "chat-alice", Source: core.ChatPRLinkIntegration,
					At: linkAt.Add(time.Duration(minutes) * time.Minute),
				}); err != nil {
					t.Fatal(err)
				}
			}
			writeAt(20)
			writeAt(40)
			f.freeze(50)
			requireLines(t, "contribution", f.contributions(), []string{"chat-alice org-alice run-b worktree_pr 0"})
			requireLines(t, "only B's cost", f.frozen("chat-alice"), f.direct("run-b", "org-alice"))
			requireLines(t, "original creation and first run event survive later writes", f.column(`SELECT
				(created_at = ?0)::text || ' ' || (run_linked_at = ?1)::text FROM chat_pr_links`, linkAt, linkAt.Add(20*time.Minute)), []string{"true true"})
		})
	}
}

// Child steps carry the root run ID, not the acting child's ID. The acting
// run comes from usage while all calls in the parent's chain are frozen.
func TestChildStepContributionFreezesTheRootChain(t *testing.T) {
	t.Parallel()
	f := newContributionFixture(t)
	execOrFatal(t, f.env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, parent_id, created_at)
		VALUES ('child', 'chat-alice', 'agent', 'child', 'chat-alice', $1)`, linkAt)
	f.call("parent", "alice", "root", "", -5, costing(100, "reported"))
	f.call("child-call", "alice", "root", "child", -1, costing(200, "reported"))
	f.call("sibling-call", "alice", "root", "sibling", 5, costing(300, "reported"))
	execOrFatal(t, f.env, `INSERT INTO step_executions (id, workflow_id, step_id, activity_name, run_id, duration_ms, created_at)
		VALUES ('child-step', 'child', 'open', 'Action', 'root', 5000, $1)`, linkAt.Add(time.Second))
	f.write(7, core.ChatPRLinkIntegration, "child", "chat-alice")
	f.freeze(10)
	requireLines(t, "acting and root runs", f.column(`SELECT run_id || ' ' || root_run_id FROM change_contributions`), []string{"child root"})
	want := f.direct("root", "org-alice")
	requireLines(t, "root chain", f.frozen("chat-alice"), want)
	if _, err := f.ledger.PruneLLMCallUsage(f.ctx, linkAt.Add(llmusage.Retention+time.Hour)); err != nil {
		t.Fatal(err)
	}
	requireLines(t, "calls pruned", f.column(`SELECT id FROM llm_call_usage`), nil)
	requireLines(t, "frozen cost survives pruning", f.frozen("chat-alice"), want)
}

// Two orgs' chats linked to one pull request each hold their own cost.
func TestContributionsOfTwoOrgsStaySeparate(t *testing.T) {
	t.Parallel()
	f := newContributionFixture(t)
	f.call("a", "alice", "run-a", "", -5, costing(1_000, "reported"))
	f.call("b", "bob", "run-b", "", -5, costing(50, "reported"))
	f.write(7, core.ChatPRLinkIntegration, "chat-alice", "chat-alice")
	f.write(7, core.ChatPRLinkIntegration, "chat-bob", "chat-bob")
	f.freeze(10)
	requireLines(t, "contributions", f.contributions(), []string{
		"chat-alice org-alice run-a integration 0", "chat-bob org-bob run-b integration 0"})
	requireLines(t, "alice's", f.frozen("chat-alice"), f.direct("run-a", "org-alice"))
	requireLines(t, "bob's", f.frozen("chat-bob"), f.direct("run-b", "org-bob"))
}

// Pruning keeps the calls a linked pull request's cost lacks until they are
// frozen, but only for LLMUsageFreezeGrace: then they go and are counted as
// lost. A chat with no link is pruned on time throughout.
func TestPruneWaitsForTheFreezeButNotForever(t *testing.T) {
	t.Parallel()
	f := newContributionFixture(t)
	f.call("linked", "alice", "run-1", "", -5, costing(1_000, "reported"))
	f.call("linked-other-run", "alice", "run-0", "", -50, nil)
	f.call("not-linked", "bob", "run-b", "", -5, nil)
	f.write(7, core.ChatPRLinkIntegration, "chat-alice", "chat-alice")
	calls := func() []string { return f.column(`SELECT id FROM llm_call_usage ORDER BY id`) }
	prune := func(at time.Time) {
		t.Helper()
		if _, err := f.ledger.PruneLLMCallUsage(f.ctx, at); err != nil {
			t.Fatalf("prune: %v", err)
		}
	}
	aged := linkAt.Add(llmusage.Retention)

	prune(aged)
	requireLines(t, "calls with no freeze", calls(), []string{"linked", "linked-other-run"})
	f.freeze(10)
	prune(aged)
	requireLines(t, "calls after the freeze", calls(), nil)
	requireLines(t, "the frozen cost outlives them", f.frozen("chat-alice"), []string{"reliant opus f 1 100 10 7 3 1000 NULL 0 0"})

	// The run makes another call, and from here on no freeze succeeds.
	f.call("never-frozen", "alice", "run-1", "", 60, costing(5, "reported"))
	f.call("not-its-run", "alice", "run-2", "", 60, nil)
	prune(aged.Add(store.LLMUsageFreezeGrace))
	requireLines(t, "calls inside the grace", calls(), []string{"never-frozen", "not-its-run"})
	prune(aged.Add(store.LLMUsageFreezeGrace + 2*time.Hour))
	requireLines(t, "calls after the grace", calls(), nil)
	requireLines(t, "the contribution says what it lacks", f.contributions(), []string{"chat-alice org-alice run-1 integration 1"})
}

// A link nothing was ever recorded for still lets its calls go, and the prune
// reports them.
func TestPruneReportsCallsOfALinkNeverRecorded(t *testing.T) {
	t.Parallel()
	f := newContributionFixture(t)
	f.call("a", "alice", "run-1", "", -5, nil)
	f.write(7, core.ChatPRLinkIntegration, "chat-alice", "chat-alice")
	got, err := store.PruneLLMCallUsage(f.ctx, f.env.ORM, linkAt.Add(store.LLMUsageFreezeGrace), 10)
	if want := (store.LLMUsagePruned{Deleted: 1, Lost: 1}); err != nil || got != want {
		t.Fatalf("prune = %+v, %v; want %+v", got, err, want)
	}
}

// Deleting a chat, its project or its owner's account leaves no contribution
// and no cost of it, and touches nobody else's. The insights team totals,
// which name no chat or person, stay. A pass that comes later brings nothing
// back.
func TestPurgesLeaveNoContribution(t *testing.T) {
	t.Parallel()
	for name, purge := range map[string]func(f *contributionFixture) error{
		"chat": func(f *contributionFixture) error { return store.RemoveChat(f.ctx, f.env.ORM, "chat-alice") },
		"project": func(f *contributionFixture) error {
			return store.DeleteUserProject(f.ctx, f.env.ORM, "proj-alice", "alice")
		},
		"account": func(f *contributionFixture) error {
			_, err := purgetest.New(f.t, f.env.Repo).Purge(f.ctx, "alice")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newContributionFixture(t)
			f.call("a", "alice", "run-a", "", -5, costing(1_000, "reported"))
			f.call("b", "bob", "run-b", "", -5, costing(50, "reported"))
			f.write(7, core.ChatPRLinkIntegration, "chat-alice", "chat-alice")
			f.write(7, core.ChatPRLinkIntegration, "chat-bob", "chat-bob")
			f.freeze(10)
			if len(f.frozen("chat-alice")) == 0 {
				t.Fatal("nothing was frozen for alice")
			}
			if err := purge(f); err != nil {
				t.Fatalf("purge: %v", err)
			}
			f.freeze(20)
			requireLines(t, "contributions", f.contributions(), []string{"chat-bob org-bob run-b integration 0"})
			// Counted without the joins contributions and frozen read through.
			requireLines(t, "rows left", f.column(`SELECT concat_ws(' ', (SELECT count(*) FROM chat_pr_links),
				(SELECT count(*) FROM change_contributions), (SELECT count(*) FROM change_contribution_models))`), []string{"1 1 1"})
			requireLines(t, "alice's org's totals", f.column(`SELECT sum(calls)::text FROM insights_model_calls_daily WHERE org_id = 'org-alice'`), []string{"1"})
		})
	}
}
