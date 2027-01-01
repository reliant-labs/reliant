import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  linkIdentity: vi.fn(),
  exchangeCodeForSession: vi.fn(),
  navigate: vi.fn(),
  search: {} as Record<string, string>,
}))

vi.mock('@tanstack/react-router', async (original) => ({
  ...(await original<typeof import('@tanstack/react-router')>()),
  useNavigate: () => mocks.navigate,
  useSearch: () => mocks.search,
}))
vi.mock('@/lib/supabase', () => ({
  supabase: { auth: {
    linkIdentity: mocks.linkIdentity,
    exchangeCodeForSession: mocks.exchangeCodeForSession,
    getSession: vi.fn(async () => ({ data: { session: null }, error: null })),
    onAuthStateChange: vi.fn(() => ({ data: { subscription: { unsubscribe: vi.fn() } } })),
  } },
}))
vi.mock('@/lib/logger', () => ({ logger: { info: vi.fn(), warn: vi.fn(), error: vi.fn(), debug: vi.fn() } }))
vi.mock('@/lib/telemetry', () => ({ setTelemetryUserId: vi.fn() }))
vi.mock('@/lib/githubCredentialSync', () => ({ githubCredentialSync: { syncProviderTokenFromSession: vi.fn() } }))

let store: typeof import('@/store/authStore').useAuthStore
let UpgradeAccount: typeof import('../UpgradeAccount').UpgradeAccount
let LinkedAccounts: typeof import('../LinkedAccounts').LinkedAccounts
let OAuthCallback: typeof import('../OAuthCallback').OAuthCallback

beforeAll(async () => {
  store = (await import('@/store/authStore')).useAuthStore
  UpgradeAccount = (await import('../UpgradeAccount')).UpgradeAccount
  LinkedAccounts = (await import('../LinkedAccounts')).LinkedAccounts
  OAuthCallback = (await import('../OAuthCallback')).OAuthCallback
}, 60_000)

const loopback = 'http://127.0.0.1:51000/auth/callback'
const consent = 'https://provider.example/authorize'
const startOAuthRedirect = vi.fn(async () => ({ redirectUri: loopback }))
const openExternal = vi.fn(async () => {})

beforeEach(() => {
  vi.clearAllMocks()
  mocks.search = {}
  startOAuthRedirect.mockResolvedValue({ redirectUri: loopback })
  Object.assign(window, { electronAPI: { startOAuthRedirect, openExternal } })
  store.setState({ initialized: true, loading: false, user: { id: 'existing-user', is_anonymous: true } as never })
  mocks.linkIdentity.mockResolvedValue({ data: { url: consent }, error: null })
})
afterEach(() => {
  cleanup()
  delete (window as unknown as { electronAPI?: unknown }).electronAPI
})

describe.each(['upgrade', 'Settings'] as const)('desktop Apple linking from %s', (entry) => {
  const begin = () => {
    if (entry === 'upgrade') {
      mocks.search = { returnTo: '/settings/billing?tab=plans' }
      render(<UpgradeAccount />)
      fireEvent.click(screen.getByRole('button', { name: /Continue with Apple/i }))
    } else {
      store.setState({ user: { id: 'existing-user', is_anonymous: false, identities: [] } as never })
      render(<LinkedAccounts />)
      const row = screen.getByText('apple').closest('.p-4')!
      fireEvent.click(within(row as HTMLElement).getByRole('button', { name: 'Link' }))
    }
  }

  it('returns through loopback and exchanges in the initiating renderer, never signs into another account', async () => {
    begin()
    await waitFor(() => expect(openExternal).toHaveBeenCalledWith(consent))
    expect(startOAuthRedirect).toHaveBeenCalledOnce()
    const request = mocks.linkIdentity.mock.calls[0][0]
    expect(request.provider).toBe('apple')
    expect(request.options.skipBrowserRedirect).toBe(true)
    const redirect = new URL(request.options.redirectTo)
    expect(redirect.origin + redirect.pathname).toBe(loopback)
    expect(redirect.searchParams.get('source')).toBe('link')
    expect(redirect.searchParams.get('returnTo')).toBe(entry === 'upgrade' ? '/settings/billing?tab=plans' : null)
    expect(mocks.exchangeCodeForSession).not.toHaveBeenCalled()

    // Electron forwards the loopback query to /auth/callback in this renderer,
    // whose Supabase client still holds the verifier created by linkIdentity.
    cleanup()
    mocks.search = Object.fromEntries(redirect.searchParams)
    mocks.search.code = 'linked-code'
    const user = { id: 'existing-user', is_anonymous: false, identities: [{ provider: 'apple' }] }
    const session = { user, access_token: 'session' }
    mocks.exchangeCodeForSession.mockResolvedValue({ data: { user, session }, error: null })
    render(<OAuthCallback />)
    await waitFor(() => expect(mocks.navigate).toHaveBeenCalled())
    expect(mocks.exchangeCodeForSession).toHaveBeenCalledWith('linked-code')
    expect(store.getState().user).toEqual(user)
    expect(store.getState().session).toEqual(session)
    expect(mocks.navigate).toHaveBeenCalledWith(entry === 'upgrade'
      ? { href: '/settings/billing?tab=plans' }
      : { to: '/', search: {} })
  })
})

it.each(['missing bridge', 'listener failure', 'empty redirect'])('does not strand linking on a hosted callback: %s', async (failure) => {
  if (failure === 'missing bridge') Object.assign(window, { electronAPI: { openExternal } })
  if (failure === 'listener failure') startOAuthRedirect.mockRejectedValueOnce(new Error('listener failed'))
  if (failure === 'empty redirect') startOAuthRedirect.mockResolvedValueOnce({ redirectUri: '' })
  await expect(store.getState().linkAppleAccount()).rejects.toThrow()
  expect(mocks.linkIdentity).not.toHaveBeenCalled()
  expect(openExternal).not.toHaveBeenCalled()
})
