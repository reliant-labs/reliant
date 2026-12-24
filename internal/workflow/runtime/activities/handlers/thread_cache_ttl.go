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

// extendedCacheProviders are the drivers that can send the 1-hour TTL. Only
// their requests count as a thread's previous one: another provider's neither
// writes nor refreshes an eligible cache entry. API-key Anthropic stays on 5m
// until usage accounting distinguishes and prices extended cache writes.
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
	if provider == string(anthropic.Family) {
		return cache.TTL5m
	}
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
