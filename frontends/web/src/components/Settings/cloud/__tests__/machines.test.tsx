import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'

/**
 * Resilient smoke tests for MachinesSection.
 *
 * The section uses real @tanstack/react-query hooks over the
 * `@/services/controlPlane/environments` data layer, so that whole service
 * module is mocked (enums + async fns). Data functions resolve to empty
 * collections, driving the deterministic empty states. `useSearch` (router)
 * and the cloud-capability gate are stubbed too.
 *
 * Assertions target STABLE structure: the PageHeader h1, the two tab buttons,
 * the empty state, and the capability-gated fallback — never marketing copy.
 *
 * The section also renders the shared PairMachinePanel (the same install and
 * pairing steps onboarding and the Add machine sheet show), stubbed below:
 * the point of the shared component is that this page never owns the copy.
 * Add machine opens the shared AddMachineSheet, also stubbed.
 */

const mocks = vi.hoisted(() => ({
  caps: { cloudDaemons: true },
  listDaemons: vi.fn(async () => ({ daemons: [] as unknown[] })),
  getComputeSubscription: vi.fn(async () => ({})),
  getComputeEligibility: vi.fn(async () => ({
    eligible: true,
    reason: 0,
    hasActiveSubscription: true,
    grantedSmallDaemonSecondsRemaining: 0,
    planName: 'Compute Small',
    allowedDaemonSizes: ['m'],
  })),
  navigate: vi.fn(),
  search: {} as Record<string, string>,
}))

vi.mock('@/lib/event-context', () => ({
  useEventBus: () => ({ emit: vi.fn(), on: vi.fn(() => () => {}) }),
}))

// The self-hosted panel polls the daemon registry; an empty, settled list
// keeps it on its instructions branch without any network.
vi.mock('@/hooks/useDaemonStatus', () => ({
  useDaemonStatus: () => ({
    daemons: [],
    activeDaemon: undefined,
    loading: false,
    refresh: vi.fn(),
  }),
}))

vi.mock('@/components/Machines/PairMachinePanel', () => ({
  PairMachinePanel: ({ mode }: { mode?: string }) => <div data-testid="pair-machine-panel" data-mode={mode} />,
}))
vi.mock('@/components/Machines/AddMachineSheet', () => ({
  AddMachineSheet: ({ open }: { open: boolean }) => (open ? <div role="dialog" aria-label="Add a machine" /> : null),
}))

vi.mock('@/services/controlPlane/capabilities', () => ({
  capabilities: mocks.caps,
}))

// useNavigate backs useGoToBilling, which the un-funded prompt routes through.
vi.mock('@tanstack/react-router', () => ({
  useSearch: () => mocks.search,
  useNavigate: () => mocks.navigate,
  useParams: () => ({}),
}))

// The real module exports proto enums at module scope that machines.tsx
// dereferences while building lookup tables — they MUST exist on the mock or
// the module fails to evaluate. Values are arbitrary-but-distinct.
vi.mock('@/services/controlPlane/environments', () => ({
  DaemonStatus: {
    UNSPECIFIED: 0,
    PENDING: 1,
    ACTIVE: 2,
    SUSPENDED: 3,
    FAILED: 4,
    DISCONNECTED: 5,
  },
  DaemonSize: { UNSPECIFIED: 0, SMALL: 1, MEDIUM: 2, LARGE: 3, XL: 4 },
  DaemonType: { UNSPECIFIED: 0, MANAGED: 1, EXTERNAL: 2 },
  PortAccessMode: { UNSPECIFIED: 0, PUBLIC: 1, AUTHENTICATED: 2, TOKEN: 3 },
  describeError: (_e: unknown, fallback = 'error') => fallback,
  // machines.tsx calls this at module scope to build its query-key table,
  // so it must exist on the mock or the module fails to evaluate.
  listDaemons: mocks.listDaemons,
  getComputeSubscription: mocks.getComputeSubscription,
  createEnvironment: vi.fn(),
  suspendDaemon: vi.fn(),
  resumeEnvironment: vi.fn(),
  setPortAccess: vi.fn(),
  removePortAccess: vi.fn(),
}))

import { MachinesSection, daemonDisplayName } from '@/components/Settings/cloud/machines'
import { DaemonLifecyclePhase, DaemonStatus } from '@/gen/reliant/v1/daemon_registry_pb'
import { DaemonUpgradeState, MachineHealthState } from '@/gen/reliant/v1/tools_daemon_pb'
import { useWelcomeOnScreen } from '@/components/Onboarding/welcomeOnScreen'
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

// The daemon list is read through connectClient(DaemonRegistryService).
beforeEach(() => setTransport(daemonRegistryTransport({ listDaemons: () => mocks.listDaemons() }, cpDaemon(), eligibilityHandlers(() => mocks.getComputeEligibility()))))
afterEach(() => setTransport(null))

function renderSection() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <MachinesSection />
    </QueryClientProvider>,
  )
}

describe('MachinesSection', () => {
  beforeEach(() => {
    mocks.caps.cloudDaemons = true
    vi.clearAllMocks()
    mocks.search = {}
    mocks.listDaemons.mockResolvedValue({ daemons: [] })
    mocks.getComputeSubscription.mockResolvedValue({})
    mocks.getComputeEligibility.mockResolvedValue({
      eligible: true,
      reason: 0,
      hasActiveSubscription: true,
      grantedSmallDaemonSecondsRemaining: 0,
      planName: 'Compute Small',
      allowedDaemonSizes: ['m'],
    })
  })

  it('renders the header, then the empty machines state', async () => {
    renderSection()

    expect(
      screen.getByRole('heading', { level: 1, name: /agent sandboxes/i }),
    ).toBeInTheDocument()

    // With no machine, connecting their own computer leads and the cloud follows.
    const own = await screen.findByRole('heading', { name: /run reliant on your own computer/i })
    const cloud = await screen.findByRole('heading', { level: 3, name: /or use a cloud sandbox/i })
    expect(own.compareDocumentPosition(cloud) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // It waits for the computer being set up, and there is nothing to filter.
    expect(screen.getByTestId('pair-machine-panel')).toHaveAttribute('data-mode', 'add')
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
    // The Setup Guide keeps to its pill, off the steps.
    expect(useWelcomeOnScreen.getState().onScreen).toBe(true)
  })

  // Without a control plane the section is NOT a dead end: registered
  // machines (and the app access granted to them, which is reliant's, not
  // control-plane's) still exist. It lists them, and offers nothing that
  // would need the control plane to answer.
  it('renders a registry-only list when cloud daemons are unavailable', async () => {
    mocks.caps.cloudDaemons = false
    renderSection()

    expect(
      screen.getByRole('heading', { level: 1, name: /agent sandboxes/i }),
    ).toBeInTheDocument()
    expect(await screen.findByTestId('pair-machine-panel')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /cloud sandbox/i })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /add sandbox/i })).not.toBeInTheDocument()
    expect(mocks.getComputeEligibility).not.toHaveBeenCalled()
    expect(mocks.getComputeSubscription).not.toHaveBeenCalled()
  })

  // The self-hosted setup instructions are the SHARED onboarding panel, and
  // they must appear in BOTH states: with a control plane (adding another
  // machine) and without one (self-hosting is the only path that still works).
  it('renders the shared self-hosted setup instructions', async () => {
    mocks.listDaemons.mockResolvedValue({
      daemons: [{ daemonId: 'd1', hostname: 'laptop', daemonType: 'external', status: DaemonStatus.ACTIVE }],
    })
    renderSection()
    await waitFor(() => expect(useWelcomeOnScreen.getState().onScreen).toBe(false))

    expect(
      await screen.findByRole('heading', {
        name: /run reliant on your own computer/i,
      }),
    ).toBeInTheDocument()
    // Rendered by the shared panel, in reference mode, not by this page.
    expect(screen.getByTestId('pair-machine-panel')).toHaveAttribute('data-mode', 'reference')
  })

  // One Add machine, always offered with a control plane: the sheet shows
  // which sizes the plan runs and takes payment in place for the rest, so
  // an unfunded account is not sent off to billing to start.
  it('opens the shared Add machine sheet, funded or not', async () => {
    mocks.getComputeEligibility.mockResolvedValue({
      eligible: false,
      reason: 1,
      hasActiveSubscription: false,
      grantedSmallDaemonSecondsRemaining: 0,
      planName: '',
      allowedDaemonSizes: [],
    })
    renderSection()
    const [add] = await screen.findAllByRole('button', { name: /add sandbox/i })
    fireEvent.click(add!)
    expect(screen.getByRole('dialog', { name: 'Add a machine' })).toBeInTheDocument()
    expect(mocks.navigate).not.toHaveBeenCalled()
  })

  it('still renders the self-hosted setup instructions without a control plane', async () => {
    mocks.caps.cloudDaemons = false
    renderSection()

    expect(
      await screen.findByRole('heading', {
        name: /run reliant on your own computer/i,
      }),
    ).toBeInTheDocument()
  })

  describe('managed vs self-hosted grouping', () => {
    // Registry rows: daemon_type is the string the daemon registered with, and
    // size is the lifecycle mirror's tier name. The table's spec column is
    // derived from size (the per-machine resource requests are control-plane
    // spec and are not on the one list).
    // A managed machine's hostname is its pod's ("ws-" + its workspace id
    // "ws-dd67e516"); what the user named it arrives as `name`.
    const managedDaemon = {
      daemonId: 'dd67e516-d02c-49d0-8210-8749022aba61',
      name: 'onboarding-daemon',
      hostname: 'ws-ws-dd67e516',
      daemonType: 'managed',
      status: DaemonStatus.ACTIVE,
      platform: '',
      size: 'l',
    }
    const externalDaemon = {
      daemonId: '2a76a273-f04d-4a8a-8391-864ad4e018f1',
      // UUID fallback name, as seen in prod.
      hostname: '2a76a273-f04d-4a8a-8391-864ad4e018f1',
      daemonType: 'self_hosted',
      status: DaemonStatus.ACTIVE,
      platform: 'darwin',
      // A self-hosted machine genuinely has no size. control-plane's row
      // carried an invented 'l' placeholder to satisfy a NOT NULL column;
      // the registry reports the truth, and nothing renders.
      size: '',
    }

    it('renders managed and self-hosted machines in separate groups', async () => {
      mocks.listDaemons.mockResolvedValue({ daemons: [managedDaemon, externalDaemon] })
      renderSection()

      expect(await screen.findByText('Cloud sandboxes')).toBeInTheDocument()
      expect(screen.getByText('Self-hosted sandboxes')).toBeInTheDocument()

      // Managed row keeps its real name.
      expect(screen.getByText('onboarding-daemon')).toBeInTheDocument()
      // External row gets the readable fallback, not the raw UUID.
      expect(screen.queryByText('2a76a273-f04d-4a8a-8391-864ad4e018f1')).not.toBeInTheDocument()
      expect(screen.getByText(/self-hosted machine \(2a76a273\)/i)).toBeInTheDocument()
    })

    it('shows no size/resources column and no Suspend control for self-hosted machines', async () => {
      mocks.listDaemons.mockResolvedValue({ daemons: [managedDaemon, externalDaemon] })
      renderSection()

      await screen.findByText('Self-hosted sandboxes')

      // Managed table still has a Resources column and a Suspend action.
      expect(screen.getByRole('columnheader', { name: /resources/i })).toBeInTheDocument()
      expect(screen.getByRole('button', { name: /suspend/i })).toBeInTheDocument()

      // Self-hosted table shows Platform instead, and only ONE Resources
      // column exists in the document (the managed table's) — the
      // self-hosted table does not add a second one.
      expect(screen.getByRole('columnheader', { name: /platform/i })).toBeInTheDocument()
      expect(screen.getAllByRole('columnheader', { name: /^resources$/i })).toHaveLength(1)
      expect(screen.getByText('darwin')).toBeInTheDocument()
      expect(screen.getByRole('button', { name: /remove/i })).toBeInTheDocument()
      // Suspend appears exactly once — on the managed row, not the self-hosted one.
      expect(screen.getAllByRole('button', { name: /suspend/i })).toHaveLength(1)
    })

    // MACHINE_LIST_BUGS_2026-10-07: the owner named a new machine "default"
    // and the list showed "ws-ws-2aab1465" — the pod hostname, with the
    // workspace id's own "ws-" prefix doubled — or nothing at all while it was
    // provisioning. A provisioning machine is listed, under its name.
    it('lists a provisioning machine under the name its owner gave it, never its pod hostname', async () => {
      mocks.listDaemons.mockResolvedValue({
        daemons: [
          {
            daemonId: '2aab1465-f76b-4d95-b61b-480d9ba070e6',
            name: 'default',
            hostname: 'ws-ws-2aab1465',
            daemonType: 'managed',
            status: DaemonStatus.PENDING,
            lifecyclePhase: DaemonLifecyclePhase.PROVISIONING,
            platform: '',
            size: 'm',
          },
        ],
      })
      renderSection()

      expect(await screen.findByText('default')).toBeInTheDocument()
      expect(screen.queryByText(/ws-ws-/)).not.toBeInTheDocument()
    })

    // reliant#1919: a machine whose process table was full stayed connected
    // and listed as Active for 24 minutes while every command on it failed.
    // Its daemon now reports it degraded, and the list says so, with why.
    it('marks a connected machine that cannot start processes as degraded, with the reason', async () => {
      const reason = 'This machine cannot start new processes: its process table is full.'
      mocks.listDaemons.mockResolvedValue({
        daemons: [
          { ...managedDaemon, health: { state: MachineHealthState.DEGRADED, code: 'process_table_full', reason } },
          { ...externalDaemon, health: { state: MachineHealthState.OK } },
        ],
      })
      renderSection()

      expect(await screen.findByText('Degraded')).toBeInTheDocument()
      expect(screen.getByTestId('machine-degraded-reason')).toHaveTextContent(reason)
      // Only the degraded machine: the healthy one keeps its status.
      expect(screen.getAllByTestId('machine-degraded-reason')).toHaveLength(1)
    })

    // ovh-build-1, 2026-12-10: a machine draining for its owner's restart
    // stayed listed as Active while every chat's tool calls waited on it.
    it('marks a connected machine that is draining for a restart as restarting, with when it is back', async () => {
      mocks.listDaemons.mockResolvedValue({
        daemons: [
          {
            ...externalDaemon,
            upgrade: { state: DaemonUpgradeState.UPDATING, deadlineUnixMs: BigInt(Date.now() + 7 * 60_000) },
          },
          managedDaemon,
        ],
      })
      renderSection()

      expect(await screen.findByText('Restarting')).toBeInTheDocument()
      expect(screen.getByTestId('machine-restart-detail')).toHaveTextContent(/back by .+ at the latest/)
      expect(screen.getAllByTestId('machine-restart-detail')).toHaveLength(1)
    })

    it('omits an empty group instead of rendering an empty table', async () => {
      mocks.listDaemons.mockResolvedValue({ daemons: [managedDaemon] })
      renderSection()

      expect(await screen.findByText('Cloud sandboxes')).toBeInTheDocument()
      expect(screen.queryByText('Self-hosted sandboxes')).not.toBeInTheDocument()
    })

    // The open machine is the URL, so Back, refresh and links work: opening
    // one navigates rather than flipping local state.
    it('opens a machine by navigating to its own URL', async () => {
      mocks.listDaemons.mockResolvedValue({ daemons: [managedDaemon] })
      renderSection()

      fireEvent.click(await screen.findByText('onboarding-daemon'))
      expect(mocks.navigate).toHaveBeenCalledWith({
        to: `/settings/machines/${managedDaemon.daemonId}`,
      })
    })

    it.each([managedDaemon, { ...externalDaemon, name: 'My laptop' }])(
      'reserves vertical clearance for the default badge and build in a $daemonType row',
      async (daemon) => {
        mocks.listDaemons.mockResolvedValue({
          daemons: [{ ...daemon, isDefault: true, version: 'v1.2.3' }],
        })
        renderSection()

        const badge = await screen.findByText('Default')
        const nameLine = badge.parentElement!
        // A real flex line centers badge and name without inline baseline lift.
        expect(nameLine).toHaveClass('flex', 'items-center')
        expect(nameLine).toHaveTextContent(daemon.name!)
        // DataTable provides only a minimum height. Both lines need padding;
        // centering alone still leaves a two-line name against the row border.
        expect(nameLine.parentElement).toHaveClass('block', 'py-2')
        expect(screen.getByText('v1.2.3').parentElement).toBe(nameLine.parentElement)
        expect(screen.getByText('v1.2.3')).toHaveClass('block')
      },
    )

    it('names the icon-only delete button', async () => {
      mocks.listDaemons.mockResolvedValue({ daemons: [managedDaemon] })
      renderSection()

      expect(await screen.findByRole('button', { name: 'Delete onboarding-daemon' })).toBeInTheDocument()
    })
  })

  it('explains where Connectors went when redirected from the retired page', async () => {
    mocks.search = { from: 'connectors' }
    renderSection()

    expect(await screen.findByRole('status')).toHaveTextContent(/Connectors moved here/)
  })

  // The registry row has ONE name field — hostname — where control-plane's had
  // a separate display `name` that fell back to it. So these cases collapse:
  // there is no "name is a bare UUID, fall back to hostname" anymore, because
  // the UUID and the hostname were never two different fields here. What still
  // matters is that a UUID-shaped or absent name never reaches the user as-is.
  describe('daemonDisplayName', () => {
    it('keeps a real, human-chosen name as-is', () => {
      expect(
        daemonDisplayName({
          daemonId: 'dd67e516-d02c-49d0-8210-8749022aba61',
          hostname: 'onboarding-daemon',
        }),
      ).toBe('onboarding-daemon')
    })

    it('falls back to a short id label when the name is a bare UUID', () => {
      // control-plane's daemon_event_consumer writes the UUID as the name when
      // a self-hosted daemon registers without one.
      expect(
        daemonDisplayName({
          daemonId: '2a76a273-f04d-4a8a-8391-864ad4e018f1',
          hostname: '2a76a273-f04d-4a8a-8391-864ad4e018f1',
        }),
      ).toBe('Self-hosted machine (2a76a273)')
    })

    it('falls back when the name equals the id but is not UUID-shaped', () => {
      expect(daemonDisplayName({ daemonId: 'abc123', hostname: 'abc123' })).toBe(
        'Self-hosted machine (abc123)',
      )
    })

    it('falls back when the name is empty', () => {
      expect(daemonDisplayName({ daemonId: 'abc123', hostname: '' })).toBe(
        'Self-hosted machine (abc123)',
      )
    })
  })
})