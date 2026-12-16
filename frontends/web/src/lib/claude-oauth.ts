import { reportError, reportFailure } from '@/lib/errorReporting'
import { completeClaudeOAuth, type SignInOutcome } from '@/hooks/settings-queries'
import { startOAuthViaLocalServer } from '@/lib/oauth-local'
import { openOAuthHelperWindow } from '@/lib/oauth-helper-navigation'
import { startOAuthViaDesktop } from '@/lib/oauth-desktop'
import { isAbort } from '@/lib/oauth-abort'
import {
  InsecureContextError,
  base64UrlEncode,
  generateCodeChallenge,
  generateCodeVerifier,
  randomBytes,
} from '@/lib/pkce'

const CLAUDE_OAUTH_AUTHORIZE_URL = 'https://claude.ai/oauth/authorize'
const CLAUDE_OAUTH_CLIENT_ID = '9d1c250a-e61b-44d9-88ed-5944d1962f5e'
const CLAUDE_OAUTH_DEFAULT_SCOPE =
  'org:create_api_key user:profile user:inference user:sessions:claude_code user:mcp_servers user:file_upload'
export const CLAUDE_OAUTH_STATE_PREFIX = 'reliant:oauth:claude:'

type ClaudeOAuthErrorCode =
  | 'pkce_generation_failed'
  | 'timeout'
  | 'cancelled'
  | 'state_mismatch'
  | 'token_exchange_failed'
  | 'daemon_error'

export type ClaudeOAuthResult =
  | {
      ok: true
      message: string
      /** What the sign-in did to the account list; see SignInOutcome. */
      outcome: SignInOutcome
    }
  | {
      ok: false
      errorCode: ClaudeOAuthErrorCode
      message: string
    }

export interface ClaudeOAuthOptions {
  signal?: AbortSignal
  authorizeUrl?: string
  clientId?: string
  scope?: string
  statePrefix?: string
  /** Reconnect target: the account that is signing in again. Empty = add / sign in. */
  accountId?: string
}

const errorResult = (errorCode: ClaudeOAuthErrorCode, message: string): ClaudeOAuthResult => ({
  ok: false,
  errorCode,
  message,
})

export async function runClaudeOAuthFlow(options: ClaudeOAuthOptions = {}): Promise<ClaudeOAuthResult> {
  const statePrefix = options.statePrefix ?? CLAUDE_OAUTH_STATE_PREFIX
  const authorizeUrl = options.authorizeUrl ?? CLAUDE_OAUTH_AUTHORIZE_URL
  const clientId = options.clientId ?? CLAUDE_OAUTH_CLIENT_ID
  const scope = options.scope ?? CLAUDE_OAUTH_DEFAULT_SCOPE

  // Where this browser cannot fetch the localhost helper (Safari), the
  // sign-in runs in a tab of its own, which has to open now, inside the
  // click, before the first await (lib/oauth-helper-navigation.ts).
  const isElectron = !!window.electronAPI
  const helperWindow = isElectron ? null : openOAuthHelperWindow()

  // Generate PKCE. This runs BEFORE the browser round trip and must not throw:
  // on a non-secure origin crypto.subtle is undefined, and the raw TypeError
  // ("reading 'digest'") escaped the flow entirely instead of reaching the UI.
  let codeVerifier: string
  let codeChallenge: string
  try {
    codeVerifier = generateCodeVerifier()
    codeChallenge = await generateCodeChallenge(codeVerifier)
  } catch (error) {
    const message =
      error instanceof InsecureContextError
        ? error.message
        : 'Could not generate the PKCE challenge required to sign in.'
    helperWindow?.close()
    reportError(error, { component: 'oauth', provider: 'claude', stage: 'pkce' })
    return errorResult('pkce_generation_failed', message)
  }

  // Generate state
  const state = statePrefix + base64UrlEncode(randomBytes(24))

  // Build authorize URL with {redirect_uri} placeholder
  const url = new URL(authorizeUrl)
  url.searchParams.set('code', 'true')
  url.searchParams.set('client_id', clientId)
  url.searchParams.set('response_type', 'code')
  url.searchParams.set('redirect_uri', '{redirect_uri}')
  url.searchParams.set('scope', scope)
  url.searchParams.set('code_challenge', codeChallenge)
  url.searchParams.set('code_challenge_method', 'S256')
  url.searchParams.set('state', state)

  // The URL will have {redirect_uri} URL-encoded in the query string.
  // We need to replace the encoded version with the literal placeholder.
  const authorizeURLTemplate = url.toString().replace(encodeURIComponent('{redirect_uri}'), '{redirect_uri}')

  try {
    // Desktop runs the callback receiver ITSELF (see lib/oauth-desktop.ts);
    // a browser uses `reliant auth serve` on localhost.
    const oauthResp = isElectron
      ? await startOAuthViaDesktop(authorizeURLTemplate, options.signal)
      : await startOAuthViaLocalServer(authorizeURLTemplate, options.signal, helperWindow)

    // Validate state
    if (oauthResp.state !== state) {
      reportFailure('Claude OAuth state mismatch', { component: 'oauth', provider: 'claude' })
      return errorResult('state_mismatch', 'OAuth state mismatch')
    }

    // Exchange code for tokens via the authenticated backend
    const result = await completeClaudeOAuth({
      code: oauthResp.code,
      codeVerifier,
      redirectUri: oauthResp.redirectUri,
      state,
      accountId: options.accountId,
    })

    if (result.success) {
      return { ok: true, message: result.message || 'Claude connected successfully', outcome: result }
    }
    reportFailure('Claude OAuth token exchange failed', { component: 'oauth', provider: 'claude' })
    return errorResult('token_exchange_failed', result.message || 'Token exchange failed')
  } catch (error: any) {
    helperWindow?.close()
    // A cancelled flow is not a failure — see isAbort. Clicking Connect twice
    // aborts the first run, and without this that abort surfaced as
    // "signal is aborted without reason" in a failure banner while the second
    // flow was succeeding.
    if (isAbort(error, options.signal)) {
      return errorResult('cancelled', 'Sign-in cancelled.')
    }
    reportError(error, { component: 'oauth', provider: 'claude' })
    return errorResult('daemon_error', error.message || 'OAuth flow failed')
  }
}