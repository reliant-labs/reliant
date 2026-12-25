// Copyright (c) 2025 Reliant Labs
package llm

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/logging"
)

// A run's model calls carry who their charge belongs to (the run, its org,
// its Engine end user and app) to Reliant's LLM gateway, which stamps it on
// the call's charge. The run's activity puts the attribution on the ctx it
// hands the driver (WithRunAttribution), the way it does the GatewayCall, and
// the Reliant gateway driver alone turns it into a signed header
// (RunAttributionAssertion, auth.RunAttributionHeader). No other driver reads
// it: a third-party provider never sees a run's identity or a signed
// assertion.

type runAttributionKey struct{}

// WithRunAttribution returns ctx carrying a: the model calls made with the
// returned ctx are attributed to a's run. Claims with no org or no run attach
// nothing, and ctx is returned as is.
func WithRunAttribution(ctx context.Context, a auth.RunAttributionClaims) context.Context {
	if !a.Complete() {
		return ctx
	}
	return context.WithValue(ctx, runAttributionKey{}, a)
}

// RunAttributionFrom is the attribution ctx carries, and whether it carries
// one.
func RunAttributionFrom(ctx context.Context) (auth.RunAttributionClaims, bool) {
	a, ok := ctx.Value(runAttributionKey{}).(auth.RunAttributionClaims)
	return a, ok
}

// runAttributionSecret is the process's INTERNAL_SERVICE_SECRET, which signs
// the assertion; nil or empty signs nothing (self-hosted, or a process with
// no secret), and the calls go unattributed.
var runAttributionSecret atomic.Pointer[string]

// ConfigureRunAttributionSecret sets the secret run-attribution assertions
// are signed with. A server role calls it once at boot, before any LLM call;
// "" turns attribution off.
func ConfigureRunAttributionSecret(secret string) {
	runAttributionSecret.Store(&secret)
}

// SetRunAttributionSecretForTest sets the signing secret for the length of a
// test.
func SetRunAttributionSecretForTest(tb testing.TB, secret string) {
	tb.Helper()
	prev := runAttributionSecret.Load()
	ConfigureRunAttributionSecret(secret)
	tb.Cleanup(func() { runAttributionSecret.Store(prev) })
}

// runAttributionSignFailed logs the first failure to sign, once per process:
// a failure that recurs would otherwise log on every model call.
var runAttributionSignFailed sync.Once

// RunAttributionAssertion is the signed assertion (auth.SignRunAttribution)
// of the attribution ctx carries, minted now: one per request, so a retried
// request sends a fresh one. ok is false when ctx carries no attribution, no
// secret is configured, or signing failed. A failure never fails the call:
// the call goes out unattributed, and the failure is logged once.
//
// Only the Reliant gateway driver may call it
// (TestOnlyTheGatewayDriverSendsRunAttribution).
func RunAttributionAssertion(ctx context.Context) (assertion string, ok bool) {
	a, ok := RunAttributionFrom(ctx)
	if !ok {
		return "", false
	}
	secret := runAttributionSecret.Load()
	if secret == nil || *secret == "" {
		return "", false
	}
	signed, err := auth.SignRunAttribution(*secret, a, time.Now())
	if err != nil {
		runAttributionSignFailed.Do(func() {
			logging.WarnContext(ctx, "LLM calls go to the gateway without run attribution: signing the assertion failed",
				"error", err)
		})
		return "", false
	}
	return signed, true
}
