// Copyright (c) 2025 Reliant Labs
package drivers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivers/antigravity"
	"github.com/reliant-labs/reliant/internal/llm/drivers/claude"
	"github.com/reliant-labs/reliant/internal/llm/drivers/codex"
	"github.com/reliant-labs/reliant/internal/llm/drivers/local"
	"github.com/reliant-labs/reliant/internal/llm/drivers/registry"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/logging"
)

// BuildAvailableDrivers creates an AvailableDrivers struct from the accounts
// scope may draw on (see Scope). scope.UserID is required.
func BuildAvailableDrivers(ctx context.Context, repo AvailabilityStore, scope Scope) (models.AvailableDrivers, error) {
	return buildAvailableDrivers(ctx, repo, scope, AccountAvailabilityClient)
}

// AccountAvailabilityClient builds the credentialed client whose account
// catalog decides a dynamic provider's availability (BuildAvailableDrivers,
// ListAvailableModels). A variable, like GetDriver, so a test that resolves
// through GetAvailableDrivers never depends on a real provider's catalog
// answering — or refusing — its fake credential.
var AccountAvailabilityClient func(ctx context.Context, driverID models.DriverID, cfg models.DriverConfig) (registry.Client, error) = clientForDriver

// buildAvailableDrivers is BuildAvailableDrivers with the availability client
// builder injected, so tests never reach a provider's real catalog endpoint.
func buildAvailableDrivers(ctx context.Context, repo AvailabilityStore, scope Scope, build clientBuilder) (models.AvailableDrivers, error) {
	return buildAvailableDriversFor(ctx, repo, currentOrgMembership(), scope, build)
}

// buildAvailableDriversFor is buildAvailableDrivers with the membership resolver injected.
func buildAvailableDriversFor(ctx context.Context, repo AvailabilityStore, members OrgMembership, scope Scope, build clientBuilder) (models.AvailableDrivers, error) {
	// The run's org policy (org_policy.go), read first: an enforced
	// automations section is total for an unattended run (§11.3, §11.6), so
	// it replaces the automation's own stamp before the candidates are
	// loaded, and narrows them below.
	policy, err := orgPolicyFilterFor(ctx, scope)
	if err != nil {
		return models.AvailableDrivers{}, err
	}
	scope = policy.liftStamp(scope)
	accounts, unavailable, orgGave, err := configuredAccounts(ctx, repo, members, scope)
	if err != nil {
		return models.AvailableDrivers{}, err
	}
	// Before the availability reports, so a refused account is never even
	// asked for its catalog.
	accounts, refused := policy.accounts(accounts)
	available := withAccountAvailability(ctx, accounts, build)
	available.Availability = policy.availability(available.Availability)
	// The free trial's limit on the managed key, whatever the policy switch
	// says (trial_limit.go).
	available = withTrialLimit(ctx, members, scope.UserID, available)
	available.PolicyRefused = refused
	available.DriverRank = driverRank(available.Accounts)
	available.OrgGave = orgGave
	for driverID, reason := range unavailable {
		if _, ok := available.Accounts[driverID]; ok {
			continue
		}
		if available.Unavailable == nil {
			available.Unavailable = make(map[models.DriverID]string)
		}
		if _, ok := available.Unavailable[driverID]; !ok {
			available.Unavailable[driverID] = reason
		}
	}
	return available, nil
}

// usableAPIKey reports whether a stored api_keys value is a credential: not
// empty, not the "dummy" placeholder, and not an OAuth provider's connection
// marker (db.ProviderOAuthMarker).
func usableAPIKey(key string) bool {
	key = strings.TrimSpace(key)
	return key != "" && key != "dummy" && key != db.ProviderOAuthMarker
}

// configuredAccounts loads every usable account scope may draw on (see Scope), per provider:
// the better tier first, then within a tier a seat before an org key, each in its owner's
// priority order. Paused accounts and accounts needing sign-in are left out; limited ones are
// in (being limited is the account router's business, not resolution's). unavailable names the
// providers whose every account of the person's own needs them to sign in again, with the
// reason to show.
//
// This is the one loader every scope goes through (control-plane
// docs/design/org-provider-accounts.md §4.1): for person u in org X it returns u's own
// unattributed accounts, u's accounts attributed to X, and X's own accounts u may use, never an
// account owned by or attributed to another org. With no org account and no attribution it
// returns exactly the person's accounts, on one tier, as before orgs.
//
// orgGave reports that the org gives the person a first-tier account it pays
// for, decided before any is left out for its status, or that it could not be
// told (models.AvailableDrivers.OrgGave).
func configuredAccounts(ctx context.Context, repo AvailabilityStore, members OrgMembership, scope Scope) (accounts map[models.DriverID][]models.AccountConfig, unavailable map[models.DriverID]string, orgGave bool, err error) {
	userID := scope.UserID
	if userID == "" {
		// Per reliant.md: no fallback paths, error out when things aren't set properly
		return nil, nil, false, fmt.Errorf("userID is required to fetch provider accounts from database")
	}
	stored, err := repo.ListProviderAccountsWithSecrets(ctx, userID)
	if err != nil {
		return nil, nil, false, fmt.Errorf("failed to get provider API keys and sign-ins: %w", err)
	}
	limits, err := repo.ListAccountLimits(ctx, userID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read account limit state; treating every account as unlimited", "user_id", userID, "error", err)
	}
	now := time.Now()

	facts := orgMemberFacts(ctx, members, scope)
	stored = withOrgManagedKey(ctx, repo, scope, facts, stored)
	orgManaged := usableOrgReliantKey(stored, scope.OrgID) != nil
	cands := make([]candidate, 0, len(stored))
	for i := range stored {
		// In an org whose own managed key the person holds, the org-less one
		// (which bills their default org) is not spent (§3.2, P10).
		if orgManaged && isManagedKey(&stored[i]) && stored[i].AttributedOrgID == "" {
			continue
		}
		c, ok := personalCandidate(ctx, scope, facts, &stored[i])
		if !ok {
			continue
		}
		if l, ok := limits[c.acct.ID]; ok {
			c.limit = &l
		}
		cands = append(cands, c)
	}
	orgCands, undecided := orgAccountCandidates(ctx, repo, scope, facts)
	cands = append(cands, orgCands...)
	// Stable: within a tier and group, the owner's priority order the reads returned.
	slices.SortStableFunc(cands, func(a, b candidate) int {
		if a.tier != b.tier {
			return int(a.tier) - int(b.tier)
		}
		return a.group - b.group
	})
	// What the org gives the person, before any account is left out: an
	// answer nobody could give (a membership, org-account or grant read that
	// failed) is not "nothing", so it counts as given.
	orgGave = facts.undecided || undecided
	for _, c := range cands {
		orgGave = orgGave || (c.tier == models.TierFirst && models.OrgFunded(c.funding))
	}

	accounts = make(map[models.DriverID][]models.AccountConfig)
	needsSignIn := make(map[models.DriverID]bool)
	for _, c := range cands {
		acct := c.acct
		driverID := models.DriverID(acct.Provider)
		// A provider is available only if its driver is registered. Credentials for
		// catalog-only providers (xai, groq, azure, bedrock) must not make their models
		// selectable: every call would fail at resolution.
		if !hasRegisteredDriver(acct.Provider) {
			continue
		}
		status := acct.Status(c.limit, now)
		switch status {
		case core.AccountNeedsSignIn:
			// Only the person can sign in again; an org key that needs attention is
			// the org admins' to fix (§4.7), so it names no reason here.
			if !acct.Owner().IsOrg() {
				needsSignIn[driverID] = true
			}
			continue
		case core.AccountPaused:
			continue
		}
		cfg, ok := accountDriverConfig(ctx, userID, acct)
		if !ok {
			continue
		}
		ac := models.AccountConfig{
			DriverConfig: cfg,
			Priority:     acct.Priority,
			Status:       models.AccountStatus(status),
			Tier:         c.tier,
			Funding:      c.funding,
		}
		if c.limit != nil && c.limit.LimitedUntil != nil && c.limit.LimitedUntil.After(now) {
			ac.LimitedUntil = *c.limit.LimitedUntil
		}
		accounts[driverID] = append(accounts[driverID], ac)
	}

	unavailable = make(map[models.DriverID]string)
	for driverID := range needsSignIn {
		if len(accounts[driverID]) == 0 {
			unavailable[driverID] = fmt.Sprintf("%s needs you to sign in again", models.ProviderDisplayName(string(driverID)))
		}
	}
	return accounts, unavailable, orgGave, nil
}

// withOrgManagedKey is stored with the managed key minted in scope's org, when
// per-org keys are on, the person is a live member of that org, uses Reliant
// credits (holds the org-less managed key) and holds no usable key of that org
// in stored: it is minted, or found minted by another resolution that won the
// race (EnsureOrgReliantKey), and the accounts are read again either way. A
// failed mint leaves stored as it was, so the org-less key serves as before.
func withOrgManagedKey(ctx context.Context, repo AvailabilityStore, scope Scope, facts memberFacts, stored []core.AccountWithSecrets) []core.AccountWithSecrets {
	if scope.Personal() || !facts.member || orglessReliantKey(stored) == nil || usableOrgReliantKey(stored, scope.OrgID) != nil {
		return stored
	}
	available, err := ensureOrgReliantKey(ctx, scope.UserID, scope.OrgID)
	if err != nil {
		logging.WarnContext(ctx, "Could not mint the managed Reliant key in this org; the org-less key serves",
			"user_id", scope.UserID, "org_id", scope.OrgID, "error", err)
		return stored
	}
	if !available {
		return stored
	}
	again, err := repo.ListProviderAccountsWithSecrets(ctx, scope.UserID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read the accounts again after minting the org's managed key",
			"user_id", scope.UserID, "org_id", scope.OrgID, "error", err)
		return stored
	}
	return again
}

// ensureOrgReliantKey is EnsureOrgReliantKey; a test substitutes it.
var ensureOrgReliantKey = EnsureOrgReliantKey

// orgOwnerID is the org that owns an account, or "" for a person's own.
func orgOwnerID(owner core.AccountOwner) string {
	if owner.IsOrg() {
		return owner.ID
	}
	return ""
}

// accountDriverConfig shapes one stored account into the credential material its driver needs.
// ok is false for an account that cannot serve anything (no usable secret, or an expired OAuth
// session with no refresh token to recover it).
func accountDriverConfig(ctx context.Context, userID string, acct *core.AccountWithSecrets) (models.DriverConfig, bool) {
	driverID := models.DriverID(acct.Provider)
	secret := strings.TrimSpace(acct.Secrets.Secret)
	refresh := strings.TrimSpace(acct.Secrets.Refresh)
	cfg := models.DriverConfig{
		DriverID:         driverID,
		APIKey:           secret,
		Enabled:          true,
		UserID:           userID,
		AccountID:        acct.ID,
		AccountLabel:     acct.DisplayLabel(),
		AccountEmail:     acct.Email,
		AccountOrgID:     orgOwnerID(acct.Owner()),
		AttributedOrgID:  acct.AttributedOrgID,
		AccountUUID:      acct.ExternalAccountID,
		OrganizationUUID: acct.OrganizationID,
	}

	switch acct.Provider {
	case "claude":
		// Don't skip expired tokens here: the transport interceptor will refresh them. Skip
		// only a session that is expired AND has no refresh token (the user must reconnect).
		if secret == "" || (claude.IsTokenExpired(acct.ExpiresAt) && refresh == "") {
			return cfg, false
		}
		// The subscription is its own provider, "claude", distinct from an Anthropic API key
		// ("anthropic"): both can be connected at once.
		cfg.RefreshToken, cfg.TokenExpiresAt = refresh, acct.ExpiresAt
	case "codex":
		if secret == "" || (codex.IsTokenExpired(secret) && refresh == "") {
			return cfg, false
		}
		// The ChatGPT account id is the per-credential discriminator: it makes each upstream
		// account derive a distinct installation_id, so one Reliant user's several accounts
		// don't share a device fingerprint (Codex enforces one account per device). Expiry is
		// the JWT's exp claim; an unparseable token yields the zero time, which the refresh
		// transport treats as "refresh before using".
		cfg.RefreshToken, cfg.TokenExpiresAt = refresh, codexTokenExpiry(secret)
	case antigravity.DriverID:
		if secret == "" || (antigravity.IsTokenExpired(acct.ExpiresAt) && refresh == "") {
			return cfg, false
		}
		cfg.RefreshToken, cfg.TokenExpiresAt = refresh, acct.ExpiresAt
		cfg.AccountUUID, cfg.OrganizationUUID = "", ""
	case "copilot":
		// The credential is the GitHub OAuth token from the device flow, used as a raw gho_
		// Bearer against a single host.
		if !usableAPIKey(secret) {
			return cfg, false
		}
		cfg.AccountUUID, cfg.OrganizationUUID = "", ""
	default:
		if !usableAPIKey(secret) {
			return cfg, false
		}
		cfg.AccountUUID, cfg.OrganizationUUID, cfg.AccountEmail = "", "", ""
		// The gateway authenticates only rlat_ access tokens (401 otherwise), so a
		// legacy-shaped key is not a usable credential. Never log the key.
		if acct.Provider == "reliant" && !IsReliantLLMKey(secret) {
			healed, configured, healErr := HealReliantKey(ctx, userID)
			if healErr == nil && IsReliantLLMKey(healed) {
				secret = healed
				cfg.APIKey = healed
			} else {
				logging.WarnContext(ctx, "Skipping reliant provider key: not an rlat_ access token and it could not be healed",
					"user_id", userID, "reason", "legacy_reliant_key_format",
					"heal_configured", configured, "error", healErr)
				return cfg, false
			}
		}
		// Add special base URLs for certain drivers.
		switch acct.Provider {
		case "openrouter":
			cfg.BaseURL = "https://openrouter.ai/api/v1"
		case "reliant":
			// Reliant routes to the platform-api proxy via RELIANT_API_BASE_URL.
			cfg.BaseURL = ResolveReliantBaseURL(secret)
		}
	}
	return cfg, true
}

// withAccountAvailability asks each configured dynamic provider account (Copilot,
// Codex: the clients implementing registry.AvailabilityReporter) what it may use, and applies
// the answers. Each report is TTL-cached by its driver, so a warm resolution makes no network
// call. The reports are per ACCOUNT: two Codex accounts may be on different plans.
//
// A failed report is either a VERDICT or an OUTAGE, and the two must not be confused:
//
//   - Verdict (registry.ErrCredentialRejected: the provider answered 400, 401 or 403 to the
//     credential every request would carry). That ACCOUNT leaves Accounts for this build, so no
//     resolution can route to it. When it was the provider's last account the provider leaves
//     Drivers and Unavailable records why, for the error that names the fix. Treating it as
//     servable is what sent chat dfd85515's sub-agents to a Copilot that answered every
//     request "Authorization header is badly formatted". The verdict is not persisted: the
//     first report the provider accepts puts the account back, with no reconnect. Persisting
//     needs-sign-in is the refresh coordinator's job, on the one signal that is authoritative
//     (invalid_grant).
//   - Outage (transport error, timeout, 429, 5xx, an unparseable body). The account stays,
//     unfiltered: the credential is not in question, and a catalog blip must never strand a
//     chat on an otherwise healthy provider.
func withAccountAvailability(ctx context.Context, accounts map[models.DriverID][]models.AccountConfig, build clientBuilder) models.AvailableDrivers {
	reg, regErr := models.GetRegistry()
	reports := make(map[string][]registry.ProviderAvailability)
	var unavailable map[models.DriverID]string

	asked := askAccountReports(ctx, accounts, build)

	kept := make(map[models.DriverID][]models.AccountConfig, len(accounts))
	for driverID, list := range accounts {
		var firstReason string
		for i, acct := range list {
			answer, ok := asked[accountRef{driverID, i}]
			if !ok {
				// Not a dynamic provider's configured account: nothing to ask.
				kept[driverID] = append(kept[driverID], acct)
				continue
			}
			report, err := answer.report, answer.err
			var rejected *registry.CredentialRejectedError
			if errors.As(err, &rejected) {
				logging.WarnContext(ctx, "provider rejected the stored credential; account unavailable until reconnected",
					"driver", string(driverID), "account_id", acct.AccountID, "error", err)
				if firstReason == "" {
					firstReason = fmt.Sprintf("%s rejected the saved credential (HTTP %d: %s)",
						models.ProviderDisplayName(string(driverID)), rejected.Status, rejected.Detail)
				}
				continue
			}
			if err != nil {
				logging.WarnContext(ctx, "provider availability report failed (outage, not a credential verdict); treating its models as servable",
					"driver", string(driverID), "account_id", acct.AccountID, "error", err)
				kept[driverID] = append(kept[driverID], acct)
				continue
			}
			reports[string(driverID)] = append(reports[string(driverID)], report)
			if regErr == nil {
				acct.Serves = servesFromReport(reg, string(driverID), report)
			}
			kept[driverID] = append(kept[driverID], acct)
		}
		if len(kept[driverID]) == 0 && firstReason != "" {
			if unavailable == nil {
				unavailable = make(map[models.DriverID]string)
			}
			unavailable[driverID] = firstReason
		}
	}

	available := models.AvailableDrivers{
		Drivers:     make(map[models.DriverID]models.DriverConfig),
		Accounts:    make(map[models.DriverID][]models.AccountConfig),
		Unavailable: unavailable,
	}
	for driverID, list := range kept {
		if len(list) == 0 {
			continue
		}
		available.Accounts[driverID] = list
		available.Drivers[driverID] = list[0].DriverConfig
	}
	if regErr == nil {
		available.Availability = mergedAvailability(reg, reports)
	}
	return available
}

// accountRef names one account of withAccountAvailability's input: its driver
// and its position in that driver's list.
type accountRef struct {
	driver models.DriverID
	index  int
}

// accountReport is one account's answer to ReportAvailability.
type accountReport struct {
	report registry.ProviderAvailability
	err    error
}

// askAccountReports asks every configured account whose client reports
// availability for its report, all at once. A cold report is a network round
// trip to the provider's catalog (up to codex's 4s timeout), and a person with
// a Codex and a Copilot account, or two of either, paid them one after
// another: the model picker's ListAvailableModels ran 1.4s p50 and 5.0s p99 in
// prod (2026-11-21), its four catalog GETs in series. Concurrently it costs the
// slowest one.
//
// Clients are built in order, before any report is asked; only the reports
// run concurrently. An account that is not configured, whose client cannot be
// built, or whose provider has no availability report is absent from the
// result.
func askAccountReports(ctx context.Context, accounts map[models.DriverID][]models.AccountConfig, build clientBuilder) map[accountRef]accountReport {
	reporters := make(map[accountRef]registry.AvailabilityReporter)
	for driverID, list := range accounts {
		for i, acct := range list {
			if !acct.IsConfigured() {
				continue
			}
			client, err := build(ctx, driverID, acct.DriverConfig)
			if err != nil {
				continue
			}
			if reporter, ok := client.(registry.AvailabilityReporter); ok {
				reporters[accountRef{driverID, i}] = reporter
			}
		}
	}

	out := make(map[accountRef]accountReport, len(reporters))
	if len(reporters) == 1 {
		for ref, reporter := range reporters {
			report, err := reporter.ReportAvailability(ctx)
			out[ref] = accountReport{report: report, err: err}
		}
		return out
	}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for ref, reporter := range reporters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			report, err := reporter.ReportAvailability(ctx)
			mu.Lock()
			out[ref] = accountReport{report: report, err: err}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// servesFromReport is whether one account's own catalog serves a model. A model the driver has
// no mapping for is left to the registry (servable here).
func servesFromReport(reg *models.ModelRegistry, driver string, report registry.ProviderAvailability) func(string) bool {
	return func(modelID string) bool {
		def, ok := reg.GetDefinition(modelID)
		if !ok {
			return true
		}
		for _, p := range def.Providers {
			if p.Driver == driver {
				return !report.For(p.APIModel).Disabled
			}
		}
		return true
	}
}

// mergedAvailability is registry.BuildAvailabilityFunc over several accounts per driver: a model
// is servable when ANY account's report serves it, and then carries that account's limits. A
// driver without a report, and a model without a mapping on that driver, is servable.
func mergedAvailability(reg *models.ModelRegistry, reports map[string][]registry.ProviderAvailability) models.AvailabilityFunc {
	if len(reports) == 0 {
		return nil
	}
	return func(driver, modelID string) models.ModelAvailability {
		list, ok := reports[driver]
		if !ok {
			return models.ModelAvailability{}
		}
		def, ok := reg.GetDefinition(modelID)
		if !ok {
			return models.ModelAvailability{}
		}
		for _, p := range def.Providers {
			if p.Driver != driver {
				continue
			}
			first := list[0].For(p.APIModel)
			for _, report := range list {
				if a := report.For(p.APIModel); !a.Disabled {
					return a
				}
			}
			return first
		}
		return models.ModelAvailability{}
	}
}

// hasRegisteredDriver reports whether a stored provider id has a registered
// driver factory.
func hasRegisteredDriver(providerID string) bool {
	_, ok := registry.GetDriverFactory(models.Family(providerID))
	return ok
}

// HasStaleReliantKey reports whether the user has a stored `reliant` provider
// key that the gateway would reject (not an rlat_ access token). It is the
// condition under which BuildAvailableDrivers silently drops the provider.
func HasStaleReliantKey(ctx context.Context, repo AccountLister, userID string) (bool, error) {
	key, err := managedReliantKey(ctx, repo, userID)
	if err != nil {
		return false, err
	}
	return key != "" && key != "dummy" && !IsReliantLLMKey(key), nil
}

// managedReliantKey is the user's stored reliant provider key ("" when they have none).
func managedReliantKey(ctx context.Context, repo AccountLister, userID string) (string, error) {
	accounts, err := repo.ListProviderAccountsWithSecrets(ctx, userID)
	if err != nil {
		return "", err
	}
	if a := orglessReliantKey(accounts); a != nil {
		return strings.TrimSpace(a.Secrets.Secret), nil
	}
	return "", nil
}

// NewLocalDriver builds a driver for a local model synthesized for this
// request. Local models are never in the registry or DriverMapping (they
// belong to a user's daemons), so GetDriverForModel's CanDriverUseModel gate
// does not apply; the caller supplies the relay via llm.WithTransport.
func NewLocalDriver(model models.Model, opts ...llm.DriverOption) (llm.Driver, error) {
	options := llm.DriverOptions{}
	for _, o := range opts {
		o(&options)
	}
	options.Model = model
	return &baseDriver{client: local.NewClient(options), model: model}, nil
}
