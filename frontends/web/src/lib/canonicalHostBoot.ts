// Copyright (c) 2025 Reliant Labs

/**
 * Sends a page load on the forge host to the canonical app host
 * (CANONICAL_APP_HOST) before anything else boots. A bare import in main.tsx,
 * like configGuard: after it (it needs the runtime config) and BEFORE
 * claimLinkBoot, which would otherwise move a claim link's token out of the
 * fragment on the old host. oauthCallbackBoot, which runs first, only
 * captures credentials on /auth/callback, an exempt path. See
 * lib/canonicalHost.ts for the rule and the exempt paths.
 *
 * It throws after calling replace, as configGuard does: that stops the module
 * graph, so no later module evaluates and the app never mounts on the old host.
 */
import { loadConfig } from "./config_gen";
import { canonicalRedirectUrl } from "./canonicalHost";
import { forgeAppHost } from "./shell";
import { demoLayer } from "./demoLayer";
import { readPendingClaim } from "./claimLink";
import { hasPreservedAuthOrigin } from "./canonicalAuthOrigin";

export interface BootLocation {
  hostname: string;
  pathname: string;
  search: string;
  hash: string;
  replace(url: string): void;
}

/** Sends `loc` to the canonical host when the rule says so, then throws to stop the boot. */
export function bootCanonicalHost(loc: BootLocation): void {
  // A pre-rollout claim has already moved its fragment into this origin's
  // storage. Keep its full-page auth/upgrade returns here until it completes.
  if (readPendingClaim() || hasPreservedAuthOrigin()) return;
  let canonicalHost = "";
  try {
    canonicalHost = loadConfig().CANONICAL_APP_HOST;
  } catch {
    // An invalid document is configGuard's to report.
  }
  const target = canonicalRedirectUrl({
    canonicalHost,
    forgeHost: forgeAppHost(),
    hostname: loc.hostname,
    pathname: loc.pathname,
    search: loc.search,
    hash: loc.hash,
    electron: !!window.electronAPI || !!window.RELIANT_CONFIG?.isElectron,
    demoBuild: !!demoLayer(),
  });
  if (!target) return;
  loc.replace(target);
  throw new Error("[canonical-host] redirecting to the canonical app host");
}

if (typeof window !== "undefined") bootCanonicalHost(window.location);
