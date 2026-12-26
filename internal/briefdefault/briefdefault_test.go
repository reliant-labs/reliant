// Copyright (c) 2026 Reliant Labs
package briefdefault

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/handlers/trigger"
)

const user = "user-1"

type fakeBrief struct {
	mu      sync.Mutex
	calls   []string // the time zones asked for
	outcome trigger.DefaultBriefOutcome
	err     error
	block   chan struct{}
	panics  bool
}

func (b *fakeBrief) EnsureDefaultBrief(ctx context.Context, tz string) (trigger.DefaultBriefOutcome, error) {
	if b.block != nil {
		<-b.block
	}
	b.mu.Lock()
	b.calls = append(b.calls, tz)
	b.mu.Unlock()
	if b.panics {
		panic("boom")
	}
	if uid, _ := auth.GetUserIDFromContext(ctx); uid != user {
		return "", errors.New("ensure ran without the person on its context")
	}
	return b.outcome, b.err
}

func (b *fakeBrief) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.calls)
}

func onboarded(context.Context) (*controlplane.Account, error) {
	return &controlplane.Account{ExternalID: user, OnboardingCompleted: true, CreatedAt: time.Now().Add(-30 * 24 * time.Hour)}, nil
}

func personCtx() context.Context {
	return auth.WithCredential(auth.WithUser(context.Background(), user, "", ""), auth.CredentialSession)
}

func newEnsurer(b *fakeBrief) (*Ensurer, *time.Time) {
	e := New(Deps{Brief: b})
	now := time.Now()
	e.now = func() time.Time { return now }
	return e, &now
}

// Seen returns at once, whatever the look does: a slow, failing or panicking
// ensure never holds up or fails the sign-in path.
func TestSeenNeverBlocksOrFailsTheCaller(t *testing.T) {
	b := &fakeBrief{outcome: trigger.DefaultBriefCreated, block: make(chan struct{})}
	e, _ := newEnsurer(b)

	done := make(chan struct{})
	go func() {
		e.Seen(personCtx(), user, "Europe/Berlin", onboarded)
		close(done)
	}()
	testkit.Receive(t, "Seen to return while the ensure is still blocked", (<-chan struct{})(done))
	close(b.block)
	e.Wait()
	if b.count() != 1 || b.calls[0] != "Europe/Berlin" {
		t.Fatalf("calls = %v, want one in the caller's zone", b.calls)
	}

	p := &fakeBrief{panics: true}
	e, _ = newEnsurer(p)
	e.Seen(personCtx(), user, "", onboarded)
	e.Wait() // a panic is recovered, not the process's
	if p.count() != 1 {
		t.Fatalf("panicking ensure ran %d times", p.count())
	}
}

// A settled answer is not asked again; a failure is, but only after an hour.
func TestSeenLooksOncePerSettledAnswerAndRetriesFailuresLater(t *testing.T) {
	b := &fakeBrief{outcome: trigger.DefaultBriefCreated}
	e, _ := newEnsurer(b)
	for i := 0; i < 3; i++ {
		e.Seen(personCtx(), user, "", onboarded)
		e.Wait()
	}
	if b.count() != 1 {
		t.Fatalf("a settled brief was looked at %d times", b.count())
	}

	f := &fakeBrief{err: errors.New("temporal down")}
	e, now := newEnsurer(f)
	e.Seen(personCtx(), user, "", onboarded)
	e.Wait()
	e.Seen(personCtx(), user, "", onboarded)
	e.Wait()
	if f.count() != 1 {
		t.Fatalf("a failed look was retried at once (%d)", f.count())
	}
	*now = now.Add(retryAfter + time.Minute)
	e.Seen(personCtx(), user, "", onboarded)
	e.Wait()
	if f.count() != 2 {
		t.Fatalf("a failed look was not retried after an hour (%d)", f.count())
	}
}

// A look that knew no time zone settles the person for calls that know none
// either, so a CLI-only person costs no database read per call, while the
// first call carrying a zone looks once more (EnsureDefaultBrief then moves a
// brief it turned on in UTC) and settles them for good.
func TestSeenLooksOnceMoreWhenAZoneArrivesAfterAZonelessAnswer(t *testing.T) {
	for _, outcome := range []trigger.DefaultBriefOutcome{trigger.DefaultBriefCreated, trigger.DefaultBriefDecided} {
		t.Run(string(outcome), func(t *testing.T) {
			b := &fakeBrief{outcome: outcome}
			e, _ := newEnsurer(b)
			for i := 0; i < 3; i++ {
				e.Seen(personCtx(), user, "", onboarded)
				e.Wait()
			}
			if b.count() != 1 {
				t.Fatalf("zoneless calls looked %d times, want once", b.count())
			}
			b.outcome = trigger.DefaultBriefDecided
			for i := 0; i < 3; i++ {
				e.Seen(personCtx(), user, "America/New_York", onboarded)
				e.Wait()
				e.Seen(personCtx(), user, "", onboarded)
				e.Wait()
			}
			if b.count() != 2 || b.calls[1] != "America/New_York" {
				t.Fatalf("calls = %v, want one more look, in the zone that arrived", b.calls)
			}
		})
	}

	// Kept (a brief the person set up) cannot move with a zone: no second look.
	b := &fakeBrief{outcome: trigger.DefaultBriefKept}
	e, _ := newEnsurer(b)
	e.Seen(personCtx(), user, "", onboarded)
	e.Wait()
	e.Seen(personCtx(), user, "America/New_York", onboarded)
	e.Wait()
	if b.count() != 1 {
		t.Fatalf("a kept brief was looked at again (%d)", b.count())
	}

	// A look that knew the zone is final for every later call.
	z := &fakeBrief{outcome: trigger.DefaultBriefCreated}
	e, _ = newEnsurer(z)
	e.Seen(personCtx(), user, "Europe/Berlin", onboarded)
	e.Wait()
	e.Seen(personCtx(), user, "America/New_York", onboarded)
	e.Wait()
	if z.count() != 1 {
		t.Fatalf("a brief settled in a known zone was looked at again (%d)", z.count())
	}
}

// Only a person who onboarded more than a day ago, per their own account, is
// turned on: a new person's answer is onboarding's brief step.
func TestSeenTurnsOnOnlyForPeopleWhoOnboardedBefore(t *testing.T) {
	cases := map[string]AccountFunc{
		"not onboarded": func(context.Context) (*controlplane.Account, error) {
			return &controlplane.Account{ExternalID: user, CreatedAt: time.Now().Add(-48 * time.Hour)}, nil
		},
		"onboarded today": func(context.Context) (*controlplane.Account, error) {
			return &controlplane.Account{ExternalID: user, OnboardingCompleted: true, CreatedAt: time.Now().Add(-time.Hour)}, nil
		},
		"someone else's account": func(context.Context) (*controlplane.Account, error) {
			return &controlplane.Account{ExternalID: "user-2", OnboardingCompleted: true}, nil
		},
		"unreadable": func(context.Context) (*controlplane.Account, error) { return nil, errors.New("cp down") },
	}
	for name, account := range cases {
		t.Run(name, func(t *testing.T) {
			b := &fakeBrief{outcome: trigger.DefaultBriefCreated}
			e, _ := newEnsurer(b)
			e.Seen(personCtx(), user, "", account)
			e.Wait()
			if b.count() != 0 {
				t.Fatal("the brief was turned on")
			}
		})
	}
}

type fakeAccounts struct {
	mu      sync.Mutex
	bearers []string
}

func (a *fakeAccounts) GetCurrentAccount(_ context.Context, jwt string) (*controlplane.Account, error) {
	a.mu.Lock()
	a.bearers = append(a.bearers, jwt)
	a.mu.Unlock()
	return onboarded(context.Background())
}

// The interceptor reads a person's own bearer and time zone, never changes
// the call, and passes a call whose ensure fails exactly as it came.
func TestInterceptorObservesPeopleAndPassesTheCallThrough(t *testing.T) {
	b := &fakeBrief{err: errors.New("broken")}
	accounts := &fakeAccounts{}
	e := New(Deps{Brief: b, Accounts: accounts})
	called := false
	next := connect.UnaryFunc(func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) {
		called = true
		return connect.NewResponse(&struct{}{}), nil
	})
	call := func(ctx context.Context, header http.Header) {
		t.Helper()
		req := connect.NewRequest(&struct{}{})
		for k, v := range header {
			req.Header()[k] = v
		}
		called = false
		if _, err := e.Interceptor().WrapUnary(next)(ctx, req); err != nil || !called {
			t.Fatalf("the call was changed: err=%v called=%v", err, called)
		}
		e.Wait()
	}

	// A machine's or software's credential is not a person's.
	software := auth.WithCredential(auth.WithUser(context.Background(), user, "", ""), auth.CredentialOAuthClient)
	call(software, http.Header{"Authorization": {"Bearer tok"}})
	// No bearer: nothing to read the account with.
	call(personCtx(), http.Header{})
	if b.count() != 0 {
		t.Fatalf("looked at a caller it should not have (%d)", b.count())
	}

	call(personCtx(), http.Header{"Authorization": {"Bearer tok"}, TimezoneHeader: {"America/New_York"}})
	if b.count() != 1 || b.calls[0] != "America/New_York" || accounts.bearers[0] != "tok" {
		t.Fatalf("calls=%v bearers=%v, want one look with the caller's bearer and zone", b.calls, accounts.bearers)
	}
}

func TestNilEnsurerDoesNothing(t *testing.T) {
	var e *Ensurer
	e.Seen(personCtx(), user, "", onboarded)
	e.Wait()
	if New(Deps{}) != nil {
		t.Fatal("an ensurer with no brief to turn on was built")
	}
}
