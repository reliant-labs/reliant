// Copyright (c) 2025 Reliant Labs

/**
 * An HTTP API key (an integration that requiresAllowedHosts): the hosts it
 * may be sent to are required, normalized as typed, refused by position
 * without quoting what was typed, and sent with the header choice. Nothing
 * may use the key until it is granted, which the dialog says before it
 * closes; the optional agent-chat grant never undoes the create.
 */

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Code, ConnectError } from '@connectrpc/connect'

import {
  ConnectionAccessMode,
  ConnectionAuthKind,
  ConnectionStatus,
  type CreateApiKeyConnectionRequest,
  type SetAttendedAgentAccessRequest,
} from '@/gen/reliant/v1/connection_pb'
import { setTransport } from '@/lib/connect'
import { mockTransport } from '@/lib/test-utils'

const mocks = vi.hoisted(() => ({
  createKey: vi.fn(),
  setAttended: vi.fn(),
}))

vi.mock('@/hooks/catalog-queries', () => ({
  useCatalogEntry: () => ({ isLoading: false, isError: false, data: undefined }),
}))

import { ConnectIntegrationDialog, type ConnectIntegrationTarget } from '../ConnectIntegrationDialog'

const KEY = 'sk-live-4f9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c'
// The server lists a "header" field for a key whose placement is open (generic HTTP).
const httpFieldLabels = { api_key: 'API key', header: 'Header' }
const apiKey = { kind: ConnectionAuthKind.API_KEY, available: true, unavailableReason: '', fieldLabels: httpFieldLabels }
const httpTarget: ConnectIntegrationTarget = {
  integrationId: 'http',
  displayName: 'HTTP',
  connection: { methods: [{ kind: 'api_key', available: true, unavailableReason: '', fieldLabels: httpFieldLabels }], params: [], requiresAllowedHosts: true },
}

function savedConnection(req: CreateApiKeyConnectionRequest) {
  return {
    connection: {
      id: 'conn_http', integrationId: 'http', authKind: ConnectionAuthKind.API_KEY, name: req.name,
      status: ConnectionStatus.ACTIVE, allowedHosts: [...req.allowedHosts].sort(), accessMode: ConnectionAccessMode.GRANTS,
    },
  }
}

function renderDialog(props: { target?: ConnectIntegrationTarget; owner?: { orgId: string; orgName: string } } = {}) {
  const onConnected = vi.fn()
  const onClose = vi.fn()
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })}>
      <ConnectIntegrationDialog target={props.target ?? httpTarget} owner={props.owner} onClose={onClose} onConnected={onConnected} />
    </QueryClientProvider>,
  )
  return { onConnected, onClose }
}

const hostsInput = () => screen.getByLabelText('Allowed hosts', { selector: 'input' })
const chips = () => within(screen.queryByRole('list', { name: 'Allowed hosts' }) ?? document.createElement('ul')).queryAllByRole('listitem').map((li) => li.textContent)
const hostError = () => document.getElementById('connect-allowed-hosts-error')

async function addHost(text: string) {
  await userEvent.type(hostsInput(), `${text}{Enter}`)
}

function paste(text: string) {
  fireEvent.paste(hostsInput(), { clipboardData: { getData: () => text } })
}

beforeEach(() => {
  mocks.createKey.mockReset().mockImplementation(async (req: CreateApiKeyConnectionRequest) => savedConnection(req))
  mocks.setAttended.mockReset().mockResolvedValue({})
  setTransport(
    mockTransport({
      'ConnectionService.CreateApiKeyConnection': (req) => mocks.createKey(req),
      'ConnectionService.SetAttendedAgentAccess': (req) => mocks.setAttended(req),
      'ConnectionService.ListIntegrations': () => ({
        integrations: [{ id: 'http', displayName: 'HTTP', methods: [apiKey], connectionParams: [], requiresAllowedHosts: true }],
      }),
    }),
  )
})

describe('ConnectIntegrationDialog for a key pinned to hosts', () => {
  it('requires at least one host before saving', async () => {
    renderDialog()
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    expect(hostError()).toHaveTextContent('Add at least one host the key may be sent to.')
    expect(mocks.createKey).not.toHaveBeenCalled()
    expect(screen.getByText(/The key is only ever sent to these hosts over HTTPS\. Hosts can't be changed later; to change them, create a new connection\./)).toBeInTheDocument()
  })

  it('normalizes entries into chips: trimmed, lower case, no trailing dot, no duplicates', async () => {
    renderDialog()
    await addHost('API.Attio.COM.')
    paste('  api.attio.com, Files.Attio.com\n auth.attio.com  ')

    expect(chips()).toEqual(['api.attio.com', 'files.attio.com', 'auth.attio.com'])
    expect(hostError()).toBeNull()
    expect(hostsInput()).toHaveValue('')
  })

  it.each([
    ['https://api.example.com', 'Host 1: enter just the host name, without https://.'],
    ['api.example.com/v1', 'Host 1: enter just the host name, without a path.'],
    ['api.example.com:8443', 'Host 1: leave out the port'],
    ['*.example.com', "Host 1: wildcards aren't allowed"],
    ['10.0.0.1', "Host 1: IP addresses aren't allowed"],
    ['[::1]', "Host 1: IP addresses aren't allowed"],
    ['localhost', 'Host 1: enter a full host name'],
  ])('refuses %s inline, by position, without quoting it', async (entry, message) => {
    renderDialog()
    paste(entry)

    expect(hostError()).toHaveTextContent(message)
    expect(hostError()?.textContent).not.toContain(entry)
    expect(chips()).toEqual([])
  })

  it('names a later entry by its position and keeps the valid ones', async () => {
    renderDialog()
    await addHost('api.example.com')
    paste('cdn.example.com ftp://x.example.com')

    expect(chips()).toEqual(['api.example.com', 'cdn.example.com'])
    expect(hostError()).toHaveTextContent('Host 3: enter just the host name, without https://.')
  })

  it('clears a pasted key instead of showing it, and never echoes it', async () => {
    renderDialog()
    paste(KEY)

    expect(hostError()).toHaveTextContent('Host 1: this looks like a key, not a host name, so it was cleared.')
    expect(hostsInput()).toHaveValue('')
    expect(document.body.textContent).not.toContain(KEY)
    expect(document.body.innerHTML).not.toContain(KEY)
  })

  it('sends the hosts and the chosen header, then says nothing may use it until it is granted', async () => {
    const { onConnected, onClose } = renderDialog({ owner: { orgId: 'org_1', orgName: 'Acme' } })
    await userEvent.type(screen.getByLabelText('Name'), 'Attio')
    await addHost('api.attio.com')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.selectOptions(screen.getByLabelText('Send the key as'), 'x-api-key')
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    await waitFor(() => expect(mocks.createKey).toHaveBeenCalledTimes(1))
    const req = mocks.createKey.mock.calls[0]![0] as CreateApiKeyConnectionRequest
    expect(req.allowedHosts).toEqual(['api.attio.com'])
    expect(req.fields).toEqual({ api_key: KEY, header: 'x-api-key' })
    expect(req.ownerOrgId).toBe('org_1')
    expect(req.name).toBe('Attio')

    expect(await screen.findByText('No workflow can use this key until an admin grants it (Access tab).')).toBeInTheDocument()
    expect(mocks.setAttended).not.toHaveBeenCalled()
    expect(onConnected).not.toHaveBeenCalled()
    await userEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(onConnected).toHaveBeenCalledWith(expect.objectContaining({ id: 'conn_http', allowedHosts: ['api.attio.com'], accessMode: 'grants' }))
    expect(onClose).toHaveBeenCalled()
  })

  it('offers the header as a picker of the allowed choices, not a free-text field', async () => {
    renderDialog()
    expect(screen.queryByLabelText('Header')).toBeNull()
    const picker = screen.getByLabelText('Send the key as')
    expect(within(picker).getAllByRole('option').map((o) => (o as HTMLOptionElement).value)).toEqual(['bearer', 'x-api-key', 'api-key', 'x-auth-token'])
  })

  it('sends bearer by default', async () => {
    renderDialog()
    await addHost('api.example.com')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    await waitFor(() => expect(mocks.createKey).toHaveBeenCalled())
    expect((mocks.createKey.mock.calls[0]![0] as CreateApiKeyConnectionRequest).fields.header).toBe('bearer')
  })

  it("adds the hosts still in the field when saving", async () => {
    renderDialog()
    await userEvent.type(hostsInput(), 'api.example.com')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    await waitFor(() => expect(mocks.createKey).toHaveBeenCalled())
    expect((mocks.createKey.mock.calls[0]![0] as CreateApiKeyConnectionRequest).allowedHosts).toEqual(['api.example.com'])
  })

  it("shows the server's refusal of the list under the hosts field", async () => {
    mocks.createKey.mockRejectedValue(new ConnectError('allowed host 1: a public suffix on its own is not allowed', Code.InvalidArgument))
    renderDialog()
    await addHost('github.io')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    await waitFor(() => expect(hostError()).toHaveTextContent('allowed host 1: a public suffix on its own is not allowed'))
    expect(screen.getByRole('button', { name: 'Save connection' })).toBeEnabled()
  })

  it("members' agent chats: off by default, granted after the create when turned on", async () => {
    renderDialog({ owner: { orgId: 'org_1', orgName: 'Acme' } })
    const toggle = screen.getByRole('switch', { name: "Members' agent chats may use it" })
    expect(toggle).toHaveAttribute('aria-checked', 'false')
    await userEvent.click(toggle)
    await addHost('api.attio.com')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    await waitFor(() => expect(mocks.setAttended).toHaveBeenCalledTimes(1))
    const req = mocks.setAttended.mock.calls[0]![0] as SetAttendedAgentAccessRequest
    expect(req).toMatchObject({ connectionId: 'conn_http', enabled: true, ownerOrgId: 'org_1' })
    expect(await screen.findByText("Acme members' agent chats may use it.")).toBeInTheDocument()
  })

  it('a server without the grant RPC: the connection is still saved, and the dialog says so', async () => {
    mocks.setAttended.mockRejectedValue(new ConnectError('not implemented', Code.Unimplemented))
    const { onConnected } = renderDialog()
    await userEvent.click(screen.getByRole('switch', { name: 'Your agent chats may use it' }))
    await addHost('api.example.com')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    expect(await screen.findByText(/Agent chats can't be given this key on this deployment yet\. The connection is saved without it\./)).toBeInTheDocument()
    expect(screen.getByText('No workflow can use this key until you grant it (Access tab).')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(onConnected).toHaveBeenCalledWith(expect.objectContaining({ id: 'conn_http' }))
  })

  it('looks the flag up in ListIntegrations when the opener came from the catalog', async () => {
    renderDialog({
      target: {
        integrationId: 'http',
        displayName: 'HTTP',
        connection: { methods: [{ kind: 'api_key', available: true, unavailableReason: '', fieldLabels: httpFieldLabels }], params: [] },
      },
    })
    expect(await screen.findByLabelText('Allowed hosts', { selector: 'input' })).toBeInTheDocument()
  })

  it('duplicate: fills in the name, asks for the key again, and pins the new hosts', async () => {
    renderDialog({ target: { ...httpTarget, duplicateOf: { name: 'Attio' } } })

    expect(screen.getByRole('dialog')).toHaveTextContent('Duplicate with new hosts')
    expect(screen.getByRole('dialog')).toHaveTextContent('A new connection like Attio, with the hosts you list.')
    expect(screen.getByLabelText('Name')).toHaveValue('Attio')
    expect(screen.getByLabelText('API key')).toHaveValue('')
    expect(screen.getByText(/Paste the key again: a saved key is never read back\./)).toBeInTheDocument()
    expect(chips()).toEqual([])
  })

  it('an integration that does not require hosts asks for none and sends no header', async () => {
    renderDialog({
      target: {
        integrationId: 'linear',
        displayName: 'Linear',
        connection: { methods: [{ kind: 'api_key', available: true, unavailableReason: '', fieldLabels: {} }], params: [], requiresAllowedHosts: false },
      },
    })
    expect(screen.queryByLabelText('Allowed hosts', { selector: 'input' })).toBeNull()
    expect(screen.queryByLabelText('Send the key as')).toBeNull()
    expect(screen.queryByRole('switch')).toBeNull()
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    await waitFor(() => expect(mocks.createKey).toHaveBeenCalled())
    const req = mocks.createKey.mock.calls[0]![0] as CreateApiKeyConnectionRequest
    expect(req.fields).toEqual({ api_key: KEY })
    expect(req.allowedHosts).toEqual([])
  })
})
