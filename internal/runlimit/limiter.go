// Package runlimit limits how fast a service account's keys start runs, and
// how many runs they keep live (dev-docs/design/reliant-engine.md §8.3).
//
// Four limits, each checked on every start a service-account key makes:
//
//   - runs one key may start per minute;
//   - runs one org's keys together may start per minute;
//   - runs one key may have pending or active at once;
//   - runs one org's keys together may have pending or active at once.
//
// The defaults are the API server's config; an org's org_run_limits row
// overrides any of them. Only a service account (auth.IsServiceAccount) is
// limited: a person's session, personal access token or daemon credential is
// admitted without a read.
//
// # Scope: the counts are in Postgres, not in process
//
// The API runs as several replicas, and an in-process token bucket would
// admit up to the replica count times each limit. An active-run limit cannot
// be in process at all: whether a run is still live is the workflows table's
// to say, and a run outlives the replica that started it. So an admission
// takes the org's transaction-scoped advisory lock, counts the org's and the
// key's rows in service_account_run_starts, and writes its own, in one
// transaction (store.AdmitRunStart). A start already costs several writes
// (the chat, the workflow, the first message); one more short transaction
// per service-account start is noise beside it, and a database outage fails
// the start either way.
//
// # The seam
//
// Every run start a service account makes passes Admit before it delegates,
// Bind once the run's id is known, and Release when it failed before it
// delegated. RunService.StartRun (internal/handlers/run) does; a
// reliant.engine.v1 StartRun that does not delegate to it must do the same.
//
// Built by hand (runlimit.New(Deps)) by the composition root.
//
//forge:exclude-contract: a concrete admission service built by hand with a plain Deps; its callers declare the narrow role they need
package runlimit

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/store"
)

// Default is each limit's built-in default: conservative, for a design
// partner's app driving runs from its backend. A deployment sets its own in
// ApiServerConfig; an org that needs more gets an org_run_limits row.
var Default = store.RunStartLimits{
	KeyStartsPerMinute: 20,
	KeyMaxActiveRuns:   10,
	OrgStartsPerMinute: 60,
	OrgMaxActiveRuns:   25,
}

const (
	// InFlight is how long an admitted start that has not bound its run yet
	// counts as an active run. A start is synchronous and takes seconds; one
	// that never bound (its replica died mid-start) stops holding a slot
	// after this.
	InFlight = 2 * time.Minute
	// activeRetryAfter is the wait an active-run refusal suggests. Nothing
	// says when a live run ends, so it is a polling interval, not a promise.
	activeRetryAfter = 30 * time.Second
)

// Limiter admits service-account run starts. A nil *Limiter admits every
// start.
type Limiter struct {
	store  Store
	limits store.RunStartLimits
	now    func() time.Time
	newID  func() string
}

// New builds a Limiter.
func New(d Deps) *Limiter {
	l := &Limiter{store: d.Store, limits: withDefaults(d.Limits), now: d.Now, newID: d.NewID}
	if l.now == nil {
		l.now = time.Now
	}
	if l.newID == nil {
		l.newID = func() string { return uuid.NewString() }
	}
	return l
}

// withDefaults fills each zero (or negative) limit with Default's.
func withDefaults(l store.RunStartLimits) store.RunStartLimits {
	pick := func(v, def int) int {
		if v > 0 {
			return v
		}
		return def
	}
	return store.RunStartLimits{
		KeyStartsPerMinute: pick(l.KeyStartsPerMinute, Default.KeyStartsPerMinute),
		KeyMaxActiveRuns:   pick(l.KeyMaxActiveRuns, Default.KeyMaxActiveRuns),
		OrgStartsPerMinute: pick(l.OrgStartsPerMinute, Default.OrgStartsPerMinute),
		OrgMaxActiveRuns:   pick(l.OrgMaxActiveRuns, Default.OrgMaxActiveRuns),
	}
}

// Limits returns the deployment's defaults this Limiter applies.
func (l *Limiter) Limits() store.RunStartLimits { return l.limits }

// Admission is one admitted service-account start. A nil *Admission is a
// start no limit applies to; its methods do nothing.
type Admission struct {
	store Store
	id    string
}

// Admit decides whether ctx's caller may start one more run. A caller that is
// not a service account is admitted with a nil Admission and no read. A
// service account over one of its limits is refused with LimitedError; one
// under all of them gets an Admission it must Bind or Release.
func (l *Limiter) Admit(ctx context.Context) (*Admission, error) {
	if l == nil || !auth.IsServiceAccount(ctx) {
		return nil, nil
	}
	p, ok := auth.MachineTokenFromContext(ctx)
	if !ok || p.TokenID == "" {
		// Only an access token binds as a service account, and it always
		// carries its principal; a context with one and not the other is a
		// bug, and an unlimited start is the wrong way to find it.
		return nil, svcerr.Internal("service account has no access-token principal")
	}
	now := l.now()
	id := l.newID()
	got, err := l.store.AdmitRunStart(ctx, store.RunStartAdmitArgs{
		ID:       id,
		OrgID:    p.OrgID,
		TokenID:  p.TokenID,
		Now:      now,
		InFlight: InFlight,
		Defaults: l.limits,
	})
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to check the run-start limits"), err)
	}
	if !got.Admitted {
		wait := activeRetryAfter
		if !got.RetryAt.IsZero() {
			wait = got.RetryAt.Sub(now)
		}
		return nil, LimitedError(got.Exceeded, got.Limit, wait)
	}
	return &Admission{store: l.store, id: id}, nil
}

// Bind records the run the admitted start made, so it counts towards the
// active-run limits for as long as it is live.
func (a *Admission) Bind(ctx context.Context, runID string) error {
	if a == nil {
		return nil
	}
	return a.store.BindRunStart(context.WithoutCancel(ctx), a.id, runID)
}

// Release gives back the slot of a start that failed before it delegated:
// no run was started, so it counts towards no limit.
func (a *Admission) Release(ctx context.Context) error {
	if a == nil {
		return nil
	}
	return a.store.ReleaseRunStart(context.WithoutCancel(ctx), a.id)
}

// LimitedError is the refusal of a start over limit: RESOURCE_EXHAUSTED,
// reason rate_limited, with the wait in a Retry-After header (whole seconds,
// at least one) and in a google.rpc.RetryInfo detail.
func LimitedError(limit store.RunStartLimit, value int, retryAfter time.Duration) error {
	secs := int64(math.Ceil(retryAfter.Seconds()))
	if secs < 1 {
		secs = 1
	}
	err := svcerr.ResourceExhausted(fmt.Sprintf("run-start limit reached: %s (%s); retry after %ds", describe(limit, value), limit, secs))
	err = svcerr.WithReason(err, errreason.RateLimited)
	err = svcerr.WithMetadata(err, errreason.RetryAfterHeader, strconv.FormatInt(secs, 10))
	return svcerr.WithDetail(err, &errdetails.RetryInfo{RetryDelay: durationpb.New(time.Duration(secs) * time.Second)})
}

// describe says a limit in words, for the refusal's message.
func describe(limit store.RunStartLimit, value int) string {
	switch limit {
	case store.RunStartLimitKeyRate:
		return fmt.Sprintf("this key may start %d runs per minute", value)
	case store.RunStartLimitOrgRate:
		return fmt.Sprintf("this org's keys may start %d runs per minute", value)
	case store.RunStartLimitKeyActive:
		return fmt.Sprintf("this key may have %d runs active at once", value)
	case store.RunStartLimitOrgActive:
		return fmt.Sprintf("this org's keys may have %d runs active at once", value)
	default:
		return fmt.Sprintf("limit %d", value)
	}
}
