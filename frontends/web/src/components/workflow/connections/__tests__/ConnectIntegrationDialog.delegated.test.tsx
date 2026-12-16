// Copyright (c) 2025 Reliant Labs

/**
 * Hosted GitHub is delegated: there is no connection to make, but runs fail
 * without a GitHub account linked to the Reliant account. The dialog says
 * which account is linked, or links one, never a dead end.
 */

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { AuthMethod } from '@/hooks/connection-queries'

const { state } = vi.hoisted(() => ({
  state: {
    credential: {
      hasToken: false,
      accountLogin: undefined as string | undefined,
      kind: undefined as string | undefined,
      installUrl: undefined as string | undefined,
      installations: [] as unknown[],
      isLoading: false,
      isError: false,
    },
    connectGitHub: vi.fn(),
    refresh: vi.fn(),
  },
}))

vi.mock('@/hooks/useGitHubCredential', () => ({
  useGitHubCredential: () => ({ ...state.credential, scopes: '', refresh: state.refresh }),
}))

vi.mock('@/lib/github-connect', () => ({
  connectGitHub: (...args: unknown[]) => state.connectGitHub(...args),
}))

vi.mock('@/hooks/connection-queries', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/hooks/connection-queries')>()),
  useCreateApiKeyConnection: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useIntegrations: () => ({ data: [] }),
  invalidateConnectionQueries: vi.fn(),
}))

import { ConnectIntegrationDialog } from '../ConnectIntegrationDialog'

const methods: AuthMethod[] = [
  { kind: 'delegated' as const, available: true, unavailableReason: '', fieldLabels: {} },
  { kind: 'oauth2' as const, available: false, unavailableReason: 'not set', fieldLabels: {} },
  { kind: 'api_key' as const, available: true, unavailableReason: '', fieldLabels: { api_key: 'Token' } },
]

function renderDialog(onClose = vi.fn()) {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ConnectIntegrationDialog
        target={{ integrationId: 'github', displayName: 'GitHub', connection: { methods, params: [] } }}
        onClose={onClose}
        redirectAfter="/settings/integrations"
      />
    </QueryClientProvider>,
  )
  return onClose
}

describe('ConnectIntegrationDialog for hosted (delegated) GitHub', () => {
  beforeEach(() => {
    state.credential = { hasToken: false, accountLogin: undefined, kind: undefined, installUrl: undefined, installations: [], isLoading: false, isError: false }
    state.connectGitHub.mockReset()
    state.refresh.mockReset()
  })

  it('no GitHub account linked: offers to link one, returning to the page', async () => {
    state.connectGitHub.mockResolvedValue({ kind: 'redirecting' })
    renderDialog()

    expect(screen.getByText('Link your GitHub account')).toBeInTheDocument()
    expect(screen.queryByText(/There is nothing more to set up/)).toBeNull()

    await userEvent.click(screen.getByRole('button', { name: /Link GitHub/ }))
    expect(state.connectGitHub).toHaveBeenCalledWith(expect.objectContaining({ returnTo: '/settings/integrations' }))
  })

  it('a failed link says why and lets it be tried again', async () => {
    state.connectGitHub.mockResolvedValue({ kind: 'error', message: 'Control plane URL not configured' })
    renderDialog()

    await userEvent.click(screen.getByRole('button', { name: /Link GitHub/ }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Control plane URL not configured')
    expect(screen.getByRole('button', { name: /Link GitHub/ })).toBeEnabled()
  })

  it('a linked account: names it, links to its settings, and Done closes', async () => {
    state.credential = { ...state.credential, hasToken: true, accountLogin: 'octocat', kind: 'github_app', installations: [{}] }
    const onClose = renderDialog()

    expect(screen.getByText('Connected as octocat')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Manage in Settings' })).toHaveAttribute('href', '/settings/git-connections')
    expect(screen.queryByText(/isn't installed/)).toBeNull()

    await userEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(onClose).toHaveBeenCalled()
  })

  it('a linked App with no installation: says it reaches no repository, with the install link', () => {
    state.credential = { ...state.credential, hasToken: true, kind: 'github_app', installUrl: 'https://github.com/apps/reliant/installations/new' }
    renderDialog()

    expect(screen.getByText(/isn't installed on any of your accounts/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Install it on GitHub/ })).toHaveAttribute('href', 'https://github.com/apps/reliant/installations/new')
  })

  it('the chosen method is a selection, not a filled primary button', () => {
    renderDialog()

    const chosen = screen.getByRole('radio', { name: 'Provided by Reliant' })
    expect(chosen).toHaveAttribute('aria-checked', 'true')
    expect(chosen.className).not.toMatch(/\bbg-primary\b/)
  })
})
