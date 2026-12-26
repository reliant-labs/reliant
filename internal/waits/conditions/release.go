// Copyright (c) 2026 Reliant Labs

package conditions

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ReleaseReader is the read-only port release.contains reads an
// environment's current release through: the hosted control plane's
// DeployInternalService.GetCurrentRelease, built in internal/app. It is
// declared here, by its consumer, and has one method, a read.
//
// orgID is the wait's organization, never one the model names: the control
// plane confines the read to it, so a wait sees only its own org's
// environments.
//
// A nil Release with no error is an environment nothing was promoted to
// yet. Errors the evaluator branches on: ErrEnvNotFound (errors.Is), and
// ErrUnsupported (errors.Is) for a deployment that cannot read releases.
// Anything else is transient.
type ReleaseReader interface {
	CurrentRelease(ctx context.Context, orgID, app, env string) (*Release, error)
}

// Release is the release an environment runs now.
type Release struct {
	ID      string
	Version string
	// Targets is empty only when the promotion moved the whole release.
	Targets []string
	// RecordedGates are post-promotion evidence, oldest first.
	RecordedGates []ReleaseRecordedGate
	// PromotedAt is when the environment was promoted to it.
	PromotedAt time.Time
	// Components are the commits it was built from: ComponentHead (the
	// app's own repository) first, then its source-pinned artifacts by
	// name, then ComponentForge.
	Components []ReleaseComponent
}

// ReleaseRecordedGate is one recorded post-promotion check.
type ReleaseRecordedGate struct {
	Name       string
	Status     string
	Summary    string
	FinishedAt time.Time
}

// ReleaseComponent is one source commit of a release.
type ReleaseComponent struct {
	// Name is ComponentHead, ComponentForge or the artifact's name.
	Name string
	// Repo is the remote as recorded ("github.com/reliant-labs/reliant");
	// empty when it was not.
	Repo string
	// Commit is empty unless State is ReleaseCommitClean or
	// ReleaseCommitDirty (then it is the dirty tree's base).
	Commit string
	State  ReleaseCommitState
}

// ReleaseCommitState is how far a release's recorded commit can be trusted
// as the bytes that run.
type ReleaseCommitState int

const (
	// ReleaseCommitUnknown: no commit was recorded.
	ReleaseCommitUnknown ReleaseCommitState = iota
	// ReleaseCommitClean: built from the commit's clean tree.
	ReleaseCommitClean
	// ReleaseCommitDirty: built from uncommitted changes on top of the
	// commit, so the bytes are no commit's.
	ReleaseCommitDirty
)

// Component names every release has.
const (
	ComponentHead  = "head"
	ComponentForge = "forge"
)

var (
	// ErrEnvNotFound is the wait's organization having no environment of
	// that app and name. Hard: no retry creates it.
	ErrEnvNotFound = errors.New("waits: no such environment in the organization")
	// ErrReleaseUnknowable is a release that cannot answer whether it
	// contains a commit: the component's commit is dirty or unrecorded.
	// Not hard: the next promotion may answer it, so the wait keeps
	// waiting, degraded (DegradedReason), and is never met by it.
	ErrReleaseUnknowable = errors.New("waits: the release's commit cannot be known")
)

// Degraded reasons (waits.degraded): why a wait's checking is impaired.
const (
	// DegradedReconnect is a wait whose owner must reconnect GitHub.
	DegradedReconnect = "github_reconnect_needed"
	// DegradedReleaseUnknowable is a wait on a release whose commit is dirty
	// or unrecorded.
	DegradedReleaseUnknowable = "release_commit_unknown"
)

// DegradedReason is the degraded reason an evaluation's error records on
// its wait; "" for none.
func DegradedReason(err error) string {
	switch {
	case errors.Is(err, ErrNeedsReconnect):
		return DegradedReconnect
	case errors.Is(err, ErrReleaseUnknowable):
		return DegradedReleaseUnknowable
	}
	return ""
}

// memoCompared is the "target...release commit" pair release.contains last
// compared: two commits' ancestry never changes, so the same pair is never
// asked again.
const memoCompared = "compared"

// evalReleaseContains evaluates release.contains: the target commit (or
// the pull request's merge commit, once merged) is in the environment's
// current release when the commit the release recorded for the component
// built from the repository is the target or a descendant of it (GitHub's
// compare: identical or ahead). Read as the wait's owner, in the wait's
// org.
func evalReleaseContains(ctx context.Context, env Env, r *reads, c *reliantv1.ReleaseContainsCondition, st *LeafState) error {
	id, err := repoID(c.GetRepositoryId())
	if err != nil || c.GetApp() == "" || c.GetEnv() == "" {
		return ErrInvalid
	}
	if env.Releases == nil {
		return fmt.Errorf("%w: this deployment has no hosted control plane to read releases from", ErrUnsupported)
	}
	if env.OrgID == "" {
		return fmt.Errorf("%w: release.contains reads an organization's environments, and this chat belongs to none", ErrInvalid)
	}
	priorMet, priorEvidence := st.Met, maps.Clone(st.Evidence)
	defer func() {
		// Quiet slows the poll while nothing changes (Schedule.NextCheck).
		if st.Met == priorMet && maps.Equal(st.Evidence, priorEvidence) {
			st.Quiet++
		} else {
			st.Quiet = 0
		}
	}()
	commit, ok, err := targetCommit(ctx, env, r, id, c.GetCommit(), c.GetPullNumber(), st)
	if err != nil || !ok {
		return err
	}
	rel, err := env.Releases.CurrentRelease(ctx, env.OrgID, c.GetApp(), c.GetEnv())
	if err != nil {
		if errors.Is(err, ErrEnvNotFound) {
			return fmt.Errorf("%w: %s of app %q", err, c.GetEnv(), c.GetApp())
		}
		return err
	}
	if rel == nil {
		st.Met, st.Evidence = false, map[string]string{"commit": commit, "release": "none"}
		return nil
	}
	// This read exposes only the newest promotion, not per-component
	// history. A scoped promotion cannot prove the environment's source
	// pins (including head and forge) were all deployed. Wait conservatively.
	applyStatus := "unknown"
	for _, gate := range rel.RecordedGates {
		if gate.Name == "apply" {
			applyStatus = gate.Status
		}
	}
	if len(rel.Targets) != 0 || applyStatus != "passed" {
		st.Met = false
		st.Evidence = map[string]string{"commit": commit, "release": rel.Version, "apply": applyStatus}
		if len(rel.Targets) != 0 {
			st.Evidence["targets"] = strings.Join(rel.Targets, ",")
		}
		return nil
	}
	comp, err := releaseComponent(rel, c)
	if err != nil {
		return err
	}
	where := fmt.Sprintf("%s's current release %s (%s of app %q)", c.GetEnv(), rel.Version, comp.Name, c.GetApp())
	switch {
	case comp.State == ReleaseCommitDirty:
		return fmt.Errorf("%w: %s was built from uncommitted changes on top of %s, so whether it contains %s is unknown until a clean release is promoted",
			ErrReleaseUnknowable, where, shortCommit(comp.Commit), shortCommit(commit))
	case comp.State != ReleaseCommitClean || comp.Commit == "":
		return fmt.Errorf("%w: %s recorded no commit, so whether it contains %s is unknown until a release with one is promoted",
			ErrReleaseUnknowable, where, shortCommit(commit))
	}
	pair := commit + "..." + comp.Commit
	if st.Memo[memoCompared] != pair || st.Memo["compared_met"] == "" {
		status, err := env.Reader.Compare(ctx, env.Owner, id, commit, comp.Commit)
		if err != nil {
			return err
		}
		st.Memo["compared_met"] = "false"
		if status == CompareIdentical || status == CompareAhead {
			st.Memo["compared_met"] = "true"
		}
		st.Memo[memoCompared] = pair
	}
	st.Met = st.Memo["compared_met"] == "true"
	st.Evidence = map[string]string{
		"commit":         commit,
		"release":        rel.Version,
		"component":      comp.Name,
		"release_commit": comp.Commit,
	}
	if !rel.PromotedAt.IsZero() {
		st.Evidence["promoted_at"] = formatTime(rel.PromotedAt)
	}
	return nil
}

// releaseComponent is the component of rel the condition compares: the
// one it names, or else the one built from its repository. A component
// that is not there, or is built from another repository, is ErrInvalid:
// the condition names the wrong thing, and the error lists what there is.
func releaseComponent(rel *Release, c *reliantv1.ReleaseContainsCondition) (ReleaseComponent, error) {
	repo := c.GetRepository()
	if name := strings.TrimSpace(c.GetComponent()); name != "" {
		for _, comp := range rel.Components {
			if !strings.EqualFold(comp.Name, name) {
				continue
			}
			if got := componentRepo(comp); got != "" && !strings.EqualFold(got, repo) {
				return ReleaseComponent{}, fmt.Errorf("%w: component %q of release %s is built from %s, not %s",
					ErrInvalid, comp.Name, rel.Version, got, repo)
			}
			return comp, nil
		}
		return ReleaseComponent{}, fmt.Errorf("%w: release %s has no component %q (it has %s)",
			ErrInvalid, rel.Version, name, listComponents(rel))
	}
	var match []ReleaseComponent
	for _, comp := range rel.Components {
		if strings.EqualFold(componentRepo(comp), repo) {
			match = append(match, comp)
		}
	}
	switch len(match) {
	case 1:
		return match[0], nil
	case 0:
		return ReleaseComponent{}, fmt.Errorf("%w: release %s has no component built from %s (it has %s); name one with component",
			ErrInvalid, rel.Version, repo, listComponents(rel))
	}
	return ReleaseComponent{}, fmt.Errorf("%w: release %s has %d components built from %s (%s); name one with component",
		ErrInvalid, rel.Version, len(match), repo, listComponents(&Release{Components: match}))
}

// componentRepo is the GitHub repository ("owner/name") a component is
// built from, or "" when it is not recorded or not on GitHub. forge records
// no remote of its own: it is reliant-labs/forge.
func componentRepo(comp ReleaseComponent) string {
	if comp.Repo == "" && comp.Name == ComponentForge {
		return "reliant-labs/forge"
	}
	return githubRepo(comp.Repo)
}

// githubRepo reads a recorded remote ("github.com/o/r",
// "https://github.com/o/r.git", "git@github.com:o/r.git") as "o/r"; "" for
// a remote on another host, or none.
func githubRepo(remote string) string {
	s := strings.TrimSpace(remote)
	for _, p := range []string{"https://", "http://", "ssh://"} {
		if len(s) >= len(p) && strings.EqualFold(s[:len(p)], p) {
			s = s[len(p):]
			break
		}
	}
	s = strings.TrimPrefix(s, "git@")
	const host = "github.com"
	if len(s) <= len(host) || !strings.EqualFold(s[:len(host)], host) || (s[len(host)] != '/' && s[len(host)] != ':') {
		return ""
	}
	s = strings.TrimSuffix(strings.Trim(s[len(host)+1:], "/"), ".git")
	if parts := strings.Split(s, "/"); len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return s
}

func listComponents(rel *Release) string {
	parts := make([]string, 0, len(rel.Components))
	for _, comp := range rel.Components {
		from := componentRepo(comp)
		if from == "" {
			from = "an unrecorded repository"
		}
		parts = append(parts, fmt.Sprintf("%s from %s", comp.Name, from))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

func shortCommit(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
