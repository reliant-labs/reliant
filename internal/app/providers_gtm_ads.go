// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/reliant-labs/reliant/internal/connections"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/adcall"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// GTM ads' platform calls (internal/gtm/adcall): the cogny integration's
// actions, through the integration runner and the write ledger, with the
// acting person's connection or their org's (connauth.NewMemberSource). The
// api-server makes a person's presses (CreateAdPaused, ActivateAd, PauseAd);
// the worker makes the ads-results sync's reads and the one pause an
// Activate pre-approved. Without connections or a write ledger they are
// off: every press and sync answers unavailable, and drafts still save.

// gtmAdCalls is gtm.AdCalls over resolver, or nil (ads unavailable).
func gtmAdCalls(resolver *connections.Resolver, ledger writeledger.Service, log *slog.Logger) gtmsvc.AdCalls {
	if resolver == nil {
		log.Info("gtm: ad calls unavailable: no connections")
		return nil
	}
	if ledger == nil {
		log.Warn("gtm: ad calls unavailable: no write ledger to record them in")
		return nil
	}
	calls, err := adcall.New(adcall.Deps{
		Runner: ledger.Wrap(httpaction.NewRunner(netguard.New())),
		Members: func(userID, orgID string) httpaction.CredentialSource {
			return connauth.NewMemberSource(resolver, userID, orgID)
		},
	})
	if err != nil {
		log.Error("gtm: ad calls unavailable", "error", err)
		return nil
	}
	return calls
}

// gtmOrgAdmins is gtm.OrgAdmins over the org roles authz decides with.
type gtmOrgAdmins struct{}

func (gtmOrgAdmins) RequireAdmin(ctx context.Context, userID, orgID, action string) error {
	return orgs.RequireAdmin(ctx, userID, orgID, action)
}

// gtmLiveMembers is gtm.Members over the org resolver.
type gtmLiveMembers struct{ orgs *orgs.Resolver }

func (m gtmLiveMembers) Member(ctx context.Context, userID, orgID string) (string, bool, error) {
	got, ok, err := m.orgs.Membership(ctx, userID, orgID)
	if err == nil && !ok {
		err = errors.New("this deployment has no organizations")
	}
	return got.DisplayName, got.Member, err
}
