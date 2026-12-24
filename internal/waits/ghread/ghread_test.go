// Copyright (c) 2025 Reliant Labs

package ghread

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
<<<<<<< HEAD
=======
	"strings"
>>>>>>> refs/remotes/origin/main
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/mergequeue/ghport"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

// fakeGitHub is GitHub's REST API for one test: routes by escaped path, and
// fails the test on anything but a GET or a request without the owner's
// token.
type fakeGitHub struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	routes map[string]http.HandlerFunc
	hits   map[string]int
	token  string
}

func newFake(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{t: t, routes: map[string]http.HandlerFunc{}, hits: map[string]int{}, token: "tok-alice"}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: the reader may only GET", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+f.token {
			t.Errorf("%s: Authorization = %q, want the owner's token", r.URL.Path, got)
		}
		path := r.URL.EscapedPath()
		f.mu.Lock()
		f.hits[path]++
		h := f.routes[path]
		f.mu.Unlock()
		if h == nil {
			t.Errorf("unexpected request %s", r.URL.String())
			w.WriteHeader(http.StatusNotFound)
			return
		}
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) handle(path string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[path] = h
}

func (f *fakeGitHub) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

// json answers body with etag, or 304 when the request already holds it.
func jsonWithETag(etag, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if etag != "" && r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

type fakeTokens struct {
	calls atomic.Int32
	token string
	err   error
}

func (f *fakeTokens) Token(_ context.Context, userID string) (string, error) {
	f.calls.Add(1)
	if userID != "alice" {
		return "", fmt.Errorf("unexpected owner %q", userID)
	}
	return f.token, f.err
}

func newReader(t *testing.T, f *fakeGitHub, tokens ghaccess.TokenSource) *Reader {
	t.Helper()
	r, err := New(tokens, Options{APIBaseURL: f.srv.URL, HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const pullBody = `{"number":7,"state":"closed","merged":true,"merge_commit_sha":"m3rg3",
	"merged_at":"2026-12-17T10:02:00Z","closed_at":"2026-12-17T10:02:00Z",
	"head":{"sha":"h3ad"},"labels":[{"name":"release:asap"},{"name":"bug"}],"body":"never read"}`

func TestGetRepoResolvesTheID(t *testing.T) {
	f := newFake(t)
	f.handle("/repos/reliant-labs/reliant", jsonWithETag("", `{"id":42,"full_name":"reliant-labs/reliant"}`))
	r := newReader(t, f, &fakeTokens{token: f.token})

	repo, err := r.GetRepo(context.Background(), "alice", "reliant-labs/reliant")
	if err != nil {
		t.Fatal(err)
	}
	if repo != (conditions.Repo{ID: 42, FullName: "reliant-labs/reliant"}) {
		t.Fatalf("GetRepo = %+v", repo)
	}
	if _, err := r.GetRepo(context.Background(), "alice", "../etc"); err == nil {
		t.Fatal("GetRepo accepted a name that is not owner/name")
	}
}

func TestGetPullDecodesAndRevalidates(t *testing.T) {
	f := newFake(t)
	var sentETag atomic.Value
	f.handle("/repositories/42/pulls/7", func(w http.ResponseWriter, r *http.Request) {
		sentETag.Store(r.Header.Get("If-None-Match"))
		jsonWithETag(`"e1"`, pullBody)(w, r)
	})
	r := newReader(t, f, &fakeTokens{token: f.token})
	ctx := context.Background()

	pull, meta, err := r.GetPull(ctx, "alice", 42, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	if sentETag.Load() != "" {
		t.Errorf("If-None-Match sent without an ETag: %q", sentETag.Load())
	}
	merged := time.Date(2026, 12, 17, 10, 2, 0, 0, time.UTC)
	if !pull.Merged || pull.State != "closed" || pull.MergeCommitSHA != "m3rg3" || pull.HeadSHA != "h3ad" ||
		!pull.MergedAt.Equal(merged) || len(pull.Labels) != 2 || pull.Labels[0] != "release:asap" {
		t.Fatalf("GetPull = %+v", pull)
	}
	if meta != (conditions.Meta{ETag: `"e1"`}) {
		t.Fatalf("meta = %+v", meta)
	}

	// The 304 path: the caller's ETag is sent and the answer is "unchanged".
	pull, meta, err = r.GetPull(ctx, "alice", 42, 7, `"e1"`)
	if err != nil {
		t.Fatal(err)
	}
	if sentETag.Load() != `"e1"` {
		t.Errorf("If-None-Match = %q, want the caller's ETag", sentETag.Load())
	}
	if !meta.NotModified || meta.ETag != `"e1"` || pull.Number != 0 {
		t.Fatalf("304 gave pull=%+v meta=%+v, want NotModified with a zero value", pull, meta)
	}

	// A stale ETag gets the full answer.
	pull, meta, err = r.GetPull(ctx, "alice", 42, 7, `"e0"`)
	if err != nil || meta.NotModified || pull.Number != 7 || meta.ETag != `"e1"` {
		t.Fatalf("stale ETag: pull=%+v meta=%+v err=%v", pull, meta, err)
	}
}

func TestRateLimitIsTyped(t *testing.T) {
<<<<<<< HEAD
	reset := time.Now().Add(10 * time.Minute).Truncate(time.Second)
=======
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	reset := now.Add(10 * time.Minute)
>>>>>>> refs/remotes/origin/main
	f := newFake(t)
	f.handle("/repositories/42/pulls/7", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
	})
	f.handle("/repositories/42/pulls/8", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	r := newReader(t, f, &fakeTokens{token: f.token})
<<<<<<< HEAD
=======
	r.now = func() time.Time { return now }
>>>>>>> refs/remotes/origin/main

	_, _, err := r.GetPull(context.Background(), "alice", 42, 7, "")
	var rl *ghport.RateLimitError
	if !errors.As(err, &rl) || rl.Secondary || !rl.Reset.Equal(reset) {
		t.Fatalf("primary limit: err = %v (%+v), want a primary RateLimitError until %s", err, rl, reset)
	}
	if !errors.Is(err, ghport.ErrRateLimited) || errors.Is(err, conditions.ErrNoAccess) {
		t.Fatalf("a rate-limited 403 must not read as no access: %v", err)
	}

	_, _, err = r.GetPull(context.Background(), "alice", 42, 8, "")
<<<<<<< HEAD
	if !errors.As(err, &rl) || !rl.Secondary || rl.Reset.IsZero() {
=======
	if !errors.As(err, &rl) || !rl.Secondary || !rl.Reset.Equal(now.Add(time.Minute)) {
>>>>>>> refs/remotes/origin/main
		t.Fatalf("secondary limit: err = %v", err)
	}
}

func TestNotFoundAndForbiddenAreNoAccess(t *testing.T) {
	f := newFake(t)
	f.handle("/repos/acme/secret", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	})
	f.handle("/repositories/42/commits/abc/check-suites", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Resource not accessible by integration"}`))
	})
	r := newReader(t, f, &fakeTokens{token: f.token})

	if _, err := r.GetRepo(context.Background(), "alice", "acme/secret"); !errors.Is(err, conditions.ErrNoAccess) {
		t.Fatalf("404: err = %v, want ErrNoAccess", err)
	}
	if _, _, err := r.ListCheckSuites(context.Background(), "alice", 42, "abc", ""); !errors.Is(err, conditions.ErrNoAccess) {
		t.Fatalf("403: err = %v, want ErrNoAccess", err)
	}
}

func TestReconnectNeededIsDegraded(t *testing.T) {
	f := newFake(t)
	f.handle("/repositories/42/pulls/7", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})

	for _, cause := range []error{ghaccess.ErrNeedsReconnect, ghaccess.ErrNotConnected} {
		r := newReader(t, f, &fakeTokens{err: fmt.Errorf("%w: reconnect GitHub in Settings", cause)})
		_, _, err := r.GetPull(context.Background(), "alice", 42, 7, "")
		if !errors.Is(err, conditions.ErrNeedsReconnect) || !errors.Is(err, cause) {
			t.Fatalf("token %v: err = %v, want ErrNeedsReconnect wrapping it", cause, err)
		}
	}
	if n := f.count("/repositories/42/pulls/7"); n != 0 {
		t.Fatalf("a read without a token reached GitHub %d times", n)
	}

	// GitHub rejecting the token it was given is the same outcome.
	r := newReader(t, f, &fakeTokens{token: f.token})
	_, _, err := r.GetPull(context.Background(), "alice", 42, 7, "")
	if !errors.Is(err, conditions.ErrNeedsReconnect) || !errors.Is(err, ghaccess.ErrTokenRejected) {
		t.Fatalf("401: err = %v, want ErrNeedsReconnect", err)
	}

	// A token source that is down is transient, not a reconnect.
	r = newReader(t, f, &fakeTokens{err: errors.New("control-plane unreachable")})
	if _, _, err := r.GetPull(context.Background(), "alice", 42, 7, ""); err == nil || errors.Is(err, conditions.ErrNeedsReconnect) {
		t.Fatalf("transient token failure: err = %v", err)
	}
}

func TestServerErrorIsTransient(t *testing.T) {
	f := newFake(t)
	f.handle("/repositories/42/pulls/7", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	r := newReader(t, f, &fakeTokens{token: f.token})
	_, _, err := r.GetPull(context.Background(), "alice", 42, 7, "")
	var te *ghport.TransientError
	if !errors.As(err, &te) || te.Status != http.StatusBadGateway {
		t.Fatalf("err = %v, want a TransientError 502", err)
	}
}

func TestListReviewsFollowsPages(t *testing.T) {
	f := newFake(t)
	f.handle("/repositories/42/pulls/7/reviews", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("per_page = %q", r.URL.Query().Get("per_page"))
		}
		switch r.URL.Query().Get("page") {
		case "":
			w.Header().Set("ETag", `"p1"`)
			w.Header().Set("Link", fmt.Sprintf(`<%s/repositories/42/pulls/7/reviews?per_page=100&page=2>; rel="next", <%s/repositories/42/pulls/7/reviews?per_page=100&page=2>; rel="last"`, f.srv.URL, f.srv.URL))
			_, _ = w.Write([]byte(`[{"id":1,"user":{"login":"bob"},"state":"CHANGES_REQUESTED","submitted_at":"2026-12-16T09:00:00Z","commit_id":"c1"}]`))
		case "2":
			_, _ = w.Write([]byte(`[{"id":2,"user":{"login":"bob"},"state":"APPROVED","submitted_at":"2026-12-17T09:00:00Z","commit_id":"c2"},{"id":3,"user":null,"state":"COMMENTED"}]`))
		default:
			t.Errorf("unexpected page %q", r.URL.Query().Get("page"))
		}
	})
	r := newReader(t, f, &fakeTokens{token: f.token})

	reviews, meta, err := r.ListReviews(context.Background(), "alice", 42, 7, `"p1"`)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 3 || reviews[0].State != "CHANGES_REQUESTED" || reviews[1].Reviewer != "bob" ||
		reviews[1].State != "APPROVED" || reviews[1].CommitID != "c2" || reviews[2].Reviewer != "" {
		t.Fatalf("reviews = %+v", reviews)
	}
	// A new review lands on the last page without changing page 1's ETag,
	// so a listing of several pages is never revalidated.
	if meta.ETag != "" || meta.NotModified {
		t.Fatalf("meta = %+v, want no ETag for a multi-page listing", meta)
	}
}

func TestNextPageNeverLeavesTheAPIHost(t *testing.T) {
	f := newFake(t)
	f.handle("/repositories/42/pulls/7/reviews", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", `<https://evil.example/steal?page=2>; rel="next"`)
		_, _ = w.Write([]byte(`[]`))
	})
	r := newReader(t, f, &fakeTokens{token: f.token})
	if _, _, err := r.ListReviews(context.Background(), "alice", 42, 7, ""); err == nil {
		t.Fatal("followed a next-page link to another host")
	}
}

func TestListCheckSuitesAndMatchingRefs(t *testing.T) {
	f := newFake(t)
	f.handle("/repositories/42/commits/abc123/check-suites", jsonWithETag(`"cs"`, `{"total_count":2,"check_suites":[
		{"id":1,"app":{"slug":"github-actions"},"head_sha":"abc123","status":"completed","conclusion":"success","latest_check_runs_count":4},
		{"id":2,"app":{"slug":"stale-app"},"head_sha":"abc123","status":"queued","conclusion":null,"latest_check_runs_count":0}]}`))
	f.handle("/repositories/42/git/matching-refs/tags/v1.", jsonWithETag(`"refs"`, `[
		{"ref":"refs/tags/v1.59.0","object":{"sha":"t59","type":"tag"}},
		{"ref":"refs/tags/v1.60.0","object":{"sha":"t60","type":"commit"}}]`))
	r := newReader(t, f, &fakeTokens{token: f.token})
	ctx := context.Background()

	suites, meta, err := r.ListCheckSuites(ctx, "alice", 42, "abc123", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []conditions.CheckSuite{
		{ID: 1, App: "github-actions", HeadSHA: "abc123", Status: "completed", Conclusion: "success", LatestCheckRuns: 4},
		{ID: 2, App: "stale-app", HeadSHA: "abc123", Status: "queued"},
	}
	if len(suites) != 2 || suites[0] != want[0] || suites[1] != want[1] || meta.ETag != `"cs"` {
		t.Fatalf("suites = %+v meta = %+v", suites, meta)
	}

	for _, prefix := range []string{"tags/v1.", "refs/tags/v1."} {
		refs, meta, err := r.MatchingRefs(ctx, "alice", 42, prefix, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(refs) != 2 || refs[1] != (conditions.Ref{Ref: "refs/tags/v1.60.0", SHA: "t60"}) || meta.ETag != `"refs"` {
			t.Fatalf("%s: refs = %+v meta = %+v", prefix, refs, meta)
		}
	}
	if _, _, err := r.MatchingRefs(ctx, "alice", 42, "tags/../heads", ""); err == nil {
		t.Fatal("MatchingRefs accepted a prefix with ..")
	}
}

func TestCompareReadsNoFiles(t *testing.T) {
	f := newFake(t)
	f.handle("/repositories/42/compare/c0ffee...v1.60.0", func(w http.ResponseWriter, r *http.Request) {
		// Page 2 of one commit each: GitHub lists the changed files on page 1 only.
		if q := r.URL.Query(); q.Get("page") != "2" || q.Get("per_page") != "1" {
			t.Errorf("compare query = %q, want page 2 of 1", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"status":"ahead","ahead_by":3,"behind_by":0,"commits":[]}`))
	})
	f.handle("/repositories/42/compare/c0ffee...v1.59.0", jsonWithETag("", `{"status":"sideways"}`))
	r := newReader(t, f, &fakeTokens{token: f.token})

	status, err := r.Compare(context.Background(), "alice", 42, "c0ffee", "v1.60.0")
	if err != nil || status != conditions.CompareAhead {
		t.Fatalf("Compare = %q, %v", status, err)
	}
	if _, err := r.Compare(context.Background(), "alice", 42, "c0ffee", "v1.59.0"); err == nil {
		t.Fatal("an unknown comparison status was accepted")
	}
}

func TestScanCoalescesReads(t *testing.T) {
	f := newFake(t)
	var calls atomic.Int32
	f.handle("/repositories/42/pulls/7", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		jsonWithETag(`"e1"`, pullBody)(w, r)
	})
	f.handle("/repositories/42/pulls/9", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	tokens := &fakeTokens{token: f.token}
	r := newReader(t, f, tokens)
	ctx := WithScan(context.Background())

	// Thirty waits on one pull request, checked at once, cost one call.
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pull, meta, err := r.GetPull(ctx, "alice", 42, 7, "")
			if err == nil && (pull.Number != 7 || meta.ETag != `"e1"`) {
				err = fmt.Errorf("pull=%+v meta=%+v", pull, meta)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// A wait already holding the answer's ETag is told it is unchanged.
	if _, meta, err := r.GetPull(ctx, "alice", 42, 7, `"e1"`); err != nil || !meta.NotModified {
		t.Fatalf("cached answer for a current ETag: meta=%+v err=%v", meta, err)
	}
	// An error is the answer for the rest of the scan.
	for i := 0; i < 2; i++ {
		if _, _, err := r.GetPull(ctx, "alice", 42, 9, ""); !errors.Is(err, conditions.ErrNoAccess) {
			t.Fatalf("err = %v", err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("GitHub was called %d times for one pull request in one scan", n)
	}
	if n := f.count("/repositories/42/pulls/9"); n != 1 {
		t.Fatalf("a 404 was asked %d times in one scan", n)
	}
	if n := tokens.calls.Load(); n != 1 {
		t.Fatalf("the owner's token was asked for %d times in one scan", n)
	}

	// A 304 seen in a scan answers the next caller with the same ETag; a
	// caller with another one still reaches GitHub.
	ctx = WithScan(context.Background())
	for i := 0; i < 2; i++ {
		if _, meta, err := r.GetPull(ctx, "alice", 42, 7, `"e1"`); err != nil || !meta.NotModified {
			t.Fatalf("meta=%+v err=%v", meta, err)
		}
	}
	if pull, _, err := r.GetPull(ctx, "alice", 42, 7, `"old"`); err != nil || pull.Number != 7 {
		t.Fatalf("pull=%+v err=%v", pull, err)
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("calls = %d, want 3 (one per scan, plus the stale ETag)", n)
	}

	// Without a scan, every read reaches GitHub.
	for i := 0; i < 2; i++ {
		if _, _, err := r.GetPull(context.Background(), "alice", 42, 7, ""); err != nil {
			t.Fatal(err)
		}
	}
	if n := calls.Load(); n != 5 {
		t.Fatalf("calls = %d, want 5", n)
	}
}
<<<<<<< HEAD
=======

// reviewsJSON is reviews from..to (inclusive) as GitHub lists them.
func reviewsJSON(from, to int) string {
	items := make([]string, 0, to-from+1)
	for i := from; i <= to; i++ {
		items = append(items, fmt.Sprintf(`{"id":%d,"user":{"login":"r%d"},"state":"COMMENTED"}`, i, i))
	}
	return "[" + strings.Join(items, ",") + "]"
}

// A listing that fills page 1 exactly grows onto a page 2 without changing
// page 1, so page 1's ETag would answer 304 and hide the new item.
func TestFullFirstPageIsNeverRevalidated(t *testing.T) {
	f := newFake(t)
	var grown atomic.Bool
	f.handle("/repositories/42/pulls/7/reviews", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(reviewsJSON(101, 101)))
			return
		}
		// Page 1 is the same 100 reviews, with the same ETag, before and
		// after the 101st lands.
		if r.Header.Get("If-None-Match") == `"p1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"p1"`)
		if grown.Load() {
			w.Header().Set("Link", fmt.Sprintf(`<%s/repositories/42/pulls/7/reviews?per_page=100&page=2>; rel="next"`, f.srv.URL))
		}
		_, _ = w.Write([]byte(reviewsJSON(1, 100)))
	})
	r := newReader(t, f, &fakeTokens{token: f.token})
	ctx := context.Background()

	reviews, meta, err := r.ListReviews(ctx, "alice", 42, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 100 || meta.ETag != "" {
		t.Fatalf("100 reviews: got %d, meta = %+v; want no ETag for a full page", len(reviews), meta)
	}

	grown.Store(true)
	reviews, meta, err = r.ListReviews(ctx, "alice", 42, 7, meta.ETag)
	if err != nil {
		t.Fatal(err)
	}
	if meta.NotModified || len(reviews) != 101 || reviews[100].ID != 101 {
		t.Fatalf("after the 101st review: got %d reviews, meta = %+v", len(reviews), meta)
	}
}

// Every listing withholds the ETag of a full page, and keeps it for a page
// with room left.
func TestEveryListingWithholdsAFullPageETag(t *testing.T) {
	suites := func(n int) string {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(`{"id":%d,"status":"completed","conclusion":"success"}`, i+1)
		}
		return fmt.Sprintf(`{"total_count":%d,"check_suites":[%s]}`, n, strings.Join(items, ","))
	}
	refs := func(n int) string {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(`{"ref":"refs/tags/v1.%d.0","object":{"sha":"s%d"}}`, i, i)
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	listings := []struct {
		name string
		path string
		body func(n int) string
		list func(r *Reader) (conditions.Meta, int, error)
	}{
		{"reviews", "/repositories/42/pulls/7/reviews", func(n int) string { return reviewsJSON(1, n) }, func(r *Reader) (conditions.Meta, int, error) {
			v, m, err := r.ListReviews(context.Background(), "alice", 42, 7, "")
			return m, len(v), err
		}},
		{"check suites", "/repositories/42/commits/abc/check-suites", suites, func(r *Reader) (conditions.Meta, int, error) {
			v, m, err := r.ListCheckSuites(context.Background(), "alice", 42, "abc", "")
			return m, len(v), err
		}},
		{"matching refs", "/repositories/42/git/matching-refs/tags/v1.", refs, func(r *Reader) (conditions.Meta, int, error) {
			v, m, err := r.MatchingRefs(context.Background(), "alice", 42, "tags/v1.", "")
			return m, len(v), err
		}},
	}
	for _, l := range listings {
		for _, n := range []int{99, 100} {
			t.Run(fmt.Sprintf("%s/%d", l.name, n), func(t *testing.T) {
				f := newFake(t)
				f.handle(l.path, jsonWithETag(`"e"`, l.body(n)))
				meta, got, err := l.list(newReader(t, f, &fakeTokens{token: f.token}))
				if err != nil || got != n {
					t.Fatalf("got %d items, err %v", got, err)
				}
				if want := map[bool]string{true: "", false: `"e"`}[n == perPage]; meta.ETag != want {
					t.Fatalf("ETag = %q, want %q", meta.ETag, want)
				}
			})
		}
	}
}
>>>>>>> refs/remotes/origin/main
