/**
 * The public demo's whole-product tour (src/demoLayer/tour.tsx), walked end
 * to end on the production build with the preview env's exact config.js
 * (deploy/kcl/preview/runtime_config.golden.json: fixture mode plus the demo
 * layer), as a visitor gets it: the welcome's "Take the tour", every stop in
 * order with its spotlight on its target, to How it was built, then Finish,
 * which leaves the visitor on that page with the tour closed.
 *
 * On a laptop the card sits beside its target; on a phone it is the bottom
 * sheet, and the phone stays on the shell for the whole walk (no hand-off to
 * the phone surface, whose pages have none of the tour's anchors).
 *
 * An old `?tour=forge:<step>` link opens the stop covering the same ground,
 * and the old demo host's links (`/forge/demo?section=…&view=…`, `/demo`, the
 * landing page's) open the page they showed, without leaving the host.
 *
 * `@harness`: no baselines. Run it with the preview of a build:
 *
 *   pnpm build && BASE_URL=http://127.0.0.1:<port> npx playwright test -c playwright.visual.config.ts demo-tour
 *
 * DEMO_TOUR_SHOTS=<dir> also saves a screenshot of every stop there
 * (`desktop/` and `phone/`), for reviewing the tour's copy and placement.
 */
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { expect, test, type Page } from '@playwright/test'

const here = dirname(fileURLToPath(import.meta.url))
const CONFIG = JSON.parse(readFileSync(resolve(here, '../../../../deploy/kcl/preview/runtime_config.golden.json'), 'utf8')) as Record<string, string>

/** The tour's stops, in order, with the page each is on. */
const STOPS: ReadonlyArray<readonly [id: string, path: RegExp]> = [
  ['dm-intro', /^\/c\/shop-chat-cart-totals$/],
  ['dm-chat', /^\/c\/shop-chat-cart-totals$/],
  ['dm-approval', /^\/c\/shop-chat-cart-totals$/],
  ['dm-workflows', /^\/workflows\/library$/],
  ['dm-inbox', /^\/inbox$/],
  ['dm-overview', /^\/forge\/p\/shop$/],
  ['dm-incident', /^\/forge\/p\/shop$/],
  ['dm-trace', /^\/forge\/p\/shop\/observability\/traces$/],
  ['dm-logs', /^\/forge\/p\/shop\/observability\/logs$/],
  ['dm-ask', /^\/forge\/p\/shop\/observability\/alerts$/],
  ['dm-releases', /^\/forge\/p\/shop\/releases$/],
  ['dm-tests', /^\/forge\/p\/shop\/tests\/flaky$/],
  ['dm-guardrails', /^\/forge\/p\/shop\/security\/vulnerabilities$/],
  ['dm-built', /^\/how-it-was-built$/],
]

async function demo(page: Page) {
  const errors: string[] = []
  page.on('pageerror', (err) => errors.push(err.message))
  await page.route('**/config.js', (route) =>
    route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(CONFIG)};` }),
  )
  // The page's own telemetry ingest: vite preview has none.
  await page.route('**/_otel/**', (route) => route.fulfill({ status: 204 }))
  return errors
}

const tourParam = (page: Page) => new URL(page.url()).searchParams.get('tour')

/** The open step's card: a spotlight's callout, or a centred card for a step with no target. */
const stepCard = (page: Page) => page.locator("[data-testid='tour-callout'], [data-testid='tour-card']")

const SHOTS = process.env.DEMO_TOUR_SHOTS

/** Walk every stop with Next, checking its page, its count and its spotlight; `side` is where the card must sit. */
async function walk(page: Page, side: (actual: string | null) => void, shots = 'desktop') {
  for (const [i, [id, path]] of STOPS.entries()) {
    await expect.poll(() => tourParam(page), { message: `the tour reaches ${id}` }).toBe(`demo:${id}`)
    expect(new URL(page.url()).pathname, `${id}'s page`).toMatch(path)
    const callout = stepCard(page)
    await expect(callout, `${id}'s card`).toBeVisible()
    await expect(callout.getByTestId('tour-step-count')).toHaveText(`Step ${i + 1} of ${STOPS.length}`)
    // dm-intro is a centred card; every other stop points at something on its page.
    if (id !== 'dm-intro') {
      await expect(callout, `${id} found its target`).not.toHaveAttribute('data-target-missing', 'true', { timeout: 5_000 })
      side(await callout.getAttribute('data-side'))
    }
    if (SHOTS) {
      await page.waitForTimeout(600)
      await page.screenshot({ path: resolve(SHOTS, shots, `${String(i + 1).padStart(2, '0')}-${id}.png`) })
    }
    if (i < STOPS.length - 1) await callout.getByTestId('tour-next').click()
  }
}

test('the demo tour walks the whole product, from the welcome to How it was built', { tag: '@harness' }, async ({ page }) => {
  const errors = await demo(page)
  await page.goto('/')
  await page.getByTestId('demo-welcome-tour').click()
  await walk(page, (side) => expect(side).not.toBe('sheet'))

  // The end: a sign-up, and Finish leaves the visitor on How it was built, the tour closed.
  const callout = stepCard(page)
  await expect(callout.getByTestId('demo-tour-signup')).toHaveAttribute('href', /utm_content=tour/)
  await expect(callout.getByTestId('tour-exit')).toHaveCount(0)
  await callout.getByTestId('tour-next').click()
  await expect.poll(() => tourParam(page)).toBeNull()
  expect(new URL(page.url()).pathname).toBe('/how-it-was-built')
  await expect(page.getByTestId('demo-built-page')).toBeVisible()
  expect(errors, 'page errors').toEqual([])
})

test("a link that starts the tour opens stop 1 on its own page, not behind an Open the page card", { tag: '@harness' }, async ({ page }) => {
  const errors = await demo(page)
  // The landing page's and a shared link's `/?tour=<journey>`: the home is not stop 1's page (src/components/Onboarding/tourStart.ts).
  for (const tour of ['forge', 'demo']) {
    await page.goto(`/?tour=${tour}`)
    await expect.poll(() => new URL(page.url()).pathname, { message: `?tour=${tour}` }).toMatch(STOPS[0][1])
    expect(tourParam(page), `?tour=${tour} is kept`).toBe(tour)
    const card = stepCard(page)
    await expect(card.getByTestId('tour-step-count'), `?tour=${tour}`).toHaveText(`Step 1 of ${STOPS.length}`)
    await expect(card, `?tour=${tour}`).toContainText('Meet shop')
    await expect(page.getByTestId('tour-open-page'), `?tour=${tour}`).toHaveCount(0)
    await expect(card.getByTestId('tour-next'), `?tour=${tour}`).toBeVisible()
  }
  // Mid-tour, a click elsewhere in the shell keeps the tour (`?tour=demo`, the same value that started it) and
  // stays there: the stop's page is offered, never forced.
  await page.getByTestId('shell-nav').getByRole('link', { name: /^Inbox/ }).first().click()
  await expect.poll(() => new URL(page.url()).pathname).toBe('/inbox')
  expect(tourParam(page)).toBe('demo')
  await expect(page.getByTestId('tour-open-page')).toBeVisible()
  expect(new URL(page.url()).pathname).toBe('/inbox')
  expect(errors, 'page errors').toEqual([])
})

test('an old forge journey link opens the demo tour at the matching stop', { tag: '@harness' }, async ({ page }) => {
  await demo(page)
  await page.goto('/forge/p/shop/observability/logs?tour=forge:fg-logs&trace=4bf92f3577b34da6a3ce929d0e0e4736')
  // The link stays as it was; the step it shows is the demo tour's.
  await expect(stepCard(page).getByTestId('tour-step-count')).toHaveText(`Step 9 of ${STOPS.length}`)
  await expect(stepCard(page)).toContainText('Exactly what it logged')
  // Moving on writes the demo tour's own name.
  await stepCard(page).getByTestId('tour-next').click()
  await expect.poll(() => tourParam(page)).toBe('demo:dm-ask')
})

test("the old demo host's links open the page they showed, in place", { tag: '@harness' }, async ({ page, baseURL }) => {
  const errors = await demo(page)
  // Nothing may leave for another host: every old link resolves on this one (src/demoLayer/legacyLinks.ts).
  const origin = new URL(baseURL!).origin
  const offHost: string[] = []
  page.on('request', (req) => {
    if (req.isNavigationRequest() && req.frame() === page.mainFrame() && new URL(req.url()).origin !== origin) offHost.push(req.url())
  })
  const LANDING = 'journey=forge&utm_campaign=forge_demo&utm_content=home_hero'
  const CASES: ReadonlyArray<readonly [from: string, path: string, visible: string]> = [
    // The landing page's "See how Forge builds an app" and its other deep links.
    [`/forge/demo?section=built&${LANDING}`, '/how-it-was-built', 'demo-built-page'],
    ['/forge/demo?section=home', '/', 'demo-welcome'],
    ['/demo', '/', 'demo-welcome'],
    ['/?section=built', '/how-it-was-built', 'demo-built-page'],
  ]
  for (const [from, path, visible] of CASES) {
    await page.goto(from)
    await expect.poll(() => new URL(page.url()).pathname, { message: from }).toBe(path)
    await expect(page.getByTestId(visible), from).toBeVisible()
  }
  // The landing page's trace screenshot: the Traces view with that trace, its attribution kept.
  await page.goto(`/forge/demo?view=traces&trace=4bf92f3577b34da6a3ce929d0e0e4736&${LANDING}`)
  await expect.poll(() => new URL(page.url()).pathname).toBe('/forge/p/shop/observability/traces')
  const url = new URL(page.url())
  expect(url.searchParams.get('trace')).toBe('4bf92f3577b34da6a3ce929d0e0e4736')
  expect(url.searchParams.get('utm_content')).toBe('home_hero')
  // An old forge journey step link: the demo tour's matching stop, on its page.
  await page.goto('/forge/demo?view=logs&tour=forge:fg-logs')
  await expect.poll(() => new URL(page.url()).pathname).toBe('/forge/p/shop/observability/logs')
  await expect(stepCard(page).getByTestId('tour-step-count')).toHaveText(`Step 9 of ${STOPS.length}`)
  expect(offHost, 'navigations off the demo host').toEqual([])
  expect(errors, 'page errors').toEqual([])
})

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })

  test('the demo tour is the bottom sheet, and the phone stays on the shell to the end', { tag: '@harness' }, async ({ page }) => {
    const errors = await demo(page)
    await page.goto('/')
    // The welcome holds the phone (it has no phone twin) until the visitor chooses.
    await expect(page.getByTestId('demo-welcome')).toBeVisible()
    await page.getByTestId('demo-welcome-tour').click()
    await walk(page, (side) => expect(side).toBe('sheet'), 'phone')
    expect(new URL(page.url()).pathname).not.toMatch(/^\/m\//)
    expect(errors, 'page errors').toEqual([])
  })
})
