// Copyright (c) 2026 Reliant Labs

package waits_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/mergequeue/ghport"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

var now = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

// memStore is the waits table in memory, caps included.
type memStore struct {
	mu      sync.Mutex
	waits   []*core.Wait
	watches map[string][]core.WaitWatch
	// archived: the chat was archived after Create read it.
	archived bool
}

func (m *memStore) AdmitWait(_ context.Context, w *core.Wait, watches []core.WaitWatch, caps core.WaitCaps) (core.WaitAdmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	chat, org := 0, 0
	for _, x := range m.waits {
		if x.ChatID == w.ChatID && x.ToolCallID == w.ToolCallID {
			return core.WaitAdmission{Wait: x}, nil
		}
		if x.State == core.WaitOpen && x.ChatID == w.ChatID {
			chat++
		}
		if x.State == core.WaitOpen && x.OrgID == w.OrgID {
			org++
		}
	}
	if m.archived {
		return core.WaitAdmission{Archived: true}, nil
	}
	if chat >= caps.PerChat {
		return core.WaitAdmission{Exceeded: core.WaitCapChat, Limit: caps.PerChat}, nil
	}
	if org >= caps.PerOrg {
		return core.WaitAdmission{Exceeded: core.WaitCapOrg, Limit: caps.PerOrg}, nil
	}
	stored := *w
	stored.CreatedAt = now
	m.waits = append(m.waits, &stored)
	if m.watches == nil {
		m.watches = map[string][]core.WaitWatch{}
	}
	m.watches[w.ID] = watches
	return core.WaitAdmission{Wait: &stored, Created: true}, nil
}

func (m *memStore) GetWaitByToolCall(_ context.Context, chatID, toolCallID string) (*core.Wait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.waits {
		if x.ChatID == chatID && x.ToolCallID == toolCallID {
			return x, nil
		}
	}
	return nil, nil
}

func (m *memStore) GetWait(_ context.Context, id string) (*core.Wait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.waits {
		if x.ID == id {
			return x, nil
		}
	}
	return nil, nil
}

func (m *memStore) ListWaits(_ context.Context, f core.WaitListFilter) ([]*core.Wait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*core.Wait
	for _, x := range m.waits {
		if (f.ChatID == "" || x.ChatID == f.ChatID) && (f.UserID == "" || x.UserID == f.UserID) {
			out = append(out, x)
		}
	}
	return out, nil
}

func (m *memStore) CancelWait(_ context.Context, id, by, reason string) (*core.Wait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.waits {
		if x.ID == id && x.State == core.WaitOpen {
			x.State, x.Outcome, x.NextCheckAt = core.WaitCancelled, core.WaitOutcomeCancelled, nil
			x.OutcomeDetail = []byte(`{"by":"` + by + `","reason":"` + reason + `"}`)
			return x, nil
		}
	}
	return nil, nil
}

func (m *memStore) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.waits)
}

type fakeChats map[string]*core.Chat

func (f fakeChats) GetChat(_ context.Context, id string) (*core.Chat, error) {
	if c, ok := f[id]; ok {
		return c, nil
	}
	return nil, core.ErrChatNotFound
}

type fakeThreads map[string]*core.Thread

func (f fakeThreads) GetThread(_ context.Context, id string) (*core.Thread, error) {
	if t, ok := f[id]; ok {
		return t, nil
	}
	return nil, errors.New("no rows")
}

// fakeGitHub is one repository, "O/R" with id 42, and its pull requests.
type fakeGitHub struct {
	mu    sync.Mutex
	pulls map[int]conditions.Pull
	err   error // every read's, when set
	reads int
}

func (f *fakeGitHub) read() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.err
}

func (f *fakeGitHub) GetRepo(_ context.Context, owner, fullName string) (conditions.Repo, error) {
	if err := f.read(); err != nil {
		return conditions.Repo{}, err
	}
	if owner != "owner-1" || !strings.EqualFold(fullName, "o/r") {
		return conditions.Repo{}, conditions.ErrNoAccess
	}
	return conditions.Repo{ID: 42, FullName: "O/R"}, nil
}

func (f *fakeGitHub) GetPull(_ context.Context, _ string, _ int64, n int, _ string) (conditions.Pull, conditions.Meta, error) {
	if err := f.read(); err != nil {
		return conditions.Pull{}, conditions.Meta{}, err
	}
	p, ok := f.pulls[n]
	if !ok {
		return conditions.Pull{}, conditions.Meta{}, conditions.ErrNoAccess
	}
	return p, conditions.Meta{ETag: `"e"`}, nil
}

func (f *fakeGitHub) ListReviews(context.Context, string, int64, int, string) ([]conditions.Review, conditions.Meta, error) {
	return nil, conditions.Meta{}, f.read()
}

func (f *fakeGitHub) ListCheckSuites(context.Context, string, int64, string, string) ([]conditions.CheckSuite, conditions.Meta, error) {
	return nil, conditions.Meta{}, f.read()
}

func (f *fakeGitHub) MatchingRefs(context.Context, string, int64, string, string) ([]conditions.Ref, conditions.Meta, error) {
	return []conditions.Ref{{Ref: "refs/tags/v1.0.0", SHA: "s1"}}, conditions.Meta{}, f.read()
}

func (f *fakeGitHub) Compare(context.Context, string, int64, string, string) (conditions.CompareStatus, error) {
	return conditions.CompareBehind, f.read()
}

type harness struct {
	svc   waits.Service
	store *memStore
	gh    *fakeGitHub
	chats fakeChats
}

func newHarness(t *testing.T, limits waits.Limits) *harness {
	t.Helper()
	return newHarnessWith(t, limits, nil)
}

// newHarnessWith is newHarness reading releases through releases (nil:
// none, a deployment with no hosted control plane).
func newHarnessWith(t *testing.T, limits waits.Limits, releases conditions.ReleaseReader) *harness {
	t.Helper()
	org, parent := "org-1", "main-1"
	h := &harness{
		store: &memStore{},
		gh:    &fakeGitHub{pulls: map[int]conditions.Pull{7: {Number: 7, State: "open", HeadSHA: "h1"}, 8: {Number: 8, State: "closed", Merged: true, MergeCommitSHA: "m8"}}},
		chats: fakeChats{
			"chat-1": {ID: "chat-1", UserID: "owner-1", OrgID: &org, State: core.ChatStateIdle, WorkflowID: &parent},
			"chat-2": {ID: "chat-2", UserID: "owner-1", OrgID: &org, State: core.ChatStateIdle},
		},
	}
	threads := fakeThreads{
		"main-1":   {ID: "main-1", ChatID: "chat-1", Origin: core.ThreadOriginNode},
		"legacy-2": {ID: "legacy-2", ChatID: "chat-2"},
		"spawn-1":  {ID: "spawn-1", ChatID: "chat-1", Origin: core.ThreadOriginSpawn, ParentThreadID: &parent},
		"fork-1":   {ID: "fork-1", ChatID: "chat-1", Origin: core.ThreadOriginFork, ParentThreadID: &parent},
	}
	n := 0
	svc, err := waits.New(waits.Deps{
		Store: h.store, Chats: h.chats, Threads: threads, GitHub: h.gh, Releases: releases, Limits: limits,
		Now:   func() time.Time { return now },
		Rand:  func() float64 { return 0.5 },
		NewID: func() string { n++; return "w_" + string(rune('a'+n-1)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.svc = svc
	return h
}

func prMerged(n int) waits.Condition {
	return waits.Condition{Kind: "github.pr", Repo: "o/r", Number: n, Until: "merged"}
}

func input(call string, conds ...waits.Condition) waits.CreateInput {
	return waits.CreateInput{
		ChatID: "chat-1", ThreadID: "main-1", ToolCallID: call,
		Request:        waits.Request{Conditions: conds, Timeout: "3d", ResumeNote: "rebase #9"},
		ActingIdentity: "app", Automation: "auto-1", Unattended: true,
	}
}

func TestCreateStoresAnOpenWait(t *testing.T) {
	t.Parallel()
	h := newHarness(t, waits.Limits{})
	res, err := h.svc.Create(context.Background(), input("call-1", prMerged(7),
		waits.Condition{Kind: "github.checks", Repo: "O/r", PR: 7, Conclusion: "success"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Met || !res.Created || res.Wait == nil {
		t.Fatalf("result = %+v", res)
	}
	w := res.Wait
	if w.ID != "w_a" || w.OrgID != "org-1" || w.UserID != "owner-1" || w.ThreadID != "main-1" || w.State != core.WaitOpen ||
		w.Mode != core.WaitModeAny || w.ResumeNote != "rebase #9" || !w.Deadline.Equal(now.Add(72*time.Hour)) ||
		w.ActingIdentity != "app" || w.Automation != "auto-1" || !w.Unattended {
		t.Fatalf("stored = %+v", w)
	}
	if w.Title != "PR O/R#7 merged (+1 more)" {
		t.Fatalf("title = %q", w.Title)
	}
	// Event-backed: the 15-minute backstop (Rand 0.5 is no jitter).
	if w.NextCheckAt == nil || !w.NextCheckAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("next check = %v", w.NextCheckAt)
	}
	leaves, err := conditions.UnmarshalConditions(w.Conditions)
	if err != nil || len(leaves) != 2 {
		t.Fatalf("conditions %v, %v", leaves, err)
	}
	if pr := leaves[0].GetGithubPullRequest(); pr.GetRepositoryId() != "42" || pr.GetRepository() != "O/R" {
		t.Fatalf("pr normalized = %v", pr)
	}
	if ch := leaves[1].GetGithubChecks(); ch.GetRepositoryId() != "42" || ch.GetPullNumber() != 7 ||
		ch.GetConclusion() != reliantv1.GitHubChecksCondition_CONCLUSION_SUCCESS {
		t.Fatalf("checks normalized = %v", ch)
	}
	states, err := conditions.UnmarshalStates(w.LeafState, 2)
	if err != nil || states[0].Evidence["state"] != "open" || states[0].ETags["pull"] == "" {
		t.Fatalf("states = %+v, %v", states, err)
	}
	want := []core.WaitWatch{
		{Provider: "github", Resource: "42", Family: "pull_request"},
		{Provider: "github", Resource: "42", Family: "check_suite"},
	}
	if got := h.store.watches["w_a"]; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("watches = %v, want %v", got, want)
	}
}

func TestCreateAlreadyMetStoresNothing(t *testing.T) {
	t.Parallel()
	for name, conds := range map[string][]waits.Condition{
		"merged pull request": {prMerged(7), prMerged(8)},
		"passed time":         {{Kind: "time.at", At: now.Add(-time.Minute).Format(time.RFC3339)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, waits.Limits{})
			res, err := h.svc.Create(context.Background(), input("call-1", conds...))
			if err != nil {
				t.Fatal(err)
			}
			if !res.Met || res.Wait != nil || h.store.count() != 0 {
				t.Fatalf("result %+v; %d stored", res, h.store.count())
			}
			met := false
			for _, st := range res.States {
				met = met || st.Met
			}
			if !met {
				t.Fatalf("no condition reported met: %+v", res.States)
			}
		})
	}
}

func TestCreateIsIdempotentPerToolCall(t *testing.T) {
	t.Parallel()
	h := newHarness(t, waits.Limits{})
	ctx := context.Background()
	first, err := h.svc.Create(ctx, input("call-1", prMerged(7)))
	if err != nil {
		t.Fatal(err)
	}
	reads := h.gh.reads
	again, err := h.svc.Create(ctx, input("call-1", prMerged(8)))
	if err != nil {
		t.Fatal(err)
	}
	if again.Created || again.Met || again.Wait.ID != first.Wait.ID || h.gh.reads != reads || len(again.Conditions) != 1 {
		t.Fatalf("retry = %+v (reads %d → %d)", again, reads, h.gh.reads)
	}
}

func TestCreateAdmitsOnlyTheMainAgent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for thread, ok := range map[string]bool{"main-1": true, "spawn-1": false, "fork-1": false} {
		h := newHarness(t, waits.Limits{})
		in := input("call-1", prMerged(7))
		in.ThreadID = thread
		_, err := h.svc.Create(ctx, in)
		if ok && err != nil {
			t.Fatalf("%s: %v", thread, err)
		}
		if !ok && (!svcerr.IsFailedPrecondition(err) || !strings.Contains(err.Error(), "only the chat's main agent can wait")) {
			t.Fatalf("%s: err = %v, want the sub-agent refusal", thread, err)
		}
	}
	// A thread from before origins were recorded, with no parent, is the root.
	h := newHarness(t, waits.Limits{})
	in := input("call-1", prMerged(7))
	in.ChatID, in.ThreadID = "chat-2", "legacy-2"
	if _, err := h.svc.Create(ctx, in); err != nil {
		t.Fatalf("legacy root: %v", err)
	}
	// A thread of another chat is not this chat's agent.
	in.ChatID, in.ThreadID = "chat-2", "main-1"
	if _, err := h.svc.Create(ctx, in); !svcerr.IsInvalidArgument(err) {
		t.Fatalf("another chat's thread: %v", err)
	}
}

func TestCreateRefusesOverTheCaps(t *testing.T) {
	t.Parallel()
	h := newHarness(t, waits.Limits{PerChat: 2, PerOrg: 3})
	ctx := context.Background()
	for _, call := range []string{"c1", "c2"} {
		if _, err := h.svc.Create(ctx, input(call, prMerged(7))); err != nil {
			t.Fatal(err)
		}
	}
	_, err := h.svc.Create(ctx, input("c3", prMerged(7)))
	if !svcerr.IsResourceExhausted(err) || !strings.Contains(err.Error(), "2 open waits") || !strings.Contains(err.Error(), "cancel_wait") {
		t.Fatalf("chat cap: %v", err)
	}
	in := input("c4", prMerged(7))
	in.ChatID, in.ThreadID = "chat-2", "legacy-2"
	if _, err := h.svc.Create(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.ToolCallID = "c5"
	if _, err := h.svc.Create(ctx, in); !svcerr.IsResourceExhausted(err) || !strings.Contains(err.Error(), "organization") {
		t.Fatalf("org cap: %v", err)
	}
	// Cancelling frees a slot.
	if _, err := h.svc.Cancel(ctx, waits.CancelInput{WaitID: "w_a", ChatID: "chat-1", By: "agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Create(ctx, input("c6", prMerged(7))); err != nil {
		t.Fatalf("after cancel: %v", err)
	}
}

func TestCreateValidatesTheRequest(t *testing.T) {
	t.Parallel()
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	ok := prMerged(7)
	for _, tc := range []struct {
		name string
		req  waits.Request
		want string
	}{
		{"no timeout", waits.Request{Conditions: []waits.Condition{ok}}, "timeout is required"},
		{"bad timeout", waits.Request{Conditions: []waits.Condition{ok}, Timeout: "soon"}, "not a duration"},
		{"timeout too long", waits.Request{Conditions: []waits.Condition{ok}, Timeout: "15d"}, "from 1m0s to 14d"},
		{"timeout too short", waits.Request{Conditions: []waits.Condition{ok}, Timeout: "30s"}, "from 1m0s to 14d"},
		{"bad mode", waits.Request{Conditions: []waits.Condition{ok}, Timeout: "1h", Mode: "some"}, "mode must be"},
		{"no conditions", waits.Request{Timeout: "1h"}, "at least one condition"},
		{"too many conditions", waits.Request{Conditions: make([]waits.Condition, 11), Timeout: "1h"}, "at most 10 conditions"},
		{"unknown kind", waits.Request{Conditions: []waits.Condition{{Kind: "k8s.rollout"}}, Timeout: "1h"}, "unknown kind"},
		{"bad repo", waits.Request{Conditions: []waits.Condition{{Kind: "github.pr", Repo: "https://github.com/o/r", Number: 1, Until: "merged"}}, Timeout: "1h"}, "owner/name"},
		{"no until", waits.Request{Conditions: []waits.Condition{{Kind: "github.pr", Repo: "o/r", Number: 1}}, Timeout: "1h"}, "until must be"},
		{"labeled without a label", waits.Request{Conditions: []waits.Condition{{Kind: "github.pr", Repo: "o/r", Number: 1, Until: "labeled"}}, Timeout: "1h"}, "needs label"},
		{"sha and pr", waits.Request{Conditions: []waits.Condition{{Kind: "github.checks", Repo: "o/r", SHA: "abcdef1", PR: 2}}, Timeout: "1h"}, "not both"},
		{"neither sha nor pr", waits.Request{Conditions: []waits.Condition{{Kind: "github.tag_contains", Repo: "o/r"}}, Timeout: "1h"}, "set commit"},
		{"bad sha", waits.Request{Conditions: []waits.Condition{{Kind: "github.checks", Repo: "o/r", SHA: "main"}}, Timeout: "1h"}, "commit sha"},
		{"bracket glob", waits.Request{Conditions: []waits.Condition{{Kind: "github.push", Repo: "o/r", Ref: "refs/tags/v[0-9]*"}}, Timeout: "1h"}, "only * and ?"},
		{"ref outside heads and tags", waits.Request{Conditions: []waits.Condition{{Kind: "github.push", Repo: "o/r", Ref: "refs/*"}}, Timeout: "1h"}, "refs/heads/ or refs/tags/"},
		{"release.contains without a repo", waits.Request{Conditions: []waits.Condition{{Kind: "release.contains", App: "a", Env: "prod", Commit: "abcdef1"}}, Timeout: "1h"}, "owner/name"},
		{"release.contains without an app", waits.Request{Conditions: []waits.Condition{{Kind: "release.contains", Repo: "o/r", Env: "prod", Commit: "abcdef1"}}, Timeout: "1h"}, "app must be"},
		{"release.contains with a bad env", waits.Request{Conditions: []waits.Condition{{Kind: "release.contains", Repo: "o/r", App: "a", Env: "../prod", Commit: "abcdef1"}}, Timeout: "1h"}, "env must be"},
		{"release.contains with a bad component", waits.Request{Conditions: []waits.Condition{{Kind: "release.contains", Repo: "o/r", App: "a", Env: "prod", Component: "a b", Commit: "abcdef1"}}, Timeout: "1h"}, "component must be"},
		{"release.contains with commit and pr", waits.Request{Conditions: []waits.Condition{{Kind: "release.contains", Repo: "o/r", App: "a", Env: "prod", Commit: "abcdef1", PR: 7}}, Timeout: "1h"}, "not both"},
		{"time after the deadline", waits.Request{Conditions: []waits.Condition{{Kind: "time.at", At: at(3 * time.Hour)}}, Timeout: "2h"}, "after the wait's deadline"},
		{"bad time", waits.Request{Conditions: []waits.Condition{{Kind: "time.at", At: "tomorrow"}}, Timeout: "2h"}, "RFC 3339"},
		{"bad duration", waits.Request{Conditions: []waits.Condition{{Kind: "time.after", Duration: "-1h"}}, Timeout: "2h"}, "positive duration"},
		{"resume note too long", waits.Request{Conditions: []waits.Condition{ok}, Timeout: "1h", ResumeNote: strings.Repeat("x", 4097)}, "resume_note"},
		{"title too long", waits.Request{Conditions: []waits.Condition{ok}, Timeout: "1h", Title: strings.Repeat("x", 121)}, "title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, waits.Limits{})
			in := input("call-1")
			in.Request = tc.req
			_, err := h.svc.Create(context.Background(), in)
			if !svcerr.IsInvalidArgument(err) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want InvalidArgument containing %q", err, tc.want)
			}
			if h.gh.reads != 0 || h.store.count() != 0 {
				t.Fatalf("a refused request read GitHub %d times, stored %d", h.gh.reads, h.store.count())
			}
		})
	}
}

func TestCreateAcceptsEveryKind(t *testing.T) {
	t.Parallel()
	h := newHarness(t, waits.Limits{})
	in := input("call-1",
		waits.Condition{Kind: "github.pr", Repo: "o/r", Number: 7, Until: "review", ReviewState: "approved"},
		waits.Condition{Kind: "github.push", Repo: "o/r", Ref: "refs/tags/v1.*"},
		waits.Condition{Kind: "github.checks", Repo: "o/r", SHA: "ABCDEF1"},
		waits.Condition{Kind: "github.tag_contains", Repo: "o/r", PR: 7},
		waits.Condition{Kind: "time.after", Duration: "1d"},
	)
	in.Request.Mode, in.Request.Timeout, in.Request.Title = "all", "1d12h", "release train"
	res, err := h.svc.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Wait.Mode != core.WaitModeAll || res.Wait.Title != "release train" || !res.Deadline.Equal(now.Add(36*time.Hour)) {
		t.Fatalf("wait = %+v", res.Wait)
	}
	if sha := res.Conditions[2].GetGithubChecks().GetSha(); sha != "abcdef1" {
		t.Fatalf("sha = %q, want lowercased", sha)
	}
	if tc := res.Conditions[3].GetGithubTagContains(); tc.GetTag() != "*" {
		t.Fatalf("tag default = %q", tc.GetTag())
	}
	if at := res.Conditions[4].GetTimeAt().GetAt().AsTime(); !at.Equal(now.Add(24 * time.Hour)) {
		t.Fatalf("time.after → %v", at)
	}
	if !res.States[1].HasBaseline {
		t.Fatalf("push snapshot not taken at registration: %+v", res.States[1])
	}
	if n := len(h.store.watches[res.Wait.ID]); n != 4 {
		// pull_request_review, push, check_suite, pull_request
		t.Fatalf("watches = %v", h.store.watches[res.Wait.ID])
	}
}

func TestCreateRefusesWhatTheOwnerCannotRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	h := newHarness(t, waits.Limits{})
	_, err := h.svc.Create(ctx, input("c1", waits.Condition{Kind: "github.pr", Repo: "x/y", Number: 1, Until: "merged"}))
	if !svcerr.IsPermissionDenied(err) || !strings.Contains(err.Error(), "no read access to x/y") {
		t.Fatalf("unreadable repository: %v", err)
	}

	_, err = h.svc.Create(ctx, input("c2", prMerged(404)))
	if !svcerr.IsInvalidArgument(err) || !strings.Contains(err.Error(), "conditions[0] (PR O/R#404 merged): not found") {
		t.Fatalf("missing pull request: %v", err)
	}

	h.gh.err = errors.Join(conditions.ErrNeedsReconnect)
	_, err = h.svc.Create(ctx, input("c3", prMerged(7)))
	if !svcerr.IsFailedPrecondition(err) || !strings.Contains(err.Error(), "reconnect") {
		t.Fatalf("not connected: %v", err)
	}
	if h.store.count() != 0 {
		t.Fatalf("stored %d", h.store.count())
	}
}

func TestCreateStoresAWaitWhoseFirstCheckFailedTransiently(t *testing.T) {
	t.Parallel()
	h := newHarness(t, waits.Limits{})
	ctx := context.Background()
	// Resolve the repository, then rate-limit the first evaluation.
	gh := &rateLimitAfterRepo{fakeGitHub: h.gh, reset: now.Add(40 * time.Minute)}
	svc, err := waits.New(waits.Deps{Store: h.store, Chats: h.chats, Threads: fakeThreads{"main-1": {ID: "main-1", ChatID: "chat-1", Origin: core.ThreadOriginMain}},
		GitHub: gh, Now: func() time.Time { return now }, Rand: func() float64 { return 0.5 }})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Create(ctx, input("c1", prMerged(7)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Wait.LastError == "" || res.States[0].Errors != 1 {
		t.Fatalf("wait = %+v states %+v", res.Wait, res.States)
	}
	// Checked again at the reset, not before.
	if !res.Wait.NextCheckAt.Equal(now.Add(40 * time.Minute)) {
		t.Fatalf("next check = %v", res.Wait.NextCheckAt)
	}
}

func TestCreateKeepsLaterEvaluationFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		errs   []error
		refuse bool
	}{
		{"no access", []error{errors.New("temporary"), conditions.ErrNoAccess}, true},
		{"reconnect", []error{errors.New("temporary"), conditions.ErrNeedsReconnect}, true},
		{"rate limit", []error{errors.New("temporary"), &ghport.RateLimitError{Reset: now.Add(time.Hour)}}, false},
		{"latest reset", []error{&ghport.RateLimitError{Reset: now.Add(40 * time.Minute)}, &ghport.RateLimitError{Reset: now.Add(time.Hour)}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, waits.Limits{})
			gh := &pullFailures{fakeGitHub: h.gh, errs: tc.errs}
			svc, err := waits.New(waits.Deps{Store: h.store, Chats: h.chats,
				Threads: fakeThreads{"main-1": {ID: "main-1", ChatID: "chat-1", Origin: core.ThreadOriginMain}},
				GitHub:  gh, Now: func() time.Time { return now }, Rand: func() float64 { return 0.5 }})
			if err != nil {
				t.Fatal(err)
			}
			in := input("failures", prMerged(1), prMerged(2))
			in.Request.Mode = "all"
			res, err := svc.Create(context.Background(), in)
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "conditions[1]") && !svcerr.IsFailedPrecondition(err) || h.store.count() != 0 {
					t.Fatalf("admitted invalid wait: result=%+v err=%v", res, err)
				}
			} else if err != nil || res.Wait.LastError == "" || !res.Wait.NextCheckAt.Equal(now.Add(time.Hour)) {
				t.Fatalf("lost error/reset: result=%+v err=%v", res, err)
			}
		})
	}
}

type pullFailures struct {
	*fakeGitHub
	errs []error
}

func (r *pullFailures) GetPull(_ context.Context, _ string, _ int64, n int, _ string) (conditions.Pull, conditions.Meta, error) {
	return conditions.Pull{}, conditions.Meta{}, r.errs[n-1]
}

type rateLimitAfterRepo struct {
	*fakeGitHub
	reset time.Time
}

func (r *rateLimitAfterRepo) GetPull(context.Context, string, int64, int, string) (conditions.Pull, conditions.Meta, error) {
	return conditions.Pull{}, conditions.Meta{}, &ghport.RateLimitError{Reset: r.reset}
}

func TestCreateRefusesAnArchivedChat(t *testing.T) {
	t.Parallel()
	h := newHarness(t, waits.Limits{})
	h.chats["chat-1"].State = core.ChatStateArchived
	if _, err := h.svc.Create(context.Background(), input("c1", prMerged(7))); !svcerr.IsFailedPrecondition(err) {
		t.Fatalf("err = %v", err)
	}
	in := input("c1", prMerged(7))
	in.ChatID = "nope"
	if _, err := h.svc.Create(context.Background(), in); !svcerr.IsNotFound(err) {
		t.Fatalf("missing chat: %v", err)
	}
}

// A chat archived while its wait's conditions were being evaluated is refused
// at admission, in the words of one archived before.
func TestCreateRefusesAChatArchivedMeanwhile(t *testing.T) {
	t.Parallel()
	h := newHarness(t, waits.Limits{})
	h.store.archived = true
	if _, err := h.svc.Create(context.Background(), input("c1", prMerged(7))); !svcerr.IsFailedPrecondition(err) {
		t.Fatalf("err = %v", err)
	}
	if len(h.store.waits) != 0 {
		t.Fatalf("stored %d waits in an archived chat", len(h.store.waits))
	}
}

func TestCancelGetAndList(t *testing.T) {
	t.Parallel()
	h := newHarness(t, waits.Limits{})
	ctx := context.Background()
	res, err := h.svc.Create(ctx, input("c1", prMerged(7)))
	if err != nil {
		t.Fatal(err)
	}
	id := res.Wait.ID
	if _, err := h.svc.Cancel(ctx, waits.CancelInput{WaitID: id, ChatID: "chat-2", By: "agent"}); !svcerr.IsNotFound(err) {
		t.Fatalf("another chat's cancel: %v", err)
	}
	if _, err := h.svc.Cancel(ctx, waits.CancelInput{WaitID: "w_none", By: "agent"}); !svcerr.IsNotFound(err) {
		t.Fatalf("missing: %v", err)
	}
	got, err := h.svc.Cancel(ctx, waits.CancelInput{WaitID: id, ChatID: "chat-1", By: "agent", Reason: strings.Repeat("é", 1000)})
	if err != nil || got.State != core.WaitCancelled {
		t.Fatalf("cancel: %+v, %v", got, err)
	}
	if _, err := h.svc.Cancel(ctx, waits.CancelInput{WaitID: id, By: "user"}); !svcerr.IsFailedPrecondition(err) {
		t.Fatalf("twice: %v", err)
	}
	if w, err := h.svc.Get(ctx, id); err != nil || w.ID != id {
		t.Fatalf("get: %v, %v", w, err)
	}
	if _, err := h.svc.Get(ctx, "w_none"); !svcerr.IsNotFound(err) {
		t.Fatalf("get missing: %v", err)
	}
	if list, err := h.svc.List(ctx, core.WaitListFilter{ChatID: "chat-1"}); err != nil || len(list) != 1 {
		t.Fatalf("list: %v, %v", list, err)
	}
	if _, err := h.svc.List(ctx, core.WaitListFilter{}); !svcerr.IsInvalidArgument(err) {
		t.Fatalf("unscoped list: %v", err)
	}
}

// releasesOf is one environment, org-1's prod of app "cp", running rel.
type releasesOf struct{ rel *conditions.Release }

func (r releasesOf) CurrentRelease(_ context.Context, orgID, app, env string) (*conditions.Release, error) {
	if orgID != "org-1" || app != "cp" || env != "prod" {
		return nil, conditions.ErrEnvNotFound
	}
	return r.rel, nil
}

func releaseOf(state conditions.ReleaseCommitState) *conditions.Release {
	return &conditions.Release{Version: "v1.2.0", RecordedGates: []conditions.ReleaseRecordedGate{{Name: "apply", Status: "passed"}}, Components: []conditions.ReleaseComponent{
		{Name: conditions.ComponentHead, Repo: "github.com/o/r", Commit: "rel1", State: state}}}
}

func releaseContains(env string) waits.Condition {
	return waits.Condition{Kind: "release.contains", Repo: "o/r", App: "cp", Env: env, Commit: "abcdef1"}
}

// release.contains is stored as a poll-only wait on the chat's org's
// release: resolved repository, no event watches. A release that cannot
// answer (dirty) is stored degraded, never met and never refused; one the
// deployment cannot read, or an environment not the org's, is refused.
func TestCreateReleaseContains(t *testing.T) {
	t.Parallel()
	t.Run("a clean release that does not contain it yet", func(t *testing.T) {
		t.Parallel()
		h := newHarnessWith(t, waits.Limits{}, releasesOf{rel: releaseOf(conditions.ReleaseCommitClean)})
		res, err := h.svc.Create(context.Background(), input("call-1", releaseContains("prod")))
		if err != nil || res.Met {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
		rc := res.Conditions[0].GetReleaseContains()
		if rc.GetRepository() != "O/R" || rc.GetRepositoryId() != "42" || rc.GetCommit() != "abcdef1" {
			t.Fatalf("condition = %v", rc)
		}
		if res.Wait.Degraded != "" || res.Wait.LastError != "" || len(h.store.watches[res.Wait.ID]) != 0 {
			t.Fatalf("wait = %+v, watches %v", res.Wait, h.store.watches[res.Wait.ID])
		}
		if res.Wait.Title != "O/R abcdef1 released to cp prod" {
			t.Fatalf("title = %q", res.Wait.Title)
		}
		if next := res.Wait.NextCheckAt.Sub(now); next != 2*time.Minute {
			t.Fatalf("first check in %s, want the poll minimum", next)
		}
	})
	t.Run("a dirty release: stored degraded", func(t *testing.T) {
		t.Parallel()
		h := newHarnessWith(t, waits.Limits{}, releasesOf{rel: releaseOf(conditions.ReleaseCommitDirty)})
		res, err := h.svc.Create(context.Background(), input("call-1", releaseContains("prod")))
		if err != nil || res.Met || res.Wait == nil {
			t.Fatalf("res = %+v, err = %v", res, err)
		}
		if res.Wait.Degraded != conditions.DegradedReleaseUnknowable || !strings.Contains(res.Wait.LastError, "uncommitted changes") {
			t.Fatalf("degraded %q, last error %q", res.Wait.Degraded, res.Wait.LastError)
		}
	})
	t.Run("no control plane: refused", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, waits.Limits{})
		_, err := h.svc.Create(context.Background(), input("call-1", releaseContains("prod")))
		if !svcerr.IsInvalidArgument(err) || !strings.Contains(err.Error(), "no hosted control plane") || h.store.count() != 0 {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("an environment not the org's: refused", func(t *testing.T) {
		t.Parallel()
		h := newHarnessWith(t, waits.Limits{}, releasesOf{})
		_, err := h.svc.Create(context.Background(), input("call-1", releaseContains("staging")))
		if !svcerr.IsInvalidArgument(err) || !strings.Contains(err.Error(), "no such environment") || h.store.count() != 0 {
			t.Fatalf("err = %v", err)
		}
	})
}
