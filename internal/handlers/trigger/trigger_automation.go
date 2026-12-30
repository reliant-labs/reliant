// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// automationGrants keeps one delegated `daemon:resume` token per (user, daemon)
// that has at least one enabled trigger naming it, or that is a member of a
// machine pool an enabled trigger names. A nil client (self-hosted: no control
// plane, no suspendable workspaces) makes every method a no-op.
//
// Minting needs the user's live JWT, so it can only happen while they are
// signed in. A failure is logged and never fails the trigger write: the trigger
// still exists, and its fire reports "automation access not granted" instead.
type automationGrants struct {
	client   AutomationTokens
	keys     AutomationKeyStore
	triggers TriggerLister
	machines daemonReader
}

// daemonReader reads a machine's record. Repository satisfies it.
type daemonReader interface {
	GetDaemon(ctx context.Context, id string) (*db.Daemon, error)
}

// wakes reports whether daemonID is a machine a token could wake: any but one
// known to be self-hosted, which nothing suspends and the control plane
// refuses to resume. Its token would do nothing, and would outlive the
// machine: only a cloud machine's tokens are revoked when it is deleted.
func (g *automationGrants) wakes(ctx context.Context, daemonID string) bool {
	d, err := g.machines.GetDaemon(ctx, daemonID)
	if err != nil || d == nil || d.DaemonType == nil {
		return true
	}
	// "external" is the control plane's word for it.
	return *d.DaemonType != "self_hosted" && *d.DaemonType != "external"
}

// ensure mints and stores the token for (userID, daemonID), when the machine
// is one a token could wake.
func (g *automationGrants) ensure(ctx context.Context, userID, daemonID string) {
	if deferActivationEffect(ctx, func(ctx context.Context) error { g.ensure(ctx, userID, daemonID); return nil }) {
		return
	}
	if g == nil || g.client == nil || daemonID == "" || !g.wakes(ctx, daemonID) {
		return
	}
	jwt, ok := auth.SessionFor(ctx, userID)
	if !ok || strings.TrimSpace(jwt) == "" {
		logging.WarnContext(ctx, "automation access not granted: no signed-in session to mint a daemon:resume token",
			"user_id", userID, "daemon_id", daemonID)
		return
	}
	tok, err := g.client.MintDaemonResumeToken(ctx, jwt, daemonID, automationcred.KeyName(daemonID))
	if err != nil || strings.TrimSpace(tok.Plaintext) == "" {
		logging.WarnContext(ctx, "automation access not granted: could not mint daemon:resume token",
			"user_id", userID, "daemon_id", daemonID, "error", err)
		return
	}
	if err := g.keys.SetAutomationToken(ctx, userID, daemonID, tok.Plaintext); err != nil {
		logging.WarnContext(ctx, "automation access not granted: could not store daemon:resume token",
			"user_id", userID, "daemon_id", daemonID, "error", err)
	}
}

// used reports whether an enabled trigger of the user's, other than except,
// may still wake daemonID.
func (g *automationGrants) used(ctx context.Context, userID, daemonID, except string) (bool, error) {
	all, err := g.triggers.ListTriggersForUser(ctx, core.TriggerFilters{UserID: userID})
	if err != nil {
		return false, err
	}
	for _, t := range all {
		if !t.Enabled || t.ID == except {
			continue
		}
		// A pool trigger may wake any member: keep the grant of a machine
		// that might be one. Over-keeping a token is safe; revoking one a pool
		// still needs strands its sleeping member.
		if t.DaemonID == daemonID || t.MachinePoolID != "" {
			return true, nil
		}
	}
	return false, nil
}

// beyondSession reports whether ctx acts for a run held to its own session
// (auth.WithRunSession) that has none for userID, so that no token can be
// minted or revoked for it.
func (g *automationGrants) beyondSession(ctx context.Context, userID string) bool {
	if g == nil || g.client == nil || !auth.HasRunSession(ctx) {
		return false
	}
	_, ok := auth.SessionFor(ctx, userID)
	return !ok
}

// held reports whether a token is stored for daemonID.
func (g *automationGrants) held(ctx context.Context, userID, daemonID string) (bool, error) {
	if daemonID == "" {
		return false, nil
	}
	token, err := g.keys.GetAutomationToken(ctx, userID, daemonID)
	if svcerr.IsNotFound(err) {
		return false, nil
	}
	return token != "", err
}

// releaseIfUnused revokes and forgets the token for (userID, daemonID) unless
// an enabled trigger of that user still names the daemon.
func (g *automationGrants) releaseIfUnused(ctx context.Context, userID, daemonID string) {
	if deferActivationEffect(ctx, func(ctx context.Context) error { g.releaseIfUnused(ctx, userID, daemonID); return nil }) {
		return
	}
	if g == nil || g.client == nil || daemonID == "" {
		return
	}
	used, err := g.used(ctx, userID, daemonID, "")
	if err != nil {
		logging.WarnContext(ctx, "could not check remaining triggers before revoking automation token",
			"user_id", userID, "daemon_id", daemonID, "error", err)
		return
	}
	if used {
		return
	}
	if jwt, ok := auth.SessionFor(ctx, userID); ok && strings.TrimSpace(jwt) != "" {
		if err := g.client.RevokeDaemonResumeTokens(ctx, jwt, daemonID); err != nil {
			logging.WarnContext(ctx, "could not revoke daemon:resume token at the control plane",
				"user_id", userID, "daemon_id", daemonID, "error", err)
		}
	} else {
		logging.WarnContext(ctx, "daemon:resume token forgotten locally but not revoked remotely: no signed-in session",
			"user_id", userID, "daemon_id", daemonID)
	}
	if err := g.keys.DeleteAutomationToken(ctx, userID, daemonID); err != nil {
		logging.WarnContext(ctx, "could not delete stored automation token", "user_id", userID, "daemon_id", daemonID, "error", err)
	}
}
