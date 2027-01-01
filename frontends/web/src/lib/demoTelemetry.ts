// Copyright (c) 2025 Reliant Labs

/**
 * What the public demo (lib/shell.ts, `demo`) records about its visitors.
 *
 * Nobody signs in on the demo host, so every visitor is an anonymous demo
 * visitor: the web runtime's attribution gives each browser a stable visitor
 * id (`visitor.id` on every event), adopting the landing page's `rid` when a
 * landing link brought them, so the landing → demo funnel joins and unique
 * visitors count the way the landing page counts them (distinct `visitor.id`).
 * The user id is never set.
 *
 * The level is the runtime config's DEMO_TELEMETRY (owner default, 2026-11-05:
 * `replay`): page and tour analytics plus session replay, which the runtime
 * records with all text and inputs masked, media blocked and no canvas. A
 * browser that sends Do Not Track or Global Privacy Control is never recorded,
 * whatever the config says: telemetry does not start at all. Phones record
 * replays too, unless DEMO_REPLAY_ON_PHONES turns them off.
 *
 * In the EEA, the UK and Switzerland, and wherever the country is unknown, the
 * demo counts anonymously instead (`anonymous`): no replay, no visitor id and
 * nothing stored in the browser, whatever the config says. The country comes
 * from the hosting platform's own `/_forge/geo`, as on reliantlabs.io, and
 * telemetry waits for it (resolveDemoRegion).
 *
 * Dependency-free beyond the generated config, like telemetryEndpoint.ts:
 * telemetry.ts and the demo banner both read it.
 */

import { loadConfig } from "./config_gen";

export type DemoTelemetry = "replay" | "analytics" | "anonymous" | "off";

type PrivacySignals = {
  doNotTrack?: string | null;
  globalPrivacyControl?: boolean;
  msDoNotTrack?: string | null;
};

/** Whether the browser asked not to be tracked: DNT (`1`/`yes`) or GPC. */
export function browserOptedOut(
  nav: PrivacySignals | undefined = typeof navigator !== "undefined" ? (navigator as PrivacySignals) : undefined,
  win: { doNotTrack?: string | null } | undefined = typeof window !== "undefined" ? (window as { doNotTrack?: string | null }) : undefined,
): boolean {
  if (nav?.globalPrivacyControl === true) return true;
  const dnt = nav?.doNotTrack ?? win?.doNotTrack ?? nav?.msDoNotTrack ?? null;
  return dnt === "1" || dnt === "yes";
}

/**
 * Where nothing is kept on a visitor's device, and no visit recorded, without
 * asking first; the demo doesn't ask. The same list as reliantlabs.io's
 * (landing-page src/lib/consent.ts OPT_IN_COUNTRIES): keep the two equal.
 */
const ASK_FIRST_COUNTRIES = new Set([
  // EU
  "AT", "BE", "BG", "HR", "CY", "CZ", "DK", "EE", "FI", "FR", "DE", "GR", "HU",
  "IE", "IT", "LV", "LT", "LU", "MT", "NL", "PL", "PT", "RO", "SK", "SI", "ES",
  "SE",
  // EU outermost regions and Åland, which a geo lookup may report separately
  "AX", "GF", "GP", "MQ", "RE", "YT", "MF",
  // Rest of the EEA
  "IS", "LI", "NO",
  // United Kingdom, Crown dependencies, Gibraltar
  "GB", "GG", "JE", "IM", "GI",
  // Switzerland
  "CH",
]);

/** Whether visitors from country are counted anonymously only. An unknown country is. Pure. */
export function anonymousOnly(country: string | null): boolean {
  if (!country || !/^[A-Z]{2}$/.test(country) || country === "XX" || country === "T1") return true;
  return ASK_FIRST_COUNTRIES.has(country);
}

/** How long telemetry waits for the country before it counts as unknown. */
const REGION_LOOKUP_TIMEOUT_MS = 1500;

let country: string | null = null;
let lookup: Promise<void> | null = null;
const regionListeners = new Set<() => void>();

async function lookUpCountry(): Promise<string | null> {
  try {
    const response = await fetch("/_forge/geo", {
      cache: "no-store",
      credentials: "omit",
      signal: AbortSignal.timeout(REGION_LOOKUP_TIMEOUT_MS),
    });
    if (!response.ok) return null;
    const found = ((await response.json()) as { country?: unknown } | null)?.country;
    return typeof found === "string" ? found.toUpperCase() : null;
  } catch {
    // No answer, or a host without the endpoint served the SPA's HTML.
    return null;
  }
}

/** Look the visitor's country up, once per page load. Until it resolves, demoTelemetry() is at most `anonymous`. */
export function resolveDemoRegion(): Promise<void> {
  return (lookup ??= lookUpCountry().then((found) => {
    country = found;
    regionListeners.forEach((listener) => listener());
  }));
}

/** Hear when the country is known, which can change demoTelemetry(). Returns the unsubscribe. */
export function subscribeDemoRegion(listener: () => void): () => void {
  regionListeners.add(listener);
  return () => regionListeners.delete(listener);
}

/** Test seam: forget the country. */
export function resetDemoRegionForTests(): void {
  country = null;
  lookup = null;
}

/** DEMO_TELEMETRY as configured, ignoring the browser. */
export function configuredDemoTelemetry(): Exclude<DemoTelemetry, "anonymous"> {
  let value = "";
  try {
    value = loadConfig().DEMO_TELEMETRY;
  } catch {
    // An invalid config document is configGuard's to report.
  }
  return value === "analytics" || value === "off" ? value : "replay";
}

/**
 * Whether the demo records session replay on phones. On by default (owner,
 * 2026-11-15: ship forge's cheaper replay recorder first, then decide).
 *
 * The switch exists to turn phone recording OFF if the cheaper recorder is not
 * enough: on a phone the recorder cost every tap 15-45%, froze scrolling for
 * 300-400 ms every few seconds and kept the main thread busy seconds longer
 * after load (research/2026-11-10-demo-errors/mobile-perf-findings.md).
 * `false` gives a phone analytics without replay; desktops record either way.
 */
export const DEMO_REPLAY_ON_PHONES = true;

/** The widest viewport (CSS px) counted as a phone. */
export const PHONE_MAX_WIDTH = 768;

type MediaQueries = { matchMedia?: (query: string) => { matches: boolean } };

/** A phone: a coarse (touch) primary pointer on a viewport no wider than PHONE_MAX_WIDTH. */
export function isPhone(win: MediaQueries | undefined = typeof window !== "undefined" ? window : undefined): boolean {
  const matches = (query: string) => win?.matchMedia?.(query)?.matches ?? false;
  return matches("(pointer: coarse)") && matches(`(max-width: ${PHONE_MAX_WIDTH}px)`);
}

let phoneAtLoad: boolean | null = null;
/** isPhone() as of the page load: a phone turned sideways mid-visit is still a phone. */
function isPhoneAtLoad(): boolean {
  return (phoneAtLoad ??= isPhone());
}

/**
 * What the demo records for THIS browser: the config, unless it opted out;
 * `anonymous` where the demo would have to ask first; analytics in place of
 * replay on a phone when replayOnPhones is off.
 */
export function demoTelemetry(
  optedOut: boolean = browserOptedOut(),
  phone: boolean = isPhoneAtLoad(),
  replayOnPhones: boolean = DEMO_REPLAY_ON_PHONES,
): DemoTelemetry {
  if (optedOut) return "off";
  const level = configuredDemoTelemetry();
  if (level !== "off" && anonymousOnly(country)) return "anonymous";
  return level === "replay" && phone && !replayOnPhones ? "analytics" : level;
}

/** The demo banner's one-line notice for a level, and whether the browser opted out. */
export function demoTelemetryNotice(level: DemoTelemetry, optedOut: boolean): string | null {
  if (optedOut) return "Your browser asked not to be tracked, so this demo records nothing.";
  if (level === "replay") return "This demo records usage and session replays to improve the product.";
  if (level === "analytics" || level === "anonymous") return "This demo counts page views and tour steps to improve the product.";
  return null;
}
