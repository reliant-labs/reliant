// Copyright (c) 2025 Reliant Labs

// Package capacitywake defines the chat-wide capacity wake: the signal sent to
// a chat's run when its provider may have capacity again, so that every
// thread blocked on the provider re-routes and goes on. Without it, each
// blocked thread would wait for its own reset or for a message. It also holds
// the one fan-out that sends the wake to every chat of a user.
//
// It is a leaf package for the same reason threadwake is. The receiver is
// internal/workflow/runtime. The senders are the chat handlers, the account
// handlers, and the usage poller that runs on the worker, and they sit on both
// sides of runtime's imports. With one definition, every sender and the
// receiver agree on the name and payload. A signal sent to a name nothing
// listens on is not an error. It is a wake that silently never lands.
package capacitywake

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/logging"
)

// SignalName is the capacity wake's Temporal signal. The wire name predates
// the broader meaning: it began as "Retry now" on a usage-limit wait. It stays
// because the histories of runs in flight carry it.
const SignalName = "signal.usage_limit.retry"

// Signal is the payload of SignalName. A zero value is a plain wake.
type Signal struct {
	// UseModel answers a usage-limit wait with a stay on another provider,
	// "<model>@<driver>", until the wait's own end. It is set for "Use <model>
	// now", and when the user switches the chat to another provider. It does
	// not change the chat's policy.
	UseModel string `json:"use_model,omitempty"`
	// ManualFallback is set only by "Use <model> now" in the wait banner.
	// Unlike a picker hint, it may temporarily override a saved provider pin.
	ManualFallback bool `json:"manual_fallback,omitempty"`
	// AllStopped resumes every sub-agent that stopped on a failure, not only
	// those a provider stopped. It is set when the user pressed Resume on the
	// chat, which asks all of the chat to go on. Account and provider changes
	// leave it unset: they fix capacity, not a bad request.
	AllStopped bool `json:"all_stopped,omitempty"`
	// KeepsRunIdentity marks an AllStopped wake another run asked for
	// (control_run), not a person. A run that ends with nothing else to answer
	// is continued as the run it was, acting identity included, instead of as
	// the owner's (runtime late_wake.go). It names no identity, so it cannot
	// give a run one. A signal from before the field existed decodes as false.
	KeepsRunIdentity bool `json:"keeps_run_identity,omitempty"`
	// OwnerPresent marks an AllStopped wake whose Resume the chat's owner
	// asked for in a way that makes a run started for it attended. A run that
	// ends as it arrives continues attended for the agents it resumes
	// (threadwake.Signal.OwnerPresent). A signal from before the field existed
	// decodes as false, which leaves the run as it was.
	OwnerPresent bool `json:"owner_present,omitempty"`
	// UserJWT is the chat owner's current session when the owner sent the
	// wake (Resume, "Retry now"): the run acts as the user with it from now
	// on, instead of with a session it started with that may have expired
	// (runtime's run_session.go). Empty for every other sender, which wakes
	// many chats on the user's behalf rather than acting in one, and from
	// a sender that predates it. Never log it.
	UserJWT string `json:"user_jwt,omitempty"`
}

// resumedByRunKey marks a context whose resume another run asked for
// (WithResumeByRun).
type resumedByRunKey struct{}

// WithResumeByRun marks ctx so the wake a resume under it sends says
// KeepsRunIdentity. Only agentruns.ResumeRun may ask for it: it is a context
// value, not a request field, so no client can claim to be a run.
func WithResumeByRun(ctx context.Context) context.Context {
	return context.WithValue(ctx, resumedByRunKey{}, true)
}

// ResumedByRun reports whether WithResumeByRun marked ctx.
func ResumedByRun(ctx context.Context) bool {
	byRun, _ := ctx.Value(resumedByRunKey{}).(bool)
	return byRun
}

// TargetLister lists the root runs of a user's chats that a provider may have
// blocked. providerbackoff.Service satisfies it (ListCapacityWakeTargets).
type TargetLister interface {
	ListCapacityWakeTargets(ctx context.Context, userID string) ([]string, error)
}

// Signaler sends one Temporal signal. A Temporal client satisfies it.
type Signaler interface {
	SignalWorkflow(ctx context.Context, workflowID, runID, signalName string, arg interface{}) error
}

// WakeUser sends a plain capacity wake to every chat of userID whose run may
// have a thread blocked on a provider, and reports how many it reached. It is
// called when the user's providers gain capacity: an account added, re-authed
// or un-paused, a usage reading that lifts an account's limit, or the Reliant
// key synced, which the web app does once the user has added credit.
//
// Each chat is best-effort. A run that cannot be signalled (it ended
// meanwhile) is logged and skipped. A run with nothing blocked treats the
// wake as a no-op. why is for the log.
func WakeUser(ctx context.Context, targets TargetLister, signals Signaler, userID, why string) int {
	if targets == nil || signals == nil || userID == "" {
		return 0
	}
	ids, err := targets.ListCapacityWakeTargets(ctx, userID)
	if err != nil {
		logging.WarnContext(ctx, "Could not list the chats to wake after a provider change", "userID", userID, "why", why, "error", err)
		return 0
	}
	woken := 0
	for _, workflowID := range ids {
		if err := signals.SignalWorkflow(ctx, workflowID, "", SignalName, Signal{}); err != nil {
			logging.InfoContext(ctx, "Could not wake a chat's run after a provider change", "workflowID", workflowID, "why", why, "error", err)
			continue
		}
		woken++
	}
	if len(ids) > 0 {
		logging.InfoContext(ctx, "Woke the user's chats blocked on a provider", "userID", userID, "why", why, "woken", woken, "candidates", len(ids))
	}
	return woken
}

// OrgTargetLister lists the root workflow ids of an org's chats a capacity
// wake can matter to (providerbackoff.Service satisfies it).
type OrgTargetLister interface {
	ListOrgCapacityWakeTargets(ctx context.Context, orgID string) ([]string, error)
}

// WakeOrg sends a capacity wake to every chat of orgID whose run may have a
// thread blocked: what an org policy change does for the chats a policy
// refusal paused (internal/orgpolicy.Watcher). It returns the root workflow
// ids it could not signal, and an error when it could not list the chats at
// all; the caller wakes those again later (WakeRuns). A capacity wake is
// idempotent: one sent to a run with nothing blocked is a no-op, and one sent
// twice retries a blocked thread once more.
func WakeOrg(ctx context.Context, targets OrgTargetLister, signals Signaler, orgID, why string) (failed []string, err error) {
	if targets == nil || signals == nil || orgID == "" {
		return nil, nil
	}
	ids, err := targets.ListOrgCapacityWakeTargets(ctx, orgID)
	if err != nil {
		logging.WarnContext(ctx, "Could not list the org's chats to wake", "orgID", orgID, "why", why, "error", err)
		return nil, fmt.Errorf("list the org's chats to wake: %w", err)
	}
	failed = WakeRuns(ctx, signals, ids, why)
	if len(ids) > 0 {
		logging.InfoContext(ctx, "Woke the org's blocked chats", "orgID", orgID, "why", why, "woken", len(ids)-len(failed), "candidates", len(ids))
	}
	return failed, nil
}

// WakeRuns sends a capacity wake to each root workflow id and returns those
// it could not signal.
func WakeRuns(ctx context.Context, signals Signaler, workflowIDs []string, why string) (failed []string) {
	if signals == nil {
		return workflowIDs
	}
	for _, workflowID := range workflowIDs {
		if err := signals.SignalWorkflow(ctx, workflowID, "", SignalName, Signal{}); err != nil {
			logging.InfoContext(ctx, "Could not wake a chat's run", "workflowID", workflowID, "why", why, "error", err)
			failed = append(failed, workflowID)
		}
	}
	return failed
}
