// Copyright (c) 2025 Reliant Labs

package conditions

import (
	"context"
	"errors"
	"time"
)

// GitHubReader is the read-only GitHub port the evaluators read through. It
// is declared here, by its consumer; internal/waits/ghread implements it over
// GitHub's REST API.
//
// Every call is made as ownerUserID, the chat owner who registered the wait,
// with their own GitHub App user token: a wait observes exactly what its
// owner could see in GitHub, and nothing else. Every method is a GET.
//
// etag is the leaf's last ETag (empty for none). When GitHub answers 304 the
// call returns Meta{NotModified: true, ETag: etag} with a zero value, and the
// caller reuses the evidence it kept; a 304 does not count against GitHub's
// primary rate limit. Meta.ETag is the value to send next time, empty when
// the answer cannot be revalidated as one (a listing longer than one page).
//
// Errors the caller branches on:
//   - ErrNoAccess (errors.Is): GitHub answered 403 or 404. A repository the
//     owner cannot see is a 404, never a 403, so the two are one outcome.
//   - ErrNeedsReconnect (errors.Is): the owner's GitHub connection is missing,
//     revoked or expired; the wait is degraded until they reconnect. It also
//     unwraps to the ghaccess sentinel that caused it.
//   - *ghport.RateLimitError (errors.As; errors.Is ghport.ErrRateLimited): a
//     primary or secondary rate limit, with the reset time GitHub gave.
//
// Anything else is transient: try again at the next check.
type GitHubReader interface {
	// GetRepo resolves a full name ("owner/name") to the repository's id,
	// which every other method takes, so a wait survives a rename.
	GetRepo(ctx context.Context, ownerUserID, fullName string) (Repo, error)
	// GetPull reads a pull request's state, merge, head and labels.
	GetPull(ctx context.Context, ownerUserID string, repoID int64, number int, etag string) (Pull, Meta, error)
	// ListReviews lists every review submitted on a pull request, oldest
	// first.
	ListReviews(ctx context.Context, ownerUserID string, repoID int64, number int, etag string) ([]Review, Meta, error)
	// ListCheckSuites lists every check suite on a commit.
	ListCheckSuites(ctx context.Context, ownerUserID string, repoID int64, sha, etag string) ([]CheckSuite, Meta, error)
	// MatchingRefs lists the refs that start with prefix, given without its
	// "refs/" ("tags/v1.", "heads/main"). A ref named exactly prefix matches.
	MatchingRefs(ctx context.Context, ownerUserID string, repoID int64, prefix, etag string) ([]Ref, Meta, error)
	// Compare reports how head relates to base: CompareIdentical or
	// CompareAhead means head contains base. It reads the comparison's status
	// only, never the changed files.
	Compare(ctx context.Context, ownerUserID string, repoID int64, base, head string) (CompareStatus, error)
}

// Repo is a repository the owner can read.
type Repo struct {
	ID int64
	// FullName is "owner/name" as GitHub spells it now.
	FullName string
}

// Pull is a pull request's state.
type Pull struct {
	Number int
	// State is "open" or "closed"; a merged pull request is closed.
	State  string
	Merged bool
	// MergeCommitSHA is the commit the merge made on the base branch, set
	// once Merged. GitHub also fills it with a test merge while open: read it
	// only when Merged.
	MergeCommitSHA string
	HeadSHA        string
	Labels         []string
	ClosedAt       time.Time
	MergedAt       time.Time
}

// Review is one review submitted on a pull request.
type Review struct {
	ID int64
	// Reviewer is the reviewer's login.
	Reviewer string
	// State is GitHub's: APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED
	// (PENDING reviews are the reviewer's own draft and never listed to
	// others).
	State       string
	SubmittedAt time.Time
	// CommitID is the head the review was given on.
	CommitID string
}

// CheckSuite is one app's checks on a commit.
type CheckSuite struct {
	ID int64
	// App is the GitHub App's slug ("github-actions").
	App     string
	HeadSHA string
	// Status is queued, in_progress, completed, waiting, requested or
	// pending.
	Status string
	// Conclusion is set once completed: success, failure, neutral,
	// cancelled, skipped, timed_out, action_required, stale or startup_failure.
	Conclusion string
	// LatestCheckRuns is how many check runs the suite holds. GitHub creates
	// a suite for every installed app that listens for checks, and one whose
	// app never ran a check stays queued forever with none.
	LatestCheckRuns int
}

// Ref is a git ref and the object it points at.
type Ref struct {
	// Ref is the full name: "refs/tags/v1.2.0", "refs/heads/main".
	Ref string
	SHA string
}

// Meta is what a revalidatable read reports beside its value.
type Meta struct {
	ETag        string
	NotModified bool
}

// CompareStatus is how a comparison's head relates to its base.
type CompareStatus string

const (
	CompareIdentical CompareStatus = "identical"
	CompareAhead     CompareStatus = "ahead"
	CompareBehind    CompareStatus = "behind"
	CompareDiverged  CompareStatus = "diverged"
)

var (
	// ErrNoAccess is GitHub answering 403 or 404 to the owner's read.
	ErrNoAccess = errors.New("waits: no read access on GitHub")
	// ErrNeedsReconnect is the owner's GitHub connection needing them to act.
	ErrNeedsReconnect = errors.New("waits: GitHub needs to be reconnected")
)
