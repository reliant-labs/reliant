/**
 * Where a finished sign-in lands: on the page's `redirect` when that is a page
 * of this app, else home. Both ways to finish on this screen (the emailed code
 * and a password) go through the same step.
 */
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const navigate = vi.fn()
let search: Record<string, string> = {}
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigate,
  useSearch: () => search,
}))

vi.mock('@/store/authStore', () => ({
  useAuthStore: () => ({
    signIn: vi.fn().mockResolvedValue(undefined),
    sendEmailSignInCode: vi.fn(),
    verifyEmailSignInCode: vi.fn(),
    signInAnonymously: vi.fn(),
    signInWithGoogle: vi.fn(),
    signInWithGithub: vi.fn(),
    signInWithApple: vi.fn(),
  }),
}))

import { AuthScreen } from '../AuthScreen'

const HERE = 'https://app.example.com/auth'
let location: { origin: string; href: string }

beforeEach(() => {
  vi.clearAllMocks()
  search = {}
  location = { origin: 'https://app.example.com', href: HERE }
  vi.stubGlobal('location', location)
})
afterEach(() => vi.unstubAllGlobals())

const signInWithPassword = () => {
  render(<AuthScreen />)
  fireEvent.click(screen.getByTestId('auth-method-toggle'))
  fireEvent.change(screen.getByLabelText(/email address/i), { target: { value: 'a@example.com' } })
  fireEvent.change(screen.getByLabelText(/^password$/i), { target: { value: 'Sup3rStr0ng!pass' } })
  fireEvent.click(screen.getByRole('button', { name: /^sign in$/i }))
}

describe('AuthScreen landing after sign-in', () => {
  it.each(['/settings/billing?tab=plans#usage', '/auth/proxy?return=https%3A%2F%2F3000-m.workspaces.example.com%2F', '/oauth/device?user_code=BDFG-HJKL', '/accept-invite', '/claim'])(
    'goes to the page of this app %s',
    async (redirect) => {
      search = { redirect }
      signInWithPassword()
      await waitFor(() => expect(location.href).toBe(redirect))
      expect(navigate).not.toHaveBeenCalled()
    },
  )

  it.each(['https://other.example/x', '//other.example/x', '/\\other.example/x', 'javascript:void(0)', ''])('goes home for %j', async (redirect) => {
    search = { redirect }
    signInWithPassword()
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: '/', search: {} }))
    expect(location.href).toBe(HERE)
  })
})
