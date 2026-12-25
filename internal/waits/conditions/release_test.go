// Copyright (c) 2026 Reliant Labs

package conditions_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

// fakeReleases is the control plane as one environment: org-1's prod of
// app "cp", running rel (nil: never promoted), or err. Calls are counted,
// with the org each one read.
type fakeReleases struct {
	rel   *conditions.Release
	err   error
	calls int
	orgs  []string
}

func (f *fakeReleases) CurrentRelease(_ context.Context, orgID, app, env string) (*conditions.Release, error) {
	f.calls++
	f.orgs = append(f.orgs, orgID)
	if f.err != nil {
		return nil, f.err
	}
	if orgID != "org-1" || app != "cp" || env != "prod" {
		return nil, conditions.ErrEnvNotFound
	}
	return f.rel, nil
}

// release is a release of control-plane ("o/cp" is not o/r): its head is
// another repository, reliant-web is built from o/r, forge records no
// remote.
func release(version, webCommit string, state conditions.ReleaseCommitState) *conditions.Release {
	return &conditions.Release{ID: "rel-" + version, Version: version, PromotedAt: t0, RecordedGates: []conditions.ReleaseRecordedGate{{Name: "apply", Status: "passed"}}, Components: []conditions.ReleaseComponent{
		{Name: conditions.ComponentHead, Repo: "github.com/o/cp", Commit: "cphead", State: conditions.ReleaseCommitClean},
		{Name: "reliant-web", Repo: "https://github.com/o/r.git", Commit: webCommit, State: state},
		{Name: conditions.ComponentForge, Commit: "f0f0f0f0f0f0", State: conditions.ReleaseCommitClean},
	}}
}

func releaseLeaf(commit string, pr int32, component string) *reliantv1.WaitCondition {
	c := &reliantv1.ReleaseContainsCondition{App: "cp", Env: "prod", Repository: "o/r", RepositoryId: "42", Component: component}
	if pr > 0 {
		c.Target = &reliantv1.ReleaseContainsCondition_PullNumber{PullNumber: pr}
	} else {
		c.Target = &reliantv1.ReleaseContainsCondition_Commit{Commit: commit}
	}
	return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_ReleaseContains{ReleaseContains: c}}
}

func releaseEnv(f *fakeReader, rel *fakeReleases) conditions.Env {
	e := env(f, t0)
	e.OrgID, e.Releases = "org-1", rel
	return e
}

func evalRelease(t *testing.T, f *fakeReader, rel *fakeReleases, leaf *reliantv1.WaitCondition, prior conditions.LeafState) (conditions.LeafState, error) {
	t.Helper()
	return conditions.EvaluateLeaf(context.Background(), releaseEnv(f, rel), leaf, prior)
}

func TestReleaseContainsCondition(t *testing.T) {
	t.Parallel()
	t.Run("met: the component's commit descends from the target", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.compare["c1...w2"] = conditions.CompareAhead
		rel := &fakeReleases{rel: release("v1.2.0", "w2", conditions.ReleaseCommitClean)}
		st, err := evalRelease(t, f, rel, releaseLeaf("c1", 0, ""), conditions.LeafState{})
		if err != nil || !st.Met {
			t.Fatalf("%+v, %v", st, err)
		}
		want := map[string]string{"commit": "c1", "release": "v1.2.0", "component": "reliant-web",
			"release_commit": "w2", "promoted_at": "2026-12-16T09:00:00Z"}
		if !equalMaps(st.Evidence, want) {
			t.Fatalf("evidence = %v, want %v", st.Evidence, want)
		}
		if rel.orgs[0] != "org-1" {
			t.Fatalf("read org %q, want the wait's", rel.orgs[0])
		}
	})
	t.Run("identical is met", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.compare["w2...w2"] = conditions.CompareIdentical
		rel := &fakeReleases{rel: release("v1.2.0", "w2", conditions.ReleaseCommitClean)}
		if st, err := evalRelease(t, f, rel, releaseLeaf("w2", 0, ""), conditions.LeafState{}); err != nil || !st.Met {
			t.Fatalf("%+v, %v", st, err)
		}
	})
	t.Run("not yet: behind or diverged, then a newer release contains it", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.compare["c1...w1"] = conditions.CompareDiverged
		rel := &fakeReleases{rel: release("v1.1.0", "w1", conditions.ReleaseCommitClean)}
		leaf := releaseLeaf("c1", 0, "")
		st, err := evalRelease(t, f, rel, leaf, conditions.LeafState{})
		if err != nil || st.Met || st.Evidence["release"] != "v1.1.0" {
			t.Fatalf("v1.1.0: %+v, %v", st, err)
		}
		// The same release again: two commits' ancestry never changes, so
		// nothing is compared, and the check counts as quiet.
		st, err = evalRelease(t, f, rel, leaf, st)
		if err != nil || st.Met || f.calls["Compare"] != 1 || st.Quiet != 1 {
			t.Fatalf("unchanged: %+v, %v after %d compares", st, err, f.calls["Compare"])
		}
		rel.rel = release("v1.2.0", "w2", conditions.ReleaseCommitClean)
		f.compare["c1...w2"] = conditions.CompareAhead
		st, err = evalRelease(t, f, rel, leaf, st)
		if err != nil || !st.Met || st.Evidence["release"] != "v1.2.0" || st.Quiet != 0 {
			t.Fatalf("v1.2.0: %+v, %v", st, err)
		}
	})
	t.Run("an environment never promoted to is not met yet", func(t *testing.T) {
		t.Parallel()
		st, err := evalRelease(t, newFake(), &fakeReleases{}, releaseLeaf("c1", 0, ""), conditions.LeafState{})
		if err != nil || st.Met || st.Evidence["release"] != "none" {
			t.Fatalf("%+v, %v", st, err)
		}
	})
	t.Run("a pull request not merged is not met, and nothing else is read", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.pulls[7] = conditions.Pull{Number: 7, State: "open", MergeCommitSHA: "test-merge"}
		rel := &fakeReleases{rel: release("v1.2.0", "w2", conditions.ReleaseCommitClean)}
		leaf := releaseLeaf("", 7, "")
		st, err := evalRelease(t, f, rel, leaf, conditions.LeafState{})
		if err != nil || st.Met || st.Evidence["state"] != "open" || rel.calls != 0 || f.calls["Compare"] != 0 {
			t.Fatalf("open: %+v, %v; %d release reads, %v", st, err, rel.calls, f.calls)
		}
		// Unchanged (304): still waiting, still nothing read.
		if st, err = evalRelease(t, f, rel, leaf, st); err != nil || st.Met || rel.calls != 0 {
			t.Fatalf("unchanged: %+v, %v", st, err)
		}
		// Closed unmerged is never contained.
		f.pulls[7] = conditions.Pull{Number: 7, State: "closed"}
		if st, err = evalRelease(t, f, rel, leaf, st); err != nil || st.Met || st.Evidence["state"] != "closed" {
			t.Fatalf("closed: %+v, %v", st, err)
		}
		// Merged: its merge commit is what the release is asked about.
		f.pulls[7] = conditions.Pull{Number: 7, State: "closed", Merged: true, MergeCommitSHA: "mc"}
		f.compare["mc...w2"] = conditions.CompareAhead
		if st, err = evalRelease(t, f, rel, leaf, st); err != nil || !st.Met || st.Evidence["commit"] != "mc" {
			t.Fatalf("merged: %+v, %v", st, err)
		}
	})
	t.Run("a dirty release never meets it: it keeps waiting, degraded", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		// Its base contains the commit; its bytes are no commit's.
		f.compare["c1...w2"] = conditions.CompareAhead
		rel := &fakeReleases{rel: release("v1.2.0", "w2", conditions.ReleaseCommitDirty)}
		res := conditions.Evaluate(context.Background(), releaseEnv(f, rel), core.WaitModeAny, []*reliantv1.WaitCondition{releaseLeaf("c1", 0, "")}, nil)
		if res.Met || !errors.Is(res.Err, conditions.ErrReleaseUnknowable) || conditions.IsHard(res.Err) {
			t.Fatalf("met = %v, err = %v", res.Met, res.Err)
		}
		if conditions.DegradedReason(res.Err) != conditions.DegradedReleaseUnknowable || f.calls["Compare"] != 0 {
			t.Fatalf("degraded = %q after %d compares", conditions.DegradedReason(res.Err), f.calls["Compare"])
		}
		if !strings.Contains(res.States[0].LastError, "uncommitted changes") {
			t.Fatalf("last error = %q", res.States[0].LastError)
		}
	})
	t.Run("a release with no recorded commit never meets it either", func(t *testing.T) {
		t.Parallel()
		rel := &fakeReleases{rel: release("v1.2.0", "", conditions.ReleaseCommitUnknown)}
		_, err := evalRelease(t, newFake(), rel, releaseLeaf("c1", 0, ""), conditions.LeafState{})
		if !errors.Is(err, conditions.ErrReleaseUnknowable) || conditions.IsHard(err) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a met condition that turns unknowable is not met", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.compare["c1...w2"] = conditions.CompareAhead
		rel := &fakeReleases{rel: release("v1.2.0", "w2", conditions.ReleaseCommitClean)}
		leaves := []*reliantv1.WaitCondition{releaseLeaf("c1", 0, "")}
		first := conditions.Evaluate(context.Background(), releaseEnv(f, rel), core.WaitModeAll, leaves, nil)
		rel.rel = release("v1.2.1", "w2", conditions.ReleaseCommitDirty)
		second := conditions.Evaluate(context.Background(), releaseEnv(f, rel), core.WaitModeAll, leaves, first.States)
		if !first.Met || second.Met {
			t.Fatalf("clean met = %v; dirty met = %v, want false", first.Met, second.Met)
		}
	})
	t.Run("a component named, and one named wrong", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		f.compare["c1...f0f0f0f0f0f0"] = conditions.CompareAhead
		rel := &fakeReleases{rel: release("v1.2.0", "w2", conditions.ReleaseCommitClean)}
		forge := releaseLeaf("c1", 0, "forge")
		forge.GetReleaseContains().Repository = "reliant-labs/forge"
		if st, err := evalRelease(t, f, rel, forge, conditions.LeafState{}); err != nil || !st.Met || st.Evidence["component"] != "forge" {
			t.Fatalf("forge: %+v, %v", st, err)
		}
		_, err := evalRelease(t, f, rel, releaseLeaf("c1", 0, "head"), conditions.LeafState{})
		if !errors.Is(err, conditions.ErrInvalid) || !strings.Contains(err.Error(), "built from o/cp, not o/r") {
			t.Fatalf("head of another repository: %v", err)
		}
		_, err = evalRelease(t, f, rel, releaseLeaf("c1", 0, "nope"), conditions.LeafState{})
		if !conditions.IsHard(err) || !strings.Contains(err.Error(), "reliant-web from o/r") {
			t.Fatalf("no such component: %v", err)
		}
	})
	t.Run("no component built from the repository is refused, listing them", func(t *testing.T) {
		t.Parallel()
		leaf := releaseLeaf("c1", 0, "")
		leaf.GetReleaseContains().Repository = "o/other"
		_, err := evalRelease(t, newFake(), &fakeReleases{rel: release("v1.2.0", "w2", conditions.ReleaseCommitClean)}, leaf, conditions.LeafState{})
		if !conditions.IsHard(err) || !strings.Contains(err.Error(), "head from o/cp, reliant-web from o/r, forge from reliant-labs/forge") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("an environment not the org's is hard", func(t *testing.T) {
		t.Parallel()
		leaf := releaseLeaf("c1", 0, "")
		leaf.GetReleaseContains().Env = "staging"
		_, err := evalRelease(t, newFake(), &fakeReleases{}, leaf, conditions.LeafState{})
		if !errors.Is(err, conditions.ErrEnvNotFound) || !conditions.IsHard(err) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a control plane outage is transient", func(t *testing.T) {
		t.Parallel()
		_, err := evalRelease(t, newFake(), &fakeReleases{err: errors.New("unavailable")}, releaseLeaf("c1", 0, ""), conditions.LeafState{})
		if err == nil || conditions.IsHard(err) || conditions.DegradedReason(err) != "" {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("no control plane, or no org, cannot be evaluated", func(t *testing.T) {
		t.Parallel()
		leaf := releaseLeaf("c1", 0, "")
		_, err := conditions.EvaluateLeaf(context.Background(), env(newFake(), t0), leaf, conditions.LeafState{})
		if !errors.Is(err, conditions.ErrUnsupported) || !conditions.IsHard(err) {
			t.Fatalf("no control plane: %v", err)
		}
		e := releaseEnv(newFake(), &fakeReleases{})
		e.OrgID = ""
		if _, err = conditions.EvaluateLeaf(context.Background(), e, leaf, conditions.LeafState{}); !errors.Is(err, conditions.ErrInvalid) {
			t.Fatalf("no org: %v", err)
		}
	})
}

func TestReleaseContainsRequiresWholeSuccessfulApply(t *testing.T) {
	t.Parallel()
	for _, component := range []string{"", "reliant-web", "head", "forge"} {
		t.Run(component, func(t *testing.T) {
			f := newFake()
			r := release("v2", "w2", conditions.ReleaseCommitClean)
			leaf := releaseLeaf("c1", 0, component)
			switch component {
			case "head":
				leaf.GetReleaseContains().Repository = "o/cp"
				f.compare["c1...cphead"] = conditions.CompareAhead
			case "forge":
				leaf.GetReleaseContains().Repository = "reliant-labs/forge"
				f.compare["c1...f0f0f0f0f0f0"] = conditions.CompareAhead
			default:
				f.compare["c1...w2"] = conditions.CompareAhead
			}
			rel := &fakeReleases{rel: r}
			st, err := evalRelease(t, f, rel, leaf, conditions.LeafState{})
			if err != nil || !st.Met {
				t.Fatalf("successful apply: %+v, %v", st, err)
			}
			// A new api-only promotion retains the same full source pins.
			r.Targets = []string{"api"}
			st, err = evalRelease(t, f, rel, leaf, st)
			if err != nil || st.Met {
				t.Fatalf("scoped apply: %+v, %v", st, err)
			}
			r.Targets = nil
			for _, status := range []string{"", "pending", "failed", "unknown", "passed", "failed", "passed"} {
				if status == "" {
					r.RecordedGates = nil
				} else {
					r.RecordedGates = append(r.RecordedGates, conditions.ReleaseRecordedGate{Name: "apply", Status: status})
				}
				// Other checks must not override the latest apply verdict.
				r.RecordedGates = append(r.RecordedGates, conditions.ReleaseRecordedGate{Name: "obs-check", Status: "passed"})
				st, err = evalRelease(t, f, rel, leaf, st)
				if err != nil || st.Met != (status == "passed") {
					t.Fatalf("apply %q: %+v, %v", status, st, err)
				}
			}
			if f.calls["Compare"] != 1 {
				t.Fatalf("immutable comparison repeated: %v", f.calls)
			}
		})
	}
}

func TestReleaseContainsAllRecoversAfterMissingRelease(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.compare["c1...w2"] = conditions.CompareAhead
	clean := release("v2", "w2", conditions.ReleaseCommitClean)
	rel := &fakeReleases{rel: clean}
	leaves := []*reliantv1.WaitCondition{releaseLeaf("c1", 0, "")}
	first := conditions.Evaluate(context.Background(), releaseEnv(f, rel), core.WaitModeAll, leaves, nil)
	rel.rel = nil
	second := conditions.Evaluate(context.Background(), releaseEnv(f, rel), core.WaitModeAll, leaves, first.States)
	rel.rel = clean
	third := conditions.Evaluate(context.Background(), releaseEnv(f, rel), core.WaitModeAll, leaves, second.States)
	if !first.Met || second.Met || !third.Met || third.Err != nil || f.calls["Compare"] != 1 {
		t.Fatalf("met: %v -> %v -> %v; error: %v; compares: %d", first.Met, second.Met, third.Met, third.Err, f.calls["Compare"])
	}
}

var _ conditions.ReleaseReader = (*fakeReleases)(nil)
