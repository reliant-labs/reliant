// Copyright (c) 2026 Reliant Labs
import { render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'

const mocks = vi.hoisted(() => ({
  listDaemons: vi.fn(async () => ({ daemons: [] as unknown[] })),
}))

vi.mock('@/components/Machines/AddMachineSheet', () => ({ AddMachineSheet: () => null }))
vi.mock('@/components/Machines/PairMachinePanel', () => ({ PairMachinePanel: () => null }))
vi.mock('@/hooks/useCloudBillingQueries', () => ({
  useComputeUsage: () => ({ data: undefined }),
  usePlans: () => ({ data: { plans: [] }, isLoading: false }),
}))
vi.mock('@/lib/event-context', () => ({
  useEventBus: () => ({ emit: vi.fn(), on: vi.fn(() => () => {}) }),
}))
vi.mock('@/hooks/useDaemonStatus', () => ({
  useDaemonStatus: () => ({ daemons: [], activeDaemon: undefined, loading: false, refresh: vi.fn() }),
}))
vi.mock('@/services/controlPlane/capabilities', () => ({
  capabilities: { cloudDaemons: true },
}))
vi.mock('@tanstack/react-router', () => ({
  useSearch: () => ({}),
  useParams: () => ({}),
  useNavigate: () => vi.fn(),
}))
vi.mock('@/services/controlPlane/environments', () => ({
  DaemonSize: { DAEMON_SIZE_UNSPECIFIED: 0, DAEMON_SIZE_SMALL: 1, DAEMON_SIZE_MEDIUM: 2, DAEMON_SIZE_LARGE: 3, DAEMON_SIZE_XL: 4 },
  PortAccessMode: { UNSPECIFIED: 0, PUBLIC: 1, AUTHENTICATED: 2, TOKEN: 3 },
  describeError: (e: unknown, fallback = 'error') => (e instanceof Error && e.message ? e.message : fallback),
  getComputeSubscription: vi.fn(async () => ({})),
  createEnvironment: vi.fn(),
  suspendDaemon: vi.fn(),
  resumeEnvironment: vi.fn(),
  setPortAccess: vi.fn(),
  removePortAccess: vi.fn(),
}))
import { MachinesSection } from '@/components/Settings/cloud/machines'
import { DaemonStatus } from '@/gen/reliant/v1/daemon_registry_pb'
import { setTransport } from '@/lib/connect'
import { cpDaemonHandlers } from '@/test/cpDaemonTransport'
import { daemonRegistryTransport } from '@/test/daemonRegistry'
import { eligibilityHandlers } from '@/test/billingTransport'

// Control-plane DaemonService answers at the transport: Settings › Machines
// reads GetDaemon and the port rules through the generated hooks.
const cpDaemon = () =>
  cpDaemonHandlers({
    getDaemon: () => ({}),
    listPortAccessRules: () => ({ rules: [] }),
  })

beforeEach(() =>
  setTransport(
    daemonRegistryTransport({
      listDaemons: () => mocks.listDaemons(),
    }, cpDaemon(), eligibilityHandlers(() => ({
    eligible: true, reason: 0, hasActiveSubscription: true,
    grantedSmallDaemonSecondsRemaining: 0, planName: 'Compute Small', allowedDaemonSizes: ['small'],
  }))),
  ),
)
afterEach(() => setTransport(null))

const machine = (name: string, daemonType = 'managed') => ({
  daemonId: `id-${name}`,
  name,
  hostname: `ws-ws-${name}`,
  daemonType,
  status: DaemonStatus.ACTIVE,
  size: 'small',
})

function renderSection() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <MachinesSection />
    </QueryClientProvider>,
  )
}

describe('MachinesSection — outdated machines', () => {
  beforeEach(() => vi.clearAllMocks())

  it('says which machine runs an outdated Reliant, against the latest release the server names', async () => {
    mocks.listDaemons.mockResolvedValue({
      daemons: [
        {
          ...machine('hannahs-mac', 'self_hosted'),
          platform: 'darwin',
          version: '1.9.0',
          latestVersion: '1.52.2',
          updateAvailable: true,
        },
        { ...machine('current-box', 'self_hosted'), platform: 'linux', version: '1.52.2', latestVersion: '1.52.2' },
      ],
    })
    renderSection()

    const outdated = await screen.findByText('Outdated: v1.9.0, latest v1.52.2')
    const row = outdated.closest('tr')!
    expect(within(row).getByText('hannahs-mac')).toBeInTheDocument()
    expect(within(row).getByText('Update available')).toBeInTheDocument()

    const current = screen.getByText('current-box').closest('tr')!
    expect(within(current).getByText('1.52.2')).toBeInTheDocument()
    expect(within(current).queryByText('Update available')).toBeNull()
    expect(screen.getAllByText('Update available')).toHaveLength(1)
  })
})
