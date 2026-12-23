import { mkdirSync } from 'node:fs'
import { join } from 'node:path'

import { expect, test, type Page } from '@playwright/test'

import { CONFIG } from './visual/harness'

// Screenshots of the account page's Security code address section, every
// state (src/components/Settings/__preview__/SecurityCodeAddressPreview.tsx),
// at desktop and phone width, light and dark.
//
// Opt-in, against a Vite DEV server (the preview route is dev-only):
//
//   cd frontends/web && npx vite --port 5199 --strictPort &      # your own, stop it by PID
//   SCA_SHOTS=1 BASE_URL=http://127.0.0.1:5199 npx playwright test e2e/security-code-address-shots.spec.ts --project=chromium
//
// SCA_SHOTS_DIR  where the PNGs go (default: test-results/security-code-address-shots)

const DIR = process.env.SCA_SHOTS_DIR || join('test-results', 'security-code-address-shots')
const BASE = '/settings-security-code-address-preview'

const VIEWPORTS = {
  desktop: { width: 1280, height: 900 },
  phone: { width: 390, height: 844 },
} as const

/** A state: the preview case, and what to do on the page to reach it. */
const STATES: { name: string; case: string; act?: (page: Page) => Promise<void> }[] = [
  { name: 'loading', case: 'loading' },
  { name: 'unreadable', case: 'unreadable' },
  { name: 'person-only', case: 'person-only' },
  { name: 'empty', case: 'empty' },
  { name: 'saved', case: 'saved' },
  { name: 'unavailable', case: 'unavailable' },
  { name: 'sent-two-codes', case: 'saved', act: send },
  { name: 'pending-after-reload', case: 'pending' },
  { name: 'one-code', case: 'one-code' },
  { name: 'expired', case: 'expired' },
  { name: 'not-sent-withdrawn', case: 'not-sent', act: send },
  { name: 'not-sent-maybe-open', case: 'maybe-open', act: send },
  { name: 'wrong-code', case: 'wrong-code', act: enterCodes },
  { name: 'ended-too-many-attempts', case: 'ended', act: enterCodes },
]

async function send(page: Page) {
  await page.getByRole('button', { name: 'Change' }).click()
  await page.getByLabel('New security code address').fill('maria@work.example')
  await page.getByRole('button', { name: 'Send codes' }).click()
}

async function enterCodes(page: Page) {
  await page.getByLabel(/current address/).fill('7KQ2M-9XRTP')
  await page.getByLabel(/new address/).fill('B4HNW-3CJ8D')
  await page.getByRole('button', { name: 'Confirm' }).click()
  await page.getByTestId('confirmation-address-notice').waitFor()
}

test.describe('security code address screenshots', () => {
  test.skip(!process.env.SCA_SHOTS && !process.env.SCA_SHOTS_DIR, 'opt-in: set SCA_SHOTS=1 (needs a Vite dev server)')
  test.setTimeout(120_000)

  test.beforeEach(async ({ page }) => {
    const { FIXTURES_SCENARIO: _s, FIXTURES_READ_ONLY: _r, ...config } = CONFIG
    await page.route('**/config.js', (route) =>
      route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(config)};` }),
    )
  })

  test.beforeAll(() => {
    mkdirSync(DIR, { recursive: true })
  })

  for (const [viewport, size] of Object.entries(VIEWPORTS)) {
    for (const dark of [false, true]) {
      for (const state of STATES) {
        const file = `${state.name}-${viewport}-${dark ? 'dark' : 'light'}.png`
        test(file, async ({ page }) => {
          await page.setViewportSize(size)
          const query = new URLSearchParams({ case: state.case })
          if (dark) query.set('dark', '1')
          await page.goto(`${BASE}?${query}`)
          await page.waitForFunction((path) => window.location.pathname !== path || !!document.querySelector('[data-testid="confirmation-address-section"]'), BASE, { timeout: 90_000 })
          test.skip(new URL(page.url()).pathname !== BASE, 'the preview is a dev-build-only route')
          const section = page.getByTestId('confirmation-address-section')
          await expect(section).toBeVisible()
          if (state.name !== 'loading') {
            await expect(page.getByTestId('confirmation-address-loading')).toHaveCount(0)
          }
          if (state.act) await state.act(page)
          await page.getByTestId('security-code-address-preview').screenshot({ path: join(DIR, file) })
        })
      }
    }
  }
})
