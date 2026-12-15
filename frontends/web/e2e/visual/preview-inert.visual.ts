/**
 * The hosted preview is inert. It serves prod's own build, so the real
 * sign-in and API code is in it; this proves that code reaches nothing.
 *
 * The page is `vite preview` of dist/ (the production build), with config.js
 * set to EXACTLY the preview env's rendered runtime config:
 * deploy/kcl/preview/runtime_config.golden.json, which internal/forgetest
 * TestThePreviewEnvRendersFixtureMode holds equal to the render. There is no
 * network shim, no fixed clock and no seeded storage: a first visit, as the
 * preview's visitors get it. Every request the browser makes off the page
 * origin is aborted and recorded, as is every WebSocket and every
 * sendBeacon. For each surface it asserts:
 *
 *   - zero requests left the page origin (fetch, XHR, WebSocket, sendBeacon);
 *   - Supabase's `/auth/v1/*` is answered in the page: the signed-in user
 *     comes back from the configured (fake) origin with no request sent;
 *   - the page is marked noindex;
 *   - no page error and no RPC escaped the fixture transport.
 *
 * The preview is also the PUBLIC DEMO: its config.js turns the demo layer on
 * (DEMO_LAYER, src/lib/demoLayer.ts), whose telemetry goes to the page's own
 * ingest (OTEL_ENDPOINT "/_otel"). So every same-origin request that is not a
 * GET is recorded too, and the one kind allowed is a POST to
 * `/_otel/v1/(traces|logs|metrics)` (answered 204 here; vite preview has no
 * ingest). The demo's own checks: its telemetry reaches that ingest and
 * nothing else, as service reliant-forge-demo with page views and replay; a
 * browser sending Global Privacy Control sends nothing at all; and every
 * account surface (sign-in, onboarding, billing, settings) is a call to
 * action, never a form.
 *
 * Then, on the same config WITHOUT the demo layer (fixture mode alone, whose
 * settings pages are the app's), it makes real writes through the UI on a
 * fresh page, and asserts the fail-closed read-only guard refused every one,
 * still with nothing sent off the page: settings saves (a palette pick and the monospace switch, each one
 * SettingsService/BatchUpsertSettings). A chat-send case was removed as flaky
 * (reliant#3583, flake:removed); the guard's refusal of every non-read RPC is
 * also covered by src/fixtures' transport tests.
 *
 * `@harness`: it runs once, in desktop-dark, and takes no screenshot.
 */
import { readFileSync } from 'node:fs'
import { gunzipSync } from 'node:zlib'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { expect, test, type Page } from '@playwright/test'

const here = dirname(fileURLToPath(import.meta.url))
/** The preview env's config.js, as forge renders it. */
const CONFIG = JSON.parse(readFileSync(resolve(here, '../../../../deploy/kcl/preview/runtime_config.golden.json'), 'utf8')) as Record<string, string>
/** The same document without the demo layer: fixture mode alone, which sends no telemetry. */
const FIXTURES_ONLY: Record<string, string> = { ...CONFIG, DEMO_LAYER: '', OTEL_ENDPOINT: '', OTEL_REPLAY: 'false' }
/** The demo's telemetry ingest: the one request a demo page may send that is not a GET of its own. */
const INGEST = /^\/_otel\/v1\/(traces|logs|metrics)$/

const SURFACES = ['/', '/projects', '/forge/p/shop', '/forge/p/shop/observability', '/settings', '/settings/appearance']

interface Probe {
  ready: boolean
  started: number
  inflight: number
  refused: string[]
  escaped: string[]
  outside: string[]
}

const readProbe = (page: Page) => page.evaluate(() => (window as unknown as { __forgeFixtures?: Probe }).__forgeFixtures ?? null)

/** Require a ready probe with no calls in flight and none started for `quietMs`. */
async function quiet(page: Page, { deadlineMs = 20_000, quietMs = 600 } = {}): Promise<void> {
  const begin = performance.now()
  let last = -1
  let quietSince = 0
  let probe: Probe | null = null
  while (performance.now() - begin < deadlineMs) {
    const now = performance.now() - begin
    probe = await readProbe(page)
    if (!probe?.ready || probe.started !== last || probe.inflight !== 0) {
      last = probe?.started ?? -1
      quietSince = now
    } else if (now - quietSince >= quietMs) {
      return
    }
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error(`Preview did not become quiescent within ${deadlineMs}ms; last probe: ${JSON.stringify(probe)}`)
}

/** An OTLP request body as text: the SDK gzips larger batches. */
function otlpText(body: Buffer | null): string {
  if (!body) return ''
  const zipped = body.length > 2 && body[0] === 0x1f && body[1] === 0x8b
  return (zipped ? gunzipSync(body) : body).toString('utf8')
}

/**
 * Serve the preview's config.js; abort and record every request off the page
 * origin, every WebSocket, and every sendBeacon.
 */
async function preview(page: Page, origin: string, config: Record<string, string> = CONFIG) {
  const egress: string[] = []
  const ingest: { path: string; body: string }[] = []
  const pageErrors: string[] = []
  page.on('pageerror', (err) => pageErrors.push(err.message))
  await page.context().route(/.*/, (route) => {
    const req = route.request()
    const url = new URL(req.url())
    if (url.origin === origin) {
      if (req.method() === 'GET') return route.continue()
      if (req.method() === 'POST' && INGEST.test(url.pathname)) {
        ingest.push({ path: url.pathname, body: otlpText(req.postDataBuffer()) })
        return route.fulfill({ status: 204 })
      }
    }
    egress.push(`${req.resourceType()} ${req.method()} ${req.url()}`)
    return route.abort('blockedbyclient')
  })
  await page.routeWebSocket(/.*/, (ws) => {
    egress.push(`websocket ${ws.url()}`)
    void ws.close()
  })
  await page.route('**/config.js', (route) =>
    route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(config)};` }),
  )
  await page.addInitScript(() => {
    const beacons: string[] = []
    ;(window as unknown as { __previewBeacons: string[] }).__previewBeacons = beacons
    const send = navigator.sendBeacon?.bind(navigator)
    if (send) {
      navigator.sendBeacon = (url, data) => {
        beacons.push(String(url))
        return send(url, data)
      }
    }
  })
  return {
    egress,
    ingest,
    pageErrors,
    beacons: () => page.evaluate(() => (window as unknown as { __previewBeacons: string[] }).__previewBeacons),
  }
}

for (const path of SURFACES) {
  test(`the preview loads ${path} with nothing sent off the page`, { tag: '@harness' }, async ({ page, baseURL }) => {
    const origin = new URL(baseURL!).origin
    const net = await preview(page, origin)

    await page.goto(path)
    await expect.poll(async () => (await readProbe(page))?.ready ?? false, { timeout: 20_000 }).toBe(true)
    await quiet(page)

    // The sign-in code asks the configured Supabase origin; the page answers it.
    const auth = await page.evaluate(async ({ url, key }) => {
      const res = await fetch(`${url}/auth/v1/user`, { headers: { apikey: key } })
      const stored = JSON.parse(localStorage.getItem('supabase-auth') ?? 'null') as { access_token?: string } | null
      return { status: res.status, user: (await res.json()) as { email?: string }, token: stored?.access_token ?? '' }
    }, { url: CONFIG.SUPABASE_URL, key: CONFIG.SUPABASE_ANON_KEY })
    expect(auth.status, '/auth/v1/user answered in the page').toBe(200)
    expect(auth.user.email, 'the pack user is signed in').toBeTruthy()
    expect(auth.token.split('.')[2], 'the session is the fixture one, signed by nobody').toBe('Zml4dHVyZXM')

    const probe = (await readProbe(page))!
    expect.soft(net.egress, 'requests that left the page origin, or were not a GET of it or its telemetry ingest').toEqual([])
    expect.soft((await net.beacons()).filter((u) => new URL(u, origin).origin !== origin || !INGEST.test(new URL(u, origin).pathname)), 'sendBeacon anywhere but the ingest').toEqual([])
    expect.soft(probe.escaped, 'rpcs that reached fetch').toEqual([])
    expect.soft(probe.outside, 'fetches the boundary refused').toEqual([])
    expect.soft(net.pageErrors, 'page errors').toEqual([])
    expect(await page.locator('meta[name="robots"]').getAttribute('content'), 'the preview is noindex').toBe('noindex, nofollow')
  })
}

test('the preview refuses real writes from the UI, with nothing sent off the page', { tag: '@harness' }, async ({ page, baseURL }) => {
  const origin = new URL(baseURL!).origin
  const net = await preview(page, origin, FIXTURES_ONLY)
  const write = 'reliant.v1.SettingsService/BatchUpsertSettings'
  const refusals = async () => ((await readProbe(page))?.refused ?? []).filter((rpc) => rpc === write).length

  await page.goto('/settings/appearance')
  await expect.poll(async () => (await readProbe(page))?.ready ?? false, { timeout: 20_000 }).toBe(true)
  await quiet(page)

  // A palette pick saves the setting.
  let before = await refusals()
  await page.getByRole('radio', { name: /Moonlit Slate/ }).click()
  await expect.poll(refusals, { message: `${write} from the palette, refused` }).toBeGreaterThan(before)

  // So does a switch.
  before = await refusals()
  await page.getByRole('switch', { name: /Separate monospace font/ }).click()
  await expect.poll(refusals, { message: `${write} from the monospace switch, refused` }).toBeGreaterThan(before)

  await quiet(page)
  const probe = (await readProbe(page))!
  expect(probe.refused.every((rpc) => rpc === write), `only the writes made: ${probe.refused.join(', ')}`).toBe(true)
  expect.soft(net.egress, 'requests that left the page origin').toEqual([])
  expect.soft(probe.escaped, 'rpcs that reached fetch').toEqual([])
  expect.soft(probe.outside, 'fetches the boundary refused').toEqual([])
  expect.soft(net.pageErrors, 'page errors').toEqual([])
})

test('the demo records to its own ingest only, as the demo, with page views and replay', { tag: '@harness' }, async ({ page, baseURL }) => {
  const origin = new URL(baseURL!).origin
  const net = await preview(page, origin)

  await page.goto('/')
  await expect(page.getByTestId('demo-welcome')).toBeVisible({ timeout: 20_000 })
  await quiet(page)
  await page.getByTestId('demo-welcome-explore').click()
  await page.goto('/forge/p/shop')
  await quiet(page)
  // Leaving the page flushes what the SDK and the replay recorder hold.
  await page.goto('about:blank')

  // The batches flushed on leaving arrive after the navigation: wait for what each one carries.
  const bodies = () => net.ingest.map((r) => r.body).join('\n')
  await expect.poll(bodies, { timeout: 20_000, message: 'filed as the demo, not the app' }).toContain('reliant-forge-demo')
  await expect.poll(bodies, { timeout: 20_000, message: 'the welcome and the console were page views' }).toContain('product.page_visited')
  await expect.poll(bodies, { timeout: 20_000, message: 'masked session replay (rrweb), as OTLP logs' }).toContain('rum.rr-web')
  expect(net.ingest.every((r) => INGEST.test(r.path))).toBe(true)
  expect(net.egress, 'nothing else left the page').toEqual([])
  expect(net.pageErrors, 'page errors').toEqual([])
})

test('the demo sends nothing for a browser that sends Global Privacy Control', { tag: '@harness' }, async ({ page, baseURL }) => {
  const origin = new URL(baseURL!).origin
  const net = await preview(page, origin)
  await page.addInitScript(() => Object.defineProperty(navigator, 'globalPrivacyControl', { value: true, configurable: true }))

  await page.goto('/')
  await expect(page.getByTestId('demo-welcome')).toBeVisible({ timeout: 20_000 })
  await quiet(page)
  await page.goto('about:blank')
  expect(net.ingest, 'telemetry from an opted-out browser').toEqual([])
  expect(net.egress).toEqual([])
})

for (const [path, entry] of [['/auth', 'sign-in'], ['/onboarding', 'onboarding'], ['/usage', 'billing'], ['/settings', 'settings']] as const) {
  test(`the demo answers ${path} with a call to action, never a form`, { tag: '@harness' }, async ({ page, baseURL }) => {
    const origin = new URL(baseURL!).origin
    const net = await preview(page, origin)

    await page.goto(path)
    const card = page.getByTestId('demo-leave-for-app')
    await expect(card).toBeVisible({ timeout: 20_000 })
    await expect(card).toHaveAttribute('data-entry', entry)
    const signup = new URL((await page.getByTestId('demo-signup').getAttribute('href'))!)
    expect(signup.origin + signup.pathname).toBe(CONFIG.DEMO_SIGNUP_URL)
    expect(signup.searchParams.get('utm_content')).toBe(entry)
    await expect(page.locator('input[type="password"], input[type="email"]'), 'no sign-in or account form').toHaveCount(0)
    expect(net.egress).toEqual([])
  })
}
