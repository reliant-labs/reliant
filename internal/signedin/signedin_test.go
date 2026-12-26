// Copyright (c) 2026 Reliant Labs
package signedin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
)

const user = "user-1"

// fakes records what a look did, in order.
type fakes struct {
	mu       sync.Mutex
	calls    []string
	settled  bool
	err      error
	zoneErr  error
	block    chan struct{}
	panics   bool
	noPerson bool
}

func (f *fakes) RecordTimezone(_ context.Context, userID, timezone string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "zone "+userID+" "+timezone)
	return f.zoneErr
}

func (f *fakes) EnsureDefaultTriggers(ctx context.Context) (bool, error) {
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "defaults")
	if f.panics {
		panic("boom")
	}
	if uid, _ := auth.GetUserIDFromContext(ctx); uid != user {
		f.noPerson = true
	}
	return f.settled, f.err
}

func (f *fakes) made() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakes) ensures() int {
	n := 0
	for _, c := range f.made() {
		if c == "defaults" {
			n++
		}
	}
	return n
}

func onboarded(context.Context) (*controlplane.Account, error) {
	return &controlplane.Account{ExternalID: user, OnboardingCompleted: true, CreatedAt: time.Now()}, nil
}

func personCtx() context.Context {
	return auth.WithCredential(auth.WithUser(context.Background(), user, "", ""), auth.CredentialSession)
}

func newObserver(f *fakes) (*Observer, *time.Time) {
	o := New(Deps{Timezones: f, Defaults: f})
	now := time.Now()
	o.now = func() time.Time { return now }
	return o, &now
}

func seen(o *Observer, zone string, account AccountFunc) {
	o.Seen(personCtx(), user, zone, account)
	o.Wait()
}

// A person who has just finished onboarding gets the default workflows at
// once, after their time zone is recorded, so these start in it.
func TestALookRecordsTheZoneThenEnsuresTheDefaults(t *testing.T) {
	f := &fakes{settled: true}
	o, _ := newObserver(f)
	seen(o, "Europe/Berlin", onboarded)
	if want := []string{"zone " + user + " Europe/Berlin", "defaults"}; !slices.Equal(f.made(), want) {
		t.Fatalf("calls = %v, want %v", f.made(), want)
	}
	if f.noPerson {
		t.Fatal("the defaults were ensured without the person on the context")
	}
}

// The request path never waits for, or fails with, a look.
func TestSeenNeverBlocksOrFailsTheCaller(t *testing.T) {
	f := &fakes{settled: true, block: make(chan struct{})}
	o, _ := newObserver(f)

	done := make(chan struct{})
	go func() {
		o.Seen(personCtx(), user, "", onboarded)
		close(done)
	}()
	testkit.Receive(t, "Seen to return while the look is still blocked", (<-chan struct{})(done))
	close(f.block)
	o.Wait()

	p := &fakes{panics: true}
	o, _ = newObserver(p)
	seen(o, "", onboarded) // a panic is recovered, not the process's
	if p.ensures() != 1 {
		t.Fatalf("a panicking look ran %d times", p.ensures())
	}
}

// A settled person is not looked at again; anyone else is, after an hour.
func TestSeenLooksOncePerSettledPersonAndRetriesTheRestLater(t *testing.T) {
	f := &fakes{settled: true}
	o, _ := newObserver(f)
	for range 3 {
		seen(o, "", onboarded)
	}
	if f.ensures() != 1 {
		t.Fatalf("a settled person was looked at %d times", f.ensures())
	}

	for name, tc := range map[string]struct {
		fakes   *fakes
		account AccountFunc
	}{
		"not onboarded": {&fakes{settled: true}, func(context.Context) (*controlplane.Account, error) {
			return &controlplane.Account{ExternalID: user}, nil
		}},
		"someone else's account": {&fakes{settled: true}, func(context.Context) (*controlplane.Account, error) {
			return &controlplane.Account{ExternalID: "other", OnboardingCompleted: true}, nil
		}},
		"account unreadable": {&fakes{settled: true}, func(context.Context) (*controlplane.Account, error) {
			return nil, errors.New("down")
		}},
		"nothing to run it in": {&fakes{settled: false}, onboarded},
		"failed":               {&fakes{err: errors.New("temporal down")}, onboarded},
		"zone not recorded":    {&fakes{settled: true, zoneErr: errors.New("db down")}, onboarded},
	} {
		t.Run(name, func(t *testing.T) {
			accounts := 0
			o, now := newObserver(tc.fakes)
			account := func(ctx context.Context) (*controlplane.Account, error) {
				accounts++
				return tc.account(ctx)
			}
			seen(o, "UTC", account)
			seen(o, "UTC", account)
			if accounts != 1 {
				t.Fatalf("looked %d times within the hour, want 1", accounts)
			}
			*now = now.Add(retryAfter + time.Minute)
			seen(o, "UTC", account)
			if accounts != 2 {
				t.Fatalf("looked %d times after the hour, want 2", accounts)
			}
		})
	}
}

// A person settled by a call with no zone is looked at once more when one
// arrives, so it is recorded.
func TestAZoneArrivingLaterIsLookedAtOnce(t *testing.T) {
	f := &fakes{settled: true}
	o, _ := newObserver(f)
	seen(o, "", onboarded)
	seen(o, "", onboarded)
	seen(o, "Asia/Tokyo", onboarded)
	seen(o, "Asia/Tokyo", onboarded)
	seen(o, "", onboarded)
	want := []string{"defaults", "zone " + user + " Asia/Tokyo", "defaults"}
	if !slices.Equal(f.made(), want) {
		t.Fatalf("calls = %v, want %v", f.made(), want)
	}
}

// Without a control plane there is no onboarding: the zone is still recorded,
// and no workflow is turned on.
func TestWithoutAnAccountOnlyTheZoneIsRecorded(t *testing.T) {
	f := &fakes{settled: true}
	o, _ := newObserver(f)
	call(t, o, personCtx(), http.Header{TimezoneHeader: {"Europe/Paris"}})
	call(t, o, personCtx(), http.Header{TimezoneHeader: {"Europe/Paris"}})
	if want := []string{"zone " + user + " Europe/Paris"}; !slices.Equal(f.made(), want) {
		t.Fatalf("calls = %v, want %v", f.made(), want)
	}
}

type fakeAccounts struct{ bearers []string }

func (a *fakeAccounts) GetCurrentAccount(_ context.Context, jwt string) (*controlplane.Account, error) {
	a.bearers = append(a.bearers, jwt)
	return &controlplane.Account{ExternalID: user, OnboardingCompleted: true}, nil
}

// call runs one unary call through o's interceptor and waits for its look.
func call(t *testing.T, o *Observer, ctx context.Context, header http.Header) {
	t.Helper()
	called := false
	next := connect.UnaryFunc(func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) {
		called = true
		return connect.NewResponse(&struct{}{}), nil
	})
	req := connect.NewRequest(&struct{}{})
	for k, v := range header {
		req.Header()[k] = v
	}
	if _, err := o.Interceptor().WrapUnary(next)(ctx, req); err != nil || !called {
		t.Fatalf("the call was changed: err=%v called=%v", err, called)
	}
	o.Wait()
}

// The interceptor reads a person's own bearer and time zone, never changes
// the call, and passes a call whose look fails exactly as it came.
func TestInterceptorObservesPeopleAndPassesTheCallThrough(t *testing.T) {
	f := &fakes{err: errors.New("broken")}
	accounts := &fakeAccounts{}
	o := New(Deps{Timezones: f, Defaults: f, Accounts: accounts})

	// A machine's or software's credential is not a person's.
	software := auth.WithCredential(auth.WithUser(context.Background(), user, "", ""), auth.CredentialOAuthClient)
	call(t, o, software, http.Header{"Authorization": {"Bearer tok"}})
	// No bearer: nothing to read the account with.
	call(t, o, personCtx(), http.Header{})
	if len(f.made()) != 0 {
		t.Fatalf("looked at a caller it should not have: %v", f.made())
	}

	call(t, o, personCtx(), http.Header{"Authorization": {"Bearer tok"}, TimezoneHeader: {"America/New_York"}})
	want := []string{"zone " + user + " America/New_York", "defaults"}
	if !slices.Equal(f.made(), want) || !slices.Equal(accounts.bearers, []string{"tok"}) {
		t.Fatalf("calls=%v bearers=%v, want one look with the caller's bearer and zone", f.made(), accounts.bearers)
	}
}
