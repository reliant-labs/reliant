/**
 * A signed-in visitor on the sign-in page goes on: to its `redirect` when that
 * is a page of this app, else home. AuthGuard.forge.test.tsx covers forge
 * sign-in; this is the Supabase guard.
 */
import { render, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const navigate = vi.fn()
let search: { redirect?: string } = {}
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigate,
  useSearch: () => search,
  useRouterState: ({ select }: { select: (s: unknown) => unknown }) => select({ location: { pathname: '/auth', href: '/auth' }, matches: [] }),
}))

vi.mock('@/lib/auth/forge-api', () => ({ isForgeAuth: () => false }))
vi.mock('@/store/authStore', () => ({
  useAuthStore: () => ({ user: { id: 'u1' }, loading: false, initialized: true, initialize: vi.fn(), signInAnonymously: vi.fn() }),
}))
vi.mock('@/hooks/useAuthMode', () => ({ useAuthMode: () => ({ authMode: 'supabase', loading: false }) }))
vi.mock('../ApiKeyLogin', () => ({ ApiKeyLogin: () => null }))
vi.mock('../Layout/LoadingSpinner', () => ({ LoadingSpinner: () => null }))
vi.mock('@/lib/shell', () => ({ isForgeShell: () => false }))

import { AuthGuard } from '../AuthGuard'

const HERE = 'https://app.example.com/auth'
let location: { origin: string; href: string }

beforeEach(() => {
  vi.clearAllMocks()
  search = {}
  location = { origin: 'https://app.example.com', href: HERE }
  vi.stubGlobal('location', location)
})
afterEach(() => vi.unstubAllGlobals())

const open = () => render(<AuthGuard requireAuth={false}>sign in</AuthGuard>)

describe('AuthGuard, signed in on the sign-in page', () => {
  it.each(['/settings/billing?tab=plans#usage', '/auth/proxy?return=https%3A%2F%2F3000-m.workspaces.example.com%2F', '/oauth/device?user_code=BDFG-HJKL', '/accept-invite', '/claim'])(
    'goes to the page of this app %s',
    async (redirect) => {
      search = { redirect }
      open()
      await waitFor(() => expect(location.href).toBe(redirect))
      expect(navigate).not.toHaveBeenCalled()
    },
  )

  it.each(['https://other.example/x', '//other.example/x', '/\\other.example/x', 'javascript:void(0)', undefined])('goes home for %j', async (redirect) => {
    search = { redirect }
    open()
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: '/', search: {} }))
    expect(location.href).toBe(HERE)
  })
})
