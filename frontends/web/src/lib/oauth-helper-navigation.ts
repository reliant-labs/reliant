/**
 * Provider sign-in through the localhost helper for a browser that cannot
 * fetch it: Safari, and every browser on iOS.
 *
 * ── Why Safari needs a different transport ────────────────────────────
 *
 * The usual path (lib/oauth-local.ts) is a fetch from this https page to
 * `http://127.0.0.1:19284`. Chrome, Firefox and Edge treat loopback as
 * potentially trustworthy, so that is not mixed content for them. WebKit
 * blocks it as mixed content before a request leaves the browser
 * (https://bugs.webkit.org/show_bug.cgi?id=171934, still open; WebKit's
 * MixedContentChecker exempts loopback only behind its Local Network Access
 * preference, which is off). The /health probe and POST /oauth/start both fail
 * as the same opaque TypeError as "nothing is listening", and the helper logs
 * nothing because nothing reached it. That is `reliant auth serve` "not
 * working on Safari".
 *
 * Mixed-content blocking never applies to a top-level navigation, and every
 * other leg of the flow already is one (the provider's redirect to the
 * localhost callback works in Safari). So here the browser walks the whole
 * flow in a tab of its own:
 *
 *   this page   opens a tab, in the click, and sends it to
 *               http://127.0.0.1:19284/oauth/authorize?authorize_url_template=…&return_to=…
 *   helper      redirects it to the provider (redirect_uri filled in)
 *   provider    redirects it to the localhost callback
 *   callback    redirects it to return_to#code=…&state=… — public/oauth-helper-return.html
 *               on THIS origin, which hands the result back over a
 *               BroadcastChannel and closes the tab
 *
 * The PKCE verifier never leaves this page's memory, and an answer is taken
 * only for the state this page issued, so a flow some other page started
 * through the helper yields nothing usable here.
 *
 * Go side: internal/auth/oauthhelper/navigate.go.
 */

/** The relay page the helper returns a navigated flow to (Go: oauthhelper.ReturnPath). */
export const OAUTH_HELPER_RETURN_PATH = '/oauth-helper-return.html'

/** The BroadcastChannel the relay page answers on (public/oauth-helper-return.js). */
export const OAUTH_HELPER_CHANNEL = 'reliant:oauth-helper'

/** The message type the relay page posts. */
export const OAUTH_HELPER_RESULT_TYPE = 'reliant:oauth-helper-result'

/**
 * How long a closed sign-in tab waits for its answer before the flow fails.
 * The relay page posts and then closes itself, and the opener can see the tab
 * closed before the message is dispatched, so "closed" alone is not "gave up".
 */
export const OAUTH_HELPER_CLOSED_GRACE_MS = 1500

const POPUP_BLOCKED_MESSAGE =
  'Your browser blocked the sign-in window. Allow pop-ups for this site, then try again.'

const WINDOW_CLOSED_MESSAGE =
  'The sign-in window was closed before sign-in finished. If it said it could not connect to ' +
  '127.0.0.1, the sign-in helper is not running: start the Reliant desktop app or ' +
  '`reliant auth serve` on this computer, then try again.'

/**
 * Whether this page cannot fetch `http://127.0.0.1` (see the module comment).
 *
 * WebKit is told by its user agent because the refusal itself cannot be: a
 * mixed-content block rejects with the same TypeError as a refused
 * connection. Every Safari, every iOS browser (CriOS, FxiOS and EdgiOS are
 * WebKit underneath) and WebKit-based macOS/Linux browsers carry `Safari/`
 * without a Chromium token. Chromium and Firefox never take this path.
 *
 * Only an https page is affected: an http page fetching http loopback is not
 * mixed content in any browser.
 */
export function loopbackFetchBlocked(
  userAgent: string = typeof navigator === 'undefined' ? '' : navigator.userAgent,
  protocol: string = typeof window === 'undefined' ? '' : window.location.protocol,
): boolean {
  if (protocol !== 'https:') return false
  if (!/AppleWebKit\//.test(userAgent) || !/Safari\//.test(userAgent)) return false
  const iOS = /\b(iPhone|iPad|iPod)\b/.test(userAgent)
  if (iOS) return true
  return !/\b(Chrome|Chromium|Edg|OPR|Brave)\//.test(userAgent)
}

/**
 * The tab a navigated sign-in runs in. `window` is null when the browser
 * refused to open it (a pop-up blocker).
 */
export interface OAuthHelperWindow {
  readonly window: Window | null
  /** Close the tab, if it is still open. Safe to call more than once. */
  close(): void
}

/**
 * Open the sign-in tab, or return null where the fetch transport works.
 *
 * MUST run synchronously inside the click, before the flow's first await:
 * Safari only lets a page open a window from the user's gesture, and PKCE
 * generation awaits WebCrypto. The tab starts blank and is sent to the helper
 * once the authorize URL exists.
 */
export function openOAuthHelperWindow(): OAuthHelperWindow | null {
  if (!loopbackFetchBlocked()) return null
  let opened: Window | null = null
  try {
    opened = window.open('', '_blank')
  } catch {
    opened = null
  }
  if (opened) {
    // The tab goes on to the provider's pages, which have no business with
    // this one. Severed from its side, so the handle here still drives it.
    try {
      opened.opener = null
    } catch {
      // Not ours to sever (a browser that already did): fine either way.
    }
    try {
      opened.document.title = 'Signing in…'
      opened.document.body.textContent = 'Connecting to the Reliant sign-in helper on this computer…'
    } catch {
      // Cosmetic only.
    }
  }
  return {
    window: opened,
    close() {
      try {
        if (opened && !opened.closed) opened.close()
      } catch {
        // Already gone.
      }
    },
  }
}

/** What the relay page posts (public/oauth-helper-return.js). */
interface RelayMessage {
  type: string
  code?: string
  state?: string
  redirect_uri?: string
  error?: string
  error_description?: string
}

function isRelayMessage(data: unknown): data is RelayMessage {
  return (
    typeof data === 'object' &&
    data !== null &&
    (data as { type?: unknown }).type === OAUTH_HELPER_RESULT_TYPE
  )
}

/** The state the flow put in its authorize URL template. */
function stateOf(authorizeURLTemplate: string): string {
  try {
    return new URL(authorizeURLTemplate).searchParams.get('state') ?? ''
  } catch {
    return ''
  }
}

/**
 * Run a sign-in through the helper as navigations in `helperWindow`, and
 * resolve with what the callback received: the same shape as
 * startOAuthViaLocalServer's fetch path.
 */
export function startOAuthViaNavigation(
  helperURL: string,
  authorizeURLTemplate: string,
  helperWindow: OAuthHelperWindow,
  signal?: AbortSignal,
): Promise<{ code: string; state: string; redirectUri: string }> {
  const tab = helperWindow.window
  if (!tab) return Promise.reject(new Error(POPUP_BLOCKED_MESSAGE))
  if (signal?.aborted) {
    helperWindow.close()
    return Promise.reject(signal.reason ?? new DOMException('Aborted', 'AbortError'))
  }
  if (typeof BroadcastChannel !== 'function') {
    helperWindow.close()
    return Promise.reject(
      new Error('This browser is too old to finish the sign-in. Update it, or use another browser.'),
    )
  }

  const state = stateOf(authorizeURLTemplate)
  const returnTo = new URL(OAUTH_HELPER_RETURN_PATH, window.location.origin).toString()
  const target = new URL(`${helperURL}/oauth/authorize`)
  target.searchParams.set('authorize_url_template', authorizeURLTemplate)
  target.searchParams.set('return_to', returnTo)

  return new Promise((resolve, reject) => {
    const channel = new BroadcastChannel(OAUTH_HELPER_CHANNEL)
    let settled = false
    let closedTimer: ReturnType<typeof setTimeout> | undefined

    const settle = () => {
      settled = true
      channel.close()
      clearInterval(watch)
      if (closedTimer) clearTimeout(closedTimer)
      signal?.removeEventListener('abort', onAbort)
    }

    channel.onmessage = (event: MessageEvent) => {
      const msg = event.data
      if (settled || !isRelayMessage(msg) || msg.state !== state) return
      settle()
      helperWindow.close()
      const code = (msg.code ?? '').trim()
      if (code) {
        resolve({ code, state: msg.state, redirectUri: msg.redirect_uri ?? '' })
        return
      }
      reject(new Error(msg.error_description || msg.error || 'Sign-in did not return a code.'))
    }

    const onAbort = () => {
      if (settled) return
      settle()
      helperWindow.close()
      reject(signal?.reason ?? new DOMException('Aborted', 'AbortError'))
    }
    signal?.addEventListener('abort', onAbort, { once: true })

    // A tab the user closed produces no message. Give a tab that closed
    // itself after posting the grace period to deliver first.
    const watch = setInterval(() => {
      if (settled || closedTimer || !tab.closed) return
      closedTimer = setTimeout(() => {
        if (settled) return
        settle()
        reject(new Error(WINDOW_CLOSED_MESSAGE))
      }, OAUTH_HELPER_CLOSED_GRACE_MS)
    }, 500)

    try {
      tab.location.href = target.toString()
    } catch {
      settle()
      helperWindow.close()
      reject(new Error(WINDOW_CLOSED_MESSAGE))
    }
  })
}
