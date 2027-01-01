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
 * Crash reports are a separate switch and keep the user id while analytics is
 * off. The runtime does that for the crash-report user it is told, separately
 * from analytics' user, and it withholds both under GPC / DNT, reading them
 * again before it records an error. So this module stamps no id of its own: it
 * names both to the runtime, which holds them until the SDK runs.
 */

import {
  ANALYTICS_OPT_OUT_STORAGE_KEY,
  analyticsOptedOut,
  grantAnalyticsConsent,
  optOutOfAnalytics,
  revokeAnalyticsConsent,
  setTelemetryUser,
} from "@reliantlabs/forge-web-runtime";
import { setCrashReportUser } from "@reliantlabs/forge-web-runtime/telemetry";

import {
  privacyConsent,
  privacyConsentKnown,
  subscribePrivacyConsent,
  subscribePrivacyConsentCleared,
} from "../hooks/privacy-queries";

/** Whether the runtime is opted in; null until first applied. */
let open: boolean | null = null;
let userId: string | null = null;
/** Whether an account has been signed out or replaced on this page. */
let accountChanged = false;
/** Whether the switch has been off: what the runtime holds may be from then. */
let refused = false;
/** The SDK has been asked to start: from here an event can leave the page. */
let sdkAsked = false;
/** The SDK is loading, holding what was recorded so far. */
let starting = false;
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

// Who crash reports name while analytics is off: nobody once crash reporting
// is off too.
function nameCrashReportUser(): void {
  setCrashReportUser(privacyConsent().crashReportingEnabled ? userId : null);
}

/** The signed-in user's id, or null after sign-out. */
export function nameTelemetryUser(id: string | null): void {
  if (userId !== null && id !== userId) accountChanged = true;
  userId = id;
  watchAnalyticsConsent();
  // First, so the calls below never stamp the previous account's.
  nameCrashReportUser();
  applyAnalyticsConsent();
  setTelemetryUser(id);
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
  // Subscribed before telemetry.ts's withdrawal listener, so a crash-reporting
  // switch off clears the crash user before disableTelemetry() ignores it.
  const stopLoads = subscribePrivacyConsent(() => {
    nameCrashReportUser();
    applyAnalyticsConsent();
  });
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
 * Call as the SDK starts, and the returned function once it has. What the
 * runtime holds may be from before an account change, or from while the switch
 * was off, so the gate then stays shut meanwhile, which drops it.
 */
export function startAnalyticsGate(): () => void {
  sdkAsked = true;
  starting = true;
  holding = accountChanged || refused;
  applyAnalyticsConsent();
  return () => {
    starting = false;
    holding = false;
    applyAnalyticsConsent();
    // Reads GPC / DNT again for every span, not only the next error.
    setTelemetryUser(userId);
  };
}

/** Test seam: forget the account and stop watching. */
export function resetAnalyticsGateForTests(): void {
  unwatch?.();
  unwatch = null;
  open = null;
  userId = null;
  accountChanged = false;
  refused = false;
  sdkAsked = false;
  starting = false;
  holding = false;
}
