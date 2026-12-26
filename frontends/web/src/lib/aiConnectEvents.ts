/**
 * The product events of connecting an AI (dev-docs/product-events.md), one
 * vocabulary for every path: the wizard, the setup dialog and Settings. Only
 * values from fixed lists go out, never a provider's error text, an account or
 * key material.
 */
import {
  describeKeyError,
  oauthErrorCode,
  type OnboardingErrorCode,
} from "@/components/OnboardingFlow/onboardingErrors";
import { trackEvent } from "@/lib/analytics";

export type AiConnectMethod = "key" | "subscription";

const PROVIDERS: readonly string[] = [
  "claude",
  "codex",
  "antigravity",
  "copilot",
  "anthropic",
  "openai",
  "gemini",
  "vertexai",
  "openrouter",
];

const providerValue = (provider: string) => (PROVIDERS.includes(provider) ? provider : "other");

export function trackAiConnectStarted(provider: string, method: AiConnectMethod): void {
  trackEvent("ai_connect_started", { provider: providerValue(provider), method });
}

export function trackAiConnected(provider: string, method: AiConnectMethod): void {
  trackEvent("ai_connected", { provider: providerValue(provider), method });
}

function trackAiConnectFailed(provider: string, method: AiConnectMethod, code: OnboardingErrorCode): void {
  trackEvent("ai_connect_failed", { provider: providerValue(provider), method, code });
}

/** A key that was refused or could not be saved: `error` is only classified, never sent. */
export function trackAiKeyFailed(provider: string, error: unknown): void {
  const text = error instanceof Error ? error.message : String(error ?? "");
  trackAiConnectFailed(provider, "key", describeKeyError(text, provider).code);
}

/** One subscription sign-in, from start to how it ended. A cancelled one did not fail. */
export async function trackSubscriptionConnect<T extends { ok: boolean; errorCode?: string }>(
  provider: string,
  signIn: () => Promise<T>,
): Promise<T> {
  trackAiConnectStarted(provider, "subscription");
  let result: T;
  try {
    result = await signIn();
  } catch (error) {
    trackAiConnectFailed(provider, "subscription", "oauth_exception");
    throw error;
  }
  if (result.ok) trackAiConnected(provider, "subscription");
  else if (result.errorCode !== "cancelled") {
    trackAiConnectFailed(provider, "subscription", oauthErrorCode(result.errorCode));
  }
  return result;
}
