// Copyright (c) 2025 Reliant Labs

/**
 * Which app shell this page load mounts: Reliant or the forge-branded shell.
 *
 * The reliant-web static site serves `app.reliantlabs.io` and may also serve
 * the configured FORGE_APP_HOST (forge.reliantlabs.io by default for compatibility).
 * The HOSTNAME picks nothing: the brand follows the visitor's JOURNEY
 * (lib/forgeJourney.ts: `?journey=forge`, a `/claim` entry, a held landing
 * journey, a forge journey this tab entered, or a forge tour in progress).
 * The public demo (`demo.reliantlabs.io`) is this bundle too, in fixture mode
 * under the demo layer (lib/demoLayer.ts), not a shell of its own.
 *
 *   forge    the app's one route tree (routes.tsx), as the forge BRAND:
 *            the same routes, guards and pages as Reliant (U6, one shell),
 *            branded "Reliant Cloud" (owner, 2026-12-17; it was "Forge by
 *            Reliant"). What the brand changes is listed at
 *            the top of routes.tsx; ask isForgeShell() for it. Telemetry is
 *            the same `reliant-web` service; page_visited carries
 *            `brand_journey` and `brand_entry` instead.
 *   reliant  everything else, unchanged.
 *
 * A dev override exists so a shell can be looked at without a journey:
 * `?shell=forge` (or `?shell=reliant`) on any page load picks a shell and
 * remembers it in localStorage; `?shell=` (empty) or `?shell=auto` forgets it.
 * `?shell=demo`, once the separate demo bundle's shell, is no longer a shell:
 * it is ignored, as is a remembered `demo`.
 * The desktop app is always Reliant: the forge shell is a website.
 *
 * A second host serving this bundle is configured through FORGE_APP_HOST
 * (explicitly empty to disable), for the origin-bound decisions that are
 * not the brand: onForgeHost() (the OAuth return origin, the cross-shell
 * return prefix) and the CANONICAL_APP_HOST redirect (lib/canonicalHost.ts).
 * With it unset, every one of those is off and the app has one origin.
 *
 * Resolved ONCE per page load (getShell memoises): the shell decides the
 * app's brand, which cannot be swapped under a mounted app.
 */

import { loadConfig } from "./config_gen";
import { demoLayer } from "./demoLayer";
import type { JourneyId } from "../components/Onboarding/tourParam";
import { forgeJourneyEntry, type BrandEntry } from "./forgeJourney";
import { readLandingJourney } from "./landingAttribution";

export type AppShell = "reliant" | "forge";

const SHELLS: readonly AppShell[] = ["reliant", "forge"];
const isShell = (value: string | null): value is AppShell => (SHELLS as readonly (string | null)[]).includes(value);

/** The app's public origin when the runtime config names none (APP_URL). */
export const DEFAULT_APP_ORIGIN = "https://app.reliantlabs.io";

/** The public demo's host, where the app's /forge/demo hands off to. */
export const DEFAULT_DEMO_APP_HOST = "demo.reliantlabs.io";

/** localStorage key of the dev override. */
export const SHELL_OVERRIDE_KEY = "reliant.shell";

/** The search parameter of the dev override. */
export const SHELL_PARAM = "shell";

/**
 * A configured host, reduced to a bare lower-case hostname. Accepts
 * `forge.example.com`, `https://forge.example.com/` and `forge.example.com:443`.
 */
export function normalizeHost(value: string | undefined | null): string {
  const raw = (value ?? "").trim().toLowerCase();
  if (!raw) return "";
  try {
    return new URL(raw.includes("://") ? raw : `https://${raw}`).hostname;
  } catch {
    return "";
  }
}

/**
 * The second host serving this bundle (FORGE_APP_HOST), or "" when there is
 * none: explicitly set it empty to disable the compatibility host.
 */
export function forgeAppHost(): string {
  let configured = "";
  try {
    configured = loadConfig().FORGE_APP_HOST;
  } catch {
    // An invalid config document is configGuard's to report; fall back.
  }
  return normalizeHost(configured);
}

/**
 * The app's public origin, for a link into the app from outside it (the
 * public demo's): APP_URL's origin, else https://app.reliantlabs.io.
 */
export function appOrigin(): string {
  let configured = "";
  try {
    configured = loadConfig().APP_URL;
  } catch {
    // An invalid config document is configGuard's to report; fall back.
  }
  try {
    if (configured.trim()) return new URL(configured.trim()).origin;
  } catch {
    // Not an absolute URL: the default.
  }
  return DEFAULT_APP_ORIGIN;
}

/**
 * The public demo's origin, for a link to it from the app (the app's
 * /forge/demo leaves for it). The DEMO_APP_HOST config key that once
 * overrode the host is removed; the demo lives on one host.
 *
 * On the public demo itself (the production build with the demo layer,
 * lib/demoLayer.ts), the page's own origin: whichever host serves it, it is
 * the demo, and nothing on it links off to another.
 */
export function demoAppOrigin(): string {
  // Keep this legitimate same-origin link distinct from the dev transport
  // ternary that verify-bundle rejects in production assets.
  if (demoLayer() && typeof window !== "undefined") return globalThis.location.origin;
  return `https://${DEFAULT_DEMO_APP_HOST}`;
}

export interface ShellInputs {
  search: string;
  /** This page load's pathname (a `/claim` entry is the forge journey). */
  pathname: string;
  /** The held landing journey (readLandingJourney()). */
  heldJourney?: JourneyId;
  /** True in the desktop app. */
  electron: boolean;
  /** localStorage: the dev override, and the forge tour's progress. */
  storage: Pick<Storage, "getItem" | "setItem" | "removeItem"> | null;
  /** sessionStorage: a forge journey this tab entered. */
  session?: Pick<Storage, "getItem" | "setItem" | "removeItem"> | null;
}

export interface ResolvedShell {
  shell: AppShell;
  /** What chose it: `override` for ?shell= / its remembered value, else the forge journey's entry or `none`. */
  entry: BrandEntry;
}

/**
 * The shell for these inputs, and what chose it. Pure apart from what it
 * records in storage: the dev override in `storage` (it outlives the query
 * string, which the router and sign-in redirects drop) and the forge journey
 * in `session`. The hostname is not an input.
 */
export function resolveShellEntry({ search, pathname, heldJourney, electron, storage, session = null }: ShellInputs): ResolvedShell {
  if (electron) return { shell: "reliant", entry: "none" };

  let param: string | null = null;
  try {
    param = new URLSearchParams(search).get(SHELL_PARAM);
  } catch {
    param = null;
  }
  if (param !== null) {
    const value = param.trim().toLowerCase();
    try {
      if (isShell(value)) storage?.setItem(SHELL_OVERRIDE_KEY, value);
      else if (value === "" || value === "auto") storage?.removeItem(SHELL_OVERRIDE_KEY);
    } catch {
      // Storage refused: the override still applies to this load.
    }
    if (isShell(value)) return { shell: value, entry: "override" };
  }

  let stored: string | null = null;
  try {
    stored = storage?.getItem(SHELL_OVERRIDE_KEY) ?? null;
  } catch {
    stored = null;
  }
  if (isShell(stored)) return { shell: stored, entry: "override" };

  const entry = forgeJourneyEntry({ search, pathname, heldJourney, session, local: storage });
  return { shell: entry === "none" ? "reliant" : "forge", entry };
}

/** The shell for these inputs (resolveShellEntry's). */
export function resolveShell(inputs: ShellInputs): AppShell {
  return resolveShellEntry(inputs).shell;
}

let resolved: ResolvedShell | null = null;

function resolveThisLoad(): ResolvedShell {
  if (resolved) return resolved;
  if (typeof window === "undefined") return { shell: "reliant", entry: "none" };
  const store = (pick: () => Storage): Storage | null => {
    try {
      return pick();
    } catch {
      return null;
    }
  };
  resolved = resolveShellEntry({
    search: window.location.search,
    pathname: window.location.pathname,
    heldJourney: readLandingJourney(),
    electron: !!window.electronAPI || !!window.RELIANT_CONFIG?.isElectron,
    storage: store(() => window.localStorage),
    session: store(() => window.sessionStorage),
  });
  return resolved;
}

/** This page load's shell. */
export function getShell(): AppShell {
  return resolveThisLoad().shell;
}

/** What chose this page load's brand (`journey_param`, `claim`, … or `none`). */
export function getBrandEntry(): BrandEntry {
  return resolveThisLoad().entry;
}

/**
 * True when this page load is forge-branded: the forge JOURNEY (lib/forgeJourney.ts)
 * or the dev override. The brand check: the brand mark, the tour's shell, the
 * landing journey, the home of a person who has not onboarded. It says nothing
 * about the host: a question about the ORIGIN (where a sign-in returns, which
 * host a link belongs to) is onForgeHost().
 */
export function isForgeShell(): boolean {
  return getShell() !== "reliant";
}

/**
 * True when this document is served from the configured second host
 * (FORGE_APP_HOST), whatever its brand; never while none is configured (the
 * default). For decisions bound to the ORIGIN: the PKCE verifier and the
 * per-origin session live on the origin that started a sign-in, so its return
 * must come back to it. Never a brand check. Never true in the desktop app,
 * whose document is not a website.
 */
export function onForgeHost(): boolean {
  if (typeof window === "undefined") return false;
  if (window.electronAPI || window.RELIANT_CONFIG?.isElectron) return false;
  const forgeHost = forgeAppHost();
  return forgeHost !== "" && normalizeHost(window.location.hostname) === forgeHost;
}

/** Test seam: forget the memoised shell (and optionally pin one). */
export function resetShellForTests(shell: AppShell | null = null, entry: BrandEntry = "none"): void {
  resolved = shell ? { shell, entry } : null;
}
