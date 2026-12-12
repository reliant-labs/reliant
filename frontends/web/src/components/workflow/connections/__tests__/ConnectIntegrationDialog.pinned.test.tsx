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
    ['https://api.example.com', 'This entry: enter just the host name, without https://.'],
    ['api.example.com/v1', 'This entry: enter just the host name, without a path.'],
    ['api.example.com:8443', 'This entry: leave out the port'],
    ['*.example.com', "This entry: wildcards aren't allowed"],
    ['10.0.0.1', "This entry: IP addresses aren't allowed"],
  ])('refuses %s inline, keeps it in the field to fix, and never quotes it', async (entry, message) => {
    renderDialog()
    paste(entry)

    expect(hostError()).toHaveTextContent(message)
    expect(hostError()?.textContent).not.toContain(entry)
    expect(hostsInput()).toHaveValue(entry)
    expect(chips()).toEqual([])
  })

  it.each([
    ['[::1]', "IP addresses aren't allowed; use the API's host name. It was cleared from the field."],
    ['localhost', 'Enter a full host name, such as api.example.com. It was cleared from the field.'],
    ['shortkey123', 'It was cleared from the field.'],
  ])('clears a refused entry with no dot (%s): a short key has none either', async (entry, message) => {
    renderDialog()
    paste(entry)

    expect(hostError()).toHaveTextContent(message)
    expect(hostsInput()).toHaveValue('')
    expect(document.body.textContent).not.toContain(entry)
  })

  it('accepts real hosts that start like a key prefix', async () => {
    renderDialog()
    paste('pkg.go.dev sky.com skyscanner.net ghost.io rk.example.com')

    expect(chips()).toEqual(['pkg.go.dev', 'sky.com', 'skyscanner.net', 'ghost.io', 'rk.example.com'])
    expect(hostError()).toBeNull()
  })

  it('keeps the valid entries and points at the refused one left in the field', async () => {
    renderDialog()
    await addHost('api.example.com')
    paste('cdn.example.com api.example.com ftp://x.example.com')

    expect(chips()).toEqual(['api.example.com', 'cdn.example.com'])
    expect(hostsInput()).toHaveValue('ftp://x.example.com')
    expect(hostError()).toHaveTextContent('This entry: enter just the host name, without https://.')
  })

  it('numbers a refused entry among those left in the field, not counting chips or duplicates', async () => {
    renderDialog()
    await addHost('api.example.com')
    paste('api.example.com a.example.com/x b.example.com/y')

    expect(hostsInput()).toHaveValue('a.example.com/x b.example.com/y')
    expect(hostError()).toHaveTextContent('Entry 1 in the field: enter just the host name, without a path.')
  })

  it('pastes at the caret, not at the end', async () => {
    renderDialog()
    const input = hostsInput() as HTMLInputElement
    fireEvent.change(input, { target: { value: 'example.com' } })
    input.setSelectionRange(0, 0)
    paste('api.')

    expect(chips()).toEqual(['api.example.com'])
  })

  it('keeps hosts past the limit of 20 in the field, with the error', async () => {
    renderDialog()
    paste(Array.from({ length: 22 }, (_, i) => `h${i + 1}.example.com`).join(' '))

    expect(chips()).toHaveLength(20)
    expect(hostsInput()).toHaveValue('h21.example.com h22.example.com')
    expect(hostError()).toHaveTextContent('At most 20 hosts; the rest are left in the field.')
  })

  it('announces chips added and removed, and puts focus back in the field on removal', async () => {
    renderDialog()
    paste('api.example.com cdn.example.com')
    expect(screen.getByTestId('allowed-hosts-news')).toHaveTextContent('Added api.example.com, cdn.example.com. 2 of 20 hosts.')

    await userEvent.click(screen.getByRole('button', { name: 'Remove api.example.com' }))
    expect(screen.getByTestId('allowed-hosts-news')).toHaveTextContent('Removed api.example.com.')
    expect(hostsInput()).toHaveFocus()
    expect(chips()).toEqual(['cdn.example.com'])
  })

  it('clears a pasted key instead of showing it, and never echoes it', async () => {
    renderDialog()
    paste(KEY)

    expect(hostError()).toHaveTextContent('This looks like a key, not a host name, so it was cleared.')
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

    expect(await screen.findByText('No workflow can use this key until an admin grants it to that workflow.')).toBeInTheDocument()
    expect(document.body).not.toHaveTextContent('Access tab')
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

  it("shows the server's quoted-host refusal under the hosts field too", async () => {
    mocks.createKey.mockRejectedValue(new ConnectError('allowed host "github.io": a public suffix on its own is not allowed', Code.InvalidArgument))
    renderDialog()
    await addHost('github.io')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    await waitFor(() => expect(hostError()).toHaveTextContent('allowed host "github.io": a public suffix on its own is not allowed'))
  })

  it('shows a refusal that is not about the hosts as the form error, not under the field', async () => {
    mocks.createKey.mockRejectedValue(new ConnectError('the host service is unavailable', Code.Unavailable))
    renderDialog()
    await addHost('api.example.com')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    expect(await screen.findByText('the host service is unavailable')).toBeInTheDocument()
    expect(hostError()).toBeNull()
  })

  it('a failed agent-chat grant (not Unimplemented) keeps the connection and says why', async () => {
    mocks.setAttended.mockRejectedValue(new ConnectError('only an admin of Acme may change who can use it', Code.PermissionDenied))
    const { onConnected } = renderDialog({ owner: { orgId: 'org_1', orgName: 'Acme' } })
    await userEvent.click(screen.getByRole('switch', { name: "Members' agent chats may use it" }))
    await addHost('api.example.com')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    expect(
      await screen.findByText("The connection is saved, but agent chats weren't given it: only an admin of Acme may change who can use it"),
    ).toBeInTheDocument()
    expect(screen.queryByText("Acme members' agent chats may use it.")).toBeNull()
    expect(document.body).not.toHaveTextContent('Access tab')
    await userEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(onConnected).toHaveBeenCalledWith(expect.objectContaining({ id: 'conn_http' }))
  })

  it('says nothing about grants when the server did not make the key grants-only', async () => {
    mocks.createKey.mockImplementation(async (req: CreateApiKeyConnectionRequest) => {
      const saved = savedConnection(req)
      return { connection: { ...saved.connection, accessMode: ConnectionAccessMode.UNSPECIFIED } }
    })
    renderDialog()
    await addHost('api.example.com')
    await userEvent.type(screen.getByLabelText('API key'), KEY)
    await userEvent.click(screen.getByRole('button', { name: 'Save connection' }))

    expect(await screen.findByRole('status')).toHaveTextContent('Saved HTTP.')
    expect(document.body).not.toHaveTextContent('No workflow can use this key')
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
    expect(screen.getByText('No workflow can use this key until you grant it to that workflow.')).toBeInTheDocument()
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
    expect(screen.getByLabelText('Name')).toHaveValue('Attio (new hosts)')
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
