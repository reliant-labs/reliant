// Copyright (c) 2026 Reliant Labs

package analytics

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	obsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/observability/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/gtm"
)

// fakeMinter is control-plane's MintForUser: it records each request and
// mints a distinct, recognisable token, or fails with err. With gate set,
// each mint waits for it to close.
type fakeMinter struct {
	mu        sync.Mutex
	reqs      []accesstokenclient.MintRequest
	ctxErrs   []error
	gate      chan struct{}
	err       error
	scopes    []string // nil: every scope asked for
	expiresAt *time.Time
}

func (f *fakeMinter) MintForUser(ctx context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	n := len(f.reqs)
	f.mu.Unlock()
	if f.gate != nil {
		<-f.gate
	}
	f.mu.Lock()
	f.ctxErrs = append(f.ctxErrs, ctx.Err())
	f.mu.Unlock()
	if f.err != nil {
		return accesstokenclient.Minted{}, f.err
	}
	scopes := f.scopes
	if scopes == nil {
		for _, s := range req.Scopes {
			scopes = append(scopes, string(s))
		}
	}
	return accesstokenclient.Minted{
		TokenID:   fmt.Sprintf("tok-%d", n),
		Plaintext: fmt.Sprintf("rlat_MINTED_%s_%s_%d", req.UserID, req.OrgID, n),
		Scopes:    scopes,
		ExpiresAt: f.expiresAt,
	}, nil
}

func (f *fakeMinter) calls() []accesstokenclient.MintRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]accesstokenclient.MintRequest(nil), f.reqs...)
}

type movingClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *movingClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *movingClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newTestMinted(f *fakeMinter, c *movingClock, log *bytes.Buffer) *MintedTokens {
	d := MintedTokensDeps{Minter: f, Name: "Reliant GTM analytics (test-host)", Log: discard()}
	if c != nil {
		d.Now = c.now
	}
	if log != nil {
		d.Log = logTo(log)
	}
	return NewMintedTokens(d)
}

const otherUser = "user-analytics-2"

// The mint is for the caller, in the caller's org, with exactly obs:read
// and deploy:read, rotating, and living DefaultMintTTL.
func TestMintedTokens_MintsForTheCaller(t *testing.T) {
	f, c := &fakeMinter{}, &movingClock{t: to}
	tok, err := newTestMinted(f, c, nil).Token(context.Background(), testUser, tenantZero)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok, "rlat_MINTED_"+testUser+"_"+tenantZero) {
		t.Errorf("token = %q", tok)
	}
	reqs := f.calls()
	if len(reqs) != 1 {
		t.Fatalf("mints = %d, want 1", len(reqs))
	}
	r := reqs[0]
	if r.UserID != testUser || r.OrgID != tenantZero {
		t.Errorf("minted for (%q, %q), want the caller (%q, %q)", r.UserID, r.OrgID, testUser, tenantZero)
	}
	if !slices.Equal(r.Scopes, []fat.Scope{fat.ScopeObsRead, fat.ScopeDeployRead}) {
		t.Errorf("scopes = %v, want exactly obs:read, deploy:read", r.Scopes)
	}
	if !r.Rotate || r.Ephemeral || r.Resource != nil {
		t.Errorf("rotate = %v, ephemeral = %v, resource = %v", r.Rotate, r.Ephemeral, r.Resource)
	}
	if r.Name != "Reliant GTM analytics (test-host)" {
		t.Errorf("name = %q", r.Name)
	}
	if r.ExpiresAt == nil || !r.ExpiresAt.Equal(to.Add(15*time.Minute)) {
		t.Errorf("expires = %v, want now + 15m", r.ExpiresAt)
	}
}

// A token is reused per (user, org) until two thirds of its life has
// passed, then minted afresh; a shorter life control-plane grants is
// honoured.
func TestMintedTokens_CachePerCallerUntilNearExpiry(t *testing.T) {
	ctx := context.Background()
	f, c := &fakeMinter{}, &movingClock{t: to}
	m := newTestMinted(f, c, nil)

	first, _ := m.Token(ctx, testUser, tenantZero)
	c.advance(9*time.Minute + 59*time.Second)
	if again, _ := m.Token(ctx, testUser, tenantZero); again != first || len(f.calls()) != 1 {
		t.Fatalf("before 2/3 of the life: token %q (first %q), mints %d", again, first, len(f.calls()))
	}
	// Another user, or the same user in another org, is a separate token.
	if other, _ := m.Token(ctx, otherUser, tenantZero); other == first {
		t.Error("another user got the first user's token")
	}
	if other, _ := m.Token(ctx, testUser, "other-org"); other == first {
		t.Error("another org got the first org's token")
	}
	if n := len(f.calls()); n != 3 {
		t.Fatalf("mints = %d, want 3", n)
	}
	c.advance(time.Second) // 10m: two thirds of 15m
	if fresh, _ := m.Token(ctx, testUser, tenantZero); fresh == first || len(f.calls()) != 4 {
		t.Fatalf("at 2/3 of the life: token %q (first %q), mints %d", fresh, first, len(f.calls()))
	}

	// control-plane granting 3 minutes: refreshed after 2.
	short := to.Add(3 * time.Minute)
	f2, c2 := &fakeMinter{expiresAt: &short}, &movingClock{t: to}
	m2 := newTestMinted(f2, c2, nil)
	_, _ = m2.Token(ctx, testUser, tenantZero)
	c2.advance(119 * time.Second)
	_, _ = m2.Token(ctx, testUser, tenantZero)
	if n := len(f2.calls()); n != 1 {
		t.Fatalf("mints = %d, want 1 before 2/3 of the granted life", n)
	}
	c2.advance(time.Second)
	_, _ = m2.Token(ctx, testUser, tenantZero)
	if n := len(f2.calls()); n != 2 {
		t.Fatalf("mints = %d, want 2 at 2/3 of the granted life", n)
	}
}

// Concurrent calls for one (user, org) share one mint.
func TestMintedTokens_SingleFlight(t *testing.T) {
	const callers = 16
	f := &fakeMinter{gate: make(chan struct{})}
	m := newTestMinted(f, nil, nil)
	var missed sync.WaitGroup
	missed.Add(callers)
	m.onMiss = missed.Done

	tokens := make([]string, callers)
	errs := make([]error, callers)
	var done sync.WaitGroup
	for i := range callers {
		done.Add(1)
		go func() {
			defer done.Done()
			tokens[i], errs[i] = m.Token(context.Background(), testUser, tenantZero)
		}()
	}
	// Every caller missed the cache before the one mint may finish: without
	// the single flight each would mint.
	missed.Wait()
	close(f.gate)
	done.Wait()
	if n := len(f.calls()); n != 1 {
		t.Fatalf("mints = %d, want 1", n)
	}
	for i := range callers {
		if errs[i] != nil || tokens[i] != tokens[0] {
			t.Errorf("caller %d: token %q, err %v; want %q", i, tokens[i], errs[i], tokens[0])
		}
	}
}

// A caller that gives up returns at once; the mint it started carries on
// for the others (its context is not the mint's).
func TestMintedTokens_CallerGivingUpDoesNotFailTheMint(t *testing.T) {
	f := &fakeMinter{gate: make(chan struct{})}
	m := newTestMinted(f, nil, nil)
	var missed sync.WaitGroup
	missed.Add(2)
	m.onMiss = missed.Done

	ctx, cancel := context.WithCancel(context.Background())
	gaveUp := make(chan error, 1)
	go func() {
		_, err := m.Token(ctx, testUser, tenantZero)
		gaveUp <- err
	}()
	waited := make(chan string, 1)
	go func() {
		tok, _ := m.Token(context.Background(), testUser, tenantZero)
		waited <- tok
	}()
	missed.Wait()
	cancel()
	if err := <-gaveUp; !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller that gave up: err = %v", err)
	}
	close(f.gate)
	if tok := <-waited; tok == "" {
		t.Fatal("the caller that waited got no token")
	}
	if n := len(f.calls()); n != 1 || f.ctxErrs[0] != nil {
		t.Fatalf("mints = %d, mint ctx err = %v", n, f.ctxErrs)
	}
}

// Forget drops the cached token only while it is still the one cached.
func TestMintedTokens_Forget(t *testing.T) {
	ctx := context.Background()
	f := &fakeMinter{}
	m := newTestMinted(f, nil, nil)
	first, _ := m.Token(ctx, testUser, tenantZero)
	if m.Forget(testUser, tenantZero, "rlat_some_other") {
		t.Error("forgot a token that is not the cached one")
	}
	if !m.Forget(testUser, tenantZero, first) {
		t.Fatal("did not forget the cached token")
	}
	if m.Forget(testUser, tenantZero, first) {
		t.Error("forgot the same token twice")
	}
	if fresh, _ := m.Token(ctx, testUser, tenantZero); fresh == first || len(f.calls()) != 2 {
		t.Fatalf("after Forget: token %q (first %q), mints %d", fresh, first, len(f.calls()))
	}
}

// Every failure fails closed with fixed text, is never cached, and never
// carries a token or the cause's text.
func TestMintedTokens_FailureModes(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		m       *MintedTokens
		user    string
		org     string
		want    error
		wantIs  error
		minter  *fakeMinter
		retries bool
	}{
		"no minter":          {m: NewMintedTokens(MintedTokensDeps{}), user: testUser, org: tenantZero, want: errMintUnavailable, wantIs: gtm.ErrAnalyticsUnavailable},
		"no org":             {user: testUser, want: errNoOrg, wantIs: gtm.ErrInvalidArgument},
		"no user":            {org: tenantZero, want: errNoUser, wantIs: gtm.ErrInvalidArgument},
		"not a member":       {user: testUser, org: tenantZero, minter: &fakeMinter{err: &accesstokenclient.RPCError{Code: "permission_denied", Message: "user is not a member of organization ch-0.internal"}}, want: errMintRefused, wantIs: gtm.ErrAnalyticsFailed, retries: true},
		"control plane down": {user: testUser, org: tenantZero, minter: &fakeMinter{err: errors.New("dial tcp ch-0.internal: refused")}, want: errMintFailed, wantIs: gtm.ErrAnalyticsFailed, retries: true},
		"timed out":          {user: testUser, org: tenantZero, minter: &fakeMinter{err: fmt.Errorf("post: %w", context.DeadlineExceeded)}, want: errTimedOut, wantIs: gtm.ErrAnalyticsFailed, retries: true},
		"no obs:read held":   {user: testUser, org: tenantZero, minter: &fakeMinter{scopes: []string{"deploy:read"}}, want: errCallerLacksObsRead, wantIs: gtm.ErrAnalyticsFailed, retries: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			m := tc.m
			f := tc.minter
			if f == nil {
				f = &fakeMinter{}
			}
			if m == nil {
				m = newTestMinted(f, nil, &log)
			}
			tok, err := m.Token(ctx, tc.user, tc.org)
			if tok != "" || err != tc.want || !errors.Is(err, tc.wantIs) {
				t.Fatalf("token %q, err = %v; want %v", tok, err, tc.want)
			}
			if strings.Contains(err.Error(), "ch-0.internal") || strings.Contains(log.String(), "rlat_MINTED") {
				t.Errorf("err = %v, log = %s", err, log.String())
			}
			if tc.retries {
				_, _ = m.Token(ctx, tc.user, tc.org)
				if n := len(f.calls()); n != 2 {
					t.Errorf("mints after two failed calls = %d, want 2 (a failure is not cached)", n)
				}
			} else if n := len(f.calls()); n != 0 {
				t.Errorf("minted %d times", n)
			}
		})
	}
}

// A control plane that predates reporting the kept scopes is trusted to
// have kept obs:read.
func TestMintedTokens_NoScopesReported(t *testing.T) {
	f := &fakeMinter{scopes: []string{}}
	if tok, err := newTestMinted(f, nil, nil).Token(context.Background(), testUser, tenantZero); err != nil || tok == "" {
		t.Fatalf("token %q, err %v", tok, err)
	}
}

// The deprecated GTM_ANALYTICS_TOKEN, when set, is sent for every caller
// and nothing is minted; unset (or blank), the caller's own is minted.
func TestWithOverride(t *testing.T) {
	ctx := context.Background()
	f := &fakeMinter{}
	minted := newTestMinted(f, nil, nil)
	override := testToken
	src := WithOverride(func() string { return override }, minted)

	for _, user := range []string{testUser, otherUser} {
		if tok, err := src.Token(ctx, user, tenantZero); err != nil || tok != testToken {
			t.Fatalf("%s: token %q, err %v; want the override", user, tok, err)
		}
	}
	if n := len(f.calls()); n != 0 {
		t.Fatalf("minted %d times with the override set", n)
	}
	if src.(TokenForgetter).Forget(testUser, tenantZero, testToken) {
		t.Error("the override was forgotten")
	}

	override = "  "
	tok, err := src.Token(ctx, testUser, tenantZero)
	if err != nil || !strings.HasPrefix(tok, "rlat_MINTED_") || len(f.calls()) != 1 {
		t.Fatalf("override blank: token %q, err %v, mints %d", tok, err, len(f.calls()))
	}
	if !src.(TokenForgetter).Forget(testUser, tenantZero, tok) {
		t.Error("a minted token handed out through the override wrapper was not forgotten")
	}
}

// UnavailableTokens names what is missing, as gtm.ErrAnalyticsUnavailable.
func TestUnavailableTokens(t *testing.T) {
	const detail = "no internal service secret (INTERNAL_SERVICE_SECRET) to mint the caller's analytics credential with"
	_, err := UnavailableTokens(detail).Token(context.Background(), testUser, tenantZero)
	if !errors.Is(err, gtm.ErrAnalyticsUnavailable) || !strings.Contains(err.Error(), "INTERNAL_SERVICE_SECRET") {
		t.Fatalf("err = %v", err)
	}
	var cd gtm.CallerDetailError
	if !errors.As(err, &cd) || cd.CallerDetail() != detail {
		t.Fatalf("caller detail = %v", err)
	}
	// Through the reader, the query fails closed without calling the
	// control plane.
	cp := &fakeCP{}
	_, err = newClient(Deps{CP: cp, Token: UnavailableTokens(detail)}).Query(context.Background(), testUser, tenantZero, sqlQueries["event_counts"])
	if !errors.Is(err, gtm.ErrAnalyticsUnavailable) || len(cp.reqs) != 0 {
		t.Fatalf("err = %v, control-plane calls = %d", err, len(cp.reqs))
	}
}

// authCP is QueryPanel refusing (Unauthenticated) the bearer tokens in
// refuse, and recording every bearer it saw.
type authCP struct {
	mu      sync.Mutex
	refuse  map[string]bool
	bearers []string
}

func (a *authCP) QueryPanel(_ context.Context, req *connect.Request[obsv1.QueryPanelRequest]) (*connect.Response[obsv1.QueryPanelResponse], error) {
	bearer := strings.TrimPrefix(req.Header().Get("Authorization"), "Bearer ")
	a.mu.Lock()
	defer a.mu.Unlock()
	a.bearers = append(a.bearers, bearer)
	if a.refuse[bearer] || a.refuse["*"] {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("token revoked"))
	}
	return connect.NewResponse(kRows(0, 0)), nil
}

// The reader sends the caller's minted token; when the control plane
// refuses it (revoked, or rotated by another process), it is forgotten and
// the query runs once more with a fresh one, and no more than once.
func TestQuery_MintedTokenRefusedIsReplacedOnce(t *testing.T) {
	ctx := context.Background()
	q := sqlQueries["event_counts"]
	f := &fakeMinter{}
	m := newTestMinted(f, nil, nil)
	first, _ := m.Token(ctx, testUser, tenantZero)

	cp := &authCP{refuse: map[string]bool{first: true}}
	var log bytes.Buffer
	c := newClient(Deps{CP: cp, Token: m, Log: logTo(&log)})
	if _, err := c.Query(ctx, testUser, tenantZero, q); err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(cp.bearers) != 2 || cp.bearers[0] != first || cp.bearers[1] == first || len(f.calls()) != 2 {
		t.Fatalf("bearers = %v, mints = %d", cp.bearers, len(f.calls()))
	}
	if strings.Contains(log.String(), "rlat_MINTED") {
		t.Errorf("token logged: %s", log.String())
	}

	// Refused every time: one retry, then the refusal.
	cp = &authCP{refuse: map[string]bool{"*": true}}
	c = newClient(Deps{CP: cp, Token: m, Log: discard()})
	if _, err := c.Query(ctx, testUser, tenantZero, q); err != errCredentialRefused {
		t.Fatalf("err = %v, want errCredentialRefused", err)
	}
	if len(cp.bearers) != 2 {
		t.Fatalf("control-plane calls = %d, want 2", len(cp.bearers))
	}

	// The static override is never retried: nothing would change.
	cp = &authCP{refuse: map[string]bool{"*": true}}
	c = newClient(Deps{CP: cp, Token: WithOverride(func() string { return testToken }, m), Log: discard()})
	if _, err := c.Query(ctx, testUser, tenantZero, q); err != errCredentialRefused || len(cp.bearers) != 1 {
		t.Fatalf("override: err = %v, control-plane calls = %d", err, len(cp.bearers))
	}
}

// The environment lookup runs with the caller's token too, and one user's
// resolution is never served to another.
func TestEnvResolver_PerCaller(t *testing.T) {
	ctx := context.Background()
	cp := &fakeDeploy{envs: orgEnvs()}
	f := &fakeMinter{}
	r := NewEnvResolver(EnvResolverDeps{CP: cp, Token: newTestMinted(f, nil, nil), Log: discard()})
	if _, err := r.Resolve(ctx, testUser, tenantZero, "prod", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve(ctx, otherUser, tenantZero, "prod", ""); err != nil {
		t.Fatal(err)
	}
	if len(cp.reqs) != 2 {
		t.Fatalf("lookups = %d, want one per caller", len(cp.reqs))
	}
	for i, user := range []string{testUser, otherUser} {
		if got := cp.reqs[i].Header().Get("Authorization"); !strings.HasPrefix(got, "Bearer rlat_MINTED_"+user+"_") {
			t.Errorf("lookup %d sent %q, want %s's token", i, got, user)
		}
	}
	// A stale resolution is forgotten for every caller.
	r.(EnvInvalidator).Invalidate(tenantZero, "prod", "")
	_, _ = r.Resolve(ctx, testUser, tenantZero, "prod", "")
	_, _ = r.Resolve(ctx, otherUser, tenantZero, "prod", "")
	if len(cp.reqs) != 4 {
		t.Fatalf("lookups after Invalidate = %d, want 4", len(cp.reqs))
	}
	// A refused mint is the lookup's answer, not "not configured".
	f.err = &accesstokenclient.RPCError{Code: "permission_denied"}
	if _, err := r.Resolve(ctx, "user-3", tenantZero, "prod", ""); err != errMintRefused {
		t.Fatalf("err = %v, want errMintRefused", err)
	}
}
