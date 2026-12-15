import { useEffect, useRef, useState } from 'react'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { CheckCircle2 } from 'lucide-react'
import { gitService } from '@/services/controlPlane/git'
import { restoredAuthIdentity } from '@/lib/auth/use-auth'
import { logger } from '@/lib/logger'
import { decodeGitHubState, ORG_INSTALL_STATE_KIND, parseLoopbackRedirect } from '@/lib/githubOAuthState'
import { isSafeReturnTo } from '@/lib/returnTo'
import { forgeShellReturnUrl, sameHostReturnTo } from '@/lib/crossShellReturn'
import { GradientBackground } from './GradientBackground'
import { BrandMark } from './icons/BrandMark'
import { homePath, settingsPath } from '@/lib/paths'

/**
 * GitHubOAuthCallback owns the app-side `/auth/github/callback` route — the
 * landing page GitHub redirects to after the user authorizes the Reliant OAuth
 * app (the connect flow that writes git_credentials, NOT Supabase sign-in,
 * which lives at /auth/callback).
 *
 * Why the app owns this route: the control-plane still exposes a
 * GET /auth/github/callback handler that exchanges + redirects, and in dev that
 * worked because Vite proxied the path to the backend. On prod (Firebase) the
 * hosting layer only does SPA-rewrites and CANNOT proxy to the GKE backend, so
 * the callback URL must resolve to an app route. This component is that route:
 * it reads `code` + signed `state`, calls the ExchangeGithubOAuthCode RPC
 * (same-origin in dev via the /controlplane.v1. proxy, CORS-clean in prod), and
 * on success hops to the decoded returnTo with `?github_connected=true` so the
 * existing listeners (githubCredentialSync, ModernApp, OnboardingRoute) react
 * exactly as they did to the old backend redirect.
 *
 * TWO FLOWS LAND HERE, and only one of them has `state`.
 *
 *   OAuth web flow      ?code&state              → exchange the code
 *   App install/setup   ?installation_id&setup_action[&code]
 *                                               → installation changed
 *
 * The install redirect is initiated by GitHub, not by us, so there is no state
 * for it to echo back. Treating a missing state as malformed is what showed
 * "Invalid GitHub callback. Please try connecting again." to a user whose
 * install had in fact just succeeded.
 *
 * WHY WE DO NOT EXCHANGE A STATELESS INSTALL CODE. `state` is not decoration
 * here: the control plane's signed state is what carries the user id the
 * credential gets attributed to (oauthState.UserID → GetUserByExternalID →
 * UpsertGitCredential). A code arriving without it is therefore both
 * unattributable and unverified — accepting one would mean writing a GitHub
 * credential on the say-so of whoever loaded the URL, which is precisely the
 * login-CSRF that state exists to prevent. GitHub says the same of
 * installation_id ("bad actors can hit this URL with a spoofed
 * installation_id... you should not rely on [its] validity").
 *
 * AN ORG INSTALL carries a state too, but not the connect flow's: Settings →
 * Organization GitHub (StartGitHubAppInstall) sends GitHub a state of kind
 * `org_install`, and GitHub echoes it with installation_id on the setup
 * redirect. That page finishes it (LinkGitHubAppInstallation verifies the
 * state, the caller, and that the caller's own GitHub account reaches the
 * installation), so this page forwards both there and exchanges nothing.
 *
 * THREE MORE SHAPES, all about who finishes the flow and who is signed in.
 *
 *   Desktop relay      state carries `lb`, the loopback address of the desktop
 *                      app that started the flow. This page then does NOT
 *                      exchange: it hands code + state (or GitHub's error) to
 *                      that address and tells the user to go back to the app,
 *                      which exchanges them as the signed-in user. The system
 *                      browser holding this tab has no Reliant session.
 *   Needs install      the exchange succeeded but the GitHub App is installed
 *                      on no account, so no repository would be visible. Send
 *                      the user to the App's install page, remembering where
 *                      they were so the setup return (which carries no state)
 *                      can land them back.
 *   No session         the browser that finishes the flow may not be signed in
 *                      (a desktop user's system browser, an install opened from
 *                      the desktop app). Navigating into a route that needs a
 *                      session would bounce to sign-in, so say what happened
 *                      and stop.
 *
 * So an install return is handled as a pure signal: refresh what the server
 * reports and tell the user their access changed. Nothing is trusted from the
 * URL. A user who has no credential yet is sent through the ordinary,
 * state-bearing connect flow, which lands back here in the OAuth shape.
 */
/** Where an in-app connect was started from, kept across the hop to GitHub's
 *  App install page so the stateless setup return can land back on it. */
const INSTALL_RETURN_KEY = 'reliant:github-install-return'

type Terminal = 'relayed' | 'connected' | 'installed'

/**
 * Whether anyone is signed in to Reliant in this browser, by the active
 * sign-in provider (lib/auth/use-auth): a Supabase session, or the forge login
 * broker's cookie session, restored first. Reading Supabase alone told a
 * signed-in forge-auth browser it had no session.
 */
async function hasSession(): Promise<boolean> {
  try {
    return (await restoredAuthIdentity()) !== null
  } catch {
    return false
  }
}

function TerminalView({ kind }: { kind: Terminal }) {
  const copy = {
    relayed: {
      title: 'Return to the Reliant app',
      body: 'GitHub is authorized. Switch back to the Reliant app to finish connecting. You can close this tab.',
    },
    connected: {
      title: 'GitHub connected',
      body: 'Return to Reliant to continue. You can close this tab.',
    },
    installed: {
      title: 'GitHub App installed',
      body: 'Return to Reliant to continue. You can close this tab.',
    },
  }[kind]
  return (
    <div className="min-h-screen flex flex-col bg-background relative overflow-hidden">
      <GradientBackground />
      <div className="drag-region h-12 flex-shrink-0" style={{ WebkitAppRegion: 'drag' } as React.CSSProperties} />
      <div className="flex-1 flex items-center justify-center p-4">
        <div className="max-w-md w-full bg-background border border-border rounded-lg shadow-xl p-8">
          <div className="flex flex-col items-center gap-4 text-center">
            <BrandMark className="h-8 w-8" />
            <CheckCircle2 className="h-6 w-6 text-primary-ink" aria-hidden="true" />
            <h2 className="text-lg font-medium">{copy.title}</h2>
            <p className="text-sm text-muted-foreground">{copy.body}</p>
          </div>
        </div>
      </div>
    </div>
  )
}

export function GitHubOAuthCallback() {
  const navigate = useNavigate()
  const search = useSearch({ from: '/auth/github/callback' })
  const [error, setError] = useState<string | null>(null)
  const [terminal, setTerminal] = useState<Terminal | null>(null)
  const exchanged = useRef(false)

  useEffect(() => {
    if (exchanged.current) return
    exchanged.current = true

    const run = async () => {
      const {
        code,
        state,
        error: errorParam,
        error_description: errorDescription,
        setup_action: setupAction,
        installation_id: installationId,
      } = search

      // A desktop app started this flow: relay and stop. GitHub echoes `state`
      // on an error redirect too, so a denial reaches the app as well. The
      // receiver understands `code`, `state`, `error` and `error_description`.
      const loopback = parseLoopbackRedirect(decodeGitHubState(state)?.lb)
      if (loopback && (code || errorParam)) {
        const relay = new URL(loopback.toString())
        if (code && !errorParam) relay.searchParams.set('code', code)
        if (state) relay.searchParams.set('state', state)
        if (errorParam) relay.searchParams.set('error', errorParam)
        if (errorDescription) relay.searchParams.set('error_description', errorDescription)
        logger.info('[GitHubOAuthCallback] Relaying GitHub result to the desktop app', {
          hadCode: !!code && !errorParam,
          error: errorParam,
        })
        setTerminal('relayed')
        window.location.replace(relay.toString())
        return
      }

      // GitHub denied / errored before we ever get a code.
      if (errorParam) {
        logger.error('[GitHubOAuthCallback] Error from GitHub', { error: errorParam, errorDescription })
        landBackHome('github_error', errorParam, errorDescription)
        return
      }

      // An org install of the App, started on Settings → Organization GitHub:
      // the state is StartGitHubAppInstall's, never a connect flow's, so a
      // `code` beside it is not exchanged. That page links the installation;
      // replace, so Back does not return here.
      if (state && decodeGitHubState(state)?.kind === ORG_INSTALL_STATE_KIND) {
        // Started from the desktop app, the install finishes in a system
        // browser with no Reliant session: the app lists the new installation
        // to link when the person goes back to it.
        if (!(await hasSession())) {
          setTerminal('installed')
          return
        }
        const target = new URLSearchParams({ link_state: state })
        if (installationId) target.set('installation_id', installationId)
        logger.info('[GitHubOAuthCallback] GitHub App installed for an organization', {
          setupAction,
          hasInstallation: !!installationId,
        })
        window.location.replace(`${settingsPath('org-github')}?${target.toString()}`)
        return
      }

      // An App install/setup return. GitHub initiated this redirect, so there
      // is no state of ours to validate and nothing in the URL is trustworthy
      // (GitHub documents installation_id as spoofable). Any `code` here is
      // deliberately NOT exchanged: without the signed state there is no user
      // to attribute the credential to, and honoring it would write a
      // credential on the say-so of whoever opened the link.
      //
      // The installation itself already happened server-side, so the right
      // move is to re-read the truth and say so. `github_connected` is the
      // existing signal that makes the app invalidate the credential query and
      // re-list repos, which is exactly the refresh this needs.
      if (setupAction && !state) {
        logger.info('[GitHubOAuthCallback] GitHub App installation changed', {
          setupAction,
          hadStatelessCode: !!code,
        })
        const remembered = takeInstallReturn()
        // A flow the forge site started goes back there, where its session is.
        if (!forgeShellReturnUrl(remembered) && !(await hasSession())) {
          setTerminal('installed')
          return
        }
        landBackHome('github_installed', undefined, undefined, remembered)
        return
      }

      if (!code || !state) {
        logger.error('[GitHubOAuthCallback] Missing code or state in callback URL')
        setError('Invalid GitHub callback. Please try connecting again.')
        return
      }

      try {
        const res = await gitService.exchangeGithubOAuthCode(code, state)
        if (!res.ok) {
          logger.error('[GitHubOAuthCallback] Exchange reported failure', { error: res.error })
          landBackHome('github_error', res.error || 'github_error', undefined, res.returnTo)
          return
        }
        logger.info('[GitHubOAuthCallback] GitHub credential connected', {
          needsInstall: res.needsInstall,
        })
        // Authorizing is not installing: the user token lists only repos of
        // accounts the App is installed on, so a user with no installation
        // would land on an empty picker. Install first, and come back.
        if (res.needsInstall && res.installUrl) {
          rememberInstallReturn(res.returnTo)
          window.location.assign(res.installUrl)
          return
        }
        if (!forgeShellReturnUrl(res.returnTo) && !(await hasSession())) {
          setTerminal('connected')
          return
        }
        landBackHome('github_connected', undefined, undefined, res.returnTo)
      } catch (err) {
        logger.error('[GitHubOAuthCallback] Unexpected exchange error', err)
        setError(err instanceof Error ? err.message : 'Failed to connect GitHub')
      }
    }

    const rememberInstallReturn = (returnTo: string | undefined) => {
      try {
        if (isSafeReturnTo(returnTo)) sessionStorage.setItem(INSTALL_RETURN_KEY, returnTo)
      } catch {
        /* storage unavailable: the install return lands on '/' */
      }
    }

    const takeInstallReturn = (): string | undefined => {
      try {
        const value = sessionStorage.getItem(INSTALL_RETURN_KEY)
        sessionStorage.removeItem(INSTALL_RETURN_KEY)
        return isSafeReturnTo(value) ? value : undefined
      } catch {
        return undefined
      }
    }

    // landBackHome restores the originating app location, merging the
    // github_connected / github_error signals into its query string so the
    // app-level listeners fire — identical to the params the old backend
    // redirect appended. returnTo is honored only when it is a same-origin
    // relative path (open-redirect guard); otherwise we land on '/'.
    const landBackHome = (
      kind: 'github_connected' | 'github_installed' | 'github_error',
      code?: string,
      msg?: string,
      returnTo?: string,
    ) => {
      // A flow started on the forge site (lib/crossShellReturn) lands there.
      const forgeUrl = forgeShellReturnUrl(returnTo)
      const local = sameHostReturnTo(returnTo)
      const safeReturnTo = isSafeReturnTo(local) ? local : '/'
      const url = forgeUrl ?? new URL(safeReturnTo, window.location.origin)
      if (kind === 'github_connected') {
        url.searchParams.set('github_connected', 'true')
      } else if (kind === 'github_installed') {
        // A distinct param so the toast can say "access updated" rather than
        // "connected" — the user did not connect anything, they changed which
        // repositories an existing App installation can see. It rides the same
        // listener, which invalidates the credential query and re-lists repos.
        url.searchParams.set('github_installed', 'true')
      } else {
        url.searchParams.set('github_error', code || 'github_error')
        if (msg) url.searchParams.set('github_error_msg', msg)
      }
      // Full reload to the in-app path: the destination route re-reads search
      // and the credential sync/toast listeners run on mount. Avoids cross-route
      // tanstack navigate() schema friction for arbitrary returnTo paths.
      window.location.assign(forgeUrl ? url.toString() : url.pathname + url.search + url.hash)
    }

    void run()
  }, [search])

  if (terminal) return <TerminalView kind={terminal} />

  if (error) {
    return (
      <div className="min-h-screen flex flex-col bg-background relative overflow-hidden">
        <GradientBackground />
        <div className="drag-region h-12 flex-shrink-0" style={{ WebkitAppRegion: 'drag' } as React.CSSProperties} />
        <div className="flex-1 flex items-center justify-center p-4">
          <div className="max-w-md w-full bg-background border border-border rounded-lg shadow-xl p-8 space-y-6">
            <div className="flex flex-col items-center gap-4">
              <BrandMark className="h-8 w-8" />
              <h2 className="text-xl font-semibold text-destructive-ink">GitHub Connection Failed</h2>
            </div>
            <div className="rounded-lg bg-red-50 dark:bg-red-950/20 border border-red-200 dark:border-red-800 p-4">
              <p className="text-sm text-red-800 dark:text-red-200">{error}</p>
            </div>
            <button
              onClick={() => navigate({ to: homePath(), search: {} })}
              className="w-full flex justify-center py-2.5 px-4 border border-border rounded-lg text-sm font-medium text-primary-foreground bg-primary hover:bg-primary/90 transition-colors"
            >
              Back to App
            </button>
          </div>
        </div>
      </div>
    )
  }

  return (
    <div className="min-h-screen flex flex-col bg-background relative overflow-hidden">
      <GradientBackground />
      <div className="drag-region h-12 flex-shrink-0" style={{ WebkitAppRegion: 'drag' } as React.CSSProperties} />
      <div className="flex-1 flex items-center justify-center p-4">
        <div className="max-w-md w-full bg-background border border-border rounded-lg shadow-xl p-8">
          <div className="flex flex-col items-center gap-4">
            <BrandMark className="h-8 w-8" />
            <h2 className="text-lg font-medium">Connecting GitHub...</h2>
            <div className="animate-spin h-6 w-6 border-2 border-primary border-t-transparent rounded-full" />
          </div>
        </div>
      </div>
    </div>
  )
}
