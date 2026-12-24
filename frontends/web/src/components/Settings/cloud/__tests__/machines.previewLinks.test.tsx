import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

/**
 * Machine → Port Access: the URL beside each rule. A self-hosted machine's
 * works only through its preview tunnel, while the control plane returns a
 * template for one either way.
 */

const mocks = vi.hoisted(() => ({
  previewTunnelOpen: false,
  getDaemon: vi.fn(),
}))

vi.mock('@/components/Machines/AddMachineSheet', () => ({ AddMachineSheet: () => null }))
vi.mock('@/components/Machines/PairMachinePanel', () => ({ PairMachinePanel: () => null }))
vi.mock('@/lib/event-context', () => ({
  useEventBus: () => ({ emit: vi.fn(), on: vi.fn(() => () => {}) }),
}))
vi.mock('@/hooks/useDaemonStatus', () => ({
  useDaemonStatus: () => ({ daemons: [], activeDaemon: undefined, loading: false, refresh: vi.fn() }),
}))
vi.mock('@/services/controlPlane/capabilities', () => ({ capabilities: { cloudDaemons: true } }))
vi.mock('@tanstack/react-router', () => ({
  useSearch: () => ({ daemon: 'd-1' }),
  useNavigate: () => vi.fn(),
  useParams: () => ({}),
}))

import { MachinesSection } from '@/components/Settings/cloud/machines'
import { PortAccessMode } from '@/services/controlPlane/environments'
import { DaemonStatus } from '@/gen/reliant/v1/daemon_registry_pb'
import { setTransport } from '@/lib/connect'
import { cpDaemonHandlers } from '@/test/cpDaemonTransport'
import { daemonRegistryTransport } from '@/test/daemonRegistry'

beforeEach(() => {
  mocks.getDaemon.mockReset()
  mocks.getDaemon.mockResolvedValue({ daemon: { id: 'd-1' }, workspaceBaseDomain: 'https://{port}-d-1.workspaces.example.com' })
  setTransport(
    daemonRegistryTransport(
      {
        listDaemons: async () => ({
          daemons: [
            {
              daemonId: 'd-1',
              hostname: 'gpu-box',
              daemonType: 'self_hosted',
              status: DaemonStatus.ACTIVE,
              previewTunnelOpen: mocks.previewTunnelOpen,
            },
          ],
        }),
      },
      cpDaemonHandlers({
        getDaemon: (req: { daemonId: string }) => mocks.getDaemon(req.daemonId),
        listPortAccessRules: () => ({ rules: [{ port: 5173, accessMode: PortAccessMode.AUTHENTICATED }] }),
      }),
    ),
  )
})
afterEach(() => setTransport(null))

function renderSection() {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MachinesSection />
    </QueryClientProvider>,
  )
}

it("links a self-hosted machine's port while its preview tunnel is open", async () => {
  mocks.previewTunnelOpen = true
  renderSection()
  const link = await screen.findByRole('link', { name: /5173-d-1/ })
  expect(link).toHaveAttribute('href', 'https://5173-d-1.workspaces.example.com')
})

it('names no URL for a self-hosted machine with no preview tunnel', async () => {
  mocks.previewTunnelOpen = false
  renderSection()
  await screen.findByText('5173')
  expect(screen.queryByRole('link', { name: /5173-d-1/ })).toBeNull()
  expect(mocks.getDaemon).not.toHaveBeenCalled()
})
