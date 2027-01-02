// Copyright (c) 2025 Reliant Labs
package drivers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivers/registry"
	"github.com/reliant-labs/reliant/internal/llm/historyrepair"
	"github.com/reliant-labs/reliant/internal/llm/imagefit"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"

	// Import drivers to trigger their init() functions for registry registration
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/anthropic"
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/codex"
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/copilot"
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/gemini"
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/local"
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/openai"
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/openrouter"
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/reliant"
	_ "github.com/reliant-labs/reliant/internal/llm/drivers/vertexai"
)

var ErrUnsupportedFamily = errors.New("unsupported model family")
var MockAllowed = false

// DriverResolver is a function that resolves an LLM driver from user preferences.
// This is the dependency-injection seam for testing: production code uses
// drivers.GetDriver (the default), while tests inject a resolver that returns
// a mock driver.
type DriverResolver func(ctx context.Context, userID string, preferences models.Preferences, opts ...llm.DriverOption) (llm.Driver, error)

// baseDriver provides base implementation for drivers
type baseDriver struct {
	model  models.Model
	client registry.Client
}

func (p *baseDriver) Name() string {
	return p.client.Name()
}

// SendMessages implements the Driver interface. The call is a gen_ai span
// (llm.GenAISpan), the parent of the transport's HTTP spans.
func (p *baseDriver) SendMessages(ctx context.Context, prompts []string, messages []message.Message, tools []tools.Tool) (*llm.DriverResponse, error) {
	ctx, span := llm.StartGenAISpan(ctx, p.client.Name(), p.model, false)
	defer span.End()
	resp, err := p.client.SendMessages(ctx, prompts, p.forRequest(ctx, messages), tools)
	err = markProviderError(err)
	span.RecordResponse(resp, "")
	span.RecordError(err)
	return resp, err
}

// StreamResponse implements the Driver interface.
//
// Every production driver streams through here, which makes this the one
// place that can guarantee a driver is never wedged by its consumer. A driver
// goroutine blocked on a send nobody will receive holds its HTTP stream and
// everything it accumulated from it for the life of the process, and
// consumers DO walk away mid-stream: CallLLM stops reading on cancellation,
// on the progress timeout and on a handler error. So the inner channel is
// always drained to its close, whatever the consumer does.
//
// It is also where the call's gen_ai span (llm.GenAISpan) lives, observing
// each event as it is relayed: tracing in a relay of its own would put a
// second hop between the driver and a consumer that keeps taking already
// produced events after it cancels.
//
// And it is where a request's history is made one the provider accepts
// (forRequest), so no driver can send a history the provider would refuse on
// every later turn.
//
// And where a provider's error is marked with what its SDK type says
// (markProviderError): a context-window refusal as
// drivererrors.ErrContextOverflow, and the HTTP status, so consumers need not
// re-read provider text for either.
func (p *baseDriver) StreamResponse(ctx context.Context, prompts []string, messages []message.Message, tools []tools.Tool) <-chan llm.DriverEvent {
	ch := make(chan llm.DriverEvent)
	ctx, span := llm.StartGenAISpan(ctx, p.client.Name(), p.model, true)
	in := p.client.StreamResponse(ctx, prompts, p.forRequest(ctx, messages), tools)
	go func() {
		defer close(ch)
		defer span.End()
		defer func() {
			for range in { //nolint:revive // draining lets the driver finish and release its stream
			}
		}()
		for event := range in {
			// Enrich the event with the model used
			event.Model = p.model
			if event.Type == llm.EventError {
				event.Error = markProviderError(event.Error)
			}
			span.Observe(event)
			if !deliverEvent(ctx, ch, event) {
				span.RecordError(ctx.Err())
				return
			}
		}
	}()
	return ch
}

// historyRuler is implemented by a driver client whose provider differs from
// the default in the history it accepts: the tool-call ids it takes, whether
// it refuses two user turns in a row. Declared here, at its one consumer.
type historyRuler interface {
	HistoryRules() historyrepair.Rules
}

// forRequest is the history a request sends: its images fit within the
// provider's per-image size and pixel limits (imagefit.ForRequest), then repaired into a
// history the provider accepts (historyrepair.ForRequest) — orphaned and
// missing tool results, blank text, an opening assistant turn, and the
// client's own rules. Both work on a copy, so the stored history is never
// changed, and both are deterministic, so the provider's prompt cache keeps
// matching from turn to turn.
func (p *baseDriver) forRequest(ctx context.Context, messages []message.Message) []message.Message {
	var rules historyrepair.Rules
	if r, ok := p.client.(historyRuler); ok {
		rules = r.HistoryRules()
	}
	return historyrepair.ForRequest(ctx, imagefit.ForRequest(ctx, messages), rules)
}

// consumerGoneGrace is how long a send waits for a receiver once ctx is done
// before the consumer is treated as gone.
//
// Not zero, because a cancelled consumer is not necessarily gone: CallLLM
// deliberately keeps taking events the driver has already handed over after
// its context is cancelled, so the partial output the user watched stream in
// is not dropped. Not long, because past this point the only thing waiting is
// a goroutine holding a dead stream. A var only so tests need not wait it out.
var consumerGoneGrace = 5 * time.Second

// deliverEvent sends ev to the consumer. It reports false when ctx is done and
// nobody has received for consumerGoneGrace, at which point the caller stops
// sending.
func deliverEvent(ctx context.Context, ch chan<- llm.DriverEvent, ev llm.DriverEvent) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
	}
	grace := time.NewTimer(consumerGoneGrace)
	defer grace.Stop()
	select {
	case ch <- ev:
		return true
	case <-grace.C:
		return false
	}
}

// Model implements the Driver interface
func (p *baseDriver) Model() models.Model {
	return p.model
}

// ValidateKey implements the Driver interface
func (p *baseDriver) ValidateKey(ctx context.Context) error {
	return p.client.ValidateKey(ctx)
}

// GetDriverForModel creates and returns a driver for the specified model
// This function determines which driver can handle the model
func GetDriverForModel(model models.Model, driverID models.Family, opts ...llm.DriverOption) (llm.Driver, error) {
	options := llm.DriverOptions{}
	for _, o := range opts {
		o(&options)
	}
	options.Model = model

	// Verify this driver supports the model
	if !models.CanDriverUseModel(driverID, model.ID) {
		return nil, fmt.Errorf("driver %s does not support model: %s", driverID, model.ID)
	}

	// Look up the driver factory from the registry
	factory, ok := registry.GetDriverFactory(driverID)
	if !ok {
		return nil, fmt.Errorf("provider %s is not supported (not registered)", driverID)
	}

	// Create the client using the registered factory
	driverClient, err := factory(&options)
	if err != nil {
		return nil, fmt.Errorf("failed to create %s client: %w", driverID, err)
	}

	return &baseDriver{client: driverClient, model: options.Model}, nil
}

// GetDriver resolves a driver for preferences from the accounts scope may draw
// on (the default account of the chosen provider). A variable so tests can
// inject a driver.
var GetDriver func(ctx context.Context, scope Scope, preferences models.Preferences, opts ...llm.DriverOption) (llm.Driver, error) = defaultGetDriver

// ReplayMode holds the current replay configuration
var ReplayMode struct {
	Enabled  bool
	FilePath string
	Driver   llm.Driver
}

// ParseModelIDWithDriver extracts the base model ID and optional driver from a combined model ID
// Format: "model-id" or "model-id@driver" (e.g., "claude-4.5-sonnet@openrouter")
// Returns: baseModelID, driverID (empty string if no driver specified)
func ParseModelIDWithDriver(modelID string) (string, string) {
	if idx := strings.LastIndex(modelID, "@"); idx != -1 {
		return modelID[:idx], modelID[idx+1:]
	}
	return modelID, ""
}

// tokenRefresherForAccount returns the refresher/reloader pair for one account of driverID, or
// (nil, nil) when the provider has no OAuth refresh path registered (providerRefreshers has no
// default arm on purpose: see there).
func tokenRefresherForAccount(ctx context.Context, driverID models.DriverID, userID, accountID string) (func(llm.OAuthTokens) (llm.OAuthTokens, error), func() (*llm.OAuthTokens, error)) {
	refresh, ok := providerRefreshers[driverID]
	if !ok {
		logging.WarnContext(ctx, "OAuth driver has a refresh token but no registered refresher; token will not be refreshed",
			"driver_id", driverID, "user_id", userID)
		return nil, nil
	}
	return buildAccountRefresher(ctx, driverID, userID, accountID, refresh)
}

// defaultGetDriver tries to get a driver using the provided model preferences,
// over the same scoped candidates the account router sees, so the default
// account can never come from a different set than a routed one.
func defaultGetDriver(ctx context.Context, scope Scope, preferences models.Preferences, opts ...llm.DriverOption) (llm.Driver, error) {
	userID := scope.UserID
	// Check if we're in replay mode
	if ReplayMode.Enabled && ReplayMode.Driver != nil {
		return ReplayMode.Driver, nil
	}
	logging.DebugContext(ctx, "calling defaultGetDriver", "preferences", preferences)
	// lastErr captures the most recent per-preference failure reason so the
	// terminal "no suitable models available" error is actionable instead of
	// opaque (previously every failure was swallowed by `continue`).
	var lastErr error
	for _, pref := range preferences {
		// Parse model ID to extract base model and optional explicit driver
		// Format: "model-id" or "model-id@driver" (e.g., "claude-4.5-sonnet@openrouter")
		baseModelID, explicitDriverID := ParseModelIDWithDriver(string(pref.ModelID))
		modelID := models.ModelID(baseModelID)

		logging.DebugContext(ctx, "parsing model preference", "original", pref.ModelID, "baseModel", baseModelID, "explicitDriver", explicitDriverID)

		// Get model details from registry
		registry := models.MustGetRegistry()
		def, ok := registry.GetDefinition(string(modelID))
		if !ok {
			logging.DebugContext(ctx, "model not found", "modelID", modelID)
			continue
		}
		model := def.ToModel()

		// Get available drivers
		availableDrivers := GetAvailableDrivers(ctx, scope)

		var driverConfig models.DriverConfig
		var found bool

		if explicitDriverID != "" {
			// An explicit "model@driver" is a decision, not a hint: it is how
			// resolveLLMCall pins the exact provider the registry chose. If that
			// driver cannot serve the model, FAIL — never auto-select another
			// provider. A silent switch runs the request on a different bill
			// with different behaviour while every record still names the
			// pinned driver; that is how a stale copilot allowlist sent nine
			// "copilot" models to anthropic/codex/antigravity unnoticed.
			config, exists := availableDrivers.Drivers[models.DriverID(explicitDriverID)]
			switch {
			case !exists || !config.IsConfigured():
				lastErr = fmt.Errorf("model %q@%s: the %s provider is not connected", modelID, explicitDriverID, explicitDriverID)
				continue
			case !models.CanDriverUseModel(models.Family(explicitDriverID), modelID):
				lastErr = fmt.Errorf("model %q@%s: the %s provider does not serve this model", modelID, explicitDriverID, explicitDriverID)
				continue
			}
			driverConfig = config
			found = true
			logging.DebugContext(ctx, "using explicit driver", "driver", explicitDriverID, "model", modelID)
		} else {
			// No provider named: the caller asked for a model, so pick the
			// best configured provider for it.
			driverConfig, found = models.SelectBestDriver(model.ID, availableDrivers)
			// DriverID only: DriverConfig carries the API key and OAuth refresh token.
			logging.DebugContext(ctx, "auto-selected driver", "driver", driverConfig.DriverID, "found", found)
		}

		if !found {
			lastErr = fmt.Errorf("model %q: no configured driver can serve it (explicitDriver=%q) — is the provider connected and is this binary current?", modelID, explicitDriverID)
			continue // Try next model in preferences
		}
		// The re-check at the driver build (org-provider-accounts §8.1 point 3):
		// a default account of another org is passed over for the next of the
		// driver's accounts this scope may use.
		if driverConfig, found = scopedDefaultAccount(ctx, scope, availableDrivers, driverConfig); !found {
			lastErr = fmt.Errorf("model %q@%s: no account of the provider may serve this run", modelID, driverConfig.DriverID)
			continue
		}

		// The model as the selected provider serves it: a provider may cap the
		// window or the output below the model-wide figures (Copilot serves
		// claude-sonnet-5 at 64,000 output). Requesting more than the provider
		// allows 400s, so max_tokens is the provider's, unless the preference
		// carries an explicit budget.
		model.ContextWindow = int64(models.EffectiveContextWindow(def, string(driverConfig.DriverID)))
		model.DefaultMaxTokens = int64(models.EffectiveMaxOutputTokens(def, string(driverConfig.DriverID)))
		driverOpts := append(PreferenceDriverOptions(model, pref), opts...)

		agentProvider, err := GetDriverForAccount(ctx, userID, driverConfig, model, driverOpts...)
		logging.DebugContext(ctx, "provider, err", "provider", agentProvider, "err", err)
		if err != nil {
			lastErr = fmt.Errorf("model %q@%s: %w", modelID, driverConfig.DriverID, err)
			continue
		}

		// Success!
		return agentProvider, nil
	}

	if lastErr != nil {
		return nil, fmt.Errorf("failed to get driver for preferences (tried %d): %w", len(preferences), lastErr)
	}
	return nil, fmt.Errorf("failed to get driver for preferences: no suitable models available: %v", preferences[0])
}

// PreferenceDriverOptions is the one place a model preference becomes driver options: the
// output cap (the preference's token budget, else the model's default), the temperature when
// the model accepts one, cache-disabling and the reasoning effort. Every path that builds a
// driver (the default resolver and the account-routed request path) goes through it, so a
// routed turn carries exactly the options a default turn does. model is the model as the
// serving provider offers it (window and output already adjusted).
func PreferenceDriverOptions(model models.Model, pref models.Preference) []llm.DriverOption {
	maxTokens := model.DefaultMaxTokens
	if pref.TokenBudget != nil {
		maxTokens = *pref.TokenBudget
	}
	opts := []llm.DriverOption{llm.WithMaxTokens(maxTokens)}

	// Some models only support their default temperature and hard-error on a value.
	if pref.Temperature != nil {
		switch model.TemperatureMode {
		case "", models.TemperatureModeAny:
			opts = append(opts, llm.WithTemperature(*pref.Temperature))
		}
	}
	if pref.DisableCache {
		opts = append(opts, llm.WithDisableCache())
	}
	return append(opts, llm.WithReasoningEffort(pref.ThinkingMode))
}

// GetDriverForAccount builds the driver for one explicit account: its credential, base URL,
// headers, identity fingerprints and token refresher come from driverConfig, whichever account
// of the driver that is. defaultGetDriver uses it for the default (priority-0) account; the
// account router's callers pass the account they assigned. opts are applied after the account's
// own options, so a caller's explicit option wins. model is the model as this provider serves
// it (window and output already adjusted).
func GetDriverForAccount(ctx context.Context, userID string, driverConfig models.DriverConfig, model models.Model, opts ...llm.DriverOption) (llm.Driver, error) {
	driverOpts := []llm.DriverOption{
		llm.WithAPIKey(driverConfig.APIKey),
		llm.WithModel(model),
	}
	if driverConfig.BaseURL != "" {
		driverOpts = append(driverOpts, llm.WithBaseURL(driverConfig.BaseURL))
	}
	if len(driverConfig.ExtraHeaders) > 0 {
		driverOpts = append(driverOpts, llm.WithExtraHeaders(driverConfig.ExtraHeaders))
	}

	// Always pass the Reliant user id (and any upstream account metadata) so drivers can derive
	// STABLE per-user, per-account identity fingerprints (device_id / installation_id /
	// machine_id). Keying on userID + account means multiple upstream accounts for one user get
	// distinct fingerprints.
	driverOpts = append(driverOpts, llm.WithAccountMetadata(userID, driverConfig.AccountUUID, driverConfig.AccountEmail, driverConfig.OrganizationUUID))
	if driverConfig.RefreshToken != "" {
		refresher, reloader := tokenRefresherForAccount(ctx, driverConfig.DriverID, userID, driverConfig.AccountID)
		if refresher != nil {
			driverOpts = append(driverOpts, llm.WithTokenRefresher(refresher, reloader, driverConfig.RefreshToken, driverConfig.TokenExpiresAt))
		}
	}
	driverOpts = append(driverOpts, opts...)
	return GetDriverForModel(model, models.Family(driverConfig.DriverID), driverOpts...)
}

// scopedDefaultAccount is cfg when CheckAccountScope admits it, else the first of its driver's
// accounts that it does. ok is false when none does.
func scopedDefaultAccount(ctx context.Context, scope Scope, avail models.AvailableDrivers, cfg models.DriverConfig) (models.DriverConfig, bool) {
	if CheckAccountScope(ctx, scope, cfg) == nil {
		return cfg, true
	}
	for _, acct := range avail.Accounts[cfg.DriverID] {
		if acct.AccountID != cfg.AccountID && CheckAccountScope(ctx, scope, acct.DriverConfig) == nil {
			return acct.DriverConfig, true
		}
	}
	return cfg, false
}
