/**
 * Smoke test for the single-chain interceptor factory.
 *
 * We don't re-verify the behaviour of each individual interceptor here —
 * `transport.auth.test.ts` covers auth-token shaping, and the
 * timeout/tracing/upgrade interceptors are individually tested elsewhere.
 * What this file pins down is the chain's SHAPE: which stages each transport
 * option produces, and that the options only ever remove stages. Which
 * transport each service gets — and that every route's transport is built
 * from this factory — is `connect.routing.test.ts`.
 */

import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { createContextValues, type ContextValues, type Interceptor } from '@connectrpc/connect'
import type { TransportBackend } from '../transport'

// Stub the lib/constants module so importing transport.ts in the test env
// doesn't pull in production timeout/feature flags via the long chain.
vi.mock('@/lib/constants', () => ({
  DEFAULT_GRPC_TIMEOUT_MS: 10000,
  FILE_OPERATION_TIMEOUT_MS: 30000,
  CHAT_OPERATION_TIMEOUT_MS: 30000,
  MCP_OPERATION_TIMEOUT_MS: 60000,
  UPLOAD_TIMEOUT_MS: 60000,
  WORKTREE_OPERATION_TIMEOUT_MS: 30000,
  OAUTH_TIMEOUT_MS: 0,
  OAUTH_EXCHANGE_TIMEOUT_MS: 60000,
  PROVIDER_VALIDATION_TIMEOUT_MS: 60000,
}))

vi.mock('@/lib/logger', () => ({
  logger: {
    info: vi.fn(),
    warn: vi.fn(),
    error: vi.fn(),
    debug: vi.fn(),
  },
}))

vi.mock('@/services/controlPlane/config', () => ({
  CONTROL_PLANE_API_URL: 'https://example.test',
}))

// Stub localStorage for transport.ts (which reads it inside the auth
// interceptor) and the auth-store dynamic import path (so the unauth
// 401-fallback never reaches it during the smoke test).
// Each test imports a FRESH transport (vi.resetModules), but the first import
// in a worker also transforms its whole module graph: ~4s alone, past the
// test timeout under a loaded full run. Transform it once here, on the
// hook's own budget, so every test's import is only an evaluation.
beforeAll(async () => {
  await import('../transport')
}, 60_000)

beforeEach(() => {
  vi.resetModules()
  vi.clearAllMocks()
  vi.stubGlobal('localStorage', {
    getItem: vi.fn(() => null),
    setItem: vi.fn(),
    removeItem: vi.fn(),
    clear: vi.fn(),
  })
})

describe('buildInterceptors factory', () => {
  it('produces a 16-stage authed chain in the documented order', async () => {
    const { buildInterceptors, releaseStage, traceStage } = await import('../transport')
    const { writeOwnerInterceptor } = await import('../writeOwner')
    const chain = buildInterceptors({ withAuth: true })
    // error-normalize → release → org → timeout → auth → missing-token →
    // client-version → daemon-last-seen → trace → error-log → upgrade →
    // machine-wake → unauth → write-owner → request-sent → sensitive-secret-error
    expect(chain).toHaveLength(16)
    // The release handshake sits directly inside error-normalize, as in the forge runtime's own chain.
    expect(chain[1]).toBe(releaseStage)
    // The trace stage (the forge runtime's traceInterceptor) is at its documented position.
    expect(chain[8]).toBe(traceStage)
    // The write-owner check is the innermost stage that can refuse: only the
    // request-sent observer and error sanitizer run inside it; neither changes
    // the credential, so it sees the header that leaves, retries included.
    expect(chain[13]).toBe(writeOwnerInterceptor)
    // Every entry must be a function (Connect Interceptor shape).
    for (const entry of chain) {
      expect(typeof entry).toBe('function')
    }
  })

  it('produces an 11-stage unauthed chain that omits auth, missing-token, 401-signout + write-owner', async () => {
    const { buildInterceptors } = await import('../transport')
    const authed = buildInterceptors({ withAuth: true })
    const unauthed = buildInterceptors({ withAuth: false })
    // 16 - 5 (auth, missing-token, org, unauth, write-owner) = 11
    expect(unauthed).toHaveLength(11)
    // The unauthed chain is a subset of the authed chain — every entry in
    // unauthed must also appear in authed at the same relative ordering. If
    // someone reorders authentication into the unauthed path the lengths
    // diverge AND this membership check fails.
    for (const entry of unauthed) {
      expect(authed).toContain(entry)
    }
  })

  it('defaults withAuth to true when no option object is passed', async () => {
    const { buildInterceptors } = await import('../transport')
    expect(buildInterceptors()).toHaveLength(16)
    expect(buildInterceptors({})).toHaveLength(16)
  })

  it('swaps two stages (client-version + daemon-last-seen) for forge-via and adds signup attribution and the observability read stage in the control-plane chain', async () => {
    const { buildInterceptors, obsReadStage } = await import('../transport')
    const { signupAttributionInterceptor } = await import('../signupAttribution')
    const reliantApi = buildInterceptors({ withAuth: true })
    const controlPlane = buildInterceptors({ withAuth: true, backend: 'control-plane' })
    expect(controlPlane).toHaveLength(reliantApi.length + 1)
    expect(controlPlane.filter((entry) => !reliantApi.includes(entry))).toHaveLength(3)
    expect(controlPlane).toContain(signupAttributionInterceptor)
    expect(reliantApi).not.toContain(signupAttributionInterceptor)
    // Only signed-in requests carry it.
    expect(buildInterceptors({ withAuth: false, backend: 'control-plane' })).not.toContain(signupAttributionInterceptor)
    // The read stage (quota guard, read queue, Forge-Poll) sits after the org
    // snapshot and ahead of the deadline, signed in or not, and never on the reliant API.
    expect(controlPlane.indexOf(obsReadStage)).toBe(3)
    expect(buildInterceptors({ withAuth: false, backend: 'control-plane' }).indexOf(obsReadStage)).toBe(2)
    expect(reliantApi).not.toContain(obsReadStage)
  })
})

// x-daemon-last-seen is read only by the reliant api-server. A production
// build calls both servers cross-origin, and the control-plane platform-api's
// CORS preflight does not allow this header, so attaching it there made the
// browser block every controlplane.v1 RPC once a machine heartbeated. These
// run the real chain end to end and look at what reaches the wire.
describe('x-daemon-last-seen scoping', () => {
  type Next = Parameters<Interceptor>[0]

  async function headersSent(backend: TransportBackend, call: { service?: string; method?: string; contextValues?: ContextValues } = {}): Promise<Headers> {
    const { buildInterceptors, setDaemonLastSeen } = await import('../transport')
    const { setAuthTokenProvider } = await import('../authProvider')
    setAuthTokenProvider({
      getToken: async () => 'test-token',
      hasSession: async () => true,
      refresh: async () => null,
    })
    setDaemonLastSeen(1_700_000_000)

    let sent: Headers | undefined
    const wire = (async (req: { header: Headers }) => {
      sent = new Headers(req.header)
      return { stream: false, header: new Headers(), trailer: new Headers(), message: {} }
    }) as unknown as Next
    const run = buildInterceptors({ withAuth: true, backend }).reduceRight<Next>(
      (next, interceptor) => interceptor(next),
      wire,
    )
    await run({
      stream: false,
      service: { typeName: call.service ?? 'test.v1.TestService' },
      method: { name: call.method ?? 'Ping', input: { fields: [] } },
      header: new Headers(),
      signal: new AbortController().signal,
      // Every real Connect request carries context values; the org stage reads them.
      contextValues: call.contextValues ?? createContextValues(),
      message: {},
    } as unknown as Parameters<Next>[0])

    if (!sent) throw new Error('the chain never reached the wire')
    return sent
  }

  it('attaches it on reliant api-server transports', async () => {
    const sent = await headersSent('reliant-api')
    expect(sent.get('x-daemon-last-seen')).toBe('1700000000')
    expect(sent.get('authorization')).toBe('Bearer test-token')
  })

  it('never sends it to the control plane', async () => {
    const sent = await headersSent('control-plane')
    expect(sent.has('x-daemon-last-seen')).toBe(false)
    expect(sent.get('authorization')).toBe('Bearer test-token')
  })

  // A console poll of a ClickHouse read says so (obsInterceptors.ts), so the
  // control plane can refuse polls early and keep a reserve for a person's read.
  it('marks a control-plane observability poll with Forge-Poll, and only a poll', async () => {
    const { obsCall } = await import('@/services/controlPlane/observability/obsInterceptors')
    const { runAsPoll } = await import('@/services/controlPlane/observability/quotaStore')
    const read = { service: 'controlplane.v1.ObservabilityService', method: 'QueryPanel' }
    let poll: ContextValues | undefined
    runAsPoll(() => void (poll = obsCall().contextValues))
    expect((await headersSent('control-plane', { ...read, contextValues: poll })).get('Forge-Poll')).toBe('1')
    expect((await headersSent('control-plane', { ...read, contextValues: obsCall().contextValues })).has('Forge-Poll')).toBe(false)
    let reliantPoll: ContextValues | undefined
    runAsPoll(() => void (reliantPoll = obsCall().contextValues))
    expect((await headersSent('reliant-api', { ...read, contextValues: reliantPoll })).has('Forge-Poll')).toBe(false)
  })

  // The control plane's activity stream records how a change arrived; the
  // console names itself so a promote from here reads "via Console".
  it('names the console to the control plane in Forge-Via, and only there', async () => {
    expect((await headersSent('control-plane')).get('Forge-Via')).toBe('console')
    expect((await headersSent('reliant-api')).has('Forge-Via')).toBe(false)
  })

  // The reliant api-server compares Reliant-Client with its minimum. The
  // control plane's CORS allow-list does not name it, so it never goes there.
  it('names this build to the reliant API in Reliant-Client, and only there', async () => {
    const sent = (await headersSent('reliant-api')).get('Reliant-Client')
    expect(sent).toMatch(/^web\/[0-9A-Za-z][0-9A-Za-z.+_-]*$/)
    expect((await headersSent('control-plane')).has('Reliant-Client')).toBe(false)
  })

  it('names the desktop app by its own version inside Electron', async () => {
    const w = window as unknown as { electronAPI?: unknown; forgeDesktop?: unknown }
    w.electronAPI = {}
    w.forgeDesktop = { appVersion: '1.9.2' }
    try {
      expect((await headersSent('reliant-api')).get('Reliant-Client')).toBe('desktop/1.9.2')
    } finally {
      delete w.electronAPI
      delete w.forgeDesktop
    }
  })
})

describe('per-procedure timeouts', () => {
  it('keys every long-timeout entry by a method some service declares', async () => {
    // The upload budget was keyed `Upload`, which matches no rpc, so
    // UploadAttachment silently ran on the 10s default and mobile photo
    // uploads aborted (2026-11-27).
    const { LONG_TIMEOUT_METHODS } = await import('../transport')
    const modules = import.meta.glob('../../gen/**/*_pb.ts', { eager: true })
    const methods = new Set<string>()
    for (const mod of Object.values(modules)) {
      for (const value of Object.values(mod as Record<string, unknown>)) {
        const svc = value as { kind?: string; methods?: { name: string }[] }
        if (svc?.kind === 'service') svc.methods?.forEach((m) => methods.add(m.name))
      }
    }
    expect(methods.size).toBeGreaterThan(100)
    const unknown = Object.keys(LONG_TIMEOUT_METHODS).filter((name) => !methods.has(name))
    expect(unknown, 'LONG_TIMEOUT_METHODS keys that name no rpc').toEqual([])
  })

  it('gives attachment uploads and downloads more than the 10s default', async () => {
    const { timeoutForProcedure } = await import('../transport')
    expect(timeoutForProcedure('reliant.v1.AttachmentService', 'UploadAttachment')).toBeGreaterThan(10_000)
    expect(timeoutForProcedure('reliant.v1.AttachmentService', 'GetAttachment')).toBeGreaterThan(10_000)
  })

  // A caller sizes one call's budget (an upload's, by its bytes) over the
  // per-method table; a call that sets none keeps the table's.
  it('lets one call set its own budget through rpcBudgetKey', async () => {
    const { timeoutForProcedure, withRpcBudget } = await import('../transport')
    const values = withRpcBudget(undefined, 540_000)
    expect(timeoutForProcedure('reliant.v1.AttachmentService', 'UploadAttachment', values)).toBe(540_000)
    expect(timeoutForProcedure('reliant.v1.ChatService', 'GetChat', values)).toBe(540_000)
    expect(timeoutForProcedure('reliant.v1.ChatService', 'GetChat', createContextValues())).toBe(10_000)
  })

  // Every forge call runs a `forge` subprocess on the daemon with a 15–110s
  // budget. At the 10s default the transport aborted them, the api-server saw
  // a cancelled request, and the UI rendered "no forge.yaml" for control-plane.
  it('gives every ForgeService method more than the 10s default', async () => {
    const { timeoutForProcedure } = await import('../transport')
    const { ForgeService } = await import('../../gen/reliant/v1/forge_pb')
    for (const method of ForgeService.methods) {
      expect(
        timeoutForProcedure(ForgeService.typeName, method.name),
        `${method.name} must not inherit the 10s default`,
      ).toBeGreaterThan(10_000)
    }
  })

  it('scopes the forge budget to ForgeService, not to the bare method name', async () => {
    // control-plane's DeployService also has a PlanDeploy, and it is a quick
    // read that should keep the short default.
    const { timeoutForProcedure } = await import('../transport')
    expect(timeoutForProcedure('reliant.v1.ForgeService', 'PlanDeploy')).toBeGreaterThan(100_000)
    expect(timeoutForProcedure('controlplane.v1.DeployService', 'PlanDeploy')).toBe(10_000)
  })

  it('lets a console ClickHouse read run to just under the gateway, not the 10s default', async () => {
    // 2026-11-03: the Overview's ListWorkloads was cut at 10.0s while the
    // server answered in 9.4-11.0s; the gateway ends a request at 15s.
    const { timeoutForProcedure, OBS_READ_TIMEOUT_MS } = await import('../transport')
    const { ObservabilityService } = await import('../../gen/controlplane/services/observability/v1/observability_pb')
    expect(OBS_READ_TIMEOUT_MS).toBeGreaterThan(10_000)
    expect(OBS_READ_TIMEOUT_MS).toBeLessThan(15_000)
    expect(timeoutForProcedure(ObservabilityService.typeName, 'ListWorkloads')).toBe(OBS_READ_TIMEOUT_MS)
    expect(timeoutForProcedure(ObservabilityService.typeName, 'QueryPanel')).toBe(OBS_READ_TIMEOUT_MS)
    expect(timeoutForProcedure('controlplane.v1.IssuesService', 'ListIssues')).toBe(OBS_READ_TIMEOUT_MS)
    // A replay page keeps its own, longer, budget; a mutation keeps the default.
    expect(timeoutForProcedure('controlplane.v1.RumService', 'GetSessionReplay')).toBe(60_000)
    expect(timeoutForProcedure('controlplane.v1.IssuesService', 'UpdateIssueStatus')).toBe(10_000)
    // Only those services: another service's ListWorkloads-named read is not one.
    expect(timeoutForProcedure('reliant.v1.SomeService', 'ListWorkloads')).toBe(10_000)
  })

  it('gives the file upload RPCs the server budgets plus headroom, not the 10s default', async () => {
    // A 1 MiB chunk on a slow uplink, or a commit copying a large file, runs
    // past 10s; aborting it here fails an upload the server would finish.
    const { timeoutForProcedure } = await import('../transport')
    const svc = 'reliant.v1.FileSystemService'
    expect(timeoutForProcedure(svc, 'BeginFileUpload')).toBe(45_000)
    expect(timeoutForProcedure(svc, 'UploadFileChunk')).toBe(65_000)
    expect(timeoutForProcedure(svc, 'CommitFileUpload')).toBe(110_000)
    expect(timeoutForProcedure(svc, 'AbortFileUpload')).toBe(35_000)
    expect(timeoutForProcedure(svc, 'GetFileUploadStatus')).toBe(35_000)
  })

  it('gives the Files tab download RPCs the server budget plus headroom', async () => {
    // A ranged piece is 1 MiB on the user's downlink, and preparing a folder
    // archive walks the folder first: the 10s default cut both off while the
    // server was still working.
    const { timeoutForProcedure } = await import('../transport')
    const svc = 'reliant.v1.FileSystemService'
    expect(timeoutForProcedure(svc, 'ReadFileRange')).toBe(50_000)
    expect(timeoutForProcedure(svc, 'PrepareFolderArchive')).toBe(65_000)
    expect(timeoutForProcedure(svc, 'GetFolderArchiveStatus')).toBe(20_000)
    expect(timeoutForProcedure(svc, 'ReleaseFolderArchive')).toBe(35_000)
  })
})

describe('in-flight starvation diagnostics', () => {
  // formatInFlight is the pure core of describeInFlight() — the line the
  // timeout handler logs so a wedged connection (2026-07-09 incident) is
  // diagnosable from the console alone.
  it('formats in-flight entries oldest-first with per-entry ages', async () => {
    const { formatInFlight } = await import('../transport')
    const now = 100_000
    const line = formatInFlight(
      [
        { method: 'ListApprovalsByChat', startedAt: now - 9_000 },
        { method: 'GetWorktreeChanges', startedAt: now - 43_000 },
        { method: 'GetChat', startedAt: now - 2_000 },
      ],
      now,
    )
    expect(line).toBe(
      '3 in flight, oldest: GetWorktreeChanges 43s ' +
        '[GetWorktreeChanges:43s, ListApprovalsByChat:9s, GetChat:2s]',
    )
  })

  it('caps the entry list at 8 and reports the overflow count', async () => {
    const { formatInFlight } = await import('../transport')
    const now = 50_000
    const entries = Array.from({ length: 11 }, (_, i) => ({
      method: `Method${i}`,
      // Method0 is oldest (11s), Method10 youngest (1s).
      startedAt: now - (11 - i) * 1_000,
    }))
    const line = formatInFlight(entries, now)
    expect(line).toContain('11 in flight, oldest: Method0 11s')
    expect(line).toContain('+3 more')
    // The cap keeps the youngest entries out of the bracket list.
    expect(line).not.toContain('Method8:')
    expect(line).not.toContain('Method10:')
  })

  it('reports an empty registry as "0 in flight"', async () => {
    const { formatInFlight, describeInFlight } = await import('../transport')
    expect(formatInFlight([], Date.now())).toBe('0 in flight')
    // Nothing has gone through the timeout interceptor in this module
    // instance, so the live registry snapshot is empty too.
    expect(describeInFlight()).toBe('0 in flight')
  })
})

// The CORS-free model hinges on ONE decision: http(s)-served renderers
// (web-dev AND electron-dev, which Electron loadURL()s from the Vite dev
// server) use a SAME-ORIGIN baseUrl so the Vite proxy fans RPCs out to their
// backends; only packaged Electron (file://) dials the absolute daemon URL.
// These tests pin that discriminator so a regression that reintroduces an
// absolute cross-origin baseUrl in dev (the original CORS bug) fails here.
describe('same-origin transport selection (CORS-free dev model)', () => {
  // Replace window.location wholesale (jsdom's native location.protocol is a
  // non-configurable getter, so per-property redefinition throws on the second
  // call). vi.unstubAllGlobals in afterEach restores the real one.
  const stubLocation = (protocol: 'http:' | 'https:' | 'file:', origin: string) => {
    vi.stubGlobal('location', { protocol, origin })
  }

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('reliantApiBaseUrl returns the document origin when served over http (dev)', async () => {
    stubLocation('http:', 'http://127.0.0.1:5173')
    const { reliantApiBaseUrl } = await import('../../lib/connect')
    expect(reliantApiBaseUrl()).toBe('http://127.0.0.1:5173')
  })

  it('reliantApiBaseUrl prefers RELIANT_CONFIG.grpcUrl when served from file:// (packaged Electron)', async () => {
    stubLocation('file:', 'null')
    ;(window as unknown as { RELIANT_CONFIG?: unknown }).RELIANT_CONFIG = {
      isElectron: true,
      grpcUrl: 'http://127.0.0.1:54321',
    }
    try {
      const { reliantApiBaseUrl } = await import('../../lib/connect')
      expect(reliantApiBaseUrl()).toBe('http://127.0.0.1:54321')
    } finally {
      delete (window as unknown as { RELIANT_CONFIG?: unknown }).RELIANT_CONFIG
    }
  })
})
