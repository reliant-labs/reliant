/**
 * 401 → sign-out discrimination.
 *
 * THE BUG THIS CLOSES (2026-08-26, packaged desktop): a user stepping through
 * the onboarding tour was dropped to the login screen mid-tour. The log line
 * was
 *
 *   401 with active session — token rejected by backend; signing out
 *     { method: 'GetDefaultPreset',
 *       message: '[unauthenticated] missing authorization token' }
 *
 * "missing" is not "invalid". The server's auth interceptor
 * (internal/grpc/interceptors/auth.go:182) emits exactly that string ONLY on
 * the empty-Authorization-header branch; a token that is expired or malformed
 * takes a different branch and reports "invalid or expired token". So the
 * request that triggered the sign-out carried no credential at all, and the
 * handler destroyed a session that the backend had never rejected.
 *
 * That tokenless window is real and transient. Measured in the same log at
 * 16:10:45–52: three ListDaemons went out with no token while the session was
 * live and 25 seconds BEFORE any sign-out — `getToken()` resolved null while
 * `hasSession()` still answered true.
 *
 * The contract pinned here has two halves, and both matter:
 *   - a 401 on a request that presented NO token must not sign out;
 *   - a 401 on a request that DID present one still must.
 */
import { beforeAll, beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { ConnectError, Code, createContextValues } from '@connectrpc/connect'

const mocks = vi.hoisted(() => ({
  getToken: vi.fn(),
  hasSession: vi.fn(),
  refresh: vi.fn(),
  isApiKey: vi.fn(() => false),
  probe: vi.fn(async (): Promise<'live' | 'rejected' | 'unknown'> => 'rejected'),
  signOut: vi.fn(async () => undefined),
  logger: {
    info: vi.fn(),
    warn: vi.fn(),
    error: vi.fn(),
    debug: vi.fn(),
  },
}))

vi.mock('@/lib/logger', () => ({ logger: mocks.logger }))

vi.mock('@/api/authProvider', () => ({
  getAuthTokenProvider: () => ({
    getToken: mocks.getToken,
    hasSession: mocks.hasSession,
    refresh: mocks.refresh,
    isApiKey: mocks.isApiKey,
  }),
}))

vi.mock('@/store/authStore', () => ({
  useAuthStore: { getState: () => ({ signOut: mocks.signOut }) },
}))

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

// The exact wire message the Go auth interceptor returns for an absent header.
const MISSING = '[unauthenticated] missing authorization token'
// ...and the one it returns for a credential it actually looked at.
const REJECTED = '[unauthenticated] invalid or expired token'

function buildRequest(headers: Record<string, string> = {}) {
  return {
    stream: false as const,
    method: { name: 'GetDefaultPreset' },
    service: { typeName: 'reliant.v1.PresetService' },
    header: new Headers(headers),
    signal: new AbortController().signal,
    contextValues: createContextValues(),
  }
}

/** The 401-signout interceptor is the last stage of the authed chain. */
/**
 * The interceptor, typed for these tests: a request here is the handful of
 * fields the interceptor reads, and a `next` answers with whatever the test
 * asserts on — neither is a whole Connect request or response.
 */
type LooseInterceptor = (next: (req: any) => Promise<unknown>) => (req: unknown) => Promise<unknown>

async function loadUnauthInterceptor(): Promise<LooseInterceptor> {
  const { buildInterceptors, setCredentialProbeForTests } = await import('../transport')
  setCredentialProbeForTests(mocks.probe)
  const chain = buildInterceptors({ withAuth: true })
  // unauthInterceptor sits just outside writeOwnerInterceptor; that, the
  // request-sent observer and the sensitive-secret error sanitizer run inside it.
  return chain[chain.length - 4] as unknown as LooseInterceptor
}

// The first import of transport.ts transforms its whole module graph, ~1s on
// an idle machine and over 5s on a loaded CI runner. Paid inside a test body,
// that cost timed out whichever test ran first (merge queue, 2026-11-18). Paid
// here, under the hook timeout, every test only re-evaluates cached modules
// after vi.resetModules().
beforeAll(async () => {
  await import('../transport')
})

describe('unauthInterceptor — 401 sign-out discrimination', () => {
  beforeEach(() => {
    vi.resetModules()
    vi.clearAllMocks()
    // A believed-active session: this is the state in which the old handler
    // signed the user out regardless of what was actually sent.
    mocks.hasSession.mockResolvedValue(true)
    mocks.getToken.mockResolvedValue(null)
    // By default the session cannot be refreshed, so a rejected token signs
    // the user out — the behaviour the tests above this change pinned.
    mocks.refresh.mockResolvedValue(null)
    mocks.isApiKey.mockReturnValue(false)
    vi.stubGlobal('location', {
      pathname: '/',
      href: '/',
    })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('keeps the session on a 401 for a request that presented no token', async () => {
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest() // no Authorization header — the reported bug
    const next = vi.fn(async () => {
      throw new ConnectError(MISSING, Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  it('DOES sign out on a 401 for a request that presented a token', async () => {
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest({ Authorization: 'Bearer real-token' })
    const next = vi.fn(async () => {
      throw new ConnectError(REJECTED, Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(mocks.signOut).toHaveBeenCalledTimes(1)
  })

  it('retries a tokenless request once when the provider resolves a token', async () => {
    // This is the transient race from the log: the attach missed, but by the
    // time the 401 comes back the provider can answer.
    mocks.getToken.mockResolvedValue('recovered-token')
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest()

    const next = vi
      .fn()
      .mockImplementationOnce(async () => {
        throw new ConnectError(MISSING, Code.Unauthenticated)
      })
      .mockImplementationOnce(async (passed: { header: Headers }) => ({
        ok: true,
        sent: passed.header.get('Authorization'),
      }))

    const result = await interceptor(next)(req)

    expect(next).toHaveBeenCalledTimes(2)
    expect((result as { sent: string }).sent).toBe('Bearer recovered-token')
    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  it('signs out when the RETRY presents a token and is still rejected', async () => {
    // A genuinely dead credential must not be rescued by the retry path.
    mocks.getToken.mockResolvedValue('stale-token')
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest()

    const next = vi.fn(async () => {
      throw new ConnectError(MISSING, Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(next).toHaveBeenCalledTimes(2)
    expect(mocks.signOut).toHaveBeenCalledTimes(1)
  })

  // #1831: an API key (an agent's CLI login, a self-host key) cannot be
  // refreshed, so a 401 used to sign it out — including the 401 a person-only
  // RPC returns for a valid key, which every page that asks who "me" is, and
  // Settings › Billing, triggered. Whether the KEY was rejected is now asked
  // of the api-server (the probe), never read off the failing RPC's message.
  it('keeps an API key session when a person-only RPC refuses a key the api-server still accepts', async () => {
    mocks.isApiKey.mockReturnValue(true)
    mocks.probe.mockResolvedValue('live')
    const interceptor = await loadUnauthInterceptor()
    for (const message of ['no user ID in context', 'a signed-in person is required', 'some wording no client has seen']) {
      const req = buildRequest({ Authorization: `Bearer rlat_key_${message.length}` })
      const next = vi.fn(async () => {
        throw new ConnectError(message, Code.Unauthenticated)
      })

      // The page still gets the refusal, to show it.
      await expect(interceptor(next)(req)).rejects.toThrow(message)
    }

    expect(mocks.signOut).not.toHaveBeenCalled()
    expect(mocks.refresh).toHaveBeenCalled()
  })

  // Settings › Billing on an API key: control-plane's billing refuses it with
  // exactly this 401, which the old allowlist of wordings did not know, so the
  // page signed the key out.
  it('keeps an API key on Settings › Billing (control-plane: "a signed-in person is required")', async () => {
    mocks.isApiKey.mockReturnValue(true)
    mocks.probe.mockResolvedValue('live')
    const interceptor = await loadUnauthInterceptor()
    const req = {
      ...buildRequest({ Authorization: 'Bearer rlat_key' }),
      method: { name: 'GetCurrentUserComputeSubscription' },
      service: { typeName: 'controlplane.v1.BillingService' },
    }
    const next = vi.fn(async () => {
      throw new ConnectError('[unauthenticated] a signed-in person is required', Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow('a signed-in person is required')

    expect(mocks.probe).toHaveBeenCalledTimes(1)
    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  it('signs an API key out when the api-server rejects the key itself', async () => {
    mocks.isApiKey.mockReturnValue(true)
    mocks.probe.mockResolvedValue('rejected')
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest({ Authorization: 'Bearer rlat_revoked' })
    const next = vi.fn(async () => {
      throw new ConnectError(REJECTED, Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(mocks.probe).toHaveBeenCalledTimes(1)
    expect(mocks.signOut).toHaveBeenCalledTimes(1)
  })

  // Whatever the failing RPC said, a key the api-server rejects is signed out:
  // the message never keeps a dead key.
  it('signs an API key out on a person-only wording when the key is in fact dead', async () => {
    mocks.isApiKey.mockReturnValue(true)
    mocks.probe.mockResolvedValue('rejected')
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest({ Authorization: 'Bearer rlat_revoked' })
    const next = vi.fn(async () => {
      throw new ConnectError('no user ID in context', Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(mocks.signOut).toHaveBeenCalledTimes(1)
  })

  // No verdict (offline, the api-server or its token store down) is no reason
  // to sign anyone out: the next 401 asks again.
  it('keeps an API key when the api-server cannot say whether it accepts it', async () => {
    mocks.isApiKey.mockReturnValue(true)
    mocks.probe.mockResolvedValue('unknown')
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest({ Authorization: 'Bearer rlat_key' })
    const next = vi.fn(async () => {
      throw new ConnectError(REJECTED, Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  // The probe's own request goes through this same chain: its 401 is the
  // verdict, so it must not start (or join, and so wait on) a recovery.
  it('passes the probe\'s own 401 straight back to it', async () => {
    mocks.isApiKey.mockReturnValue(true)
    const interceptor = await loadUnauthInterceptor()
    const { credentialProbeContextForTests } = await import('../transport')
    const req = { ...buildRequest({ Authorization: 'Bearer rlat_revoked' }), contextValues: credentialProbeContextForTests() }
    const next = vi.fn(async () => {
      throw new ConnectError(REJECTED, Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(mocks.probe).not.toHaveBeenCalled()
    expect(mocks.refresh).not.toHaveBeenCalled()
    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  // A scope refusal is PermissionDenied, never a 401 (the api-server's one
  // admission check, procedure_scopes.go): the page shows it, and nothing
  // about the session changes.
  it('never signs out on a scope refusal', async () => {
    mocks.isApiKey.mockReturnValue(true)
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest({ Authorization: 'Bearer rlat_narrow' })
    const next = vi.fn(async () => {
      throw new ConnectError('this credential lacks the reliant:api scope', Code.PermissionDenied)
    })

    await expect(interceptor(next)(req)).rejects.toThrow('lacks the reliant:api scope')

    expect(mocks.probe).not.toHaveBeenCalled()
    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  it('reads the probe\'s answer as a verdict on the credential', async () => {
    const { verdictOf } = await import('../transport')
    expect(verdictOf(new ConnectError(REJECTED, Code.Unauthenticated))).toBe('rejected')
    for (const code of [Code.PermissionDenied, Code.NotFound, Code.FailedPrecondition, Code.InvalidArgument]) {
      // Past authentication: the key was accepted.
      expect(verdictOf(new ConnectError('x', code)), Code[code]).toBe('live')
    }
    for (const code of [Code.Unavailable, Code.DeadlineExceeded, Code.Canceled, Code.Unknown, Code.Internal]) {
      expect(verdictOf(new ConnectError('x', code)), Code[code]).toBe('unknown')
    }
    expect(verdictOf(new TypeError('Failed to fetch'))).toBe('unknown')
  })

  it('does not sign out when there is no session at all', async () => {
    // Pre-existing guard: no session means nothing to tear down, and signing
    // out here would loop the sign-in screen against itself.
    mocks.hasSession.mockResolvedValue(false)
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest({ Authorization: 'Bearer whatever' })
    const next = vi.fn(async () => {
      throw new ConnectError(REJECTED, Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  it('records whether a token was attached at warn level so packaged builds can diagnose this', async () => {
    // "Auth token set for request" is info-level, and createLogFunction
    // no-ops info in packaged builds — so the one fact needed to tell an
    // attach-miss from a rejection was invisible in the very logs where the
    // incident was reported.
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest()
    const next = vi.fn(async () => {
      throw new ConnectError(MISSING, Code.Unauthenticated)
    })

    await expect(interceptor(next)(req)).rejects.toThrow()

    expect(mocks.logger.warn).toHaveBeenCalledWith(
      '[gRPC Client] 401 received',
      expect.objectContaining({
        method: 'GetDefaultPreset',
        tokenAttached: false,
      }),
    )
  })

  it('passes non-401 errors straight through', async () => {
    const interceptor = await loadUnauthInterceptor()
    const req = buildRequest({ Authorization: 'Bearer real-token' })
    const next = vi.fn(async () => {
      throw new ConnectError('boom', Code.Internal)
    })

    await expect(interceptor(next)(req)).rejects.toThrow('boom')

    expect(next).toHaveBeenCalledTimes(1)
    expect(mocks.signOut).not.toHaveBeenCalled()
  })
})

/**
 * An expired token, seen by every request in flight at once.
 *
 * THE BUG THIS CLOSES (gtm/reviews/product-ux-findings.md A-6): one expired
 * token produced ~75 failures EACH of ListModels, ListSettings, ListProjects,
 * DeleteSetting and GetPrivacySettings, and `SettingsSync failed after
 * retries` x76, instead of one re-login. Every 401 was handled on its own: an
 * expired token was never refreshed, and the guard against concurrent
 * sign-outs was checked before an await and set after it, so every 401 in a
 * burst signed out again.
 */
describe('unauthInterceptor — one recovery per rejected token', () => {
  const SERVICES = ['ListModels', 'ListSettings', 'ListProjects', 'DeleteSetting', 'GetPrivacySettings']

  beforeEach(() => {
    vi.resetModules()
    vi.clearAllMocks()
    mocks.hasSession.mockResolvedValue(true)
    mocks.getToken.mockResolvedValue(null)
    vi.stubGlobal('location', { pathname: '/', href: '/' })
    vi.stubGlobal('window', { location: globalThis.location, setTimeout: (fn: () => void, ms: number) => setTimeout(fn, ms) })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  function burstRequest(method: string) {
    return { ...buildRequest({ Authorization: 'Bearer expired-token' }), method: { name: method } }
  }

  /** A backend that rejects the expired token and accepts the fresh one. */
  function backend() {
    return vi.fn(async (passed: { header: Headers; method: { name: string } }) => {
      if (passed.header.get('Authorization') === 'Bearer expired-token') {
        throw new ConnectError(REJECTED, Code.Unauthenticated)
      }
      return { ok: true, method: passed.method.name }
    })
  }

  it('refreshes the session ONCE and retries every request in the burst with the new token', async () => {
    let resolveRefresh: (token: string) => void = () => {}
    mocks.refresh.mockImplementation(() => new Promise<string>((resolve) => { resolveRefresh = resolve }))
    const interceptor = await loadUnauthInterceptor()
    const next = backend()

    const burst = SERVICES.map((m) => interceptor(next)(burstRequest(m)))
    // Let every 401 land before the refresh answers — the worst case.
    for (let i = 0; i < 20; i += 1) await Promise.resolve()
    resolveRefresh('fresh-token')
    const results = await Promise.all(burst)

    expect(mocks.refresh).toHaveBeenCalledTimes(1)
    expect(mocks.signOut).not.toHaveBeenCalled()
    expect(results.map((r) => (r as { ok: boolean }).ok)).toEqual(SERVICES.map(() => true))
  })

  it('signs out exactly ONCE when the session cannot be refreshed', async () => {
    mocks.refresh.mockResolvedValue(null)
    const interceptor = await loadUnauthInterceptor()
    const next = backend()

    const outcomes = await Promise.allSettled(SERVICES.map((m) => interceptor(next)(burstRequest(m))))

    expect(outcomes.every((o) => o.status === 'rejected')).toBe(true)
    // One decision to sign out for the whole burst. The old guard was checked
    // before an await and set after it, so all five 401s decided separately.
    const signOutDecisions = mocks.logger.warn.mock.calls.filter(([msg]) => String(msg).includes('signing out'))
    expect(signOutDecisions).toHaveLength(1)
    expect(mocks.signOut).toHaveBeenCalledTimes(1)
    expect(mocks.refresh).toHaveBeenCalledTimes(1)
    // Each request was sent once: nothing retried against a dead session.
    expect(next).toHaveBeenCalledTimes(SERVICES.length)
  })

  it('a 401 that lands just after recovery finished joins it instead of starting another', async () => {
    mocks.refresh.mockResolvedValue(null)
    const interceptor = await loadUnauthInterceptor()
    const next = backend()

    await expect(interceptor(next)(burstRequest('ListSettings'))).rejects.toThrow()
    // A request that was already on the wire with the same expired token.
    await expect(interceptor(next)(burstRequest('ListProjects'))).rejects.toThrow()

    expect(mocks.refresh).toHaveBeenCalledTimes(1)
    expect(mocks.signOut).toHaveBeenCalledTimes(1)
  })

  it('signs out rather than loops when the refresh hands back the rejected token', async () => {
    mocks.refresh.mockResolvedValue('expired-token')
    const interceptor = await loadUnauthInterceptor()
    const next = backend()

    await expect(interceptor(next)(burstRequest('ListSettings'))).rejects.toThrow()

    expect(next).toHaveBeenCalledTimes(1)
    expect(mocks.signOut).toHaveBeenCalledTimes(1)
  })
})
