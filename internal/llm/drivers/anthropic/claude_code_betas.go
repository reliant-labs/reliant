// Copyright (c) 2025 Reliant Labs
package anthropic

// Per-model anthropic-beta header strings, captured verbatim from real
// claude-cli traffic (2.1.204 for most models; fable-5.1 is 2.1.261 and
// opus-5.5 is 2.1.280). Order and content are load-bearing for fidelity, so each
// string is stored exactly as captured rather than composed from feature flags.
// Keep these byte-identical to the captures.
const (
	// haiku-4.5 (api_model: claude-haiku-4-5-20251001)
	betaHaiku45 = "oauth-2025-04-20,interleaved-thinking-2025-05-14,redact-thinking-2026-02-12,thinking-token-count-2026-05-13,context-management-2025-06-27,prompt-caching-scope-2026-01-05,claude-code-20250219,advisor-tool-2026-03-01,advanced-tool-use-2025-11-20,server-side-fallback-2026-06-01,fallback-credit-2026-06-01,extended-cache-ttl-2025-04-11,cache-diagnosis-2026-04-07"

	// sonnet-5 (api_model: claude-sonnet-5)
	betaSonnet5 = "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,redact-thinking-2026-02-12,thinking-token-count-2026-05-13,context-management-2025-06-27,prompt-caching-scope-2026-01-05,mid-conversation-system-2026-04-07,advisor-tool-2026-03-01,advanced-tool-use-2025-11-20,effort-2025-11-24,server-side-fallback-2026-06-01,fallback-credit-2026-06-01,extended-cache-ttl-2025-04-11,cache-diagnosis-2026-04-07"

	// opus-4.8 (api_model: claude-opus-4-8) — same as sonnet-5 plus context-1m-2025-08-07 in 3rd position
	betaOpus48 = "claude-code-20250219,oauth-2025-04-20,context-1m-2025-08-07,interleaved-thinking-2025-05-14,redact-thinking-2026-02-12,thinking-token-count-2026-05-13,context-management-2025-06-27,prompt-caching-scope-2026-01-05,mid-conversation-system-2026-04-07,advisor-tool-2026-03-01,advanced-tool-use-2025-11-20,effort-2025-11-24,server-side-fallback-2026-06-01,fallback-credit-2026-06-01,extended-cache-ttl-2025-04-11,cache-diagnosis-2026-04-07"

	// fable-5 (api_model: claude-fable-5) — inferred (no curl captured); assumed identical to sonnet-5.
	betaFable5 = "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,redact-thinking-2026-02-12,thinking-token-count-2026-05-13,context-management-2025-06-27,prompt-caching-scope-2026-01-05,mid-conversation-system-2026-04-07,advisor-tool-2026-03-01,advanced-tool-use-2025-11-20,effort-2025-11-24,server-side-fallback-2026-06-01,fallback-credit-2026-06-01,extended-cache-ttl-2025-04-11,cache-diagnosis-2026-04-07"

	// opus-5 (api_model: claude-opus-5) — opus-class, so identical to opus-4.8
	// (includes context-1m-2025-08-07). A 2.1.219 capture drops
	// server-side-fallback-2026-06-01, but we keep the whole Claude Code spoof on
	// the 2.1.204 fingerprint (User-Agent + billing version + prompt blocks all
	// 2.1.204), so opus-5 reuses the 2.1.204 opus-4.8 header verbatim.
	betaOpus5 = betaOpus48

	// fable-5.1 (api_model: claude-fable-5-1) — captured from claude-cli/2.1.261,
	// the only model on that fingerprint. Versus betaFable5 it DROPS
	// redact-thinking-2026-02-12, ADDS per-turn-control-2026-07-01,
	// thinking-display-updates-2026-08-18 and afk-mode-2026-01-31, and moves
	// server-side-fallback from -2026-06-01 to -2026-07-01. context-1m is absent.
	betaFable51 = "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,thinking-token-count-2026-05-13,context-management-2025-06-27,prompt-caching-scope-2026-01-05,mid-conversation-system-2026-04-07,per-turn-control-2026-07-01,advisor-tool-2026-03-01,advanced-tool-use-2025-11-20,effort-2025-11-24,server-side-fallback-2026-07-01,fallback-credit-2026-06-01,thinking-display-updates-2026-08-18,afk-mode-2026-01-31,extended-cache-ttl-2025-04-11,cache-diagnosis-2026-04-07"

	// opus-5.5 (api_model: claude-opus-5-5) — captured from claude-cli/2.1.280.
	// Versus betaFable51 it is opus-class, so context-1m-2025-08-07 returns in
	// 3rd position. It also ADDS mid-conversation-tool-changes-2026-07-01,
	// mid-conversation-system-clear-at-2026-08-21 and
	// thinking-binding-controls-2026-08-01, and DROPS the whole server-side
	// fallback pair (server-side-fallback / fallback-credit) plus afk-mode —
	// consistent with the capture sending no `fallbacks` field at all.
	betaOpus55 = "claude-code-20250219,oauth-2025-04-20,context-1m-2025-08-07,interleaved-thinking-2025-05-14,thinking-token-count-2026-05-13,context-management-2025-06-27,prompt-caching-scope-2026-01-05,mid-conversation-system-2026-04-07,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,advisor-tool-2026-03-01,advanced-tool-use-2025-11-20,mid-conversation-system-clear-at-2026-08-21,effort-2025-11-24,thinking-binding-controls-2026-08-01,thinking-display-updates-2026-08-18,extended-cache-ttl-2025-04-11,cache-diagnosis-2026-04-07"

	// fable-5.2 (api_model: claude-fable-5-2) — sends the 2.1.280 header
	// verbatim under its 2.1.321 metadata (see profileFable52); the 2.1.321
	// binary still carries every one of these betas. context-1m-2025-08-07 is
	// included: fable-5.2 is served at its 1M window.
	betaFable52 = betaOpus55

	// Opus and Sonnet 5.6 send this same beta list in the successful 2.1.355
	// follow-up captures. Both are natively 1M, without the context-1m beta.
	beta56 = "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,prompt-caching-scope-2026-01-05,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,advanced-tool-use-2025-11-20,mid-conversation-system-clear-at-2026-08-21,effort-2025-11-24,fallback-credit-2026-06-01,thinking-binding-controls-2026-08-01,thinking-display-updates-2026-08-18,extended-cache-ttl-2025-04-11,cache-diagnosis-2026-04-07,message-threads-2026-08-12"

	// betaDefault is retained for OLDER models not present in the captures
	// (opus-4.5/4.6, sonnet-4.5/4.6). They still work with this set.
	betaDefault = "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,redact-thinking-2026-02-12,context-management-2025-06-27,prompt-caching-scope-2026-01-05,advanced-tool-use-2025-11-20,effort-2025-11-24"
)

// claudeCodeMaxTokens returns the max_tokens claude-cli sends for the given
// api_model (the request bodies in .dev/claude/), or 0 for a model with no
// capture. The catalog declares each model's published maximum output, which is
// larger: the subscription request is clamped to the captured value so it keeps
// claude-cli's shape. A model with no capture is sent the catalog value.
func claudeCodeMaxTokens(apiModel string) int64 {
	switch apiModel {
	case "claude-haiku-4-5-20251001":
		return 32000
	case "claude-sonnet-5", "claude-opus-4-8", "claude-opus-5", "claude-fable-5", apiModelFable51:
		return 64000
	case apiModelOpus55, apiModelFable52, apiModelOpus56, apiModelSonnet56:
		return 128000
	default:
		return 0
	}
}

// claudeCodeBetaHeader returns the exact anthropic-beta header string for the given
// api_model, falling back to betaDefault for models not seen in the captures.
func claudeCodeBetaHeader(apiModel string) string {
	switch apiModel {
	case "claude-haiku-4-5-20251001":
		return betaHaiku45
	case "claude-sonnet-5":
		return betaSonnet5
	case "claude-opus-4-8":
		return betaOpus48
	case "claude-opus-5":
		return betaOpus5
	case "claude-fable-5":
		return betaFable5
	case apiModelFable51:
		return betaFable51
	case apiModelOpus55:
		return betaOpus55
	case apiModelFable52, apiModelHaiku55:
		return betaFable52
	case apiModelOpus56, apiModelSonnet56:
		return beta56
	default:
		return betaDefault
	}
}
