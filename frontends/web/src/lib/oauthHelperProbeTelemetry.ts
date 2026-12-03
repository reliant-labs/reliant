/**
 * The record of what the browser saw when it probed the localhost OAuth
 * helper (lib/oauth-local.ts).
 *
 * A probe that fails leaves nothing behind: the panel just keeps "Connect"
 * disabled and polls. So a user whose browser cannot reach a helper that IS
 * running (Chrome or Brave blocking a public page's request to loopback, a
 * helper too old to answer that preflight, an origin it does not admit) looked
 * exactly like a user who never started one, and the only way to tell was to
 * ask them for screenshots. This records each outcome as the product event
 * `oauth_helper_probe_changed`, with the helper's version when it answered and
 * the browser family, so both show up in aggregate.
 *
 * Once per CHANGE, not per poll: the hook probes every few seconds while the
 * panel is open, and a session stuck on `network_error` is one row, not
 * hundreds. The previous outcome rides along, so `ok` after `network_error`
 * reads as "the user fixed it".
 */

import type {
  OAuthHelperProbeOutcome,
  OAuthHelperProbeResult,
} from '@/lib/oauth-local'

export const OAUTH_HELPER_PROBE_EVENT = 'oauth_helper_probe_changed'

/**
 * The browser engine/brand a user is on, by name only (no version). Brave
 * sends Chrome's user agent, so it is told apart by `navigator.brave`; Edge
 * and Opera by their own UA tokens, checked before Chrome's because their UAs
 * contain it.
 */
export type BrowserFamily =
  | 'brave'
  | 'edge'
  | 'opera'
  | 'firefox'
  | 'chrome'
  | 'safari'
  | 'other'

export function browserFamily(
  nav: { userAgent: string; brave?: unknown } = navigator as Navigator & {
    brave?: unknown
  },
): BrowserFamily {
  if (nav.brave) return 'brave'
  const ua = nav.userAgent ?? ''
  if (/\bEdg(?:e|A|iOS)?\//.test(ua)) return 'edge'
  if (/\bOPR\/|\bOpera\b/.test(ua)) return 'opera'
  if (/\bFirefox\/|\bFxiOS\//.test(ua)) return 'firefox'
  if (/\bChrome\/|\bCriOS\/|\bChromium\//.test(ua)) return 'chrome'
  if (/\bSafari\//.test(ua) && /\bVersion\//.test(ua)) return 'safari'
  return 'other'
}

/**
 * The props that identify an outcome. Two probes with the same props are the
 * same outcome, so this is also the de-duplication key.
 */
export function oauthHelperProbeProps(
  result: OAuthHelperProbeResult,
): Record<string, string | number | boolean> {
  switch (result.outcome) {
    case 'ok':
      return {
        outcome: result.outcome,
        // An outdated helper (e.g. 1.9.0, which predates the Private Network
        // preflight answer) is visible by version.
        helper_version: result.health.version,
        helper_source: result.health.source,
        helper_ready: result.health.ready,
      }
    case 'http_error':
      return { outcome: result.outcome, http_status: result.status }
    case 'wrong_service':
      return { outcome: result.outcome, detail: result.detail }
    case 'network_error':
      // Refused, blocked by the browser, or CORS-refused: indistinguishable
      // from the page (see OAuthHelperProbeResult). Said in the row so nobody
      // reads it as "not running".
      return { outcome: result.outcome, detail: 'refused_blocked_or_not_running' }
    case 'timeout':
      return { outcome: result.outcome }
  }
}

let last: { key: string; outcome: OAuthHelperProbeOutcome } | null = null

/**
 * Record a probe's outcome if it differs from the last one recorded in this
 * page. Never throws: telemetry must not be able to break the probe.
 */
export function recordOAuthHelperProbe(result: OAuthHelperProbeResult): void {
  try {
    const props = oauthHelperProbeProps(result)
    const key = JSON.stringify(props)
    if (last?.key === key) return
    const previous = last?.outcome ?? 'none'
    last = { key, outcome: result.outcome }

    const event = {
      ...props,
      previous_outcome: previous,
      browser: browserFamily(),
      page_origin: window.location.origin,
    }
    // The console line is what a dev stack's log (.forge/logs/dev) and a
    // session replay show; the event is what aggregates.
    console.info('[oauth-helper] probe outcome changed', event)
    // Loaded lazily, like the daemon client in oauth-local: the analytics
    // module pulls in the query client and privacy settings, which the probe
    // has no other reason to load.
    void import('@/lib/analytics')
      .then(({ trackEvent }) => trackEvent(OAUTH_HELPER_PROBE_EVENT, event))
      .catch(() => {})
  } catch {
    // Best-effort, like every analytics path.
  }
}

/** Forget the last recorded outcome. Tests only. */
export function resetOAuthHelperProbeRecord(): void {
  last = null
}
