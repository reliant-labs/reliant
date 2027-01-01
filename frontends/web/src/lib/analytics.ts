/**
 * Product event pipe.
 *
 * `trackEvent` sends an event to ClickStack, through forge's web runtime
 * `track()`, when the build ships browser telemetry (the runtime config's
 * OTEL_ENDPOINT is set; telemetryEndpoint.ts). The event becomes a span named
 * `product.<event>` on the same session as the page's errors and replay; the
 * runtime bounds and redacts the props. This is where funnels are queried: the
 * backend's product events are log records with the same `product.` names
 * (dev-docs/product-events.md).
 *
 * The user is attached by telemetry.ts (`setTelemetryUserId`), not here. The
 * org is named per event (`track`'s `org`), never stamped on the page, so no
 * error report or request span carries it. The runtime drops it under GPC /
 * DNT, again when it replays a held event, and trackEvent sends nothing at all
 * with analytics off.
 */

import { privacyConsent, privacyConsentKnown } from "../hooks/privacy-queries";
import { track } from "@reliantlabs/forge-web-runtime";
import { syncAnalyticsGate } from "./analyticsGate";
import { isDev } from "./constants";
import { getConfirmedOrgId } from "./orgScope";
import { clickstackEnabled } from "./telemetryEndpoint";
import { getShell } from "./shell";
import { demoLayerRequested } from "./demoLayer";
import { demoTelemetry } from "./demoTelemetry";

/** Starts every product event's ClickStack name, on web and backend alike. */
export const PRODUCT_EVENT_PREFIX = "product.";

function isEnabled(): boolean {
  if (isDev) return false;
  // The public demo's layer: the privacy settings are the sample user's, so
  // the visitor's consent is the demo's notice and their browser (DNT/GPC
  // record nothing), as telemetry.ts decides for the demo's sessions.
  if (demoLayerRequested()) return demoTelemetry() !== "off";
  return privacyConsent().analyticsEnabled;
}

/**
 * Whether trackEvent would reach ClickStack right now. A caller that must know
 * an event went out (to record that it has) asks this first; trackEvent itself
 * returns nothing.
 */
export function clickstackDeliveryActive(): boolean {
  // Until the account's setting loads, the runtime drops what it is handed.
  return (demoLayerRequested() || privacyConsentKnown()) && isEnabled() && clickstackEnabled();
}

/**
 * Track a product event. No-op when analytics is disabled or in dev mode.
 *
 * `org` is the org the event happened in, read now; a caller that holds an
 * event to send later passes the one it happened in. The public demo's is the
 * sample user's, so its events name none.
 */
export function trackEvent(
  eventName: string,
  metadata?: Record<string, string | number | boolean>,
  org?: string | null,
): void {
  if (!isEnabled()) return;

  if (clickstackEnabled()) sendToClickstack(eventName, metadata, org);
}

/**
 * The runtime keeps only keys matching [a-z0-9_.]{1,64} and drops the rest, so
 * a camelCase key (`stepId`) would vanish without a trace. Callers keep their
 * names; they are snake_cased here, once.
 */
export function toSnakeCaseKey(key: string): string {
  return key
    .replace(/([a-z0-9])([A-Z])/g, "$1_$2")
    .replace(/[^A-Za-z0-9_.]+/g, "_")
    .toLowerCase();
}

/**
 * Send an event through the web runtime's `track()` as `product.<event>`.
 * Best-effort: analytics must never be able to break the app. Bounding (20
 * keys, 256-char values, credential redaction) is the runtime's; calls made
 * before the SDK has started are held and replayed.
 */
function sendToClickstack(
  eventName: string,
  metadata: Record<string, string | number | boolean> | undefined,
  org: string | null | undefined,
): void {
  try {
    // Which product the event happened in (lib/shell.ts; the demo layer is
    // the public demo). A default, so a caller that names its own `surface`
    // keeps it.
    const props: Record<string, string | number | boolean> = { surface: demoLayerRequested() ? "demo" : getShell() };
    if (metadata) {
      for (const [key, value] of Object.entries(metadata)) {
        props[toSnakeCaseKey(key)] = value;
      }
    }
    syncAnalyticsGate();
    const at = demoLayerRequested() ? null : org === undefined ? getConfirmedOrgId() : org;
    if (at) track(PRODUCT_EVENT_PREFIX + eventName, props, { org: at });
    else track(PRODUCT_EVENT_PREFIX + eventName, props);
  } catch {
    // Analytics is best-effort and must never surface to the user.
  }
}
