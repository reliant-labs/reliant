/**
 * A message that did not go because something is missing: what counts, and the
 * `message_send_blocked` product event (dev-docs/product-events.md).
 */
import { trackEvent } from "@/lib/analytics";
import { isNoMachineError } from "@/lib/daemon-errors";

export type SendBlockedReason = "no_ai" | "no_machine" | "project_not_on_machine";

/**
 * Whether a start or send failed because the user has no model provider.
 * Matches the server's ErrNoAPIKeysConfigured and model selection's
 * "no API keys configured - please add an API key in Settings"
 * (internal/llm/drivers).
 */
export function isMissingProviderKeyError(message: string): boolean {
  return /no api keys? configured/i.test(message);
}

export function trackSendBlocked(reason: SendBlockedReason): void {
  trackEvent("message_send_blocked", { reason });
}

/**
 * For a send the server refused: counts the refusals that are final and mean
 * something is missing. A project that is not on the machine is counted by the
 * composer, which may set it up and send again.
 */
export function trackRefusedSend(error: unknown): void {
  if (error instanceof Error && isMissingProviderKeyError(error.message)) trackSendBlocked("no_ai");
  else if (isNoMachineError(error)) trackSendBlocked("no_machine");
}
