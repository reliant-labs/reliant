import { useEffect, useRef, useState } from 'react'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { supabase } from '@/lib/supabase'
import { logger } from '@/lib/logger'
import { mintProxySessionCallbackUrl, proxyCallbackPath } from '@/lib/proxy-session'
import { isForgeAuth } from '@/lib/auth/forge-api'
import { getAuthIdentity } from '@/lib/auth/use-auth'
import { useAuthStore } from '@/store/authStore'
import { GradientBackground } from './GradientBackground'
import Logo from '../assets/logo.svg'
import { authPath, homePath, proxyAuthPath } from '@/lib/paths'

/**
 * ProxyAuth handles the proxy session authentication flow.
 *
 * Flow:
 * 1. Proxy redirects browser to /auth/proxy?return={originalURL}[&callback={path}]
 * 2. This component checks for a valid session (Supabase's, or forge's cookie session)
 * 3. If no session → redirect to /auth with return back here (callback kept)
 * 4. If session → POST to platform-api (control-plane) /api/proxy-session to mint a proxy token
 *    (forge sign-in: same-origin under /_api/@cp with the cookie, no Authorization header)
 * 5. Redirect to {return_url_origin}{callback}?token={token}. callback is
 *    /__proxy/callback when absent (the workspace-proxy), or another path
 *    from PROXY_CALLBACK_PATHS (a protected deployment's gate:
 *    /__reliant/protect/callback); anything else is refused, never followed.
 *
 * The embedded browser skips this bounce: lib/proxy-session mints the token
 * before it opens a preview (see signedInPreviewUrl).
 */
export function ProxyAuth() {
  const navigate = useNavigate()
  const { return: returnURL, callback } = useSearch({ from: '/auth/proxy' })
  const [error, setError] = useState<string | null>(null)
  const started = useRef(false)

  useEffect(() => {
    if (started.current) return
    started.current = true

    const handleProxyAuth = async () => {
      if (!returnURL) {
        setError('Missing return URL parameter.')
        return
      }

      // Validate the return URL is a valid URL.
      let parsedReturn: URL
      try {
        parsedReturn = new URL(returnURL)
      } catch {
        setError('Invalid return URL.')
        return
      }

      const callbackPath = proxyCallbackPath(callback)
      if (!callbackPath) {
        setError('Invalid callback.')
        return
      }

      // Check for an existing session: Supabase's, or (forge sign-in) the
      // login broker's, as the auth store restored it from the cookie.
      let accessToken: string | null = null
      let signedIn: boolean
      if (isForgeAuth()) {
        await useAuthStore.getState().initialize()
        signedIn = getAuthIdentity() !== null
      } else {
        const { data: { session }, error: sessionError } = await supabase.auth.getSession()
        signedIn = !sessionError && !!session
        accessToken = session?.access_token ?? null
      }

      if (!signedIn) {
        // No session — redirect to login, then back here.
        logger.info('[ProxyAuth] No session, redirecting to login')
        const back = callback
          ? `${proxyAuthPath()}?return=${encodeURIComponent(returnURL)}&callback=${encodeURIComponent(callbackPath)}`
          : `${proxyAuthPath()}?return=${encodeURIComponent(returnURL)}`
        navigate({ to: authPath(), search: { redirect: back } })
        return
      }

      // Session exists — mint a proxy session token via the platform-api and
      // redirect to the proxy callback on the workspace domain.
      try {
        logger.info('[ProxyAuth] Minting proxy session token')
        const callbackURL = await mintProxySessionCallbackUrl(returnURL, accessToken, callbackPath)
        logger.info('[ProxyAuth] Redirecting to proxy callback', { origin: parsedReturn.origin })
        window.location.href = callbackURL
      } catch (err) {
        logger.error('[ProxyAuth] Proxy session failed', err)
        setError(err instanceof Error ? err.message : 'Authentication failed')
      }
    }

    void handleProxyAuth()
  }, [navigate, returnURL, callback])

  if (error) {
    return (
      <div className="min-h-screen flex flex-col bg-background relative overflow-hidden">
        <GradientBackground />
        <div className="drag-region h-12 flex-shrink-0" style={{ WebkitAppRegion: 'drag' } as React.CSSProperties} />
        <div className="flex-1 flex items-center justify-center p-4">
          <div className="max-w-md w-full bg-background border border-border rounded-lg shadow-xl p-8 space-y-6">
            <div className="flex flex-col items-center gap-4">
              <img src={Logo} alt="Reliant Logo" className="h-8 w-auto" />
              <h2 className="text-xl font-semibold text-destructive-ink">Workspace Authentication Failed</h2>
            </div>
            <div className="rounded-lg bg-red-50 dark:bg-red-950/20 border border-red-200 dark:border-red-800 p-4">
              <p className="text-sm text-red-800 dark:text-red-200">{error}</p>
            </div>
            <button
              onClick={() => navigate({ to: homePath(), search: {} })}
              className="w-full flex justify-center py-2.5 px-4 border border-border rounded-lg text-sm font-medium text-primary-foreground bg-primary hover:bg-primary/90 transition-colors"
            >
              Go to Dashboard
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
            <img src={Logo} alt="Reliant Logo" className="h-8 w-auto" />
            <h2 className="text-lg font-medium">Authenticating workspace access...</h2>
            <div className="animate-spin h-6 w-6 border-2 border-primary border-t-transparent rounded-full" />
          </div>
        </div>
      </div>
    </div>
  )
}
