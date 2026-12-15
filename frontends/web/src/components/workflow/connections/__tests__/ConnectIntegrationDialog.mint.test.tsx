// Copyright (c) 2025 Reliant Labs

/**
 * An api_key Reliant can mint itself (Reliant Cloud's access token) connects
 * in one click: nothing to paste, the server mints a least-privilege token
 * for the signed-in person. Pasting a token of one's own stays available.
 */

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'

const { state } = vi.hoisted(() => ({
  state: {
    mint: vi.fn(),
    paste: vi.fn(),
  },
}))

vi.mock('@/hooks/connection-queries', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/hooks/connection-queries')>()),
  useCreateApiKeyConnection: () => ({ mutateAsync: state.paste, isPending: false }),
  useCreateReliantTokenConnection: () => ({ mutateAsync: state.mint, isPending: false }),
  useIntegrations: () => ({ data: [] }),
  invalidateConnectionQueries: vi.fn(),
}))

import { ConnectIntegrationDialog } from '../ConnectIntegrationDialog'

const created = {
  connection: { id: 'conn_1', integrationId: 'reliant_cloud', name: 'Reliant Cloud', authKind: 3, status: 1, scopes: [], allowedHosts: [], params: {} },
}

function renderDialog(reliantMints: boolean, owner?: { orgId: string; orgName: string }) {
  const onConnected = vi.fn()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ConnectIntegrationDialog
        target={{
          integrationId: 'reliant_cloud',
          displayName: 'Reliant Cloud',
          connection: {
            methods: [{ kind: 'api_key', available: true, unavailableReason: '', fieldLabels: { api_key: 'Reliant Cloud access token with vuln:read' }, reliantMints }],
            params: [],
          },
        }}
        onClose={vi.fn()}
        onConnected={onConnected}
        owner={owner}
      />
    </QueryClientProvider>,
  )
  return { onConnected }
}

describe('ConnectIntegrationDialog for a key Reliant mints', () => {
  beforeEach(() => {
    state.mint.mockReset().mockResolvedValue(created)
    state.paste.mockReset().mockResolvedValue(created)
  })

  it('connects in one click, with no token field', async () => {
    const { onConnected } = renderDialog(true)

    expect(screen.queryByLabelText('Reliant Cloud access token with vuln:read')).toBeNull()
    expect(document.body).toHaveTextContent('Settings → Access tokens')
    fireEvent.click(screen.getByRole('button', { name: 'Connect with my Reliant account' }))

    await waitFor(() => expect(onConnected).toHaveBeenCalled())
    expect(state.mint).toHaveBeenCalledWith({ integrationId: 'reliant_cloud', name: 'Reliant Cloud' })
    expect(state.paste).not.toHaveBeenCalled()
  })

  it('still takes a pasted token', async () => {
    renderDialog(true)

    fireEvent.click(screen.getByRole('button', { name: 'Paste an access token instead' }))
    fireEvent.change(screen.getByLabelText('Reliant Cloud access token with vuln:read'), { target: { value: 'rlat_pasted' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    await waitFor(() => expect(state.paste).toHaveBeenCalled())
    expect(state.paste.mock.calls[0][0].fields).toEqual({ api_key: 'rlat_pasted' })
    expect(state.mint).not.toHaveBeenCalled()
  })

  it('asks for a token where this deployment cannot mint one', () => {
    renderDialog(false)

    expect(screen.getByLabelText('Reliant Cloud access token with vuln:read')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Connect with my Reliant account' })).toBeNull()
  })

  it("never mints for an organization's connection", () => {
    renderDialog(true, { orgId: 'org_1', orgName: 'Acme' })

    expect(screen.getByLabelText('Reliant Cloud access token with vuln:read')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Connect with my Reliant account' })).toBeNull()
  })

  it('shows why a mint was refused', async () => {
    state.mint.mockRejectedValue(new Error('your organization permissions do not include vuln:read'))
    renderDialog(true)

    fireEvent.click(screen.getByRole('button', { name: 'Connect with my Reliant account' }))

    expect(await screen.findByRole('alert')).toHaveTextContent(/vuln:read|couldn't|could not|failed/i)
  })
})
