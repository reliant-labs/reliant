// Copyright (c) 2026 Reliant Labs
package drivers

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/telemetry"
)

const otherPerson = "someone-else"

// mediaCalls is every way a generation is asked for, load_tool's check among
// them.
func mediaCalls(ctx context.Context, userID string) map[string]func() error {
	return map[string]func() error{
		"image": func() error {
			_, err := ResolveImageGenerator(ctx, userID, models.ModelSelector{})
			return err
		},
		"video": func() error {
			_, err := ResolveVideoGenerator(ctx, userID, models.ModelSelector{})
			return err
		},
		"load_tool's image check": func() error { return CheckMediaAvailable(ctx, userID, models.ModalityImage) },
		"load_tool's video check": func() error { return CheckMediaAvailable(ctx, userID, models.ModalityVideo) },
	}
}

// Inside a run, a generation is the run's person's or it is not made: another
// person's id gets neither the run's accounts nor their own, whatever the run
// says about funding. Both people here have keys that serve.
func TestMediaInARunIsTheRunsPersonsAlone(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	InitializeAPIKeyProvider(db.TestAccounts(t, repo), rowreads.WithRepo(repo))
	previous := AccountAvailabilityClient
	AccountAvailabilityClient = noReportClients
	t.Cleanup(func() { AccountAvailabilityClient = previous })
	for _, userID := range []string{policyUser, otherPerson} {
		db.SeedProviderAccount(t, repo, userID, "gemini", "AIza-"+userID)
	}
	withProvidersSwitch(t, orgpolicy.EnforcementEnforce)
	base := telemetry.WithRunScope(policyCtx(onlyDrivers(enforced, "gemini")), telemetry.RunScope{ChatID: "chat-7"})

	// orgScope spends policyUser.
	run := func(actor string, funding RunFunding) context.Context {
		return WithRunScope(base, actor, func() (Scope, RunFunding) { return orgScope(true), funding })
	}
	orgOnly := RunFunding{OrgOnly: true}
	for name, tc := range map[string]struct {
		ctx    context.Context
		userID string
	}{
		"the call is made as another person than the run's actor": {run(policyUser, RunFunding{}), otherPerson},
		"the run spends another person than its actor":            {run(otherPerson, RunFunding{}), otherPerson},
		"and org only, called as another person":                  {run(policyUser, orgOnly), otherPerson},
		"and org only, spending another person":                   {run(otherPerson, orgOnly), otherPerson},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			for call, resolve := range mediaCalls(tc.ctx, tc.userID) {
				var refused *models.MediaRunScopeError
				assert.ErrorAs(t, resolve(), &refused, call)
			}
			assert.Contains(t, logs.String(), telemetry.AttrChatID+"=chat-7")
			assert.NotContains(t, logs.String(), otherPerson, "the line names the chat, no one")
		})
	}

	t.Run("the run's person", func(t *testing.T) {
		for call, resolve := range mediaCalls(run(policyUser, RunFunding{PersonalFirst: true}), policyUser) {
			assert.NoError(t, resolve(), call)
		}
	})

	t.Run("org only is kept", func(t *testing.T) {
		for call, resolve := range mediaCalls(run(policyUser, orgOnly), policyUser) {
			var funding *models.MediaPersonalFundingError
			require.ErrorAs(t, resolve(), &funding, call)
			assert.True(t, funding.OrgOnly, call)
		}
	})

	t.Run("no run", func(t *testing.T) {
		for call, resolve := range mediaCalls(base, otherPerson) {
			assert.NoError(t, resolve(), call)
		}
	})
}
