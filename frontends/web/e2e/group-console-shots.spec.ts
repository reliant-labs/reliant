import { mkdirSync } from 'node:fs'
import { join } from 'node:path'

import { test, type Page } from '@playwright/test'

import { CONFIG } from './visual/harness'

// Screenshots of the GROUP console (dev-docs/design/group-console.md): every page
// of /forge-group-console-preview (src/components/Forge/Console/__preview__), the real
// console over the multi-app fixture world (shop, billing, search deployed; ledger not).
//
// Opt-in, against a Vite DEV server (the preview route is dev-only):
//
//   cd frontends/web && npx vite --port 5199 --strictPort &      # your own, stop it by PID
//   GROUP_SHOTS=1 BASE_URL=http://127.0.0.1:5199 npx playwright test e2e/group-console-shots.spec.ts --project=chromium
//
// GROUP_SHOTS_DIR  where the PNGs go (default: test-results/group-console-shots)
// GROUP_SHOTS_PAGES  comma list of page ids to capture (default: all)
// GROUP_SHOTS_ENV / GROUP_SHOTS_SCOPE  the env switch (default prod) and scope (group | all | a,b)
// GROUP_SHOTS_DARK=1  dark mode;  GROUP_SHOTS_HEIGHT  viewport height (default 1700: the console scrolls inside the window)
// GROUP_SHOTS_WIDTH  viewport width (default 1440);  GROUP_SHOTS_ONLY  the in-page app filter (`?only=<app>`)
// GROUP_SHOTS_PREFIX  a prefix for the file names, to keep several runs in one dir

const DIR = process.env.GROUP_SHOTS_DIR || join('test-results', 'group-console-shots')
const ALL = ['overview', 'releases', 'tests', 'services', 'environments', 'activity', 'tests-coverage', 'tests-runs', 'tests-flaky', 'secrets', 'domains', 'data', 'auth', 'storage', 'usage', 'runbooks', 'vulnerabilities', 'sboms', 'experiments', 'analytics', 'events', 'dashboards']
const PAGES = (process.env.GROUP_SHOTS_PAGES || ALL.join(',')).split(',').filter(Boolean)
const ENV = process.env.GROUP_SHOTS_ENV || 'prod'
const SCOPE = process.env.GROUP_SHOTS_SCOPE || 'group'
const ONLY = process.env.GROUP_SHOTS_ONLY
const PREFIX = process.env.GROUP_SHOTS_PREFIX || ''

test.describe('group console screenshots', () => {
  test.skip(!process.env.GROUP_SHOTS && !process.env.GROUP_SHOTS_DIR, 'opt-in: set GROUP_SHOTS=1 (needs a Vite dev server)')
  test.use({ viewport: { width: Number(process.env.GROUP_SHOTS_WIDTH || 1440), height: Number(process.env.GROUP_SHOTS_HEIGHT || 1700) }, deviceScaleFactor: 1 })
  test.setTimeout(180_000)

  test.beforeEach(async ({ page }) => {
    // The managed product's runtime config, every URL fake: the preview serves every call itself.
    const { FIXTURES_SCENARIO: _s, FIXTURES_READ_ONLY: _r, ...config } = CONFIG
    await page.route('**/config.js', (route) =>
      route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(config)};` }),
    )
  })

  // In beforeAll, never at collection: a skipped (not opted-in) run must not touch the disk,
  // and collection runs for every suite that loads this file.
  test.beforeAll(() => {
    mkdirSync(DIR, { recursive: true })
  })

  for (const id of PAGES) {
    test(`group console: ${id}`, async ({ page }) => {
      const errors: string[] = []
      page.on('pageerror', (error) => errors.push(error.message))
      const query = new URLSearchParams({ case: id, env: ENV, scope: SCOPE, devtools: '0' })
      if (process.env.GROUP_SHOTS_DARK) query.set('dark', '1')
      if (ONLY) query.set('only', ONLY)
      const base = '/forge-group-console-preview'
      // A cold Vite dev server can fail a lazy import while it optimizes deps: reload until the page renders (3 tries).
      for (let attempt = 0; attempt < 3; attempt++) {
        if (attempt === 0) await page.goto(`${base}?${query}`)
        else await page.reload()
        // A production build redirects the dev-only route to /; a cold dev server compiles for a while.
        await page.waitForFunction((path) => window.location.pathname !== path || !!document.querySelector('h1'), base, { timeout: 90_000 }).catch(() => {})
        test.skip(new URL(page.url()).pathname !== base, 'the group preview is a dev-build-only route')
        await settle(page)
        if (!(await page.getByText('Something went wrong').count())) break
      }
      await page.screenshot({ path: join(DIR, `${PREFIX}${ENV === 'prod' ? '' : `${ENV}-`}${id}.png`), fullPage: true })
      if (errors.length) console.log(`[group-shots] ${id}: page errors: ${errors.join(' | ')}`)
    })
  }
})

/** Network quiet and no skeletons left, bounded: a page that never settles is captured as it is. */
async function settle(page: Page) {
  await page.locator('[data-testid="blend-header"], h1').first().waitFor({ timeout: 60_000 }).catch(() => {})
  await page.waitForLoadState('networkidle', { timeout: 20_000 }).catch(() => {})
  await page.locator('[aria-busy="true"]').first().waitFor({ state: 'detached', timeout: 15_000 }).catch(() => {})
  await page.waitForTimeout(1500)
}
