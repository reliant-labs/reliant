// Copyright (c) 2026 Reliant Labs

/**
 * Where the public demo's calls to action lead: the real app's sign-up,
 * DEMO_SIGNUP_URL in config.js (fixtures_guard.k holds it to https on
 * reliantlabs.io), with `utm_source=demo` and the placement as
 * `utm_content`. Through the web runtime's withAttribution the link also
 * carries this visitor's id (`rid`) when telemetry runs, so the sign-up joins
 * the demo's funnel. Each click records `demo_cta_clicked{cta, placement}`,
 * the event the earlier demo recorded.
 */

import { withAttribution } from "@reliantlabs/forge-web-runtime";

import { trackEvent } from "@/lib/analytics";
import { loadConfig } from "@/lib/config_gen";
import type { AccountEntry } from "@/lib/demoLayer";

/** When config.js names none, or names one that is not an https URL. */
export const DEFAULT_SIGNUP_URL = "https://app.reliantlabs.io/auth";

/** Where a call to action sits: an account surface the demo replaced, the welcome, the shell's card, or the tour's last step. */
export type CtaPlacement = AccountEntry | "welcome" | "card" | "tour";

function configuredSignupUrl(): string {
  try {
    return loadConfig().DEMO_SIGNUP_URL;
  } catch {
    // An invalid config document is configGuard's to report.
    return "";
  }
}

/** The sign-up URL without attribution: config.js's when it is https, else the default. */
export function signupBase(raw: string = configuredSignupUrl()): string {
  try {
    const url = new URL(raw.trim());
    if (url.protocol === "https:") return url.href;
  } catch {
    // Not a URL: the default.
  }
  return DEFAULT_SIGNUP_URL;
}

/** The sign-up link from `placement`. */
export function signupHref(placement: CtaPlacement, base: string = signupBase()): string {
  const url = new URL(base);
  url.searchParams.set("utm_source", "demo");
  url.searchParams.set("utm_medium", "web");
  url.searchParams.set("utm_campaign", "reliant_demo");
  url.searchParams.set("utm_content", placement);
  try {
    return withAttribution(url.href);
  } catch {
    return url.href;
  }
}

export function trackSignupClick(placement: CtaPlacement): void {
  trackEvent("demo_cta_clicked", { cta: "signup", placement });
}

/** A visitor reached an account surface the demo replaces (a route, a dialog or a refused write). */
export function trackAccountEntry(entry: AccountEntry): void {
  trackEvent("demo_account_entry", { entry });
}
