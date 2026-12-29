// Copyright (c) 2025 Reliant Labs

package orgs

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
)

// fakeSource: members[user] is the set of orgs a user is in; defaults[user]
// their default org. err, when set, fails every call.
type fakeSource struct {
	members  map[string]map[string]bool
	defaults map[string]string
	// roles[user][org] is a member's role; a member with none answers no
	// role, as a control plane that predates the field does.
	roles map[string]map[string]string
	err   error
	calls int
}

func (f *fakeSource) ResolveOrgMembership(_ context.Context, userID, orgID string) (accesstokenclient.OrgMembership, error) {
	f.calls++
	if f.err != nil {
		return accesstokenclient.OrgMembership{}, f.err
	}
	if orgID == "" {
		def := f.defaults[userID]
		return accesstokenclient.OrgMembership{OrgID: def, Member: def != ""}, nil
	}
	m := accesstokenclient.OrgMembership{OrgID: orgID, Member: f.members[userID][orgID]}
	if m.Member {
		m.Role = f.roles[userID][orgID]
	}
	return m, nil
}

func newFake() *fakeSource {
	return &fakeSource{
		members:  map[string]map[string]bool{"alice": {"acme": true, "home": true}},
		defaults: map[string]string{"alice": "home"},
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newResolver(src *fakeSource) (*Resolver, *clock) {
	r := New(src)
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	r.now = c.now
	return r, c
}

// A lookup that fails because the request ended (its client went away, or its
// deadline passed) is that, not an outage: a client navigating away must not
// read, log or count as a server error (v1.15.0 prod, 2026-11-11: ListInbox
// and ListProjects answered Unavailable to cancelled requests).
func TestALookupOfAnEndedRequestIsNotUnavailable(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancelExpired()
	outage := errors.New("dial admin-server: connection refused")
	cases := map[string]struct {
		ctx  context.Context
		err  error
		want connect.Code
	}{
		"live request, outage":          {context.Background(), outage, connect.CodeUnavailable},
		"cancelled request":             {cancelled, fmt.Errorf("post: %w", context.Canceled), connect.CodeCanceled},
		"cancelled, cause not ctx's":    {cancelled, outage, connect.CodeCanceled},
		"deadline exceeded":             {expired, fmt.Errorf("post: %w", context.DeadlineExceeded), connect.CodeDeadlineExceeded},
		"deadline exceeded, other root": {expired, outage, connect.CodeDeadlineExceeded},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := svcerr.Code(LookupFailed(tc.ctx, "could not verify the organization; try again", tc.err)); got != tc.want {
				t.Fatalf("LookupFailed code = %v, want %v", got, tc.want)
			}
		})
	}
	// Through the resolver: the source's failure under a cancelled request.
	r, _ := newResolver(&fakeSource{err: fmt.Errorf("post: %w", context.Canceled)})
	if _, err := r.Named(cancelled, "alice", "acme"); svcerr.Code(err) != connect.CodeCanceled {
		t.Fatalf("Named on a cancelled request = %v (%v), want Canceled", svcerr.Code(err), err)
	}
	if _, err := r.ListScope(expired, "alice", "acme", nil); svcerr.Code(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("ListScope past its deadline = %v (%v), want DeadlineExceeded", svcerr.Code(err), err)
	}
	r, _ = newResolver(&fakeSource{err: outage})
	if _, err := r.Named(context.Background(), "alice", "acme"); svcerr.Code(err) != connect.CodeUnavailable {
		t.Fatalf("Named during an outage = %v (%v), want Unavailable", svcerr.Code(err), err)
	}
}

func TestNilResolverIsADeploymentWithNoOrgs(t *testing.T) {
	ctx := context.Background()
	var r *Resolver
	if New(nil) != nil {
		t.Fatal("New(nil) must be the no-orgs resolver, nil")
	}
	if org, err := r.ActingOrg(ctx, "alice", "acme"); org != "" || err != nil {
		t.Fatalf("ActingOrg = %q, %v; want no org", org, err)
	}
	if scope, err := r.ListScope(ctx, "alice", "acme", nil); scope != nil || err != nil {
		t.Fatalf("ListScope = %v, %v; want no filter", scope, err)
	}
	if _, ok, err := r.IsMember(ctx, "alice", "acme"); ok || err != nil {
		t.Fatalf("IsMember ok=%v err=%v; want no answer", ok, err)
	}
}

func TestNamed(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		src       *fakeSource
		requested string
		want      string
		code      connect.Code
		reason    string
	}{
		"a member's org":              {src: newFake(), requested: "acme", want: "acme"},
		"nothing named":               {src: newFake(), requested: " ", want: ""},
		"not a member":                {src: newFake(), requested: "globex", code: connect.CodePermissionDenied, reason: ReasonNotOrgMember},
		"an outage fails closed":      {src: &fakeSource{err: errors.New("down")}, requested: "acme", code: connect.CodeUnavailable},
		"no rpc on the control plane": {src: &fakeSource{err: fmt.Errorf("%w: x", accesstokenclient.ErrUnsupported)}, requested: "acme", want: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, _ := newResolver(tc.src)
			got, err := r.Named(ctx, "alice", tc.requested)
			if tc.code != 0 {
				if svcerr.Code(err) != tc.code {
					t.Fatalf("err %v (code %v), want %v", err, svcerr.Code(err), tc.code)
				}
				if tc.reason != "" && reasonOf(err) != tc.reason {
					t.Fatalf("reason %q, want %q", reasonOf(err), tc.reason)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// A machine credential acts in exactly one org: its own, named or not, and
// only while its acting user is a live member of it; naming another is
// refused without asking control-plane.
func TestNamedMachineCredentialActsInItsOrg(t *testing.T) {
	src := newFake()
	r, _ := newResolver(src)
	ctx := auth.WithMachineToken(context.Background(), &fat.Principal{OrgID: "acme", ActingUserID: "alice"})
	_, err := r.Named(ctx, "alice", "home")
	if svcerr.Code(err) != connect.CodePermissionDenied || reasonOf(err) != ReasonOrgMismatch {
		t.Fatalf("another org: %v, want PermissionDenied %s", err, ReasonOrgMismatch)
	}
	if src.calls != 0 {
		t.Fatalf("asked control-plane %d times about another org; the credential already says", src.calls)
	}
	if got, err := r.Named(ctx, "alice", ""); got != "acme" || err != nil {
		t.Fatalf("unnamed: %q, %v; want the credential's org", got, err)
	}
	if got, err := r.Named(ctx, "alice", "acme"); got != "acme" || err != nil {
		t.Fatalf("own org: %q, %v", got, err)
	}

	// The acting user has left the credential's org: the credential acts
	// nowhere.
	left := newFake()
	delete(left.members["alice"], "acme")
	r, _ = newResolver(left)
	if _, err := r.Named(ctx, "alice", ""); svcerr.Code(err) != connect.CodePermissionDenied || reasonOf(err) != ReasonNotOrgMember {
		t.Fatalf("a credential whose user left its org: %v, want PermissionDenied %s", err, ReasonNotOrgMember)
	}
}

// A create that names no org never fails over the default: an outage stores
// no org, which is today's owner-only semantics.
func TestActingOrgDefaultsAndNeverFailsOnTheDefault(t *testing.T) {
	ctx := context.Background()
	r, _ := newResolver(newFake())
	if got, err := r.ActingOrg(ctx, "alice", ""); got != "home" || err != nil {
		t.Fatalf("got %q, %v; want the default org", got, err)
	}
	down, _ := newResolver(&fakeSource{err: errors.New("down")})
	if got, err := down.ActingOrg(ctx, "alice", ""); got != "" || err != nil {
		t.Fatalf("outage: %q, %v; want no org and no error", got, err)
	}
	if _, err := down.ActingOrg(ctx, "alice", "acme"); svcerr.Code(err) != connect.CodeUnavailable {
		t.Fatalf("outage with a named org: %v, want Unavailable", err)
	}
}

func TestAnswersAreCachedForTheTTLAndErrorsNever(t *testing.T) {
	ctx := context.Background()
	src := newFake()
	r, c := newResolver(src)
	for range 3 {
		if m, _, _ := r.IsMember(ctx, "alice", "acme"); !m {
			t.Fatal("alice is in acme")
		}
	}
	if src.calls != 1 {
		t.Fatalf("calls = %d, want 1 within the TTL", src.calls)
	}
	// Removed at control-plane: seen once the cached answer expires.
	delete(src.members["alice"], "acme")
	c.t = c.t.Add(CacheTTL - time.Second)
	if m, _, _ := r.IsMember(ctx, "alice", "acme"); !m {
		t.Fatal("within the TTL the cached answer stands")
	}
	c.t = c.t.Add(2 * time.Second)
	if m, _, _ := r.IsMember(ctx, "alice", "acme"); m {
		t.Fatal("after the TTL a removal is seen")
	}

	src.err = errors.New("down")
	c.t = c.t.Add(CacheTTL + time.Second)
	if _, _, err := r.IsMember(ctx, "alice", "acme"); err == nil {
		t.Fatal("an outage is an error")
	}
	src.err = nil
	src.members["alice"]["acme"] = true
	if m, _, err := r.IsMember(ctx, "alice", "acme"); !m || err != nil {
		t.Fatalf("after the outage: member=%v err=%v; the error was cached", m, err)
	}
}

func TestListScope(t *testing.T) {
	ctx := context.Background()
	var stamped []string
	stamp := func(_ context.Context, userID, orgID string) error {
		stamped = append(stamped, userID+"→"+orgID)
		return nil
	}

	r, c := newResolver(newFake())
	if scope, err := r.ListScope(ctx, "alice", "", stamp); scope != nil || err != nil {
		t.Fatalf("no org named: %v, %v; want no filter", scope, err)
	}
	scope, err := r.ListScope(ctx, "alice", "acme", stamp)
	if err != nil || scope == nil || scope.OrgID != "acme" || scope.IncludeUnassigned {
		t.Fatalf("another member org: %+v, %v; want acme without unassigned rows", scope, err)
	}
	if len(stamped) != 0 {
		t.Fatalf("stamped %v for a non-default org", stamped)
	}
	scope, err = r.ListScope(ctx, "alice", "home", stamp)
	if err != nil || scope == nil || !scope.IncludeUnassigned {
		t.Fatalf("the default org: %+v, %v; want unassigned rows included", scope, err)
	}
	if _, err := r.ListScope(ctx, "alice", "home", stamp); err != nil {
		t.Fatal(err)
	}
	if len(stamped) != 1 || stamped[0] != "alice→home" {
		t.Fatalf("stamped %v, want once within BackfillInterval", stamped)
	}
	c.t = c.t.Add(BackfillInterval)
	if _, err := r.ListScope(ctx, "alice", "home", stamp); err != nil {
		t.Fatal(err)
	}
	if len(stamped) != 2 {
		t.Fatalf("stamped %v, want again after BackfillInterval", stamped)
	}

	_, err = r.ListScope(ctx, "alice", "globex", stamp)
	if svcerr.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("not a member: %v, want PermissionDenied", err)
	}
	down, _ := newResolver(&fakeSource{err: errors.New("down")})
	if _, err := down.ListScope(ctx, "alice", "home", stamp); svcerr.Code(err) != connect.CodeUnavailable {
		t.Fatalf("outage: %v, want Unavailable (fail closed)", err)
	}
}

func TestListScopeMobileDoesNotBackfill(t *testing.T) {
	r, _ := newResolver(newFake())
	expiry := time.Now().Add(time.Hour)
	p := &fat.Principal{OrgID: "home", ActingUserID: "alice", ClientID: fat.ReliantMobileClientID, Scopes: fat.SetOf(fat.ScopeReliantMobileRead), ExpiresAt: &expiry}
	if !p.IsReliantMobile() {
		t.Fatal("test credential must be mobile")
	}
	calls := 0
	stamp := func(context.Context, string, string) error { calls++; return nil }
	ctx := auth.WithMachineToken(context.Background(), p)
	scope, err := r.ListScope(ctx, "alice", "", stamp)
	if err != nil || scope == nil || scope.OrgID != "home" || !scope.IncludeUnassigned || calls != 0 {
		t.Fatalf("mobile scope = %+v, error = %v, stamps = %d", scope, err, calls)
	}
	// Skipping mobile must not consume the backfill interval for other callers.
	scope, err = r.ListScope(context.Background(), "alice", "home", stamp)
	if err != nil || scope == nil || !scope.IncludeUnassigned || calls != 1 {
		t.Fatalf("interactive scope = %+v, error = %v, stamps = %d", scope, err, calls)
	}
}

// A failed stamp is retried by the next list, not remembered as done.
func TestListScopeRetriesAFailedStamp(t *testing.T) {
	ctx := context.Background()
	r, _ := newResolver(newFake())
	fails := 1
	calls := 0
	stamp := func(context.Context, string, string) error {
		calls++
		if fails > 0 {
			fails--
			return errors.New("db down")
		}
		return nil
	}
	for range 2 {
		if scope, err := r.ListScope(ctx, "alice", "home", stamp); err != nil || !scope.IncludeUnassigned {
			t.Fatalf("a failed stamp must not fail the list: %+v, %v", scope, err)
		}
	}
	if calls != 2 {
		t.Fatalf("stamp calls = %d, want the failed one retried", calls)
	}
}

// reasonOf is the x-forge-error-reason err carries on the wire.
func reasonOf(err error) string {
	var ce *connect.Error
	if !errors.As(svcerr.Wrap(err), &ce) {
		return ""
	}
	return ce.Meta().Get(svcerr.ReasonHeader)
}

// A machine credential lists only its own org, named or not: omitting org_id
// must not widen it to the acting user's other orgs.
func TestListScopeMachineCredentialIsItsOrg(t *testing.T) {
	r, _ := newResolver(newFake())
	ctx := auth.WithMachineToken(context.Background(), &fat.Principal{OrgID: "acme", ActingUserID: "alice"})
	scope, err := r.ListScope(ctx, "alice", "", nil)
	if err != nil || scope == nil || scope.OrgID != "acme" || scope.IncludeUnassigned {
		t.Fatalf("unnamed: %+v, %v; want the credential's org (not the default) only", scope, err)
	}
	ctx = auth.WithMachineToken(context.Background(), &fat.Principal{OrgID: "home", ActingUserID: "alice"})
	if scope, err := r.ListScope(ctx, "alice", "", nil); err != nil || scope == nil || scope.OrgID != "home" || !scope.IncludeUnassigned {
		t.Fatalf("a credential of the default org: %+v, %v; want home with unassigned rows", scope, err)
	}
	if _, err := r.ListScope(ctx, "alice", "acme", nil); svcerr.Code(err) != connect.CodePermissionDenied || reasonOf(err) != ReasonOrgMismatch {
		t.Fatalf("another org: %v, want PermissionDenied %s", err, ReasonOrgMismatch)
	}

	// The acting user has left the credential's org: it lists nothing of it,
	// named or not.
	left := newFake()
	delete(left.members["alice"], "acme")
	r, _ = newResolver(left)
	ctx = auth.WithMachineToken(context.Background(), &fat.Principal{OrgID: "acme", ActingUserID: "alice"})
	for _, named := range []string{"", "acme"} {
		if _, err := r.ListScope(ctx, "alice", named, nil); svcerr.Code(err) != connect.CodePermissionDenied || reasonOf(err) != ReasonNotOrgMember {
			t.Fatalf("a credential whose user left its org, org_id %q: %v, want PermissionDenied %s", named, err, ReasonNotOrgMember)
		}
	}
}

func TestInProject(t *testing.T) {
	acme := "acme"
	cases := map[string]struct {
		project    *string
		named, def string
		want       string
		refused    bool
	}{
		"the project's org decides":       {project: &acme, def: "home", want: "acme"},
		"naming the project's org":        {project: &acme, named: "acme", want: "acme"},
		"naming another org is refused":   {project: &acme, named: "home", refused: true},
		"no project org: the named org":   {named: "acme", def: "home", want: "acme"},
		"no project org: the default org": {def: "home", want: "home"},
		"no orgs at all":                  {want: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := InProject(tc.project, tc.named, tc.def)
			if tc.refused {
				if svcerr.Code(err) != connect.CodeFailedPrecondition {
					t.Fatalf("err = %v, want FailedPrecondition", err)
				}
				return
			}
			if err != nil || (got == nil) != (tc.want == "") || (got != nil && *got != tc.want) {
				t.Fatalf("got %v, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// Membership is the whole answer for one org, cached like IsMember; a nil
// resolver has no orgs, and an outage is an error, never a negative.
func TestMembership(t *testing.T) {
	src := newFake()
	src.roles = map[string]map[string]string{"alice": {"acme": RoleAdmin}}
	r, _ := newResolver(src)
	ctx := context.Background()

	m, ok, err := r.Membership(ctx, "alice", "acme")
	if err != nil || !ok || !m.Member || m.Role != RoleAdmin || m.OrgID != "acme" {
		t.Fatalf("member: %+v ok=%v err=%v", m, ok, err)
	}
	calls := src.calls
	if _, _, _ = r.Membership(ctx, "alice", "acme"); src.calls != calls {
		t.Fatalf("a second ask within the TTL went to control-plane")
	}
	if m, ok, err = r.Membership(ctx, "alice", "globex"); err != nil || !ok || m.Member {
		t.Fatalf("non-member: %+v ok=%v err=%v", m, ok, err)
	}
	var none *Resolver
	if _, ok, err = none.Membership(ctx, "alice", "acme"); ok || err != nil {
		t.Fatalf("no orgs: ok=%v err=%v", ok, err)
	}
	down := newFake()
	down.err = errors.New("control plane down")
	rd, _ := newResolver(down)
	if _, _, err = rd.Membership(ctx, "alice", "acme"); err == nil {
		t.Fatal("an outage must be an error")
	}
}

// memberSince is a Source answering a member with when their membership
// began, or with no start (a control plane that predates the field).
type memberSince struct {
	member bool
	since  time.Time
	err    error
}

func (m *memberSince) ResolveOrgMembership(_ context.Context, _, orgID string) (accesstokenclient.OrgMembership, error) {
	if m.err != nil {
		return accesstokenclient.OrgMembership{}, m.err
	}
	out := accesstokenclient.OrgMembership{OrgID: orgID, Member: m.member}
	if m.member {
		out.MemberSince = m.since
	}
	return out, nil
}

// MemberSince is a member's current membership start; there is none for a
// non-member, an old control plane, a deployment without the rpc and no
// orgs; an outage is an error.
func TestMemberSince(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		src   Source
		since time.Time
		ok    bool
		err   bool
	}{
		{"a member", &memberSince{member: true, since: at}, at, true, false},
		{"a member of an old control plane", &memberSince{member: true}, time.Time{}, false, false},
		{"a non-member", &memberSince{member: false, since: at}, time.Time{}, false, false},
		{"no rpc", &memberSince{err: accesstokenclient.ErrUnsupported}, time.Time{}, false, false},
		{"an outage", &memberSince{err: errors.New("control plane down")}, time.Time{}, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			since, ok, err := New(tc.src).MemberSince(ctx, "alice", "acme")
			if (err != nil) != tc.err || ok != tc.ok || !since.Equal(tc.since) {
				t.Fatalf("got since=%v ok=%v err=%v", since, ok, err)
			}
		})
	}
	var none *Resolver
	if _, ok, err := none.MemberSince(ctx, "alice", "acme"); ok || err != nil {
		t.Fatalf("no orgs: ok=%v err=%v", ok, err)
	}
}

// departedAt is a Source answering a non-member with their last departure,
// or with none (they never left, or a control plane that predates the field).
type departedAt struct {
	member bool
	at     time.Time
	err    error
}

func (d *departedAt) ResolveOrgMembership(_ context.Context, _, orgID string) (accesstokenclient.OrgMembership, error) {
	if d.err != nil {
		return accesstokenclient.OrgMembership{}, d.err
	}
	out := accesstokenclient.OrgMembership{OrgID: orgID, Member: d.member}
	if !d.member {
		out.DepartedAt = d.at
	}
	return out, nil
}

// DepartedAt is a non-member's most recent departure; there is none for a
// member, someone who never left (or an old control plane), a deployment
// without the rpc and no orgs; an outage is an error.
func TestDepartedAt(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		src  Source
		at   time.Time
		ok   bool
		err  bool
	}{
		{"a departed non-member", &departedAt{at: at}, at, true, false},
		{"never left, or an old control plane", &departedAt{}, time.Time{}, false, false},
		{"a member", &departedAt{member: true, at: at}, time.Time{}, false, false},
		{"no rpc", &departedAt{err: accesstokenclient.ErrUnsupported}, time.Time{}, false, false},
		{"an outage", &departedAt{err: errors.New("control plane down")}, time.Time{}, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, err := New(tc.src).DepartedAt(ctx, "alice", "acme")
			if (err != nil) != tc.err || ok != tc.ok || !got.Equal(tc.at) {
				t.Fatalf("got at=%v ok=%v err=%v", got, ok, err)
			}
		})
	}
	var none *Resolver
	if _, ok, err := none.DepartedAt(ctx, "alice", "acme"); ok || err != nil {
		t.Fatalf("no orgs: ok=%v err=%v", ok, err)
	}
}

// liveCount is a Source answering a member with a live-member count, or none
// (a control plane that predates the field), or a refusal.
type liveCount struct {
	member bool
	count  *int32
	err    error
	calls  int
}

func (l *liveCount) ResolveOrgMembership(_ context.Context, _, orgID string) (accesstokenclient.OrgMembership, error) {
	l.calls++
	if l.err != nil {
		return accesstokenclient.OrgMembership{}, l.err
	}
	m := accesstokenclient.OrgMembership{OrgID: orgID, Member: l.member}
	if l.member && l.count != nil {
		m.OrgLiveMembers, m.OrgLiveMembersKnown = *l.count, true
	}
	return m, nil
}

// LiveMembersFresh maps control-plane's answer onto (count, known): a member's
// count when it has one; unknown for a non-member, an old control plane, a
// deployment that does not support the rpc and no org; an outage is an error.
// It always asks (never a cached answer).
func TestLiveMembersFresh(t *testing.T) {
	two := int32(2)
	for _, tc := range []struct {
		name      string
		src       *liveCount
		orgID     string
		n         int
		known, ok bool
	}{
		{name: "a member's count", src: &liveCount{member: true, count: &two}, orgID: "acme", n: 2, known: true, ok: true},
		{name: "an old control plane gives no count", src: &liveCount{member: true}, orgID: "acme", ok: true},
		{name: "not a member is told nothing", src: &liveCount{member: false, count: &two}, orgID: "acme", ok: true},
		{name: "a control plane without the rpc", src: &liveCount{err: fmt.Errorf("x: %w", accesstokenclient.ErrUnsupported)}, orgID: "acme", ok: true},
		{name: "no org asks nothing", src: &liveCount{member: true, count: &two}, ok: true},
		{name: "an outage is an error", src: &liveCount{err: errors.New("down")}, orgID: "acme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(tc.src)
			n, known, err := r.LiveMembersFresh(context.Background(), "alice", tc.orgID)
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v", err)
			}
			if n != tc.n || known != tc.known {
				t.Fatalf("got (%d, %v), want (%d, %v)", n, known, tc.n, tc.known)
			}
			calls := tc.src.calls
			_, _, _ = r.LiveMembersFresh(context.Background(), "alice", tc.orgID)
			if tc.orgID != "" && tc.src.calls != calls+1 {
				t.Fatal("LiveMembersFresh asks every time")
			}
		})
	}
	var nilResolver *Resolver
	if n, known, err := nilResolver.LiveMembersFresh(context.Background(), "alice", "acme"); n != 0 || known || err != nil {
		t.Fatal("a deployment with no orgs knows no count")
	}
}
