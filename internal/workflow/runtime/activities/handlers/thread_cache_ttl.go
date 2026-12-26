// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"slices"
	"time"

	"github.com/reliant-labs/reliant/internal/llm/cache"
	"github.com/reliant-labs/reliant/internal/llm/drivers/anthropic"
	"github.com/reliant-labs/reliant/internal/logging"
)

// threadCacheTimeout bounds the reads and the write behind threadCacheTTL
// together: a slow database costs the turn a cheaper cache, not its start. A
// variable so tests on a busy machine can wait longer.
var threadCacheTimeout = time.Second

// extendedCacheProviders are the providers whose threads may move to the
// 1-hour cache: Claude subscriptions, which have no per-call price. An
// Anthropic API key is left out until a 1-hour write can be priced: the ledger
// does not tell it from a 5-minute one, and it costs 1.6 times as much
// (org_usage.listCost).
//
// Only their requests count as a thread's previous one: no other provider's
// writes or refreshes an entry the subscription can read. The model and the
// account are not compared: a change of either writes the prefix again
// whatever the gap, and the gap still says that the thread idles.
var extendedCacheProviders = []string{string(anthropic.ClaudeFamily)}

// threadCacheTTL is the prompt-cache TTL the thread's request to provider at
// now is sent with: cache.TTL1h from the first request that resumes the thread
// after a gap only the 1-hour cache survives (cache.UpgradesAfter), else
// cache.TTL5m. "" is a provider this does not decide for.
//
// It never fails the turn. State that cannot be read is the 5-minute cache; a
// move that cannot be stored still applies to this request, whose prefix is
// written in full either way.
func (a *CallLLMActivity) threadCacheTTL(ctx context.Context, chatID, thread, provider string, now time.Time) string {
	if !slices.Contains(extendedCacheProviders, provider) {
		return ""
	}
	if a.threadCache == nil || thread == "" || !cache.IdleUpgradeEnabled() {
		return cache.TTL5m
	}
	ctx, cancel := context.WithTimeout(ctx, threadCacheTimeout)
	defer cancel()
	state, err := a.threadCache.GetThreadCacheState(ctx, chatID, thread, extendedCacheProviders, now.Add(-cache.ExtendedLifetime))
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not read the thread's prompt-cache state; using the 5-minute cache",
			"chatID", chatID, "thread", thread, "error", err)
		return cache.TTL5m
	}
	if state.ExtendedSince != nil {
		return cache.TTL1h
	}
	if state.PreviousStart == nil || !cache.UpgradesAfter(now.Sub(*state.PreviousStart)) {
		return cache.TTL5m
	}
	if err := a.threadCache.MarkThreadExtendedCache(ctx, chatID, thread, now); err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not store the thread's move to the 1-hour prompt cache; using it for this request only",
			"chatID", chatID, "thread", thread, "error", err)
	}
	return cache.TTL1h
}

// heldCacheTTL is the prompt-cache TTL the thread is already on, for a request
// that is not a turn of it: it never moves the thread to the 1-hour cache.
func (a *CallLLMActivity) heldCacheTTL(ctx context.Context, chatID, thread, provider string) string {
	if !slices.Contains(extendedCacheProviders, provider) {
		return ""
	}
	if a.threadCache == nil || thread == "" || !cache.IdleUpgradeEnabled() {
		return cache.TTL5m
	}
	ctx, cancel := context.WithTimeout(ctx, threadCacheTimeout)
	defer cancel()
	state, err := a.threadCache.GetThreadCacheState(ctx, chatID, thread, extendedCacheProviders, time.Now().Add(-cache.ExtendedLifetime))
	if err != nil {
		logging.WarnContext(ctx, "[Compact] Could not read the thread's prompt-cache state; using the 5-minute cache",
			"chatID", chatID, "thread", thread, "error", err)
		return cache.TTL5m
	}
	if state.ExtendedSince != nil {
		return cache.TTL1h
	}
	return cache.TTL5m
}
