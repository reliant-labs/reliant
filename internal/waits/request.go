// Copyright (c) 2026 Reliant Labs

package waits

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

// Request is what an agent asks wait_for for: the tool's arguments, as the
// model wrote them. Nothing in it is trusted; parse validates all of it.
type Request struct {
	// Conditions are the leaves, combined by Mode.
	Conditions []Condition `json:"conditions"`
	// Mode is "any" (the default) or "all".
	Mode string `json:"mode,omitempty"`
	// Timeout is required: a Go duration or whole days ("3d", "1d12h"),
	// from MinTimeout to the deployment's maximum.
	Timeout string `json:"timeout"`
	// ResumeNote is the agent's note to itself, shown back with the result.
	ResumeNote string `json:"resume_note,omitempty"`
	// Title is the UI's label; generated when empty.
	Title string `json:"title,omitempty"`
}

// Condition is one leaf of a Request. Kind decides which fields apply:
//
//	github.pr           repo, number, until (merged|closed|labeled|review), label, review_state
//	github.push         repo, ref (a glob on the full ref: refs/heads/… or refs/tags/…)
//	github.checks       repo, sha xor pr, conclusion (success|failure|completed; default completed)
//	github.tag_contains repo, commit xor pr, tag (a glob on the tag name; default *)
//	release.contains    app, env, repo, commit xor pr, component (default: the one built from repo)
//	time.at             at (RFC 3339)
//	time.after          duration
type Condition struct {
	Kind        string `json:"kind"`
	Repo        string `json:"repo,omitempty"`
	Number      int    `json:"number,omitempty"`
	Until       string `json:"until,omitempty"`
	Label       string `json:"label,omitempty"`
	ReviewState string `json:"review_state,omitempty"`
	Ref         string `json:"ref,omitempty"`
	SHA         string `json:"sha,omitempty"`
	PR          int    `json:"pr,omitempty"`
	Conclusion  string `json:"conclusion,omitempty"`
	Commit      string `json:"commit,omitempty"`
	Tag         string `json:"tag,omitempty"`
	App         string `json:"app,omitempty"`
	Env         string `json:"env,omitempty"`
	Component   string `json:"component,omitempty"`
	At          string `json:"at,omitempty"`
	Duration    string `json:"duration,omitempty"`
}

// Condition kinds.
const (
	KindGitHubPR          = "github.pr"
	KindGitHubPush        = "github.push"
	KindGitHubChecks      = "github.checks"
	KindGitHubTagContains = "github.tag_contains"
	KindReleaseContains   = "release.contains"
	KindTimeAt            = "time.at"
	KindTimeAfter         = "time.after"
)

const (
	// MinTimeout is the shortest timeout a wait takes.
	MinTimeout = time.Minute
	// MaxResumeNote bounds the resume note, in bytes.
	MaxResumeNote = 4 << 10
	// MaxTitle bounds the title, in characters.
	MaxTitle = 120
)

var (
	repoPattern = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
	// namePattern is an app, environment or release component name.
	namePattern = regexp.MustCompile(`^[A-Za-z0-9][\w.-]{0,99}$`)
	shaPattern  = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	daysPrefix  = regexp.MustCompile(`^(\d+)d(.*)$`)
)

// parsed is a validated Request: conditions in their stored shape except
// for repository ids, which normalize resolves.
type parsed struct {
	mode       core.WaitMode
	leaves     []*reliantv1.WaitCondition
	deadline   time.Time
	resumeNote string
	title      string
}

// invalid is a validation refusal, worded for the agent that sent it.
type invalid struct{ msg string }

func (e *invalid) Error() string { return e.msg }

func refuse(format string, args ...any) error { return &invalid{msg: fmt.Sprintf(format, args...)} }

// parse validates req against limits at now and converts it to stored
// conditions: time.after becomes time.at, defaults are filled in.
func parse(req Request, limits Limits, now time.Time) (*parsed, error) {
	out := &parsed{mode: core.WaitModeAny}
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "", "any":
	case "all":
		out.mode = core.WaitModeAll
	default:
		return nil, refuse("mode must be \"any\" or \"all\", not %q", req.Mode)
	}
	if strings.TrimSpace(req.Timeout) == "" {
		return nil, refuse("timeout is required (e.g. \"6h\" or \"3d\"; at most %s)", formatDuration(limits.MaxTimeout))
	}
	timeout, err := parseDuration(req.Timeout)
	if err != nil {
		return nil, refuse("timeout %q is not a duration (e.g. \"90m\", \"6h\", \"3d\")", req.Timeout)
	}
	if timeout < MinTimeout || timeout > limits.MaxTimeout {
		return nil, refuse("timeout must be from %s to %s, not %s", formatDuration(MinTimeout), formatDuration(limits.MaxTimeout), req.Timeout)
	}
	out.deadline = now.Add(timeout)
	if len(req.ResumeNote) > MaxResumeNote {
		return nil, refuse("resume_note is %d bytes; at most %d", len(req.ResumeNote), MaxResumeNote)
	}
	out.resumeNote = req.ResumeNote
	title := strings.TrimSpace(req.Title)
	if utf8.RuneCountInString(title) > MaxTitle {
		return nil, refuse("title is longer than %d characters", MaxTitle)
	}
	switch n := len(req.Conditions); {
	case n == 0:
		return nil, refuse("conditions must name at least one condition")
	case n > limits.MaxConditions:
		return nil, refuse("a wait takes at most %d conditions, not %d", limits.MaxConditions, n)
	}
	for i, c := range req.Conditions {
		leaf, err := parseCondition(c, now, out.deadline, limits.MaxTimeout)
		if err != nil {
			return nil, refuse("conditions[%d] (%s): %s", i, c.Kind, err.Error())
		}
		out.leaves = append(out.leaves, leaf)
	}
	// Empty: generated once the repositories are resolved, so it names them
	// as GitHub spells them.
	out.title = title
	return out, nil
}

func parseCondition(c Condition, now, deadline time.Time, maxDuration time.Duration) (*reliantv1.WaitCondition, error) {
	kind := strings.ToLower(strings.TrimSpace(c.Kind))
	repo := strings.TrimSpace(c.Repo)
	needRepo := func() error {
		if !repoPattern.MatchString(repo) {
			return fmt.Errorf("repo must be \"owner/name\", not %q", c.Repo)
		}
		return nil
	}
	switch kind {
	case KindGitHubPR:
		if err := needRepo(); err != nil {
			return nil, err
		}
		if c.Number <= 0 || c.Number > math.MaxInt32 {
			return nil, fmt.Errorf("number must be the pull request's number")
		}
		pr := &reliantv1.GitHubPullRequestCondition{Repository: repo, Number: int32(c.Number)}
		switch strings.ToLower(c.Until) {
		case "merged":
			pr.Until = reliantv1.GitHubPullRequestCondition_UNTIL_MERGED
		case "closed":
			pr.Until = reliantv1.GitHubPullRequestCondition_UNTIL_CLOSED
		case "labeled":
			pr.Until = reliantv1.GitHubPullRequestCondition_UNTIL_LABELED
			pr.Label = strings.TrimSpace(c.Label)
			if pr.Label == "" || len(pr.Label) > 100 {
				return nil, fmt.Errorf("until labeled needs label (at most 100 characters)")
			}
		case "review":
			pr.Until = reliantv1.GitHubPullRequestCondition_UNTIL_REVIEW
			switch strings.ToLower(c.ReviewState) {
			case "", "any":
				pr.ReviewState = reliantv1.GitHubPullRequestCondition_REVIEW_STATE_ANY
			case "approved":
				pr.ReviewState = reliantv1.GitHubPullRequestCondition_REVIEW_STATE_APPROVED
			case "changes_requested":
				pr.ReviewState = reliantv1.GitHubPullRequestCondition_REVIEW_STATE_CHANGES_REQUESTED
			default:
				return nil, fmt.Errorf("review_state must be approved, changes_requested or any, not %q", c.ReviewState)
			}
		default:
			return nil, fmt.Errorf("until must be merged, closed, labeled or review, not %q", c.Until)
		}
		return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubPullRequest{GithubPullRequest: pr}}, nil

	case KindGitHubPush:
		if err := needRepo(); err != nil {
			return nil, err
		}
		ref := strings.TrimSpace(c.Ref)
		if !conditions.ValidGlob(ref) {
			return nil, fmt.Errorf("ref must be a glob of at most %d characters with only * and ? as wildcards", conditions.MaxGlobLen)
		}
		prefix := conditions.GlobPrefix(ref)
		if !strings.HasPrefix(prefix, "refs/heads/") && !strings.HasPrefix(prefix, "refs/tags/") {
			return nil, fmt.Errorf("ref must start with refs/heads/ or refs/tags/ before any wildcard (e.g. \"refs/tags/v1.*\"), not %q", c.Ref)
		}
		return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubPush{
			GithubPush: &reliantv1.GitHubPushCondition{Repository: repo, Ref: ref}}}, nil

	case KindGitHubChecks:
		if err := needRepo(); err != nil {
			return nil, err
		}
		ch := &reliantv1.GitHubChecksCondition{Repository: repo}
		sha, err := target("sha", c.SHA, c.PR)
		if err != nil {
			return nil, err
		}
		if sha != "" {
			ch.Target = &reliantv1.GitHubChecksCondition_Sha{Sha: sha}
		} else {
			ch.Target = &reliantv1.GitHubChecksCondition_PullNumber{PullNumber: int32(c.PR)}
		}
		switch strings.ToLower(c.Conclusion) {
		case "", "completed":
			ch.Conclusion = reliantv1.GitHubChecksCondition_CONCLUSION_COMPLETED
		case "success":
			ch.Conclusion = reliantv1.GitHubChecksCondition_CONCLUSION_SUCCESS
		case "failure":
			ch.Conclusion = reliantv1.GitHubChecksCondition_CONCLUSION_FAILURE
		default:
			return nil, fmt.Errorf("conclusion must be success, failure or completed, not %q", c.Conclusion)
		}
		return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubChecks{GithubChecks: ch}}, nil

	case KindGitHubTagContains:
		if err := needRepo(); err != nil {
			return nil, err
		}
		tc := &reliantv1.GitHubTagContainsCondition{Repository: repo, Tag: strings.TrimSpace(c.Tag)}
		if tc.Tag == "" {
			tc.Tag = "*"
		}
		if !conditions.ValidGlob(tc.Tag) {
			return nil, fmt.Errorf("tag must be a glob of at most %d characters with only * and ? as wildcards", conditions.MaxGlobLen)
		}
		commit, err := target("commit", c.Commit, c.PR)
		if err != nil {
			return nil, err
		}
		if commit != "" {
			tc.Target = &reliantv1.GitHubTagContainsCondition_Commit{Commit: commit}
		} else {
			tc.Target = &reliantv1.GitHubTagContainsCondition_PullNumber{PullNumber: int32(c.PR)}
		}
		return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubTagContains{GithubTagContains: tc}}, nil

	case KindReleaseContains:
		if err := needRepo(); err != nil {
			return nil, err
		}
		rc := &reliantv1.ReleaseContainsCondition{Repository: repo, App: strings.TrimSpace(c.App),
			Env: strings.TrimSpace(c.Env), Component: strings.TrimSpace(c.Component)}
		if !namePattern.MatchString(rc.App) {
			return nil, fmt.Errorf("app must be the forge project's name (forge.yaml name), not %q", c.App)
		}
		if !namePattern.MatchString(rc.Env) {
			return nil, fmt.Errorf("env must be the environment's name (e.g. \"prod\"), not %q", c.Env)
		}
		if rc.Component != "" && !namePattern.MatchString(rc.Component) {
			return nil, fmt.Errorf("component must be head, forge or a release artifact's name (e.g. \"reliant-web\"), not %q", c.Component)
		}
		commit, err := target("commit", c.Commit, c.PR)
		if err != nil {
			return nil, err
		}
		if commit != "" {
			rc.Target = &reliantv1.ReleaseContainsCondition_Commit{Commit: commit}
		} else {
			rc.Target = &reliantv1.ReleaseContainsCondition_PullNumber{PullNumber: int32(c.PR)}
		}
		return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_ReleaseContains{ReleaseContains: rc}}, nil

	case KindTimeAt:
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(c.At))
		if err != nil {
			return nil, fmt.Errorf("at must be an RFC 3339 time (e.g. \"2026-12-18T09:00:00Z\"), not %q", c.At)
		}
		return timeAt(at, deadline)

	case KindTimeAfter:
		d, err := parseDuration(c.Duration)
		if err != nil || d <= 0 || d > maxDuration {
			return nil, fmt.Errorf("duration must be a positive duration of at most %s (e.g. \"30m\", \"6h\", \"2d\"), not %q", formatDuration(maxDuration), c.Duration)
		}
		return timeAt(now.Add(d), deadline)

	case "":
		return nil, fmt.Errorf("kind is required")
	default:
		return nil, fmt.Errorf("unknown kind; use github.pr, github.push, github.checks, github.tag_contains, release.contains, time.at or time.after")
	}
}

// target reads a sha-or-pull-request pair: exactly one must be set.
func target(name, sha string, pr int) (string, error) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	switch {
	case sha != "" && pr != 0:
		return "", fmt.Errorf("set %s or pr, not both", name)
	case sha != "":
		if !shaPattern.MatchString(sha) {
			return "", fmt.Errorf("%s must be a commit sha (7 to 40 hex characters), not %q", name, sha)
		}
		return sha, nil
	case pr > 0 && pr <= math.MaxInt32:
		return "", nil
	default:
		return "", fmt.Errorf("set %s (a commit sha) or pr (a pull request number)", name)
	}
}

func timeAt(at, deadline time.Time) (*reliantv1.WaitCondition, error) {
	if at.After(deadline) {
		return nil, fmt.Errorf("%s is after the wait's deadline %s; raise timeout to cover it", at.UTC().Format(time.RFC3339), deadline.UTC().Format(time.RFC3339))
	}
	return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_TimeAt{
		TimeAt: &reliantv1.TimeAtCondition{At: timestamppb.New(at.UTC())}}}, nil
}

// parseDuration reads a Go duration, optionally led by whole days: "90m",
// "6h", "3d", "1d12h".
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	var days time.Duration
	if m := daysPrefix.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n > 3650 {
			return 0, fmt.Errorf("invalid days in %q", s)
		}
		days = time.Duration(n) * 24 * time.Hour
		if s = m[2]; s == "" {
			return days, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	return days + d, nil
}

// formatDuration writes d as parseDuration reads it, in days when whole.
func formatDuration(d time.Duration) string {
	if day := 24 * time.Hour; d >= day && d%day == 0 {
		return strconv.Itoa(int(d/day)) + "d"
	}
	return d.String()
}

// repositories lists the distinct repositories the leaves name, in order.
func repositories(leaves []*reliantv1.WaitCondition) []string {
	var out []string
	for _, l := range leaves {
		if r := leafRepository(l); r != "" && !containsFold(out, r) {
			out = append(out, r)
		}
	}
	return out
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

func leafRepository(l *reliantv1.WaitCondition) string {
	switch k := l.GetKind().(type) {
	case *reliantv1.WaitCondition_GithubPullRequest:
		return k.GithubPullRequest.GetRepository()
	case *reliantv1.WaitCondition_GithubPush:
		return k.GithubPush.GetRepository()
	case *reliantv1.WaitCondition_GithubChecks:
		return k.GithubChecks.GetRepository()
	case *reliantv1.WaitCondition_GithubTagContains:
		return k.GithubTagContains.GetRepository()
	case *reliantv1.WaitCondition_ReleaseContains:
		return k.ReleaseContains.GetRepository()
	}
	return ""
}

// setRepository records a leaf's resolved repository: GitHub's spelling of
// its name and its id.
func setRepository(l *reliantv1.WaitCondition, repo conditions.Repo) {
	id := strconv.FormatInt(repo.ID, 10)
	switch k := l.GetKind().(type) {
	case *reliantv1.WaitCondition_GithubPullRequest:
		k.GithubPullRequest.Repository, k.GithubPullRequest.RepositoryId = repo.FullName, id
	case *reliantv1.WaitCondition_GithubPush:
		k.GithubPush.Repository, k.GithubPush.RepositoryId = repo.FullName, id
	case *reliantv1.WaitCondition_GithubChecks:
		k.GithubChecks.Repository, k.GithubChecks.RepositoryId = repo.FullName, id
	case *reliantv1.WaitCondition_GithubTagContains:
		k.GithubTagContains.Repository, k.GithubTagContains.RepositoryId = repo.FullName, id
	case *reliantv1.WaitCondition_ReleaseContains:
		k.ReleaseContains.Repository, k.ReleaseContains.RepositoryId = repo.FullName, id
	}
}

// watches are the event routing keys of the leaves: per repository, the
// event families that can change a leaf. An event only makes the wait due;
// the leaf's read decides.
func watches(leaves []*reliantv1.WaitCondition) []core.WaitWatch {
	var out []core.WaitWatch
	add := func(repoID string, families ...string) {
		for _, f := range families {
			w := core.WaitWatch{Provider: "github", Resource: repoID, Family: f}
			if repoID != "" && !containsWatch(out, w) {
				out = append(out, w)
			}
		}
	}
	for _, l := range leaves {
		switch k := l.GetKind().(type) {
		case *reliantv1.WaitCondition_GithubPullRequest:
			if k.GithubPullRequest.GetUntil() == reliantv1.GitHubPullRequestCondition_UNTIL_REVIEW {
				add(k.GithubPullRequest.GetRepositoryId(), "pull_request_review")
			} else {
				add(k.GithubPullRequest.GetRepositoryId(), "pull_request")
			}
		case *reliantv1.WaitCondition_GithubPush:
			add(k.GithubPush.GetRepositoryId(), "push")
		case *reliantv1.WaitCondition_GithubChecks:
			add(k.GithubChecks.GetRepositoryId(), "check_suite")
			if k.GithubChecks.GetPullNumber() > 0 {
				// A new head moves what is checked.
				add(k.GithubChecks.GetRepositoryId(), "pull_request")
			}
		case *reliantv1.WaitCondition_GithubTagContains:
			add(k.GithubTagContains.GetRepositoryId(), "push")
			if k.GithubTagContains.GetPullNumber() > 0 {
				// The merge gives the commit.
				add(k.GithubTagContains.GetRepositoryId(), "pull_request")
			}
		}
	}
	return out
}

func containsWatch(list []core.WaitWatch, w core.WaitWatch) bool {
	for _, v := range list {
		if v == w {
			return true
		}
	}
	return false
}

// generateTitle labels a wait by its first condition.
func generateTitle(leaves []*reliantv1.WaitCondition) string {
	if len(leaves) == 0 {
		return "Wait"
	}
	t := describe(leaves[0])
	if n := len(leaves) - 1; n > 0 {
		t += fmt.Sprintf(" (+%d more)", n)
	}
	if utf8.RuneCountInString(t) > MaxTitle {
		r := []rune(t)
		t = string(r[:MaxTitle-1]) + "…"
	}
	return t
}

// describe says a condition in a few words.
func describe(l *reliantv1.WaitCondition) string {
	switch k := l.GetKind().(type) {
	case *reliantv1.WaitCondition_GithubPullRequest:
		c := k.GithubPullRequest
		ref := fmt.Sprintf("PR %s#%d", c.GetRepository(), c.GetNumber())
		switch c.GetUntil() {
		case reliantv1.GitHubPullRequestCondition_UNTIL_MERGED:
			return ref + " merged"
		case reliantv1.GitHubPullRequestCondition_UNTIL_CLOSED:
			return ref + " closed"
		case reliantv1.GitHubPullRequestCondition_UNTIL_LABELED:
			return ref + " labeled " + c.GetLabel()
		default:
			switch c.GetReviewState() {
			case reliantv1.GitHubPullRequestCondition_REVIEW_STATE_APPROVED:
				return ref + " approved"
			case reliantv1.GitHubPullRequestCondition_REVIEW_STATE_CHANGES_REQUESTED:
				return ref + " changes requested"
			}
			return ref + " reviewed"
		}
	case *reliantv1.WaitCondition_GithubPush:
		return fmt.Sprintf("push to %s in %s", k.GithubPush.GetRef(), k.GithubPush.GetRepository())
	case *reliantv1.WaitCondition_GithubChecks:
		c := k.GithubChecks
		on := shortSHA(c.GetSha())
		if c.GetPullNumber() > 0 {
			on = fmt.Sprintf("#%d", c.GetPullNumber())
		}
		verb := "completed"
		switch c.GetConclusion() {
		case reliantv1.GitHubChecksCondition_CONCLUSION_SUCCESS:
			verb = "passed"
		case reliantv1.GitHubChecksCondition_CONCLUSION_FAILURE:
			verb = "failed"
		}
		return fmt.Sprintf("checks on %s %s %s", c.GetRepository(), on, verb)
	case *reliantv1.WaitCondition_GithubTagContains:
		c := k.GithubTagContains
		what := shortSHA(c.GetCommit())
		if c.GetPullNumber() > 0 {
			what = fmt.Sprintf("#%d", c.GetPullNumber())
		}
		return fmt.Sprintf("%s %s in a %s tag", c.GetRepository(), what, c.GetTag())
	case *reliantv1.WaitCondition_ReleaseContains:
		c := k.ReleaseContains
		what := shortSHA(c.GetCommit())
		if c.GetPullNumber() > 0 {
			what = fmt.Sprintf("#%d", c.GetPullNumber())
		}
		return fmt.Sprintf("%s %s released to %s %s", c.GetRepository(), what, c.GetApp(), c.GetEnv())
	case *reliantv1.WaitCondition_TimeAt:
		return "until " + k.TimeAt.GetAt().AsTime().UTC().Format("2006-01-02 15:04Z")
	}
	return "Wait"
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
