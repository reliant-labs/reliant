/**
 * The "Analytics and usage data" switch, applied to forge's web runtime.
 *
 * trackEvent (analytics.ts) checks the switch for the app's own events, but the
 * runtime records some itself (a feature test's `flag_evaluated`,
 * `user_identified`) and asks only its analytics tier. So the tier follows the
 * account's setting: opted out unless that setting is loaded and on. That
 * covers the time before it loads, a sign-out, and the next account on the
 * same page. Events the runtime holds while the SDK loads are judged by the
 * tier it starts under.
 *
 * Crash reports are a separate switch and keep the user id, which the runtime
 * withholds while opted out, so once the SDK runs it is stamped here then
 * (never under GPC or DNT, as the runtime does).
 *
 * Before the SDK runs nothing is stamped here. The runtime is told the user,
 * queues it, and reads GPC / DNT again as it replays it, ahead of the errors it
 * held. So those carry the id only if the gate is open as the SDK starts (shut,
 * the user is replayed as nobody), and an event recorded before anyone was
 * named carries none.
 */

import {
  ANALYTICS_OPT_OUT_STORAGE_KEY,
  analyticsOptedOut,
  grantAnalyticsConsent,
  optOutOfAnalytics,
  revokeAnalyticsConsent,
  setTelemetryUser,
} from "@reliantlabs/forge-web-runtime";
import { setTelemetryAttributes } from "@reliantlabs/forge-web-runtime/telemetry";

import {
  privacyConsent,
  privacyConsentKnown,
  subscribePrivacyConsent,
  subscribePrivacyConsentCleared,
} from "../hooks/privacy-queries";

/** Whether the runtime is opted in; null until first applied. */
let open: boolean | null = null;
let userId: string | null = null;
/** The user id this module last stamped for crash reports. */
let stamped = "";
/** Whether an account has been signed out or replaced on this page. */
let accountChanged = false;
/** Whether the switch has been off: what the runtime holds may be from then. */
let refused = false;
/** The SDK has been asked to start: from here an event can leave the page. */
let sdkAsked = false;
/** The SDK is loading, holding what was recorded so far. */
let starting = false;
/** The SDK has started: the runtime may be told the user. */
let sdkRunning = false;
/** Keeps the gate shut until the SDK has started, so what it held is dropped. */
let holding = false;
let unwatch: (() => void) | null = null;

/** The signed-in account's own setting is loaded and on. */
export function analyticsAllowed(): boolean {
  return !holding && privacyConsentKnown() && privacyConsent().analyticsEnabled;
}

/** Whether this page has moved off the account it started with. */
export function accountChangedOnThisPage(): boolean {
  return accountChanged;
}

// The runtime's Global Privacy Control / Do Not Track rule, which it does not export.
function browserAsksNotToTrack(): boolean {
  const nav = navigator as Navigator & { globalPrivacyControl?: boolean; msDoNotTrack?: string };
  const legacy = (window as Window & { doNotTrack?: string }).doNotTrack;
  return (
    nav.globalPrivacyControl === true ||
    [nav.doNotTrack, nav.msDoNotTrack, legacy].some((value) => value === "1" || value === "yes")
  );
}

// The user id for crash reports, which the runtime withholds while opted out.
function stampCrashReportUser(): void {
  if (!sdkRunning) return;
  const next = userId && !browserAsksNotToTrack() ? userId : "";
  if (!next && !stamped) return;
  stamped = next;
  setTelemetryAttributes({ userId: next });
}

/** The signed-in user's id, or null after sign-out. */
export function nameTelemetryUser(id: string | null): void {
  if (userId !== null && id !== userId) accountChanged = true;
  userId = id;
  watchAnalyticsConsent();
  applyAnalyticsConsent();
  // Until the SDK runs, the runtime only queues it, so it is told of every
  // change and never replays an account that has gone. Running and closed,
  // telling it would blank the id on crash reports.
  if (!sdkRunning || open) setTelemetryUser(id);
  else stampCrashReportUser();
}

/** Make the runtime match the setting now. */
export function applyAnalyticsConsent(): void {
  // Until the SDK starts, events are only held, and opting out would strip the
  // ids from them (a feature test's account), so wait for the answer.
  if (!sdkAsked && !privacyConsentKnown()) return;
  if (privacyConsentKnown() && !privacyConsent().analyticsEnabled) {
    refused = true;
    holding = starting;
  }
  const next = analyticsAllowed();
  if (next === open) return;
  open = next;

  if (!next) {
    optOutOfAnalytics();
    // The runtime remembers an objection per browser. Here it is the account's,
    // read again on every load, so the next person must not inherit it.
    try {
      window.localStorage.removeItem(ANALYTICS_OPT_OUT_STORAGE_KEY);
    } catch {
      // Blocked storage kept nothing.
    }
    stampCrashReportUser();
    return;
  }

  if (analyticsOptedOut()) {
    // Granting is the runtime's one way to lift an opt-out. A landing handoff
    // raises its mode to `full` (a stored visitor id, replay) for good, where a
    // grant raises the tier too, so revoke at once, with nobody named. `full`
    // is then never restored after the switch was off, nor passed to the next
    // account: both come through here.
    setTelemetryUser(null);
    grantAnalyticsConsent();
    revokeAnalyticsConsent();
  }
  setTelemetryUser(userId);
}

/**
 * For a sender about to record: apply a setting that has changed before this
 * module's own subscription heard of it (an earlier subscriber is sending).
 */
export function syncAnalyticsGate(): void {
  if (unwatch) applyAnalyticsConsent();
}

/** Follow the setting from here on: each load, change and sign-out. Idempotent. */
export function watchAnalyticsConsent(): void {
  if (unwatch) return;
  const stopLoads = subscribePrivacyConsent(() => applyAnalyticsConsent());
  const stopClears = subscribePrivacyConsentCleared(() => {
    accountChanged = true;
    holding = starting;
    applyAnalyticsConsent();
  });
  unwatch = () => {
    stopLoads();
    stopClears();
  };
}

/**
 * Call as the SDK starts, and the returned function once it has, saying
 * whether it is running. What the runtime holds may be from before an account
 * change, or from while the switch was off, so the gate then stays shut
 * meanwhile, which drops it.
 */
export function startAnalyticsGate(): (running: boolean) => void {
  sdkAsked = true;
  starting = true;
  holding = accountChanged || refused;
  applyAnalyticsConsent();
  return (running) => {
    starting = false;
    holding = false;
    sdkRunning = running;
    applyAnalyticsConsent();
    // Both read GPC / DNT again, which may have changed while it loaded.
    if (!open) stampCrashReportUser();
    else if (sdkRunning) setTelemetryUser(userId);
  };
}

/** Test seam: forget the account and stop watching. */
export function resetAnalyticsGateForTests(): void {
  unwatch?.();
  unwatch = null;
  open = null;
  userId = null;
  stamped = "";
  accountChanged = false;
  refused = false;
  sdkAsked = false;
  starting = false;
  sdkRunning = false;
  holding = false;
}
