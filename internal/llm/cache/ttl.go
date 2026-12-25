// Copyright (c) 2025 Reliant Labs
package cache

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Anthropic-dialect breakpoints carry no ttl (the API's 5m default) until
// their thread first resumes after a gap the 5m cache does not survive and the
// 1h one does (UpgradesAfter). From that request on, the claude (subscription)
// driver sends ttl "1h" on every breakpoint of the thread. Every other driver
// stays on 5m, the anthropic API-key one until the usage ledger, its rollups
// and the cost estimate can price a 1h write.
//
// A 1h write costs 2x base input against 1.25x for 5m, so the TTL pays only
// where gaps happen. 1h everywhere was reverted in October (#654): under 2% of
// read tokens came after a gap over 5 minutes. Replaying 341k Opus calls since
// Nov 25 2026, moving a thread at its first such gap and keeping it there
// changes cost by -27.7% (Nov 25 to Dec 22) and -32.8% (since Dec 22 18:00Z);
// 1h everywhere by -26.7% and -32.6%.
//
// Anthropic requires longer-TTL breakpoints to precede shorter ones
// (tools -> system -> messages), so a request that uses 1h uses it throughout.

// The prompt-cache lifetimes Anthropic offers, as cache_control.ttl spells
// them. The 5m one is the default and is sent as no ttl at all.
const (
	TTL5m = "5m"
	TTL1h = "1h"
)

const (
	// DefaultLifetime is how long a 5m entry lasts, from the start of the
	// request that last wrote or read it.
	DefaultLifetime = 5 * time.Minute
	// ExtendedLifetime is how long a 1h entry lasts.
	ExtendedLifetime = time.Hour
)

// UpgradesAfter reports whether a thread that resumes gap after the start of
// its previous request moves to the 1h cache: the 5m entry has expired, so the
// prefix is written again whatever the TTL, and a 1h entry would have lasted.
func UpgradesAfter(gap time.Duration) bool {
	return gap > DefaultLifetime && gap <= ExtendedLifetime
}

// idleUpgradeOff is the kill switch (RELIANT_LLM_IDLE_CACHE_UPGRADE=off).
var idleUpgradeOff atomic.Bool

// ConfigureIdleUpgrade sets the process's kill switch. A server role calls it
// once at boot (drivers.Configure).
func ConfigureIdleUpgrade(off bool) { idleUpgradeOff.Store(off) }

// IdleUpgradeEnabled reports whether threads may use the 1h cache.
func IdleUpgradeEnabled() bool { return !idleUpgradeOff.Load() }

// SetIdleUpgradeOffForTest throws the kill switch for one test.
func SetIdleUpgradeOffForTest(tb testing.TB) {
	tb.Helper()
	prev := idleUpgradeOff.Swap(true)
	tb.Cleanup(func() { idleUpgradeOff.Store(prev) })
}

// OpenAIExtendedRetention is the prompt_cache_retention value that keeps an
// OpenAI prompt-cache prefix for up to 24 hours instead of the in-memory
// default of 5–10 minutes (up to an hour off-peak).
const OpenAIExtendedRetention = "24h"

// openAIExtendedRetentionModels is OpenAI's documented list of models that
// accept prompt_cache_retention:"24h", verbatim from
// https://platform.openai.com/docs/guides/prompt-caching.
//
// It is an allowlist on purpose. OpenAI documents no behavior for the field on
// an unlisted model, and its neighbors show both outcomes are live: gpt-5.5
// rejects "in_memory" outright, and GPT-5.6+ replaced the field with
// prompt_cache_options. A request that 400s costs far more than a cache that
// expires early, so an unlisted model gets the provider default.
//
// Notably absent, per the docs: every -pro except gpt-5.5-pro, gpt-5.2-codex,
// gpt-5.3-codex, gpt-5.4-mini, and the GPT-5.6/GPT-6 families (whose only
// knob, prompt_cache_options.ttl, accepts nothing longer than its "30m"
// default, so there is nothing to extend).
var openAIExtendedRetentionModels = map[string]struct{}{
	"gpt-5.5":             {},
	"gpt-5.5-pro":         {},
	"gpt-5.4":             {},
	"gpt-5.2":             {},
	"gpt-5.1-codex-max":   {},
	"gpt-5.1":             {},
	"gpt-5.1-codex":       {},
	"gpt-5.1-codex-mini":  {},
	"gpt-5.1-chat-latest": {},
	"gpt-5":               {},
	"gpt-5-codex":         {},
	"gpt-4.1":             {},
}

// SupportsOpenAIExtendedRetention reports whether apiModel — the identifier
// sent to the OpenAI platform API — accepts prompt_cache_retention:"24h".
//
// For an organization without Zero Data Retention, "24h" is already the
// default on these models, so sending it changes nothing there. It is sent
// anyway so the retention does not silently depend on account settings: a ZDR
// organization defaults to in-memory, and an explicit value states what this
// client wants rather than inheriting whatever the account was provisioned with.
func SupportsOpenAIExtendedRetention(apiModel string) bool {
	_, ok := openAIExtendedRetentionModels[strings.ToLower(strings.TrimSpace(apiModel))]
	return ok
}
