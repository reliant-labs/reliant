/**
 * The API-key probe end to end (#1831): a 401 on an API-key session asks the
 * reliant api-server, over a real Connect client, whether it still accepts
 * the key, and only its 401 signs the key out.
 *
 * unauthInterceptor.signout.test.ts pins the decision with the probe stubbed;
 * this pins the probe itself: which rpc it calls, that it carries the
 * session's key, and how the answer is read.
 */
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { Code, ConnectError, createContextValues, createRouterTransport } from '@connectrpc/connect'

import { SettingsService } from '@/gen/reliant/v1/settings_pb'

const mocks = vi.hoisted(() => ({
  signOut: vi.fn(async () => undefined),
  sentAuthorization: [] as Array<string | null>,
}))

vi.mock('@/api/authProvider', () => ({
  getAuthTokenProvider: () => ({
    getToken: async () => 'rlat_session_key',
    hasSession: async () => true,
    refresh: async () => null,
    isApiKey: () => true,
  }),
}))

vi.mock('@/store/authStore', () => ({
  useAuthStore: { getState: () => ({ signOut: mocks.signOut }) },
}))

type LooseInterceptor = (next: (req: any) => Promise<unknown>) => (req: unknown) => Promise<unknown>

/**
 * A reliant api-server whose GetPreferences answers with `answer`, reached
 * through the app's own reliant-api interceptor chain (auth included), as the
 * probe's request is.
 */
async function serveProbe(answer: () => object) {
  const { setTransport } = await import('@/lib/connect')
  const { buildInterceptors } = await import('../transport')
  return setTransport(
    createRouterTransport(
      ({ service }) => {
        service(SettingsService, {
          getPreferences: (_req, ctx) => {
            mocks.sentAuthorization.push(ctx.requestHeader.get('Authorization'))
            return answer()
          },
        })
      },
      { transport: { interceptors: buildInterceptors({ withAuth: true, backend: 'reliant-api' }) } },
    ),
  )
}

async function billingRefusal() {
  const { buildInterceptors, resetAuthRecoveryForTests } = await import('../transport')
  resetAuthRecoveryForTests()
  const chain = buildInterceptors({ withAuth: true, backend: 'control-plane' })
  const unauth = chain[chain.length - 5] as unknown as LooseInterceptor
  const req = {
    stream: false as const,
    method: { name: 'GetCurrentUserComputeSubscription' },
    service: { typeName: 'controlplane.v1.BillingService' },
    header: new Headers({ Authorization: 'Bearer rlat_session_key' }),
    signal: new AbortController().signal,
    contextValues: createContextValues(),
  }
  return unauth(async () => {
    throw new ConnectError('a signed-in person is required', Code.Unauthenticated)
  })(req)
}

beforeAll(async () => {
  await import('../transport')
  await import('@/lib/connect')
})

describe('the API-key probe', () => {
  let restore: () => void = () => {}

  beforeEach(() => {
    vi.clearAllMocks()
    mocks.sentAuthorization.length = 0
    vi.stubGlobal('location', { pathname: '/settings/billing', href: '/settings/billing' })
  })

  afterEach(() => {
    restore()
    vi.unstubAllGlobals()
  })

  it('keeps the key when the api-server still accepts it', async () => {
    restore = await serveProbe(() => ({}))

    await expect(billingRefusal()).rejects.toThrow('a signed-in person is required')

    expect(mocks.sentAuthorization).toEqual(['Bearer rlat_session_key'])
    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  it('keeps the key when the api-server accepts it but refuses the read', async () => {
    restore = await serveProbe(() => {
      throw new ConnectError('this credential lacks the reliant:api scope', Code.PermissionDenied)
    })

    await expect(billingRefusal()).rejects.toThrow()

    expect(mocks.signOut).not.toHaveBeenCalled()
  })

  it('signs the key out when the api-server rejects it', async () => {
    restore = await serveProbe(() => {
      throw new ConnectError('invalid or expired token', Code.Unauthenticated)
    })

    await expect(billingRefusal()).rejects.toThrow()

    expect(mocks.sentAuthorization).toHaveLength(1)
    expect(mocks.signOut).toHaveBeenCalledTimes(1)
  })
})
