// Copyright (c) 2025 Reliant Labs

/**
 * Which app shell this page load mounts: Reliant, the forge-branded shell, or
 * the public forge demo.
 *
 * The reliant-web static site serves `app.reliantlabs.io` and the forge host
 * (`forge.reliantlabs.io`, runtime config FORGE_APP_HOST) with the same bytes.
 * The HOSTNAME picks nothing: the brand follows the visitor's JOURNEY
 * (lib/forgeJourney.ts: `?journey=forge`, a `/claim` entry, a held landing
 * journey, a forge journey this tab entered, or a forge tour in progress).
 * The public demo (`demo.reliantlabs.io`) is a build of its own (demo.html,
 * the forge-demo frontend), which is always the demo shell
 * (`__WEB_TARGET__`); this bundle mounts the demo shell only through the dev
 * override below.
 *
 *   forge    the app's one route tree (routes.tsx), as the forge BRAND:
 *            the same routes, guards and pages as Reliant (U6, one shell),
 *            branded "Forge by Reliant". What the brand changes is listed at
 *            the top of routes.tsx; ask isForgeShell() for it. Telemetry is
 *            the same `reliant-web` service; page_visited carries
 *            `brand_journey` and `brand_entry` instead.
 *   demo     the public forge demo (demoShellRoutes.tsx): ONE route,
 *            `/forge/demo`, on sample data, read-only, the forge tour started
 *            on every visit. No sign-in, no account, no control-plane call.
 *            Telemetry service `reliant-forge-demo`.
 *   reliant  everything else, unchanged.
 *
 * A dev override exists so a shell can be looked at without a journey:
 * `?shell=forge`, `?shell=demo` (or `?shell=reliant`) on any page load picks a
 * shell and remembers it in localStorage; `?shell=` (empty) or `?shell=auto`
 * forgets it.
 * The desktop app is always Reliant: the forge shell is a website.
 *
 * The forge HOST is still a thing, for the origin-bound decisions that are
 * not the brand: onForgeHost() (the OAuth return origin, the cross-shell
 * return prefix) and the CANONICAL_APP_HOST redirect (lib/canonicalHost.ts).
 * It needs DNS, TLS, CORS and auth-redirect configuration outside this repo:
 * dev-docs/forge-shell-rollout.md has the order, the post-deploy checks and
 * the rollback.
 *
 * Resolved ONCE per page load (getShell memoises): the shell decides which
 * router is built (the demo's or the app's) and the app's brand, and neither
 * can be swapped under a mounted app.
 */

import { loadConfig } from "./config_gen";
import { demoLayer } from "./demoLayer";
import type { JourneyId } from "../components/Onboarding/tourParam";
import { forgeJourneyEntry, type BrandEntry } from "./forgeJourney";
import { readLandingJourney } from "./landingAttribution";

export type AppShell = "reliant" | "forge" | "demo";

const SHELLS: readonly AppShell[] = ["reliant", "forge", "demo"];
const isShell = (value: string | null): value is AppShell => (SHELLS as readonly (string | null)[]).includes(value);

/** The forge app host when the runtime config names none. */
export const DEFAULT_FORGE_APP_HOST = "forge.reliantlabs.io";

/** The public demo's host: its own build (demo.html), where the app's /forge/demo hands off to. */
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

/** The forge app's hostname: FORGE_APP_HOST, else the default. */
export function forgeAppHost(): string {
  let configured = "";
  try {
    configured = loadConfig().FORGE_APP_HOST;
  } catch {
    // An invalid config document is configGuard's to report; fall back.
  }
  return normalizeHost(configured) || DEFAULT_FORGE_APP_HOST;
}

/** The forge host's public origin, for a link into the app from outside it (the public demo's). */
export function forgeAppOrigin(): string {
  return `https://${forgeAppHost()}`;
}

/**
 * The public demo's origin, for a link to it from the app (the app's
 * /forge/demo leaves for it). The DEMO_APP_HOST config key that once
 * overrode the host is removed; the demo's own build lives on one host.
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
  // The forge demo's own bundle (demo.html, vite.config.ts) is the demo shell
  // on every host. The app's build defines "app", so this folds away there.
  if (__WEB_TARGET__ === "demo") return (resolved = { shell: "demo", entry: "none" });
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
 * or the demo. The brand check: the brand mark, the tour's shell, the landing
 * journey, the home of a person who has not onboarded. It says nothing about
 * the host: a question about the ORIGIN (where a sign-in returns, which host
 * a link belongs to) is onForgeHost().
 */
export function isForgeShell(): boolean {
  return getShell() !== "reliant";
}

/**
 * True when this document is served from the forge host (FORGE_APP_HOST),
 * whatever its brand. For decisions bound to the ORIGIN: the PKCE verifier
 * and the per-origin session live on the origin that started a sign-in, so
 * its return must come back to it. Never a brand check. Never true in the
 * desktop app, whose document is not a website.
 */
export function onForgeHost(): boolean {
  if (typeof window === "undefined") return false;
  if (window.electronAPI || window.RELIANT_CONFIG?.isElectron) return false;
  return normalizeHost(window.location.hostname) === forgeAppHost();
}

/** True on the public demo host: one route, sample data, the tour on every load. */
export function isDemoShell(): boolean {
  return getShell() === "demo";
}

/** Test seam: forget the memoised shell (and optionally pin one). */
export function resetShellForTests(shell: AppShell | null = null, entry: BrandEntry = "none"): void {
  resolved = shell ? { shell, entry } : null;
}
