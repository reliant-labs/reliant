/**
 * A `returnTo` that brings a flow started on the forge site back there.
 *
 * GitHub's OAuth callback is Reliant's (GITHUB_REDIRECT_URI is
 * app.reliantlabs.io/auth/github/callback), and the control plane keeps only a
 * relative `returnTo` (gitcredential.safeReturnTo). So the onboarding wizard's
 * GitHub step, run on the forge host, came back to a page on the Reliant host:
 * a different session, and the wrong shell.
 *
 * The forge site therefore sends its path under FORGE_SHELL_RETURN_PREFIX, and
 * the callback page maps that prefix to the forge site's origin. The origin is
 * this bundle's own config (FORGE_APP_HOST), never the URL's, so the prefix
 * cannot name another host.
 *
 * The forge host was retired on 2026-12-03 and FORGE_APP_HOST is unset by
 * default: nothing is prefixed then, and a prefixed `returnTo` a flow started
 * before the retirement still carries lands on its path on this host
 * (sameHostReturnTo).
 */

import { forgeAppHost, onForgeHost } from "@/lib/shell";
import { isSafeReturnTo } from "@/lib/returnTo";

/** The path prefix that means "on the forge site". */
export const FORGE_SHELL_RETURN_PREFIX = "/__forge";

/** `path` (a same-origin path of this page) as a `returnTo` that survives a hop through the Reliant host. */
export function crossShellReturnTo(path: string): string {
  return onForgeHost() ? `${FORGE_SHELL_RETURN_PREFIX}${path}` : path;
}

/** The forge-site URL a prefixed `returnTo` means, or null when it is not one. */
export function forgeShellReturnUrl(returnTo: string | undefined | null): URL | null {
  if (!returnTo || !returnTo.startsWith(`${FORGE_SHELL_RETURN_PREFIX}/`)) return null;
  const forgeHost = forgeAppHost();
  if (!forgeHost) return null;
  const path = returnTo.slice(FORGE_SHELL_RETURN_PREFIX.length);
  if (!isSafeReturnTo(path)) return null;
  const origin = `https://${forgeHost}`;
  const url = new URL(path, origin);
  return url.origin === origin ? url : null;
}

/**
 * `returnTo` as a path on this host: a prefixed one loses its prefix when no
 * forge host is configured (forgeShellReturnUrl is null for it), anything
 * else is returned unchanged.
 */
export function sameHostReturnTo(returnTo: string | undefined): string | undefined {
  if (!returnTo || !returnTo.startsWith(`${FORGE_SHELL_RETURN_PREFIX}/`) || forgeAppHost()) return returnTo;
  return returnTo.slice(FORGE_SHELL_RETURN_PREFIX.length);
}
