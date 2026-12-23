/**
 * "Already have an account? Sign in" on the screens that save a temporary
 * account: the /upgrade page and the account pop-up over a checkout (REL-44).
 *
 * What is pinned, and why:
 *
 *  1. The way out is there, in both places, and on the "email already
 *     registered" error, whose copy tells the person to sign in.
 *  2. Nothing happens without the confirmation. Signing in elsewhere strands
 *     the temporary account's work for good, so Cancel must change nothing:
 *     asserted against spies on signOut and the page load, not on the text.
 *  3. Confirming signs out FIRST, then loads /auth with the page to return to.
 *     The order matters: /auth sends anyone still signed in straight back.
 *  4. The return path is the page, never the checkout: the query, where a
 *     purchase in progress lives, is dropped.
 *  5. The claim flow keeps its own "Already on Reliant?" and gains nothing.
 */
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mockNavigate = vi.fn()
let mockSearch: { returnTo?: string } = {}

vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  useNavigate: () => mockNavigate,
  useSearch: () => mockSearch,
}))

vi.mock('@/lib/logger', () => ({
  logger: { info: vi.fn(), warn: vi.fn(), error: vi.fn() },
}))

const hardNavigate = vi.fn()
vi.mock('@/lib/hardNavigate', () => ({ hardNavigate: (p: string) => hardNavigate(p) }))

const calls: string[] = []
const signOut = vi.fn()
const linkOAuthIdentity = vi.fn().mockResolvedValue(undefined)
const linkEmailIdentity = vi.fn()
const signInAnonymously = vi.fn()

vi.mock('@/store/authStore', async () => {
  const { identityOf } = await import('@/lib/auth/identity')
  const user = { is_anonymous: true }
  const identity = identityOf({ id: 'u1', ...user } as never)
  const state = () => ({
    user,
    identity,
    initialized: true,
    loading: false,
    initialize: vi.fn(),
    signOut,
    signInAnonymously,
    linkOAuthIdentity,
    linkEmailIdentity,
    sendEmailIdentityVerification: vi.fn(),
    verifyEmailIdentityOTP: vi.fn(),
  })
  return {
    useAuthStore: (selector?: (s: ReturnType<typeof state>) => unknown) => (selector ? selector(state()) : state()),
  }
})

const { UpgradeAccount } = await import('../UpgradeAccount')
const { LinkIdentityModal } = await import('../Billing/LinkIdentityModal')
const { SIGN_IN_ELSEWHERE_COPY, signInReturnPath } = await import('../SignInToAnotherAccount')

const onLinked = vi.fn()
const onDismiss = vi.fn()

function renderPopUp(returnTo?: string) {
  return render(
    <LinkIdentityModal message="We need an account to bill." returnTo={returnTo} onLinked={onLinked} onDismiss={onDismiss} />,
  )
}

const signInLink = () => screen.getByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.link })
const dialog = () => screen.queryByTestId('sign-in-to-another-account')
const confirmButton = () => screen.getByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.confirm })

async function failWithEmailTaken() {
  linkEmailIdentity.mockRejectedValueOnce(
    Object.assign(new Error('A user with this email address has already been registered'), { code: 'email_exists' }),
  )
  fireEvent.change(screen.getByLabelText(/Email address/i), { target: { value: 'me@example.com' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'Abcdef1!x' } })
  fireEvent.change(screen.getByLabelText('Confirm Password'), { target: { value: 'Abcdef1!x' } })
  fireEvent.submit(screen.getByLabelText(/Email address/i).closest('form')!)
  await screen.findByText(/already attached to another account/i)
}

beforeEach(() => {
  vi.clearAllMocks()
  // clearAllMocks keeps queued *Once implementations; one a test left unused
  // must not fire in the next.
  for (const m of [signOut, hardNavigate, linkEmailIdentity]) m.mockReset()
  calls.length = 0
  mockSearch = {}
  signOut.mockImplementation(async () => {
    calls.push('signOut')
  })
  hardNavigate.mockImplementation((p: string) => {
    calls.push(`navigate ${p}`)
  })
})

describe('the "Save your account" page (/upgrade)', () => {
  it('offers "Already have an account? Sign in"', () => {
    render(<UpgradeAccount />)

    expect(screen.getByText(SIGN_IN_ELSEWHERE_COPY.prompt)).toBeInTheDocument()
    expect(signInLink()).toBeInTheDocument()
    expect(dialog()).toBeNull()
  })

  it('asks first, saying the work stays behind and cannot be reached again', () => {
    render(<UpgradeAccount />)

    fireEvent.click(signInLink())

    expect(screen.getByRole('dialog', { name: SIGN_IN_ELSEWHERE_COPY.title })).toBeInTheDocument()
    expect(screen.getByText(SIGN_IN_ELSEWHERE_COPY.leavesWork)).toBeInTheDocument()
    expect(screen.getByText(SIGN_IN_ELSEWHERE_COPY.noWayBack)).toBeInTheDocument()
    // Cancel takes the first focus, so Enter on the fresh dialog keeps the work.
    expect(screen.getByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.cancel })).toHaveFocus()
    expect(signOut).not.toHaveBeenCalled()
  })

  it('Cancel changes nothing', () => {
    render(<UpgradeAccount />)

    fireEvent.click(signInLink())
    fireEvent.click(screen.getByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.cancel }))

    expect(dialog()).toBeNull()
    expect(signOut).not.toHaveBeenCalled()
    expect(hardNavigate).not.toHaveBeenCalled()
    expect(mockNavigate).not.toHaveBeenCalled()
    expect(screen.getByLabelText(/Email address/i)).toBeInTheDocument()
  })

  it('confirming signs out, then opens sign-in returning to the page', async () => {
    mockSearch = { returnTo: '/settings/billing?tab=plans&planId=compute-pro' }
    render(<UpgradeAccount />)

    fireEvent.click(signInLink())
    fireEvent.click(confirmButton())

    await waitFor(() => expect(hardNavigate).toHaveBeenCalled())
    expect(calls).toEqual(['signOut', `navigate /auth?redirect=${encodeURIComponent('/settings/billing')}`])
    expect(linkEmailIdentity).not.toHaveBeenCalled()
    expect(signInAnonymously).not.toHaveBeenCalled()
  })

  it('opens plain sign-in when there is no page to return to', async () => {
    render(<UpgradeAccount />)

    fireEvent.click(signInLink())
    fireEvent.click(confirmButton())

    await waitFor(() => expect(hardNavigate).toHaveBeenCalledWith('/auth'))
  })

  it('still opens sign-in when the sign-out fails, since signing in replaces the session', async () => {
    signOut.mockRejectedValueOnce(new Error('network down'))
    render(<UpgradeAccount />)

    fireEvent.click(signInLink())
    fireEvent.click(confirmButton())

    await waitFor(() => expect(hardNavigate).toHaveBeenCalledWith('/auth'))
  })

  it('offers a link to sign-in, not a dead end, when opening it fails after the sign-out', async () => {
    mockSearch = { returnTo: '/settings/billing' }
    hardNavigate.mockImplementationOnce(() => {
      throw new Error('navigation blocked')
    })
    render(<UpgradeAccount />)

    fireEvent.click(signInLink())
    fireEvent.click(confirmButton())

    const link = await screen.findByRole('link', { name: SIGN_IN_ELSEWHERE_COPY.openSignIn })
    expect(link).toHaveAttribute('href', `/auth?redirect=${encodeURIComponent('/settings/billing')}`)
    expect(screen.getByText(SIGN_IN_ELSEWHERE_COPY.navigationFailed)).toBeInTheDocument()
    expect(signOut).toHaveBeenCalledTimes(1)
  })

  it('offers the same action when the email already has an account', async () => {
    render(<UpgradeAccount />)

    await failWithEmailTaken()
    fireEvent.click(screen.getByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.emailTaken }))

    expect(screen.getByRole('dialog', { name: SIGN_IN_ELSEWHERE_COPY.title })).toBeInTheDocument()
    expect(signOut).not.toHaveBeenCalled()
  })

  it('does not offer it on other errors', async () => {
    linkEmailIdentity.mockRejectedValueOnce(Object.assign(new Error('Database error'), { code: 'unexpected_failure' }))
    render(<UpgradeAccount />)

    fireEvent.change(screen.getByLabelText(/Email address/i), { target: { value: 'me@example.com' } })
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'Abcdef1!x' } })
    fireEvent.change(screen.getByLabelText('Confirm Password'), { target: { value: 'Abcdef1!x' } })
    fireEvent.submit(screen.getByLabelText(/Email address/i).closest('form')!)

    await screen.findByText('Database error')
    expect(screen.queryByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.emailTaken })).toBeNull()
  })

  it('leaves the claim flow as it was: its own "Already on Reliant?", nothing added', async () => {
    mockSearch = { returnTo: '/claim' }
    render(<UpgradeAccount />)

    expect(screen.getByTestId('claim-existing-account')).toBeInTheDocument()
    expect(screen.queryByText(SIGN_IN_ELSEWHERE_COPY.prompt)).toBeNull()

    await failWithEmailTaken()
    expect(screen.queryByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.emailTaken })).toBeNull()

    fireEvent.click(screen.getByTestId('claim-existing-account-button'))
    await waitFor(() => expect(hardNavigate).toHaveBeenCalledWith('/auth?redirect=%2Fclaim'))
  })
})

describe('the account pop-up over a checkout (LinkIdentityModal)', () => {
  it('offers "Already have an account? Sign in"', () => {
    renderPopUp('/settings/billing')

    expect(screen.getByText(SIGN_IN_ELSEWHERE_COPY.prompt)).toBeInTheDocument()
    expect(signInLink()).toBeInTheDocument()
  })

  it('Cancel changes nothing and keeps the pop-up open', () => {
    renderPopUp('/settings/billing')

    fireEvent.click(signInLink())
    fireEvent.click(screen.getByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.cancel }))

    expect(dialog()).toBeNull()
    expect(screen.getByRole('dialog', { name: 'Finish setting up your account' })).toBeInTheDocument()
    expect(signOut).not.toHaveBeenCalled()
    expect(hardNavigate).not.toHaveBeenCalled()
    expect(onDismiss).not.toHaveBeenCalled()
    expect(onLinked).not.toHaveBeenCalled()
  })

  it('returns to the page without the checkout in its query, so no purchase restarts', async () => {
    renderPopUp('/onboarding?plan=eyJzdGVwIjoiY2hlY2tvdXQifQ')

    fireEvent.click(signInLink())
    fireEvent.click(confirmButton())

    await waitFor(() => expect(hardNavigate).toHaveBeenCalled())
    expect(calls).toEqual(['signOut', `navigate /auth?redirect=${encodeURIComponent('/onboarding')}`])
    // Retrying the checkout is what onLinked does; leaving must not.
    expect(onLinked).not.toHaveBeenCalled()
  })

  it('offers the same action when the email already has an account', async () => {
    renderPopUp('/settings/billing')

    await failWithEmailTaken()
    fireEvent.click(screen.getByRole('button', { name: SIGN_IN_ELSEWHERE_COPY.emailTaken }))
    fireEvent.click(confirmButton())

    await waitFor(() =>
      expect(hardNavigate).toHaveBeenCalledWith(`/auth?redirect=${encodeURIComponent('/settings/billing')}`),
    )
    expect(calls[0]).toBe('signOut')
  })
})

describe('signInReturnPath', () => {
  it.each([
    [undefined, undefined],
    ['/', undefined],
    ['//evil.example.com/x', undefined],
    ['/settings/billing?planId=pro#top', '/settings/billing'],
    ['/o/temp-org/settings', '/settings'],
    ['/o/temp-org', undefined],
  ])('%s → %s', (returnTo, expected) => {
    expect(signInReturnPath(returnTo)).toBe(expected)
  })
})
