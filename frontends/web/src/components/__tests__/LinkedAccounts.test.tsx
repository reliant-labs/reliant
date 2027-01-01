import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const linkAppleAccount = vi.fn()
const unlinkIdentity = vi.fn()
let identities: { id: string; provider: string; identity_data?: { email: string } }[] = []

vi.mock('@/lib/auth/forge-api', () => ({ isForgeAuth: () => false }))
vi.mock('@/lib/github-connect', () => ({ connectGitHub: vi.fn() }))
vi.mock('../Settings/forge/ForgeLinkedAccounts', () => ({ ForgeLinkedAccounts: () => null }))
vi.mock('@/store/authStore', () => ({
  useAuthStore: () => ({
    linkGoogleAccount: vi.fn(),
    linkAppleAccount,
    unlinkIdentity,
    user: { identities },
  }),
}))

import { LinkedAccounts } from '../LinkedAccounts'

const google = { id: 'g1', provider: 'google', identity_data: { email: 'a@example.com' } }
const apple = { id: 'a1', provider: 'apple', identity_data: { email: 'x@privaterelay.appleid.com' } }

beforeEach(() => {
  vi.clearAllMocks()
  linkAppleAccount.mockResolvedValue(undefined)
  unlinkIdentity.mockResolvedValue(undefined)
})

describe('LinkedAccounts', () => {
  it('offers Apple to link beside the other providers', async () => {
    identities = [google]
    render(<LinkedAccounts />)

    expect(screen.getByText('apple')).toBeInTheDocument()
    const link = screen.getAllByRole('button', { name: 'Link' })
    fireEvent.click(link[link.length - 1])

    await waitFor(() => expect(linkAppleAccount).toHaveBeenCalledTimes(1))
  })

  it('shows a linked Apple account and unlinks it', async () => {
    identities = [google, apple]
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    render(<LinkedAccounts />)

    expect(screen.getByText('x@privaterelay.appleid.com')).toBeInTheDocument()
    const unlink = screen.getAllByRole('button', { name: 'Unlink' })
    fireEvent.click(unlink[unlink.length - 1])

    await waitFor(() => expect(unlinkIdentity).toHaveBeenCalledWith('a1'))
  })
})
