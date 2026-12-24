// Copyright (c) 2025 Reliant Labs

// Package ghread is the waits' read-only port onto GitHub's REST API: the
// conditions.GitHubReader a wait's conditions are evaluated through.
//
// forge:outbound-io
//
// Every call is a GET made as the wait's owner, with their own GitHub App
// user token from a ghaccess.TokenSource, so a wait sees exactly what its
// owner could see in GitHub. There is no write path in this package, and
// internal/architecture's waits read-only guard keeps it that way.
//
//	GET /repos/{owner}/{name}                              GetRepo
//	GET /repositories/{id}/pulls/{n}                       GetPull
//	GET /repositories/{id}/pulls/{n}/reviews               ListReviews
//	GET /repositories/{id}/commits/{sha}/check-suites      ListCheckSuites
//	GET /repositories/{id}/git/matching-refs/{prefix}      MatchingRefs
//	GET /repositories/{id}/compare/{base}...{head}         Compare
//
// Repositories are addressed by id after GetRepo, so a rename never breaks a
// wait. Compare reads the comparison's second page of one commit each: GitHub
// lists the changed files on the first page only, and the status is on
// every page, so no file content reaches the server (the server roles touch
// no repository contents).
//
// Reads are conditional: a caller's ETag is sent as If-None-Match, and a 304
// (free against GitHub's primary rate limit) comes back as NotModified. Reads
// made under one WithScan context are coalesced: thirty waits on one pull
// request cost one call per scan.
//
// Errors map onto the port's: 403/404/410 is conditions.ErrNoAccess; a
// missing, revoked or rejected connection is conditions.ErrNeedsReconnect
// (also unwrapping to the ghaccess sentinel); a rate limit is a
// *ghport.RateLimitError; a 5xx or transport failure a *ghport.TransientError.
// No error carries the token or a response body beyond GitHub's short
// message.
//
// Built by the worker for the waits scanner and by the wait registration
// service, over the TokenSource internal/app selects for GitHub access (the
// control-plane delegated token when hosted, a saved connection when
// self-hosted); not a node compose.go constructs from Deps.
//
//forge:provided
package ghread

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/mergequeue/ghport"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

const (
	// DefaultAPIBaseURL is GitHub's REST API.
	DefaultAPIBaseURL = "https://api.github.com"

	apiVersion = "2022-11-28"
	userAgent  = "reliant-waits"

	perPage = 100
	// maxPages bounds one listing: 3,000 reviews or check suites. A longer
	// one is an error, never a silently partial set a condition could be
	// wrongly decided on.
	maxPages = 30
	// maxBody bounds one response.
	maxBody = 8 << 20
)

// Options configure a Reader.
type Options struct {
	// APIBaseURL overrides GitHub's API (tests, GitHub Enterprise). Empty is
	// DefaultAPIBaseURL.
	APIBaseURL string
	// HTTPClient performs the calls. nil is an SSRF-guarded traced client
	// with a 30s timeout.
	HTTPClient *http.Client
}

// Reader is the conditions.GitHubReader over GitHub's REST API. It is safe
// for concurrent use.
//
//forge:contract
type Reader struct {
	tokens ghaccess.TokenSource
	base   *url.URL
	client *http.Client
	now    func() time.Time
}

var _ conditions.GitHubReader = (*Reader)(nil)

// New builds a Reader that reads as each call's owner, with tokens.
func New(tokens ghaccess.TokenSource, opts Options) (*Reader, error) {
	raw := strings.TrimSuffix(strings.TrimSpace(opts.APIBaseURL), "/")
	if raw == "" {
		raw = DefaultAPIBaseURL
	}
	base, err := url.Parse(raw)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, fmt.Errorf("ghread: invalid API base URL %q", raw)
	}
	client := opts.HTTPClient
	if client == nil {
		client = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 30 * time.Second, Base: netguard.New().Transport()})
	}
	return &Reader{tokens: tokens, base: base, client: client, now: time.Now}, nil
}

// fullNamePattern is a repository's "owner/name".
var fullNamePattern = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)

// GetRepo implements conditions.GitHubReader.
func (r *Reader) GetRepo(ctx context.Context, ownerUserID, fullName string) (conditions.Repo, error) {
	owner, name, _ := strings.Cut(fullName, "/")
	if !fullNamePattern.MatchString(fullName) || dotSegment(owner) || dotSegment(name) {
		return conditions.Repo{}, fmt.Errorf("ghread: %q is not a repository's owner/name", fullName)
	}
	a, err := r.get(ctx, ownerUserID, request{segments: []string{"repos", owner, name}, what: "repository " + fullName})
	if err != nil {
		return conditions.Repo{}, err
	}
	var body struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	}
	if err := a.decode(&body); err != nil {
		return conditions.Repo{}, err
	}
	if body.ID == 0 {
		return conditions.Repo{}, fmt.Errorf("ghread: GitHub returned no id for %s", fullName)
	}
	return conditions.Repo{ID: body.ID, FullName: body.FullName}, nil
}

// GetPull implements conditions.GitHubReader.
func (r *Reader) GetPull(ctx context.Context, ownerUserID string, repoID int64, number int, etag string) (conditions.Pull, conditions.Meta, error) {
	if err := validIDs(repoID, number); err != nil {
		return conditions.Pull{}, conditions.Meta{}, err
	}
	a, err := r.get(ctx, ownerUserID, request{
		segments: []string{"repositories", id(repoID), "pulls", strconv.Itoa(number)},
		etag:     etag,
		what:     fmt.Sprintf("pull request #%d", number),
	})
	if err != nil || a.notModified {
		return conditions.Pull{}, a.meta(), err
	}
	var body struct {
		Number         int        `json:"number"`
		State          string     `json:"state"`
		Merged         bool       `json:"merged"`
		MergeCommitSHA string     `json:"merge_commit_sha"`
		ClosedAt       *time.Time `json:"closed_at"`
		MergedAt       *time.Time `json:"merged_at"`
		Head           struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := a.decode(&body); err != nil {
		return conditions.Pull{}, conditions.Meta{}, err
	}
	out := conditions.Pull{
		Number:         body.Number,
		State:          body.State,
		Merged:         body.Merged,
		MergeCommitSHA: body.MergeCommitSHA,
		HeadSHA:        body.Head.SHA,
		ClosedAt:       deref(body.ClosedAt),
		MergedAt:       deref(body.MergedAt),
	}
	for _, l := range body.Labels {
		out.Labels = append(out.Labels, l.Name)
	}
	return out, a.meta(), nil
}

// ListReviews implements conditions.GitHubReader.
func (r *Reader) ListReviews(ctx context.Context, ownerUserID string, repoID int64, number int, etag string) ([]conditions.Review, conditions.Meta, error) {
	if err := validIDs(repoID, number); err != nil {
		return nil, conditions.Meta{}, err
	}
	a, err := r.get(ctx, ownerUserID, request{
		segments: []string{"repositories", id(repoID), "pulls", strconv.Itoa(number), "reviews"},
		etag:     etag,
		paged:    true,
		what:     fmt.Sprintf("reviews of pull request #%d", number),
	})
	if err != nil || a.notModified {
		return nil, a.meta(), err
	}
	var out []conditions.Review
	for _, raw := range a.pages {
		var page []struct {
			ID   int64 `json:"id"`
			User *struct {
				Login string `json:"login"`
			} `json:"user"`
			State       string     `json:"state"`
			SubmittedAt *time.Time `json:"submitted_at"`
			CommitID    string     `json:"commit_id"`
		}
		if err := decode(raw, &page, a.path); err != nil {
			return nil, conditions.Meta{}, err
		}
		for _, rv := range page {
			review := conditions.Review{ID: rv.ID, State: rv.State, SubmittedAt: deref(rv.SubmittedAt), CommitID: rv.CommitID}
			if rv.User != nil {
				review.Reviewer = rv.User.Login
			}
			out = append(out, review)
		}
	}
	return out, a.meta(), nil
}

// ListCheckSuites implements conditions.GitHubReader.
func (r *Reader) ListCheckSuites(ctx context.Context, ownerUserID string, repoID int64, sha, etag string) ([]conditions.CheckSuite, conditions.Meta, error) {
	if err := validRepo(repoID); err != nil {
		return nil, conditions.Meta{}, err
	}
	if strings.TrimSpace(sha) == "" || dotSegment(sha) {
		return nil, conditions.Meta{}, errors.New("ghread: a commit sha is required")
	}
	a, err := r.get(ctx, ownerUserID, request{
		segments:  []string{"repositories", id(repoID), "commits", sha, "check-suites"},
		etag:      etag,
		paged:     true,
		listField: "check_suites",
		what:      "check suites of " + sha,
	})
	if err != nil || a.notModified {
		return nil, a.meta(), err
	}
	var out []conditions.CheckSuite
	for _, raw := range a.pages {
		var page struct {
			CheckSuites []struct {
				ID  int64 `json:"id"`
				App *struct {
					Slug string `json:"slug"`
				} `json:"app"`
				HeadSHA              string `json:"head_sha"`
				Status               string `json:"status"`
				Conclusion           string `json:"conclusion"`
				LatestCheckRunsCount int    `json:"latest_check_runs_count"`
			} `json:"check_suites"`
		}
		if err := decode(raw, &page, a.path); err != nil {
			return nil, conditions.Meta{}, err
		}
		for _, cs := range page.CheckSuites {
			suite := conditions.CheckSuite{ID: cs.ID, HeadSHA: cs.HeadSHA, Status: cs.Status, Conclusion: cs.Conclusion, LatestCheckRuns: cs.LatestCheckRunsCount}
			if cs.App != nil {
				suite.App = cs.App.Slug
			}
			out = append(out, suite)
		}
	}
	return out, a.meta(), nil
}

// MatchingRefs implements conditions.GitHubReader.
func (r *Reader) MatchingRefs(ctx context.Context, ownerUserID string, repoID int64, prefix, etag string) ([]conditions.Ref, conditions.Meta, error) {
	if err := validRepo(repoID); err != nil {
		return nil, conditions.Meta{}, err
	}
	prefix = strings.TrimPrefix(strings.TrimSpace(prefix), "refs/")
	if prefix == "" {
		return nil, conditions.Meta{}, errors.New("ghread: a ref prefix (tags/…, heads/…) is required")
	}
	segments := []string{"repositories", id(repoID), "git", "matching-refs"}
	for _, s := range strings.Split(prefix, "/") {
		if dotSegment(s) {
			return nil, conditions.Meta{}, fmt.Errorf("ghread: invalid ref prefix %q", prefix)
		}
		segments = append(segments, s)
	}
	a, err := r.get(ctx, ownerUserID, request{segments: segments, etag: etag, paged: true, what: "refs/" + prefix})
	if err != nil || a.notModified {
		return nil, a.meta(), err
	}
	var out []conditions.Ref
	for _, raw := range a.pages {
		var page []struct {
			Ref    string `json:"ref"`
			Object struct {
				SHA string `json:"sha"`
			} `json:"object"`
		}
		if err := decode(raw, &page, a.path); err != nil {
			return nil, conditions.Meta{}, err
		}
		for _, ref := range page {
			out = append(out, conditions.Ref{Ref: ref.Ref, SHA: ref.Object.SHA})
		}
	}
	return out, a.meta(), nil
}

// Compare implements conditions.GitHubReader.
func (r *Reader) Compare(ctx context.Context, ownerUserID string, repoID int64, base, head string) (conditions.CompareStatus, error) {
	if err := validRepo(repoID); err != nil {
		return "", err
	}
	if strings.TrimSpace(base) == "" || strings.TrimSpace(head) == "" || strings.Contains(base+head, "...") {
		return "", fmt.Errorf("ghread: invalid comparison %q...%q", base, head)
	}
	// Page 2 of one commit per page: the changed files (with their patches)
	// are listed on page 1 only, and the status is on every page.
	a, err := r.get(ctx, ownerUserID, request{
		segments: []string{"repositories", id(repoID), "compare", base + "..." + head},
		query:    url.Values{"per_page": {"1"}, "page": {"2"}},
		what:     "comparison " + base + "..." + head,
	})
	if err != nil {
		return "", err
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := a.decode(&body); err != nil {
		return "", err
	}
	switch s := conditions.CompareStatus(body.Status); s {
	case conditions.CompareIdentical, conditions.CompareAhead, conditions.CompareBehind, conditions.CompareDiverged:
		return s, nil
	default:
		return "", fmt.Errorf("ghread: GitHub returned an unknown comparison status %q", body.Status)
	}
}

// ---- requests ----

// request is one read: the path's segments (each escaped), its query, the
// ETag to revalidate, and whether to follow the listing's pages.
type request struct {
	segments []string
	query    url.Values
	etag     string
	paged    bool
	// listField is the field of a paged listing's body that holds its
	// items; empty when the body is the array itself.
	listField string
	// what names the object in an error.
	what string
}

<<<<<<< HEAD
=======
// kind names the read for the polls metric: a fixed vocabulary, never an
// id or a name from the path.
func (req request) kind() string {
	seg := req.segments
	switch {
	case len(seg) > 0 && seg[0] == "repos":
		return "repo"
	case len(seg) >= 5 && seg[2] == "pulls" && seg[4] == "reviews":
		return "reviews"
	case len(seg) >= 4 && seg[2] == "pulls":
		return "pull"
	case len(seg) >= 5 && seg[2] == "commits":
		return "check_suites"
	case len(seg) >= 4 && seg[2] == "git":
		return "refs"
	case len(seg) >= 3 && seg[2] == "compare":
		return "compare"
	}
	return "other"
}

// statusClass is a failed answer's status for the polls metric.
func statusClass(status int, err error) string {
	switch {
	case errors.Is(err, ghport.ErrRateLimited):
		return "ratelimited"
	case status >= 500:
		return "5xx"
	default:
		return "4xx"
	}
}

>>>>>>> refs/remotes/origin/main
// answer is a read's outcome: the body of every page, or a 304.
type answer struct {
	pages       [][]byte
	etag        string
	notModified bool
	path        string
}

func (a answer) meta() conditions.Meta {
	return conditions.Meta{ETag: a.etag, NotModified: a.notModified}
}

// as is the answer a caller holding etag gets from a cached full answer.
func (a answer) as(etag string) answer {
	if etag != "" && etag == a.etag {
		return answer{etag: etag, notModified: true, path: a.path}
	}
	return a
}

func (a answer) decode(out any) error {
	if len(a.pages) != 1 {
		return fmt.Errorf("ghread: %s: expected one response, got %d", a.path, len(a.pages))
	}
	return decode(a.pages[0], out, a.path)
}

func decode(raw []byte, out any, path string) error {
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("ghread: decoding %s: %w", path, err)
	}
	return nil
}

// target is the request's first URL.
func (r *Reader) target(req request) *url.URL {
	escaped := make([]string, len(req.segments))
	for i, s := range req.segments {
		escaped[i] = url.PathEscape(s)
	}
	u := *r.base
	u.Path = strings.TrimSuffix(r.base.Path, "/") + "/" + strings.Join(req.segments, "/")
	u.RawPath = strings.TrimSuffix(r.base.EscapedPath(), "/") + "/" + strings.Join(escaped, "/")
	q := url.Values{}
	for k, v := range req.query {
		q[k] = v
	}
	if req.paged {
		q.Set("per_page", strconv.Itoa(perPage))
	}
	u.RawQuery = q.Encode()
	return &u
}

// fetch performs one read as owner: every page of a listing, or a 304.
func (r *Reader) fetch(ctx context.Context, token string, req request) (answer, error) {
	next := r.target(req)
	out := answer{path: next.Path}
	for page := 1; next != nil; page++ {
		if page > maxPages {
			return answer{}, fmt.Errorf("ghread: %s lists more than %d pages", out.path, maxPages)
		}
		etag := ""
		if page == 1 {
			etag = req.etag
		}
		resp, body, err := r.do(ctx, token, next, etag)
		if err != nil {
<<<<<<< HEAD
			return answer{}, err
		}
		if page == 1 && resp.StatusCode == http.StatusNotModified && etag != "" {
			return answer{etag: etag, notModified: true, path: out.path}, nil
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return answer{}, r.mapStatus(resp, body, req.what)
		}
=======
			observability.WaitPolls.WithLabelValues(req.kind(), "error").Inc()
			return answer{}, err
		}
		if page == 1 && resp.StatusCode == http.StatusNotModified && etag != "" {
			observability.WaitPolls.WithLabelValues(req.kind(), "304").Inc()
			return answer{etag: etag, notModified: true, path: out.path}, nil
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			err := r.mapStatus(resp, body, req.what)
			observability.WaitPolls.WithLabelValues(req.kind(), statusClass(resp.StatusCode, err)).Inc()
			return answer{}, err
		}
		observability.WaitPolls.WithLabelValues(req.kind(), "200").Inc()
>>>>>>> refs/remotes/origin/main
		if page == 1 {
			out.etag = resp.Header.Get("ETag")
		}
		out.pages = append(out.pages, body)
		next = nil
		if req.paged {
			if next, err = r.nextPage(resp.Header.Get("Link")); err != nil {
				return answer{}, err
			}
		}
	}
<<<<<<< HEAD
	if len(out.pages) > 1 {
		// Page 1's ETag does not change when a later page does (a new
		// review lands on the last), so a listing of several pages is never
		// revalidated: it is read whole every time.
=======
	if req.paged && (len(out.pages) > 1 || fullPage(out.pages[0], req.listField)) {
		// Page 1's ETag does not change when a later page does (a new
		// review lands on the last), so a listing of several pages is never
		// revalidated: it is read whole every time. Nor is a listing that
		// fills page 1 exactly: its next item lands on a page 2 that does
		// not exist yet, and page 1 would answer 304 without it.
>>>>>>> refs/remotes/origin/main
		out.etag = ""
	}
	return out, nil
}

<<<<<<< HEAD
=======
// fullPage reports whether a listing's page holds perPage items or more. A
// page it cannot count is treated as full: never revalidated, always read.
func fullPage(raw []byte, field string) bool {
	if field != "" {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return true
		}
		raw = obj[field]
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return true
	}
	return len(items) >= perPage
}

>>>>>>> refs/remotes/origin/main
// do sends one GET. Errors never carry the token.
func (r *Reader) do(ctx context.Context, token string, target *url.URL, etag string) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("ghread: building the request for %s: %w", target.Path, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+token)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, &ghport.TransientError{Status: 0, Message: "GET " + target.Path + ": " + errText(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, nil, &ghport.TransientError{Status: resp.StatusCode, Message: "reading " + target.Path + ": " + err.Error()}
	}
	if len(body) > maxBody {
		return nil, nil, fmt.Errorf("ghread: %s response exceeds %d bytes", target.Path, maxBody)
	}
	return resp, body, nil
}

// nextPage is the Link header's rel="next", which must stay on the API host:
// the token is never sent anywhere else.
func (r *Reader) nextPage(link string) (*url.URL, error) {
	for _, part := range strings.Split(link, ",") {
		segs := strings.Split(part, ";")
		if len(segs) < 2 {
			continue
		}
		isNext := false
		for _, p := range segs[1:] {
			if strings.TrimSpace(p) == `rel="next"` {
				isNext = true
			}
		}
		if !isNext {
			continue
		}
		raw := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(segs[0]), "<"), ">")
		next, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("ghread: invalid next-page link: %w", err)
		}
		if next.Scheme != r.base.Scheme || next.Host != r.base.Host {
			return nil, fmt.Errorf("ghread: next-page link leaves %s", r.base.Host)
		}
		return next, nil
	}
	return nil, nil
}

// statusError is a GitHub answer none of the port's errors describes.
type statusError struct {
	status  int
	what    string
	message string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("ghread: GitHub answered %d for %s: %s", e.status, e.what, e.message)
}

// mapStatus turns a non-2xx answer into the port's errors.
func (r *Reader) mapStatus(resp *http.Response, raw []byte, what string) error {
	var body struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &body)
	msg := body.Message
	if len(msg) > 300 {
		msg = msg[:300]
	}
	if limited := ghport.RateLimitFromResponse(resp.StatusCode, resp.Header, msg, r.now()); limited != nil {
		return limited
	}
	switch status := resp.StatusCode; {
	case status == http.StatusUnauthorized:
		return fmt.Errorf("%w: GitHub rejected the token reading %s: %w", conditions.ErrNeedsReconnect, what, ghaccess.ErrTokenRejected)
	case status == http.StatusForbidden || status == http.StatusNotFound || status == http.StatusGone:
		return fmt.Errorf("%w: GitHub answered %d for %s", conditions.ErrNoAccess, status, what)
	case status >= 500:
		return &ghport.TransientError{Status: status, Message: msg}
	default:
		return &statusError{status: status, what: what, message: msg}
	}
}

// token is owner's GitHub App user token.
func (r *Reader) token(ctx context.Context, owner string) (string, error) {
	if strings.TrimSpace(owner) == "" {
		return "", errors.New("ghread: every read is made as a user; none was given")
	}
	if r.tokens == nil {
		return "", errors.New("ghread: no GitHub token source configured")
	}
	tok, err := r.tokens.Token(ctx, owner)
	switch {
	case ghaccess.IsPermanent(err):
		return "", fmt.Errorf("%w: %w", conditions.ErrNeedsReconnect, err)
	case err != nil:
		return "", fmt.Errorf("ghread: GitHub token: %w", err)
	case tok == "":
		return "", fmt.Errorf("%w: %w", conditions.ErrNeedsReconnect, ghaccess.ErrNotConnected)
	}
	return tok, nil
}

func validRepo(repoID int64) error {
	if repoID <= 0 {
		return fmt.Errorf("ghread: invalid repository id %d", repoID)
	}
	return nil
}

func validIDs(repoID int64, number int) error {
	if err := validRepo(repoID); err != nil {
		return err
	}
	if number <= 0 {
		return fmt.Errorf("ghread: invalid pull request number %d", number)
	}
	return nil
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

// dotSegment is a path segment a URL resolves away.
func dotSegment(s string) bool { return s == "." || s == ".." }

func deref(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func errText(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}
