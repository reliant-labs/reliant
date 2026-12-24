// Copyright (c) 2026 Reliant Labs

package conditions_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/mergequeue/ghport"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

var t0 = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

func env(f *fakeReader, now time.Time) conditions.Env {
	return conditions.Env{Reader: f, Owner: "user-1", Now: now}
}

func prLeaf(until reliantv1.GitHubPullRequestCondition_Until, mut ...func(*reliantv1.GitHubPullRequestCondition)) *reliantv1.WaitCondition {
	c := &reliantv1.GitHubPullRequestCondition{Repository: "o/r", RepositoryId: "42", Number: 7, Until: until}
	for _, m := range mut {
		m(c)
	}
	return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubPullRequest{GithubPullRequest: c}}
}

func reviewLeaf(want reliantv1.GitHubPullRequestCondition_ReviewState) *reliantv1.WaitCondition {
	return prLeaf(reliantv1.GitHubPullRequestCondition_UNTIL_REVIEW, func(c *reliantv1.GitHubPullRequestCondition) { c.ReviewState = want })
}

func checksLeaf(sha string, pr int32, want reliantv1.GitHubChecksCondition_Conclusion) *reliantv1.WaitCondition {
	c := &reliantv1.GitHubChecksCondition{Repository: "o/r", RepositoryId: "42", Conclusion: want}
	if pr > 0 {
		c.Target = &reliantv1.GitHubChecksCondition_PullNumber{PullNumber: pr}
	} else {
		c.Target = &reliantv1.GitHubChecksCondition_Sha{Sha: sha}
	}
	return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubChecks{GithubChecks: c}}
}

func pushLeaf(ref string) *reliantv1.WaitCondition {
	return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubPush{
		GithubPush: &reliantv1.GitHubPushCondition{Repository: "o/r", RepositoryId: "42", Ref: ref}}}
}

func tagLeaf(commit string, pr int32, glob string) *reliantv1.WaitCondition {
	c := &reliantv1.GitHubTagContainsCondition{Repository: "o/r", RepositoryId: "42", Tag: glob}
	if pr > 0 {
		c.Target = &reliantv1.GitHubTagContainsCondition_PullNumber{PullNumber: pr}
	} else {
		c.Target = &reliantv1.GitHubTagContainsCondition_Commit{Commit: commit}
	}
	return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubTagContains{GithubTagContains: c}}
}

func timeLeaf(at time.Time) *reliantv1.WaitCondition {
	return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_TimeAt{TimeAt: &reliantv1.TimeAtCondition{At: timestamppb.New(at)}}}
}

func evalOnce(t *testing.T, f *fakeReader, leaf *reliantv1.WaitCondition, prior conditions.LeafState) conditions.LeafState {
	t.Helper()
	st, err := conditions.EvaluateLeaf(context.Background(), env(f, t0), leaf, prior)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	return st
}

func TestPullRequestCondition(t *testing.T) {
	t.Parallel()
	open := conditions.Pull{Number: 7, State: "open", HeadSHA: "aaa"}
	closed := conditions.Pull{Number: 7, State: "closed", ClosedAt: t0}
	merged := conditions.Pull{Number: 7, State: "closed", Merged: true, MergeCommitSHA: "m1", MergedAt: t0}
	labeled := conditions.Pull{Number: 7, State: "open", Labels: []string{"bug", "Release:ASAP"}}
	withLabel := func(c *reliantv1.GitHubPullRequestCondition) { c.Label = "release:asap" }
	for _, tc := range []struct {
		name  string
		until reliantv1.GitHubPullRequestCondition_Until
		pull  conditions.Pull
		met   bool
		ev    map[string]string
	}{
		{"merged: open", reliantv1.GitHubPullRequestCondition_UNTIL_MERGED, open, false, map[string]string{"state": "open"}},
		{"merged: closed unmerged", reliantv1.GitHubPullRequestCondition_UNTIL_MERGED, closed, false, map[string]string{"state": "closed", "closed_at": "2026-12-16T09:00:00Z"}},
		{"merged: merged", reliantv1.GitHubPullRequestCondition_UNTIL_MERGED, merged, true, map[string]string{"state": "merged", "merge_commit": "m1", "merged_at": "2026-12-16T09:00:00Z"}},
		{"closed: open", reliantv1.GitHubPullRequestCondition_UNTIL_CLOSED, open, false, nil},
		{"closed: closed", reliantv1.GitHubPullRequestCondition_UNTIL_CLOSED, closed, true, nil},
		{"closed includes merged", reliantv1.GitHubPullRequestCondition_UNTIL_CLOSED, merged, true, nil},
		{"labeled: absent", reliantv1.GitHubPullRequestCondition_UNTIL_LABELED, open, false, nil},
		{"labeled: present, any case", reliantv1.GitHubPullRequestCondition_UNTIL_LABELED, labeled, true, map[string]string{"state": "open", "label": "release:asap"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			f.pulls[7] = tc.pull
			st := evalOnce(t, f, prLeaf(tc.until, withLabel), conditions.LeafState{})
			if st.Met != tc.met {
				t.Fatalf("met = %v, want %v (evidence %v)", st.Met, tc.met, st.Evidence)
			}
			if tc.ev != nil && !equalMaps(st.Evidence, tc.ev) {
				t.Fatalf("evidence = %v, want %v", st.Evidence, tc.ev)
			}
		})
	}
}

func TestReviewConditionReadsEachReviewersLatestStanding(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	rv := func(who, state string, m int) conditions.Review {
		return conditions.Review{Reviewer: who, State: state, SubmittedAt: at(m)}
	}
	for _, tc := range []struct {
		name    string
		want    reliantv1.GitHubPullRequestCondition_ReviewState
		reviews []conditions.Review
		met     bool
		who     string
	}{
		{"approved", reliantv1.GitHubPullRequestCondition_REVIEW_STATE_APPROVED,
			[]conditions.Review{rv("alice", "APPROVED", -5)}, true, "alice"},
		{"approval superseded by changes requested", reliantv1.GitHubPullRequestCondition_REVIEW_STATE_APPROVED,
			[]conditions.Review{rv("alice", "APPROVED", -5), rv("alice", "CHANGES_REQUESTED", -2)}, false, ""},
		{"a later comment keeps the approval", reliantv1.GitHubPullRequestCondition_REVIEW_STATE_APPROVED,
			[]conditions.Review{rv("alice", "APPROVED", -5), rv("alice", "COMMENTED", -1)}, true, "alice"},
		{"a dismissed approval does not count", reliantv1.GitHubPullRequestCondition_REVIEW_STATE_APPROVED,
			[]conditions.Review{rv("alice", "APPROVED", -5), rv("alice", "DISMISSED", -1)}, false, ""},
		{"listed out of order", reliantv1.GitHubPullRequestCondition_REVIEW_STATE_CHANGES_REQUESTED,
			[]conditions.Review{rv("bob", "APPROVED", -1), rv("bob", "CHANGES_REQUESTED", -9)}, false, ""},
		{"another reviewer's standing", reliantv1.GitHubPullRequestCondition_REVIEW_STATE_CHANGES_REQUESTED,
			[]conditions.Review{rv("alice", "APPROVED", -5), rv("bob", "CHANGES_REQUESTED", -3)}, true, "bob"},
		{"any: only reviews before registration", reliantv1.GitHubPullRequestCondition_REVIEW_STATE_ANY,
			[]conditions.Review{rv("alice", "APPROVED", -5)}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			f.reviews[7] = tc.reviews
			st := evalOnce(t, f, reviewLeaf(tc.want), conditions.LeafState{})
			if st.Met != tc.met || (tc.met && st.Evidence["reviewer"] != tc.who) {
				t.Fatalf("met = %v evidence %v, want %v by %q", st.Met, st.Evidence, tc.met, tc.who)
			}
		})
	}

	t.Run("any: a comment after registration", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.reviews[7] = []conditions.Review{rv("alice", "APPROVED", -5)}
		st := evalOnce(t, f, reviewLeaf(reliantv1.GitHubPullRequestCondition_REVIEW_STATE_ANY), conditions.LeafState{})
		if st.Met || !st.Since.Equal(t0) {
			t.Fatalf("at registration: met %v since %v", st.Met, st.Since)
		}
		f.reviews[7] = append(f.reviews[7], rv("carol", "COMMENTED", 10))
		st, err := conditions.EvaluateLeaf(context.Background(), env(f, at(20)), reviewLeaf(reliantv1.GitHubPullRequestCondition_REVIEW_STATE_ANY), st)
		if err != nil || !st.Met || st.Evidence["reviewer"] != "carol" || st.Evidence["review_state"] != "commented" {
			t.Fatalf("after: %+v, %v", st, err)
		}
	})
}

func TestChecksCondition(t *testing.T) {
	t.Parallel()
	suite := func(app, status, conclusion string, runs int) conditions.CheckSuite {
		return conditions.CheckSuite{App: app, Status: status, Conclusion: conclusion, LatestCheckRuns: runs}
	}
	idle := suite("idle-app", "queued", "", 0)
	ok := suite("github-actions", "completed", "success", 3)
	skipped := suite("lint", "completed", "skipped", 1)
	running := suite("buildkite", "in_progress", "", 2)
	failed := suite("buildkite", "completed", "failure", 2)
	const (
		success   = reliantv1.GitHubChecksCondition_CONCLUSION_SUCCESS
		failure   = reliantv1.GitHubChecksCondition_CONCLUSION_FAILURE
		completed = reliantv1.GitHubChecksCondition_CONCLUSION_COMPLETED
	)
	for _, tc := range []struct {
		name   string
		suites []conditions.CheckSuite
		want   reliantv1.GitHubChecksCondition_Conclusion
		met    bool
	}{
		{"no suites yet", nil, completed, false},
		{"only a suite that never runs", []conditions.CheckSuite{idle}, completed, false},
		{"all passed: success", []conditions.CheckSuite{ok, skipped, idle}, success, true},
		{"all passed: completed", []conditions.CheckSuite{ok, skipped, idle}, completed, true},
		{"all passed: not failure", []conditions.CheckSuite{ok, skipped}, failure, false},
		{"one running: success waits", []conditions.CheckSuite{ok, running}, success, false},
		{"one running: completed waits", []conditions.CheckSuite{ok, running}, completed, false},
		{"one failed, one running: failure is known", []conditions.CheckSuite{failed, running}, failure, true},
		{"one failed: completed", []conditions.CheckSuite{ok, failed}, completed, true},
		{"one failed: never success", []conditions.CheckSuite{ok, failed}, success, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			f.suites["abc1234"] = tc.suites
			st := evalOnce(t, f, checksLeaf("abc1234", 0, tc.want), conditions.LeafState{})
			if st.Met != tc.met {
				t.Fatalf("met = %v, want %v (evidence %v)", st.Met, tc.met, st.Evidence)
			}
		})
	}

	t.Run("a pull request's current head", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.pulls[7] = conditions.Pull{Number: 7, State: "open", HeadSHA: "h1"}
		f.suites["h1"] = []conditions.CheckSuite{failed}
		f.suites["h2"] = []conditions.CheckSuite{ok}
		leaf := checksLeaf("", 7, success)
		st := evalOnce(t, f, leaf, conditions.LeafState{})
		if st.Met || st.Evidence["sha"] != "h1" || st.Evidence["failed"] != "buildkite: failure" {
			t.Fatalf("on h1: %+v", st)
		}
		// Unchanged pull request (304): the remembered head is checked.
		st = evalOnce(t, f, leaf, st)
		if st.Met || st.Evidence["sha"] != "h1" || f.etagSeen["GetPull"] == "" {
			t.Fatalf("on h1 again: %+v (pull etag %q)", st, f.etagSeen["GetPull"])
		}
		// A new push moves the head.
		f.pulls[7] = conditions.Pull{Number: 7, State: "open", HeadSHA: "h2"}
		st = evalOnce(t, f, leaf, st)
		if !st.Met || st.Evidence["sha"] != "h2" {
			t.Fatalf("on h2: %+v", st)
		}
	})
}

func TestPushConditionNeedsAChangeSinceRegistration(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.refs = []conditions.Ref{
		{Ref: "refs/tags/v1.2.0", SHA: "s1"},
		{Ref: "refs/tags/v2.0.0", SHA: "s2"},
		{Ref: "refs/heads/main", SHA: "m1"},
	}
	tags := pushLeaf("refs/tags/v1.*")
	st := evalOnce(t, f, tags, conditions.LeafState{})
	if st.Met || !st.HasBaseline || st.Evidence["refs"] != "1" {
		t.Fatalf("registration takes the snapshot and never holds: %+v", st)
	}
	st = evalOnce(t, f, tags, st)
	if st.Met || f.etagSeen["MatchingRefs"] == "" {
		t.Fatalf("unchanged: %+v (etag %q)", st, f.etagSeen["MatchingRefs"])
	}
	// A tag outside the glob changes nothing.
	f.refs = append(f.refs, conditions.Ref{Ref: "refs/tags/v2.1.0", SHA: "s3"})
	if st = evalOnce(t, f, tags, st); st.Met {
		t.Fatalf("v2.1.0 met v1.*: %+v", st)
	}
	f.refs = append(f.refs, conditions.Ref{Ref: "refs/tags/v1.3.0", SHA: "s4"})
	st = evalOnce(t, f, tags, st)
	if !st.Met || st.Evidence["ref"] != "refs/tags/v1.3.0" || st.Evidence["sha"] != "s4" {
		t.Fatalf("new tag: %+v", st)
	}

	t.Run("a branch moved", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.refs = []conditions.Ref{{Ref: "refs/heads/main", SHA: "m1"}}
		main := pushLeaf("refs/heads/main")
		st := evalOnce(t, f, main, conditions.LeafState{})
		f.refs = []conditions.Ref{{Ref: "refs/heads/main", SHA: "m2"}}
		if st = evalOnce(t, f, main, st); !st.Met || st.Evidence["sha"] != "m2" {
			t.Fatalf("moved: %+v", st)
		}
	})
	t.Run("a deleted ref is not a push", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.refs = []conditions.Ref{{Ref: "refs/heads/a", SHA: "1"}, {Ref: "refs/heads/b", SHA: "2"}}
		leaf := pushLeaf("refs/heads/*")
		st := evalOnce(t, f, leaf, conditions.LeafState{})
		f.refs = f.refs[:1]
		if st = evalOnce(t, f, leaf, st); st.Met {
			t.Fatalf("deleted: %+v", st)
		}
	})
}

func TestTagContainsCondition(t *testing.T) {
	t.Parallel()
	refs := []conditions.Ref{
		{Ref: "refs/tags/v1.9.0"}, {Ref: "refs/tags/v1.10.0"}, {Ref: "refs/tags/v1.10.1-rc.1"},
		{Ref: "refs/tags/nightly"}, {Ref: "refs/tags/v1.8.0"},
	}
	t.Run("compares the newest tags by semver", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.refs = refs
		f.compare["c1...v1.10.0"] = conditions.CompareAhead
		st := evalOnce(t, f, tagLeaf("c1", 0, "v*"), conditions.LeafState{})
		if !st.Met || st.Evidence["tag"] != "v1.10.0" {
			t.Fatalf("%+v", st)
		}
		// v1.10.1-rc.1 is newer than v1.10.0 and was compared first.
		if f.calls["Compare"] != 2 {
			t.Fatalf("compares = %d, want 2 (rc first, then v1.10.0)", f.calls["Compare"])
		}
	})
	t.Run("identical holds; behind and diverged do not", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.refs = []conditions.Ref{{Ref: "refs/tags/v1.0.0"}}
		for status, met := range map[conditions.CompareStatus]bool{
			conditions.CompareIdentical: true, conditions.CompareAhead: true,
			conditions.CompareBehind: false, conditions.CompareDiverged: false,
		} {
			f.compare["c1...v1.0.0"] = status
			if st := evalOnce(t, f, tagLeaf("c1", 0, "v*"), conditions.LeafState{}); st.Met != met {
				t.Fatalf("%s: met = %v", status, st.Met)
			}
		}
	})
<<<<<<< HEAD
	t.Run("only the newest five are compared", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.refs = refs
		f.compare["c1...v1.8.0"] = conditions.CompareAhead
		st := evalOnce(t, f, tagLeaf("c1", 0, "*"), conditions.LeafState{})
		// Newest first: v1.10.1-rc.1, v1.10.0, v1.9.0, v1.8.0, then nightly.
		if !st.Met || st.Evidence["tag"] != "v1.8.0" || f.calls["Compare"] != 4 {
=======
	t.Run("an older release line beyond the newest five", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.refs = []conditions.Ref{
			{Ref: "refs/tags/v2.0.0"}, {Ref: "refs/tags/v2.0.1"},
			{Ref: "refs/tags/v2.0.2"}, {Ref: "refs/tags/v2.0.3"},
			{Ref: "refs/tags/v2.0.4"}, {Ref: "refs/tags/v1.2.1"},
		}
		f.compare["c1...v1.2.1"] = conditions.CompareAhead
		st := evalOnce(t, f, tagLeaf("c1", 0, "v*"), conditions.LeafState{})
		if !st.Met || st.Evidence["tag"] != "v1.2.1" || f.calls["Compare"] != 6 {
>>>>>>> refs/remotes/origin/main
			t.Fatalf("%+v after %d compares", st, f.calls["Compare"])
		}
	})
	t.Run("a pull request's merge commit", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.refs = refs
		f.pulls[7] = conditions.Pull{Number: 7, State: "open", MergeCommitSHA: "test-merge"}
		leaf := tagLeaf("", 7, "v*")
		st := evalOnce(t, f, leaf, conditions.LeafState{})
		if st.Met || f.calls["Compare"] != 0 || f.calls["MatchingRefs"] != 0 {
			t.Fatalf("unmerged: %+v, %v", st, f.calls)
		}
		f.pulls[7] = conditions.Pull{Number: 7, State: "closed", Merged: true, MergeCommitSHA: "mc"}
		f.compare["mc...v1.10.0"] = conditions.CompareIdentical
		if st = evalOnce(t, f, leaf, st); !st.Met || st.Evidence["commit"] != "mc" {
			t.Fatalf("merged: %+v", st)
		}
	})
	t.Run("unchanged tags are not compared again", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.refs = refs
		leaf := tagLeaf("c1", 0, "v*")
		st := evalOnce(t, f, leaf, conditions.LeafState{})
		n := f.calls["Compare"]
		if st = evalOnce(t, f, leaf, st); st.Met || f.calls["Compare"] != n {
			t.Fatalf("%+v; compares %d → %d", st, n, f.calls["Compare"])
		}
	})
}

func TestTimeAtCondition(t *testing.T) {
	t.Parallel()
	leaf := timeLeaf(t0.Add(time.Hour))
	st, err := conditions.EvaluateLeaf(context.Background(), env(newFake(), t0), leaf, conditions.LeafState{})
	if err != nil || st.Met {
		t.Fatalf("before: %+v, %v", st, err)
	}
	st, err = conditions.EvaluateLeaf(context.Background(), env(newFake(), t0.Add(time.Hour)), leaf, st)
	if err != nil || !st.Met || st.Evidence["at"] != "2026-12-16T10:00:00Z" {
		t.Fatalf("at: %+v, %v", st, err)
	}
}

func TestReleaseContainsIsUnsupported(t *testing.T) {
	t.Parallel()
	leaf := &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_ReleaseContains{ReleaseContains: &reliantv1.ReleaseContainsCondition{App: "a", Env: "prod"}}}
	_, err := conditions.EvaluateLeaf(context.Background(), env(newFake(), t0), leaf, conditions.LeafState{})
	if !errors.Is(err, conditions.ErrUnsupported) || !conditions.IsHard(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestNotModifiedKeepsTheLastResult(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.pulls[7] = conditions.Pull{Number: 7, State: "closed", Merged: true, MergeCommitSHA: "m1"}
	leaf := prLeaf(reliantv1.GitHubPullRequestCondition_UNTIL_MERGED)
	first := evalOnce(t, f, leaf, conditions.LeafState{})
	second := evalOnce(t, f, leaf, first)
	if f.etagSeen["GetPull"] != first.ETags["pull"] || first.ETags["pull"] == "" {
		t.Fatalf("sent etag %q, kept %q", f.etagSeen["GetPull"], first.ETags["pull"])
	}
	if !second.Met || !equalMaps(second.Evidence, first.Evidence) || second.ETags["pull"] != first.ETags["pull"] {
		t.Fatalf("after 304: %+v, want the first result %+v", second, first)
	}
}

func TestAFailedEvaluationKeepsTheLastResult(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.pulls[7] = conditions.Pull{Number: 7, State: "open", Labels: []string{"x"}}
	leaf := prLeaf(reliantv1.GitHubPullRequestCondition_UNTIL_LABELED, func(c *reliantv1.GitHubPullRequestCondition) { c.Label = "x" })
	good := evalOnce(t, f, leaf, conditions.LeafState{})
	rl := &ghport.RateLimitError{Reset: t0.Add(time.Minute)}
	f.errs["GetPull"] = rl
	bad, err := conditions.EvaluateLeaf(context.Background(), env(f, t0), leaf, good)
	if !errors.As(err, new(*ghport.RateLimitError)) || conditions.IsHard(err) {
		t.Fatalf("err = %v", err)
	}
	if !bad.Met || bad.Errors != 1 || bad.LastError == "" || bad.ETags["pull"] != good.ETags["pull"] {
		t.Fatalf("after an error: %+v", bad)
	}
	f.errs["GetPull"] = nil
	again := evalOnce(t, f, leaf, bad)
	if again.Errors != 0 || again.LastError != "" || !again.Met {
		t.Fatalf("recovered: %+v", again)
	}
}

func TestEvaluateCombinesByMode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	merged := conditions.Pull{Number: 7, State: "closed", Merged: true, MergeCommitSHA: "m1"}
	open := conditions.Pull{Number: 7, State: "open"}
	pr := prLeaf(reliantv1.GitHubPullRequestCondition_UNTIL_MERGED)
	past, future := timeLeaf(t0.Add(-time.Minute)), timeLeaf(t0.Add(time.Hour))

	t.Run("any: a passed time costs no read", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.pulls[7] = open
		res := conditions.Evaluate(ctx, env(f, t0), core.WaitModeAny, []*reliantv1.WaitCondition{pr, past}, nil)
		if !res.Met || res.Err != nil || f.calls["GetPull"] != 0 || !res.States[1].Met || res.States[0].Index != 0 {
			t.Fatalf("%+v; calls %v", res, f.calls)
		}
	})
	t.Run("any: none holds", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.pulls[7] = open
		res := conditions.Evaluate(ctx, env(f, t0), core.WaitModeAny, []*reliantv1.WaitCondition{pr, future}, nil)
		if res.Met || len(res.States) != 2 {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("any: one holds despite another's error", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.pulls[7] = merged
		res := conditions.Evaluate(ctx, env(f, t0), core.WaitModeAny,
			[]*reliantv1.WaitCondition{prLeaf(reliantv1.GitHubPullRequestCondition_UNTIL_MERGED, func(c *reliantv1.GitHubPullRequestCondition) { c.Number = 8 }), pr}, nil)
		if !res.Met || !errors.Is(res.Err, conditions.ErrNoAccess) || res.ErrIndex != 0 {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("all: every one must hold", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.pulls[7] = open
		leaves := []*reliantv1.WaitCondition{pr, past}
		res := conditions.Evaluate(ctx, env(f, t0), core.WaitModeAll, leaves, nil)
		if res.Met || !res.States[1].Met || res.States[0].Met {
			t.Fatalf("progress: %+v", res)
		}
		f.pulls[7] = merged
		res = conditions.Evaluate(ctx, env(f, t0), core.WaitModeAll, leaves, res.States)
		if !res.Met {
			t.Fatalf("all met: %+v", res)
		}
	})
	t.Run("all: an error decides nothing", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.pulls[7] = merged
		f.errs["GetPull"] = errors.New("boom")
		prior := []conditions.LeafState{{Index: 0, Met: true}, {Index: 1, Met: true}}
		res := conditions.Evaluate(ctx, env(f, t0), core.WaitModeAll, []*reliantv1.WaitCondition{pr, past}, prior)
		if res.Met || res.Err == nil || res.ErrIndex != 0 {
			t.Fatalf("%+v", res)
		}
	})
}

func TestCodecRoundTrips(t *testing.T) {
	t.Parallel()
	leaves := []*reliantv1.WaitCondition{
		prLeaf(reliantv1.GitHubPullRequestCondition_UNTIL_MERGED), checksLeaf("", 7, reliantv1.GitHubChecksCondition_CONCLUSION_SUCCESS),
		pushLeaf("refs/tags/v*"), tagLeaf("abc1234", 0, "v*"), timeLeaf(t0),
	}
	raw, err := conditions.MarshalConditions(leaves)
	if err != nil {
		t.Fatal(err)
	}
	back, err := conditions.UnmarshalConditions(raw)
	if err != nil || len(back) != len(leaves) {
		t.Fatalf("%v, %v", back, err)
	}
	for i := range leaves {
		if !proto.Equal(leaves[i], back[i]) {
			t.Fatalf("condition %d: %v != %v", i, back[i], leaves[i])
		}
	}
	states := []conditions.LeafState{{Index: 1, Met: true, CheckedAt: t0, Evidence: map[string]string{"a": "b"}}}
	rawStates, err := conditions.MarshalStates(states)
	if err != nil {
		t.Fatal(err)
	}
	got, err := conditions.UnmarshalStates(rawStates, 2)
	if err != nil || len(got) != 2 || got[0].Index != 0 || !got[1].Met || !got[1].CheckedAt.Equal(t0) {
		t.Fatalf("%+v, %v", got, err)
	}
	if empty, _ := conditions.MarshalStates(nil); string(empty) != "[]" {
		t.Fatalf("empty = %s", empty)
	}
}

func TestGlob(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		glob, s string
		match   bool
	}{
		{"refs/tags/v1.*", "refs/tags/v1.2.3", true},
		{"refs/tags/v1.*", "refs/tags/v2.0.0", false},
		{"refs/heads/*", "refs/heads/feat/x", true},
		{"v?.0", "v1.0", true},
		{"v?.0", "v10.0", false},
		{"v1.0", "v1.0", true},
		{"v1.0", "v1x0", false},
		{"a+b*", "a+bc", true},
	} {
		if got := conditions.MatchGlob(tc.glob, tc.s); got != tc.match {
			t.Errorf("MatchGlob(%q, %q) = %v", tc.glob, tc.s, got)
		}
	}
	for g, ok := range map[string]bool{"v*": true, "": false, "v[0-9]": false, "a b": false, `a\b`: false, "{a,b}": false} {
		if conditions.ValidGlob(g) != ok {
			t.Errorf("ValidGlob(%q) = %v", g, !ok)
		}
	}
	if p := conditions.GlobPrefix("refs/tags/v1.*"); p != "refs/tags/v1." {
		t.Errorf("prefix = %q", p)
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
