// Copyright (c) 2026 Reliant Labs

package conditions

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// The reads a condition keeps an ETag for.
const (
	readPull    = "pull"
	readReviews = "reviews"
	readRefs    = "refs"
	readTags    = "tags"
	// readSuites is per commit: "suites:<sha>".
	readSuites = "suites:"
)

// Memo keys.
const (
	memoHead    = "head"
	memoCommit  = "commit"
	memoChecked = "checked"
)

// tagCandidates is how many of the newest matching tags tag_contains
// compares a commit against.
const tagCandidates = 5

// Check suite conclusions, by what they mean for a checks condition.
var (
	suitePassed = []string{"success", "neutral", "skipped"}
	suiteFailed = []string{"failure", "timed_out", "cancelled", "action_required", "startup_failure"}
)

// evalPull evaluates github.pr: merged and closed read the pull request,
// labeled its labels, review its reviews.
func evalPull(ctx context.Context, env Env, r *reads, c *reliantv1.GitHubPullRequestCondition, st *LeafState) error {
	id, err := repoID(c.GetRepositoryId())
	if err != nil || c.GetNumber() <= 0 {
		return ErrInvalid
	}
	n := int(c.GetNumber())
	if c.GetUntil() == reliantv1.GitHubPullRequestCondition_UNTIL_REVIEW {
		return evalReview(ctx, env, r, id, n, c.GetReviewState(), st)
	}
	p, meta, err := env.Reader.GetPull(ctx, env.Owner, id, n, r.etag(readPull))
	if err != nil {
		return err
	}
	r.keep(readPull, meta)
	if meta.NotModified {
		return nil
	}
	ev := map[string]string{"state": pullState(p)}
	switch c.GetUntil() {
	case reliantv1.GitHubPullRequestCondition_UNTIL_MERGED:
		st.Met = p.Merged
	case reliantv1.GitHubPullRequestCondition_UNTIL_CLOSED:
		st.Met = p.State == "closed" || p.Merged
	case reliantv1.GitHubPullRequestCondition_UNTIL_LABELED:
		st.Met = slices.ContainsFunc(p.Labels, func(l string) bool { return strings.EqualFold(l, c.GetLabel()) })
		if st.Met {
			ev["label"] = c.GetLabel()
		}
	default:
		return ErrInvalid
	}
	if p.Merged {
		ev["merge_commit"] = p.MergeCommitSHA
		if !p.MergedAt.IsZero() {
			ev["merged_at"] = formatTime(p.MergedAt)
		}
	} else if p.State == "closed" && !p.ClosedAt.IsZero() {
		ev["closed_at"] = formatTime(p.ClosedAt)
	}
	st.Evidence = ev
	return nil
}

func pullState(p Pull) string {
	if p.Merged {
		return "merged"
	}
	return p.State
}

// evalReview evaluates github.pr until review. Each reviewer's standing is
// their latest review that is not a comment (approved, changes requested,
// dismissed); approved and changes_requested hold when some reviewer's
// standing is that. any holds on any review submitted after the condition's
// first evaluation, a comment included.
func evalReview(ctx context.Context, env Env, r *reads, id int64, n int, want reliantv1.GitHubPullRequestCondition_ReviewState, st *LeafState) error {
	if st.Since.IsZero() {
		st.Since = env.Now
	}
	reviews, meta, err := env.Reader.ListReviews(ctx, env.Owner, id, n, r.etag(readReviews))
	if err != nil {
		return err
	}
	r.keep(readReviews, meta)
	if meta.NotModified {
		return nil
	}
	reviews = slices.Clone(reviews)
	slices.SortStableFunc(reviews, func(a, b Review) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
	st.Met, st.Evidence = false, map[string]string{"reviews": strconv.Itoa(len(reviews))}
	match := func(rv Review) {
		st.Met = true
		st.Evidence = map[string]string{
			"reviewer":     rv.Reviewer,
			"review_state": strings.ToLower(rv.State),
			"submitted_at": formatTime(rv.SubmittedAt),
		}
	}
	if want == reliantv1.GitHubPullRequestCondition_REVIEW_STATE_ANY {
		for _, rv := range slices.Backward(reviews) {
			if rv.SubmittedAt.After(st.Since) {
				match(rv)
				return nil
			}
		}
		return nil
	}
	var wantState string
	switch want {
	case reliantv1.GitHubPullRequestCondition_REVIEW_STATE_APPROVED:
		wantState = "APPROVED"
	case reliantv1.GitHubPullRequestCondition_REVIEW_STATE_CHANGES_REQUESTED:
		wantState = "CHANGES_REQUESTED"
	default:
		return ErrInvalid
	}
	standing := map[string]Review{}
	var reviewers []string
	for _, rv := range reviews {
		s := strings.ToUpper(rv.State)
		if s == "COMMENTED" || s == "PENDING" || rv.Reviewer == "" {
			continue
		}
		if _, seen := standing[rv.Reviewer]; !seen {
			reviewers = append(reviewers, rv.Reviewer)
		}
		standing[rv.Reviewer] = rv
	}
	for _, who := range reviewers {
		if rv := standing[who]; strings.ToUpper(rv.State) == wantState {
			match(rv)
			return nil
		}
	}
	return nil
}

// evalPush evaluates github.push: it holds once some ref matching the glob
// is new or points somewhere else than in the snapshot taken at the
// condition's first evaluation. That first evaluation only takes the
// snapshot, so it never holds at registration.
func evalPush(ctx context.Context, env Env, r *reads, c *reliantv1.GitHubPushCondition, st *LeafState) error {
	id, err := repoID(c.GetRepositoryId())
	if err != nil || !ValidGlob(c.GetRef()) || !strings.HasPrefix(c.GetRef(), "refs/") {
		return ErrInvalid
	}
	prefix := strings.TrimPrefix(GlobPrefix(c.GetRef()), "refs/")
	etag := ""
	if st.HasBaseline {
		etag = r.etag(readRefs)
	}
	refs, meta, err := env.Reader.MatchingRefs(ctx, env.Owner, id, prefix, etag)
	if err != nil {
		return err
	}
	r.keep(readRefs, meta)
	if meta.NotModified {
		return nil
	}
	var matching []Ref
	for _, ref := range refs {
		if MatchGlob(c.GetRef(), ref.Ref) {
			matching = append(matching, ref)
		}
	}
	if !st.HasBaseline {
		st.Baseline, st.HasBaseline = refDigest(matching), true
		st.Met, st.Evidence = false, map[string]string{"refs": strconv.Itoa(len(matching))}
		return nil
	}
	seen := digestSet(st.Baseline)
	for _, ref := range matching {
		if _, ok := seen[refHash(ref)]; !ok {
			st.Met = true
			st.Evidence = map[string]string{"ref": ref.Ref, "sha": ref.SHA}
			return nil
		}
	}
	st.Met, st.Evidence = false, map[string]string{"refs": strconv.Itoa(len(matching))}
	return nil
}

// refDigest is a compact snapshot of refs: each (ref, sha) pair's 64-bit
// FNV-1a hash, sorted, base64. A tag glob can match thousands of tags; a
// digest is 8 bytes each where the names would be ~60.
func refDigest(refs []Ref) string {
	hs := make([]uint64, len(refs))
	for i, ref := range refs {
		hs[i] = refHash(ref)
	}
	slices.Sort(hs)
	buf := make([]byte, 8*len(hs))
	for i, h := range hs {
		binary.BigEndian.PutUint64(buf[8*i:], h)
	}
	return base64.RawStdEncoding.EncodeToString(buf)
}

func digestSet(d string) map[uint64]struct{} {
	buf, _ := base64.RawStdEncoding.DecodeString(d)
	out := make(map[uint64]struct{}, len(buf)/8)
	for i := 0; i+8 <= len(buf); i += 8 {
		out[binary.BigEndian.Uint64(buf[i:])] = struct{}{}
	}
	return out
}

func refHash(ref Ref) uint64 {
	h := fnv.New64a()
	h.Write([]byte(ref.Ref))
	h.Write([]byte{0})
	h.Write([]byte(ref.SHA))
	return h.Sum64()
}

// evalChecks evaluates github.checks on a commit, or on a pull request's
// current head. Suites that never ran a check (an installed app that
// listens and never runs) are ignored; with none left it does not hold.
// success holds once every suite completed and passed (success, neutral,
// skipped); failure as soon as one completed and failed, since the overall
// result cannot pass any more; completed once every suite completed.
func evalChecks(ctx context.Context, env Env, r *reads, c *reliantv1.GitHubChecksCondition, st *LeafState) error {
	id, err := repoID(c.GetRepositoryId())
	if err != nil {
		return ErrInvalid
	}
	sha := c.GetSha()
	if pr := c.GetPullNumber(); pr > 0 {
		p, meta, err := env.Reader.GetPull(ctx, env.Owner, id, int(pr), r.etag(readPull))
		if err != nil {
			return err
		}
		if meta.NotModified && st.Memo[memoHead] == "" {
			// Nothing remembered to reuse: read it whole.
			if p, meta, err = env.Reader.GetPull(ctx, env.Owner, id, int(pr), ""); err != nil {
				return err
			}
		}
		r.keep(readPull, meta)
		if !meta.NotModified {
			st.Memo[memoHead] = p.HeadSHA
		}
		sha = st.Memo[memoHead]
	}
	if sha == "" {
		return ErrInvalid
	}
	key := readSuites + sha
	suites, meta, err := env.Reader.ListCheckSuites(ctx, env.Owner, id, sha, r.etag(key))
	if err != nil {
		return err
	}
	r.keep(key, meta)
	if meta.NotModified {
		return nil
	}
	var ran, pending, passed int
	failed := ""
	for _, s := range suites {
		completed := strings.EqualFold(s.Status, "completed")
		if !completed && s.LatestCheckRuns == 0 {
			continue
		}
		ran++
		switch {
		case !completed:
			pending++
		case slices.Contains(suitePassed, strings.ToLower(s.Conclusion)):
			passed++
		case slices.Contains(suiteFailed, strings.ToLower(s.Conclusion)) && failed == "":
			failed = cmp.Or(s.App, "a suite") + ": " + strings.ToLower(s.Conclusion)
		}
	}
	summary := "pending"
	switch {
	case failed != "":
		summary = "failure"
	case ran > 0 && pending == 0 && passed == ran:
		summary = "success"
	case ran > 0 && pending == 0:
		summary = "completed"
	}
	switch c.GetConclusion() {
	case reliantv1.GitHubChecksCondition_CONCLUSION_SUCCESS:
		st.Met = summary == "success"
	case reliantv1.GitHubChecksCondition_CONCLUSION_FAILURE:
		st.Met = summary == "failure"
	case reliantv1.GitHubChecksCondition_CONCLUSION_COMPLETED:
		st.Met = ran > 0 && pending == 0
	default:
		return ErrInvalid
	}
	st.Evidence = map[string]string{
		"sha":        sha,
		"conclusion": summary,
		"suites":     strconv.Itoa(ran),
		"pending":    strconv.Itoa(pending),
	}
	if failed != "" {
		st.Evidence["failed"] = failed
	}
	return nil
}

// evalTagContains evaluates github.tag_contains: some tag matching the glob
// contains the commit (GitHub's comparison from the commit to the tag is
// identical or ahead). Only the newest tagCandidates matching tags (by
// semver, then name) are compared: a release line's newest tag contains
// everything an older one does. A pull request's commit is its merge
// commit; unmerged, it does not hold.
func evalTagContains(ctx context.Context, env Env, r *reads, c *reliantv1.GitHubTagContainsCondition, st *LeafState) error {
	id, err := repoID(c.GetRepositoryId())
	if err != nil || !ValidGlob(c.GetTag()) {
		return ErrInvalid
	}
	commit, ok, err := targetCommit(ctx, env, r, id, c.GetCommit(), c.GetPullNumber(), st)
	if err != nil || !ok {
		return err
	}
	etag := ""
	if st.Memo[memoChecked] == commit {
		etag = r.etag(readTags)
	}
	refs, meta, err := env.Reader.MatchingRefs(ctx, env.Owner, id, "tags/"+GlobPrefix(c.GetTag()), etag)
	if err != nil {
		return err
	}
	r.keep(readTags, meta)
	if meta.NotModified {
		return nil
	}
	var tags []string
	for _, ref := range refs {
		name, ok := strings.CutPrefix(ref.Ref, "refs/tags/")
		if ok && MatchGlob(c.GetTag(), name) {
			tags = append(tags, name)
		}
	}
	slices.SortFunc(tags, newestTagFirst)
	st.Met, st.Evidence = false, map[string]string{"commit": commit, "tags": strconv.Itoa(len(tags))}
	for _, tag := range tags[:min(len(tags), tagCandidates)] {
		status, err := env.Reader.Compare(ctx, env.Owner, id, commit, tag)
		if err != nil {
			return err
		}
		if status == CompareIdentical || status == CompareAhead {
			st.Met = true
			st.Evidence = map[string]string{"commit": commit, "tag": tag}
			break
		}
	}
	st.Memo[memoChecked] = commit
	return nil
}

// targetCommit is the commit a contains condition (tag_contains,
// release.contains) asks about: commit, or pull request pr's merge commit
// once it is merged. ok is false while there is none: the pull request is
// unmerged, which st then says, or unchanged since a read that said so.
func targetCommit(ctx context.Context, env Env, r *reads, repoID int64, commit string, pr int32, st *LeafState) (string, bool, error) {
	if pr <= 0 {
		if commit == "" {
			return "", false, ErrInvalid
		}
		return commit, true, nil
	}
	p, meta, err := env.Reader.GetPull(ctx, env.Owner, repoID, int(pr), r.etag(readPull))
	if err != nil {
		return "", false, err
	}
	r.keep(readPull, meta)
	if !meta.NotModified {
		st.Memo[memoCommit] = ""
		if !p.Merged {
			st.Met, st.Evidence = false, map[string]string{"state": pullState(p)}
			return "", false, nil
		}
		st.Memo[memoCommit] = p.MergeCommitSHA
	}
	commit = st.Memo[memoCommit]
	// Empty: unmerged and unchanged.
	return commit, commit != "", nil
}

// newestTagFirst orders tags newest first: semver tags (with or without a
// leading v) by version, descending, then every other tag by name,
// descending.
func newestTagFirst(a, b string) int {
	va, vb := tagVersion(a), tagVersion(b)
	switch {
	case va != "" && vb != "":
		if c := semver.Compare(vb, va); c != 0 {
			return c
		}
	case va != "":
		return -1
	case vb != "":
		return 1
	}
	return strings.Compare(b, a)
}

func tagVersion(tag string) string {
	v := tag
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if semver.IsValid(v) {
		return v
	}
	return ""
}
