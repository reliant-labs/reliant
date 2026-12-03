import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { classifyOAuthHelperProbe, probeOAuthHelper } from '@/lib/oauth-local'
import {
  OAUTH_HELPER_PROBE_EVENT,
  browserFamily,
  resetOAuthHelperProbeRecord,
} from '@/lib/oauthHelperProbeTelemetry'

/**
 * A user whose browser could not reach a RUNNING sign-in helper (Chrome
 * blocking loopback, a 1.9.0 helper too old to answer that preflight) looked
 * exactly like one who never started it: the probe returned null and recorded
 * nothing. These pin (a) that every probe outcome is classified, and (b) that
 * the record is once per change, not once per 2-second poll.
 */

const mocks = vi.hoisted(() => ({ trackEvent: vi.fn() }))
vi.mock('@/lib/analytics', () => ({ trackEvent: mocks.trackEvent }))

const fetchMock = vi.fn()

const health = (over: Record<string, unknown> = {}) =>
  new Response(
    JSON.stringify({
      status: 'ok',
      service: 'reliant',
      ready: true,
      version: '1.52.2',
      source: 'auth-serve',
      ...over,
    }),
    { status: 200, headers: { 'Content-Type': 'application/json' } },
  )

/** Let the recorder's lazy import of analytics settle. */
const flush = async () => {
  await import('@/lib/analytics')
  for (let i = 0; i < 5; i++) await Promise.resolve()
}

beforeEach(() => {
  vi.stubGlobal('fetch', fetchMock)
  vi.spyOn(console, 'info').mockImplementation(() => {})
  resetOAuthHelperProbeRecord()
  fetchMock.mockReset()
  mocks.trackEvent.mockReset()
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('classifyOAuthHelperProbe', () => {
  it('ok: reliant answered, with version and source', async () => {
    fetchMock.mockResolvedValueOnce(health({ version: '1.9.0', source: 'daemon' }))
    await expect(classifyOAuthHelperProbe()).resolves.toEqual({
      outcome: 'ok',
      health: {
        status: 'ok',
        service: 'reliant',
        ready: true,
        version: '1.9.0',
        source: 'daemon',
      },
    })
  })

  it('network_error: the opaque TypeError (refused, CORS, or Private Network block)', async () => {
    fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await expect(classifyOAuthHelperProbe()).resolves.toEqual({ outcome: 'network_error' })
  })

  it('timeout: AbortSignal.timeout fired', async () => {
    fetchMock.mockRejectedValueOnce(new DOMException('signal timed out', 'TimeoutError'))
    await expect(classifyOAuthHelperProbe()).resolves.toEqual({ outcome: 'timeout' })
  })

  it('http_error: an error status from whatever holds the port', async () => {
    fetchMock.mockResolvedValueOnce(new Response('nope', { status: 503 }))
    await expect(classifyOAuthHelperProbe()).resolves.toEqual({
      outcome: 'http_error',
      status: 503,
    })
  })

  it('wrong_service: another service on the port', async () => {
    fetchMock.mockResolvedValueOnce(health({ service: 'some-dev-server' }))
    await expect(classifyOAuthHelperProbe()).resolves.toEqual({
      outcome: 'wrong_service',
      detail: 'other_service',
    })
  })

  it('wrong_service: a 200 that is not JSON', async () => {
    fetchMock.mockResolvedValueOnce(new Response('<html>', { status: 200 }))
    await expect(classifyOAuthHelperProbe()).resolves.toEqual({
      outcome: 'wrong_service',
      detail: 'not_json',
    })
  })
})

describe('probeOAuthHelper records outcome changes', () => {
  it('keeps its contract: the identity, or null', async () => {
    fetchMock.mockResolvedValueOnce(health())
    await expect(probeOAuthHelper()).resolves.toMatchObject({ service: 'reliant' })
    fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await expect(probeOAuthHelper()).resolves.toBeNull()
  })

  it.each([
    ['refused connection', () => Promise.reject(new TypeError('Failed to fetch')), 'network_error'],
    ['wrong helper identity', () => Promise.resolve(health({ service: 'other' })), 'wrong_service'],
    ['HTTP failure', () => Promise.resolve(new Response('', { status: 503 })), 'http_error'],
    ['timeout', () => Promise.reject(new DOMException('timed out', 'TimeoutError')), 'timeout'],
  ])('returns null and records the category for %s', async (_name, response, outcome) => {
    fetchMock.mockImplementationOnce(response)
    await expect(probeOAuthHelper()).resolves.toBeNull()
    await flush()
    expect(mocks.trackEvent).toHaveBeenCalledWith(
      OAUTH_HELPER_PROBE_EVENT,
      expect.objectContaining({ outcome }),
    )
  })

  it('records once per change, not once per poll', async () => {
    fetchMock.mockRejectedValue(new TypeError('Failed to fetch'))
    for (let i = 0; i < 5; i++) await probeOAuthHelper()
    await flush()
    expect(mocks.trackEvent).toHaveBeenCalledTimes(1)
    expect(mocks.trackEvent).toHaveBeenLastCalledWith(
      OAUTH_HELPER_PROBE_EVENT,
      expect.objectContaining({
        outcome: 'network_error',
        previous_outcome: 'none',
        detail: 'refused_blocked_or_not_running',
        browser: expect.any(String),
        page_origin: window.location.origin,
      }),
    )

    // The user starts the helper: one more row, naming what it changed from.
    fetchMock.mockReset()
    fetchMock.mockImplementation(async () => health({ version: '1.9.0' }))
    for (let i = 0; i < 3; i++) await probeOAuthHelper()
    await flush()
    expect(mocks.trackEvent).toHaveBeenCalledTimes(2)
    expect(mocks.trackEvent).toHaveBeenLastCalledWith(
      OAUTH_HELPER_PROBE_EVENT,
      expect.objectContaining({
        outcome: 'ok',
        previous_outcome: 'network_error',
        helper_version: '1.9.0',
        helper_source: 'auth-serve',
        helper_ready: true,
      }),
    )
  })

  it('a different helper version is a change, so an upgrade is visible', async () => {
    fetchMock.mockImplementationOnce(async () => health({ version: '1.9.0' }))
    await probeOAuthHelper()
    fetchMock.mockImplementationOnce(async () => health({ version: '1.52.2' }))
    await probeOAuthHelper()
    await flush()
    expect(mocks.trackEvent).toHaveBeenCalledTimes(2)
    expect(mocks.trackEvent).toHaveBeenLastCalledWith(
      OAUTH_HELPER_PROBE_EVENT,
      expect.objectContaining({ outcome: 'ok', previous_outcome: 'ok', helper_version: '1.52.2' }),
    )
  })

  it('a different HTTP status is a change', async () => {
    fetchMock.mockResolvedValueOnce(new Response('', { status: 404 }))
    await probeOAuthHelper()
    fetchMock.mockResolvedValueOnce(new Response('', { status: 404 }))
    await probeOAuthHelper()
    fetchMock.mockResolvedValueOnce(new Response('', { status: 500 }))
    await probeOAuthHelper()
    await flush()
    expect(mocks.trackEvent.mock.calls.map((c) => c[1].http_status)).toEqual([404, 500])
  })

  it('a telemetry failure never breaks the probe', async () => {
    mocks.trackEvent.mockImplementation(() => {
      throw new Error('analytics down')
    })
    fetchMock.mockResolvedValueOnce(health())
    await expect(probeOAuthHelper()).resolves.toMatchObject({ service: 'reliant' })
    await flush()
  })
})

describe('browserFamily', () => {
  const ua = {
    chrome:
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
    edge: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0',
    opera:
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 OPR/115.0.0.0',
    firefox: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 14.7; rv:133.0) Gecko/20100101 Firefox/133.0',
    safari:
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15',
    iosChrome:
      'Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0.6778.73 Mobile/15E148 Safari/604.1',
  }

  it.each([
    [ua.chrome, undefined, 'chrome'],
    [ua.chrome, {}, 'brave'],
    [ua.edge, undefined, 'edge'],
    [ua.opera, undefined, 'opera'],
    [ua.firefox, undefined, 'firefox'],
    [ua.safari, undefined, 'safari'],
    [ua.iosChrome, undefined, 'chrome'],
    ['curl/8.0', undefined, 'other'],
  ])('%s (brave=%o) is %s', (userAgent, brave, want) => {
    expect(browserFamily({ userAgent, brave })).toBe(want)
  })
})
