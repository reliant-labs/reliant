/**
 * AnonSignInNudge — the periodic prompt to a person still on a temporary
 * (anonymous) account.
 *
 * Its button leads to /upgrade, which SAVES the temporary account by attaching
 * an email or provider to it; it does not sign in to another account. A prompt
 * labelled "Sign in" sent people looking for a sign-in that page does not have
 * (REL-44), so the wording must say what the page does.
 */
import { render, screen, fireEvent } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mockNavigate = vi.fn()
const close = vi.fn()
const dismiss = vi.fn()

vi.mock('@/hooks/useAnonSignInNudge', () => ({
  useAnonSignInNudge: () => ({ open: true, dismiss, close }),
}))

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => mockNavigate,
  useLocation: () => ({ pathname: '/chats' }),
}))

vi.mock('../forge-ui/modal', () => ({
  default: ({ title, children }: { title: React.ReactNode; children: React.ReactNode }) => (
    <div role="dialog">
      <h2>{title}</h2>
      {children}
    </div>
  ),
}))

const { AnonSignInNudge } = await import('../AnonSignInNudge')

beforeEach(() => {
  vi.clearAllMocks()
})

describe('AnonSignInNudge', () => {
  it('offers to save the account, not to sign in', () => {
    render(<AnonSignInNudge />)

    expect(
      screen.getByRole('heading', { name: "Save your account so you don't lose your work" }),
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save my account' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /sign in/i })).toBeNull()
    expect(screen.queryByText(/sign in/i)).toBeNull()
  })

  it('takes "Save my account" to /upgrade and brings the person back', () => {
    window.history.pushState({}, '', '/chats?tab=recent')
    render(<AnonSignInNudge />)

    fireEvent.click(screen.getByRole('button', { name: 'Save my account' }))

    expect(close).toHaveBeenCalledTimes(1)
    expect(dismiss).not.toHaveBeenCalled()
    expect(mockNavigate).toHaveBeenCalledWith({
      to: '/upgrade',
      search: { returnTo: '/chats?tab=recent' },
    })
  })
})
