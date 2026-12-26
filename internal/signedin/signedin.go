// Copyright (c) 2026 Reliant Labs

// Package signedin does, once, what a person's account is due as soon as they
// use Reliant: it records their time zone, and turns on the workflows that are
// on by default.
//
// It runs on the paths every signed-in person hits, never in the browser
// alone, so a CLI-only or desktop-only person is covered too: the API's user
// chain (Interceptor) and the login broker's /auth/session (Seen, for the
// app's cookie session). Either way it is best effort and off the request's
// path: Seen returns at once, the work runs in the background under its own
// deadline, and a failure is logged and retried later, never returned.
//
// A look records the time zone the call carries, then, for a person the
// control plane says has completed onboarding, ensures their default
// triggers. Both are idempotent. Each person is looked at once a process per
// final answer, and at most once an hour until then. A final answer reached
// without a time zone (a CLI call, or a sign-in that sends none) settles them
// only for calls that send none either: the first call that carries a zone
// looks once more.
//
//forge:exclude-contract: a concrete hook built by hand with a plain Deps; its collaborators are consumer-declared interfaces here, and its callers hold the concrete *Observer
package signedin

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
)

// TimezoneHeader names the caller's IANA time zone on a request: the web and
// desktop app send the browser's (api/transport.ts).
const TimezoneHeader = "Reliant-Time-Zone"

const (
	// retryAfter is how long a person who could not be settled (not
	// onboarded yet, an outage, no project) waits to be looked at again.
	retryAfter = time.Hour
	// runTimeout bounds one look, which runs off the request's path.
	runTimeout = 30 * time.Second
)

// Timezones saves the time zone a person was seen in when they have none, and
// ignores an empty or unknown one. *triggers.Timezones satisfies it.
type Timezones interface {
	RecordTimezone(ctx context.Context, userID, timezone string) error
}

// Defaults turns on what is on by default for the person ctx is bound to;
// settled reports that nothing is left to do for them. *trigger.Service
// satisfies it.
type Defaults interface {
	EnsureDefaultTriggers(ctx context.Context) (settled bool, err error)
}

// Accounts reads the caller's control-plane account with their token.
// controlplane.Service satisfies it.
type Accounts interface {
	GetCurrentAccount(ctx context.Context, jwt string) (*controlplane.Account, error)
}

// AccountFunc reads the person's control-plane account.
type AccountFunc func(ctx context.Context) (*controlplane.Account, error)

// Deps is what an Observer needs.
type Deps struct {
	Timezones Timezones
	Defaults  Defaults
	// Accounts reads accounts for Interceptor; nil is a deployment with no
	// control plane, so no onboarding to have completed: only time zones are
	// recorded.
	// forge:optional-dep
	Accounts Accounts
	// forge:optional-dep
	Logger *slog.Logger
}

// Observer looks at each signed-in person once, in the background.
type Observer struct {
	timezones Timezones
	defaults  Defaults
	accounts  Accounts
	logger    *slog.Logger
	now       func() time.Time

	mu sync.Mutex
	// next is when each person may be looked at again; running marks a
	// look in flight. zoneless marks a person settled by a look that knew
	// no time zone: a call carrying one is looked at once more.
	next     map[string]time.Time
	running  map[string]bool
	zoneless map[string]bool
	wg       sync.WaitGroup
}

// New is an Observer.
func New(d Deps) *Observer {
	logger := d.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Observer{
		timezones: d.Timezones, defaults: d.Defaults, accounts: d.Accounts, logger: logger, now: time.Now,
		next: map[string]time.Time{}, running: map[string]bool{}, zoneless: map[string]bool{},
	}
}

// Seen notes that userID, whom ctx is authenticated as, is using Reliant from
// timezone ("" when unknown), and returns at once. When the person is due a
// look it runs in the background, detached from ctx's cancellation but keeping
// its values (the user and credential that what it creates is written as).
// account reads their control-plane account; nil turns nothing on.
func (o *Observer) Seen(ctx context.Context, userID, timezone string, account AccountFunc) {
	if o == nil || userID == "" || !o.start(userID, timezone) {
		return
	}
	o.wg.Add(1)
	go func() {
		defer o.wg.Done()
		next := o.now().Add(retryAfter)
		zoneless := false
		defer func() {
			if r := recover(); r != nil {
				o.logger.ErrorContext(ctx, "signed-in look panicked", "user_id", userID, "panic", r)
			}
			o.finish(userID, next, zoneless)
		}()
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runTimeout)
		defer cancel()
		if o.look(runCtx, userID, timezone, account) {
			next = time.Time{}
			zoneless = timezone == ""
		}
	}()
}

// Wait blocks until every look in flight has ended: for tests and shutdown.
func (o *Observer) Wait() {
	if o != nil {
		o.wg.Wait()
	}
}

// start claims a look at userID when one is due and none is running: a
// person settled without a zone is due again when timezone names one.
func (o *Observer) start(userID, timezone string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.running[userID] {
		return false
	}
	if next, seen := o.next[userID]; seen {
		if next.IsZero() && (!o.zoneless[userID] || timezone == "") {
			return false
		}
		if !next.IsZero() && o.now().Before(next) {
			return false
		}
	}
	o.running[userID] = true
	return true
}

// finish records when userID may be looked at again: zero is never, in this
// process, except that a person settled zoneless may be looked at once more
// by a call carrying a time zone.
func (o *Observer) finish(userID string, next time.Time, zoneless bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.running, userID)
	o.next[userID] = next
	if zoneless {
		o.zoneless[userID] = true
	} else {
		delete(o.zoneless, userID)
	}
}

// look is one look, and true when nothing is left to do for the person. The
// time zone comes first, so what is turned on starts in it.
func (o *Observer) look(ctx context.Context, userID, timezone string, account AccountFunc) bool {
	settled := true
	if timezone != "" && o.timezones != nil {
		if err := o.timezones.RecordTimezone(ctx, userID, timezone); err != nil {
			o.logger.WarnContext(ctx, "could not record a person's time zone; looking again later", "user_id", userID, "error", err)
			settled = false
		}
	}
	if account == nil || o.defaults == nil {
		return settled
	}
	acct, err := account(ctx)
	if err != nil || acct == nil {
		o.logger.DebugContext(ctx, "default workflows: the account could not be read; looking again later", "user_id", userID, "error", err)
		return false
	}
	// The control plane answers for its token's subject, which is reliant's
	// user id: an account naming anyone else is not this person's.
	if acct.ExternalID == "" || acct.ExternalID != userID {
		o.logger.DebugContext(ctx, "default workflows: the account is not the caller's", "user_id", userID)
		return false
	}
	if !acct.OnboardingCompleted {
		return false
	}
	done, err := o.defaults.EnsureDefaultTriggers(ctx)
	if err != nil {
		o.logger.WarnContext(ctx, "could not turn on the default workflows; looking again later", "user_id", userID, "error", err)
		return false
	}
	return settled && done
}

// Interceptor looks at the person behind each authenticated call of the API's
// user chain: their app session or CLI login. With a control plane it needs a
// bearer it can read the account with (a cookie session is seen at
// /auth/session instead). It must run inside authentication. It never changes
// the call: it reads its headers and calls Seen, which returns at once.
func (o *Observer) Interceptor() connect.Interceptor {
	return &interceptor{o: o}
}

type interceptor struct{ o *Observer }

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
// account, an Engine end user or a machine-bound token, which are no person's
// own use of Reliant.
func (i *interceptor) observe(ctx context.Context, header interface{ Get(string) string }) {
	o := i.o
	if o == nil {
		return
	}
	switch auth.CredentialFromContext(ctx) {
	case auth.CredentialSession, auth.CredentialAccessToken, auth.CredentialBrowserSession:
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
	var account AccountFunc
	if o.accounts != nil {
		bearer := auth.BearerToken(header.Get("Authorization"))
		if bearer == "" {
			return
		}
		accounts := o.accounts
		account = func(ctx context.Context) (*controlplane.Account, error) {
			return accounts.GetCurrentAccount(ctx, bearer)
		}
	}
	o.Seen(ctx, userID, strings.TrimSpace(header.Get(TimezoneHeader)), account)
}
