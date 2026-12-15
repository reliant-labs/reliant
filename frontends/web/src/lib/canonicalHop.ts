// Copyright (c) 2025 Reliant Labs

/**
 * After a sign-in finishes on the forge host's return page, where to go next
 * when the canonical host is configured: its copy of the same target, via
 * `location.replace`, so the person ends on one host. Stays put (null) unless
 * the session is the shared cookie, which the canonical host can read; with
 * per-origin sessions (AUTH_COOKIE_DOMAIN unset) the hop would land them
 * signed out. See lib/canonicalHost.ts canonicalHopUrl.
 */
import { canonicalHopUrl } from "./canonicalHost";
import { loadConfig } from "./config_gen";
import { forgeAppHost } from "./shell";
import { demoLayer } from "./demoLayer";
import { hasSharedAuthSession } from "./supabase";
import { isForgeAuth } from "./auth/forge-api";
import { isClaimPath, readPendingClaim } from "./claimLink";

/** The canonical URL for a same-origin `target` (a path with its query), or null to navigate in place. */
export function canonicalHop(target: string): string | null {
  if (typeof window === "undefined") return null;
  try {
    // Native broker cookies are host-only. Claim progress is origin-local even
    // when the Supabase session is shared; finish it before changing hosts.
    if (isForgeAuth() || isClaimPath(target.split(/[?#]/)[0]) || readPendingClaim()) return null;
    return canonicalHopUrl({
      canonicalHost: loadConfig().CANONICAL_APP_HOST,
      forgeHost: forgeAppHost(),
      hostname: window.location.hostname,
      pathname: window.location.pathname,
      electron: !!window.electronAPI || !!window.RELIANT_CONFIG?.isElectron,
      demoBuild: !!demoLayer(),
      sharedSession: hasSharedAuthSession(),
      target,
    });
  } catch {
    return null;
  }
}
