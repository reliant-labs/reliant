// Copyright (c) 2026 Reliant Labs

// Package briefdefault turns the daily brief on, once, for people who
// onboarded before it was on by default (owner, 2026-12: the brief is on by
// default for everyone, existing users included).
//
// It runs on the paths every signed-in person hits, never in the browser
// alone, so a CLI-only or desktop-only person is covered too: the API's user
// chain (Interceptor, for a caller whose bearer the control plane reads) and
// the login broker's /auth/session (Seen, for the app's cookie session).
// Either way it is best effort and off the request's path: Seen returns at
// once, the work runs in the background under its own deadline, and a
// failure is logged and retried later, never returned.
//
// What it decides from is the control plane's account (onboarding completed,
// and not in the last day, when onboarding's own brief step is the person's
// answer); what it does is trigger.Service.EnsureDefaultBrief, which is
// idempotent and never touches a person who turned the brief off or already
// has one. Each person is looked at once a process per final answer, and at
// most once an hour until then. A final answer reached without the person's
// time zone (a CLI call, or a sign-in that sends none) settles them only for
// calls that send none either: the first call that carries a zone looks once
// more, so EnsureDefaultBrief can move a brief it turned on in UTC to it.
//
//forge:exclude-contract: a concrete hook built by hand with a plain Deps; its collaborators (Brief, Accounts) are consumer-declared interfaces here, and its callers hold the concrete *Ensurer
package briefdefault

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/handlers/trigger"
)

// TimezoneHeader names the caller's IANA time zone on a request: the web and
// desktop app send the browser's (api/transport.ts), so a brief turned on
// from an RPC runs at 08:00 where the person is.
const TimezoneHeader = "Reliant-Time-Zone"

const (
	// retryAfter is how long a person whose brief could not be settled
	// (not onboarded yet, an outage, no project) waits to be looked at again.
	retryAfter = time.Hour
	// onboardingGrace leaves a person who onboarded in the last day to
	// onboarding's own brief step, whose answer arrives right after.
	onboardingGrace = 24 * time.Hour
	// runTimeout bounds one look, which runs off the request's path.
	runTimeout = 30 * time.Second
)

// Brief turns the brief on for the person ctx is bound to.
// *trigger.Service satisfies it.
type Brief interface {
	EnsureDefaultBrief(ctx context.Context, timezone string) (trigger.DefaultBriefOutcome, error)
}

// Accounts reads the caller's control-plane account with their token.
// controlplane.Service satisfies it.
type Accounts interface {
	GetCurrentAccount(ctx context.Context, jwt string) (*controlplane.Account, error)
}

// AccountFunc reads the person's control-plane account.
type AccountFunc func(ctx context.Context) (*controlplane.Account, error)

// Deps is what an Ensurer needs.
type Deps struct {
	// Brief turns the brief on; nil builds no Ensurer (New returns nil, which
	// does nothing).
	// forge:optional-dep
	Brief Brief
	// Accounts reads accounts for Interceptor; nil leaves the interceptor a
	// pass-through (Seen still works with an account it is handed).
	// forge:optional-dep
	Accounts Accounts
	// forge:optional-dep
	Logger *slog.Logger
}

// Ensurer looks at each signed-in person once, in the background.
type Ensurer struct {
	brief    Brief
	accounts Accounts
	logger   *slog.Logger
	now      func() time.Time

	mu sync.Mutex
	// next is when each person may be looked at again; running marks a
	// look in flight. zoneless marks a person settled by a look that knew
	// no time zone: a call carrying one is looked at once more.
	next     map[string]time.Time
	running  map[string]bool
	zoneless map[string]bool
	wg       sync.WaitGroup
}

// New is an Ensurer, or nil (which does nothing) without a Brief.
func New(d Deps) *Ensurer {
	if d.Brief == nil {
		return nil
	}
	logger := d.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Ensurer{
		brief: d.Brief, accounts: d.Accounts, logger: logger, now: time.Now,
		next: map[string]time.Time{}, running: map[string]bool{}, zoneless: map[string]bool{},
	}
}

// Seen notes that userID, whom ctx is authenticated as, is using Reliant, and
// returns at once. When the person is due a look, it reads their account and
// turns their brief on if they need it, in the background, detached from
// ctx's cancellation but keeping its values (the user and credential that
// EnsureDefaultBrief and the trigger it creates are written as).
func (e *Ensurer) Seen(ctx context.Context, userID, timezone string, account AccountFunc) {
	if e == nil || userID == "" || account == nil || !e.start(userID, timezone) {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		next := e.now().Add(retryAfter)
		zoneless := false
		defer func() {
			if r := recover(); r != nil {
				e.logger.ErrorContext(ctx, "daily brief default: a look panicked", "user_id", userID, "panic", r)
			}
			e.finish(userID, next, zoneless)
		}()
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runTimeout)
		defer cancel()
		if outcome, settled := e.run(runCtx, userID, timezone, account); settled {
			next = time.Time{}
			// Kept and unavailable cannot change with a zone: only a brief
			// the server turned on can still move to the person's.
			zoneless = timezone == "" && (outcome == trigger.DefaultBriefCreated || outcome == trigger.DefaultBriefDecided)
		}
	}()
}

// Wait blocks until every look in flight has ended: for tests and shutdown.
func (e *Ensurer) Wait() {
	if e != nil {
		e.wg.Wait()
	}
}

// start claims a look at userID when one is due and none is running: a
// person settled without a zone is due again when timezone names one.
func (e *Ensurer) start(userID, timezone string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running[userID] {
		return false
	}
	if next, seen := e.next[userID]; seen {
		if next.IsZero() && (!e.zoneless[userID] || timezone == "") {
			return false
		}
		if !next.IsZero() && e.now().Before(next) {
			return false
		}
	}
	e.running[userID] = true
	return true
}

// finish records when userID may be looked at again: zero is never, in this
// process (their brief is settled), except that a person settled zoneless
// may be looked at once more by a call carrying a time zone.
func (e *Ensurer) finish(userID string, next time.Time, zoneless bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.running, userID)
	e.next[userID] = next
	if zoneless {
		e.zoneless[userID] = true
	} else {
		delete(e.zoneless, userID)
	}
}

// run is one look: what EnsureDefaultBrief did, and true when the person's
// brief is settled for good.
func (e *Ensurer) run(ctx context.Context, userID, timezone string, account AccountFunc) (trigger.DefaultBriefOutcome, bool) {
	acct, err := account(ctx)
	if err != nil || acct == nil {
		e.logger.DebugContext(ctx, "daily brief default: the account could not be read; looking again later", "user_id", userID, "error", err)
		return "", false
	}
	// The control plane answers for its token's subject, which is reliant's
	// user id: an account naming anyone else is not this person's.
	if acct.ExternalID == "" || acct.ExternalID != userID {
		e.logger.DebugContext(ctx, "daily brief default: the account is not the caller's", "user_id", userID)
		return "", false
	}
	if !acct.OnboardingCompleted {
		return "", false
	}
	if !acct.CreatedAt.IsZero() && e.now().Sub(acct.CreatedAt) < onboardingGrace {
		return "", false
	}
	outcome, err := e.brief.EnsureDefaultBrief(ctx, timezone)
	if err != nil {
		e.logger.WarnContext(ctx, "daily brief default: could not turn the brief on; looking again later", "user_id", userID, "error", err)
		return "", false
	}
	if outcome == trigger.DefaultBriefCreated {
		e.logger.InfoContext(ctx, "daily brief default: turned the brief on", "user_id", userID)
	}
	return outcome, outcome.Final()
}

// Interceptor looks at the person behind each authenticated call of the
// API's user chain whose bearer the control plane can read: an app session
// token or a CLI login. It must run inside authentication. It never changes
// the call: it reads its headers and calls Seen, which returns at once.
func (e *Ensurer) Interceptor() connect.Interceptor {
	return &interceptor{e: e}
}

type interceptor struct{ e *Ensurer }

func (i *interceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		i.observe(ctx, req.Header())
		return next(ctx, req)
	}
}

func (i *interceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (i *interceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		i.observe(ctx, conn.RequestHeader())
		return next(ctx, conn)
	}
}

// observe calls Seen for a person's own credential: never a service
// account, an Engine end user or a machine-bound token, which have no
// onboarding and no brief.
func (i *interceptor) observe(ctx context.Context, header interface{ Get(string) string }) {
	e := i.e
	if e == nil || e.accounts == nil {
		return
	}
	switch auth.CredentialFromContext(ctx) {
	case auth.CredentialSession, auth.CredentialAccessToken:
	default:
		return
	}
	if auth.IsServiceAccount(ctx) {
		return
	}
	if _, endUser := auth.EndUserID(ctx); endUser {
		return
	}
	// A token bound to a resource (a machine's) acts for that resource.
	if p, ok := auth.MachineTokenFromContext(ctx); ok && p.Resource != nil {
		return
	}
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok {
		return
	}
	bearer := auth.BearerToken(header.Get("Authorization"))
	if bearer == "" {
		return
	}
	accounts := e.accounts
	e.Seen(ctx, userID, strings.TrimSpace(header.Get(TimezoneHeader)), func(ctx context.Context) (*controlplane.Account, error) {
		return accounts.GetCurrentAccount(ctx, bearer)
	})
}
