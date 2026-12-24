import { expect, test, type Page } from '@playwright/test';

import { mockAppsBackend } from './appsMocks';

// The route tree is a chunk of its own that every page needs, and so is the
// fixture pack of a demo. A phone that loses its connection for a moment while
// one loads used to get "Something went wrong" with the import's error. Here
// the chunk fails in a real browser, because browsers differ in whether a
// second import() asks again: Chromium before 156 answers it from memory, and
// only a reload helps.

// The built file, or the dev server's module.
const ROUTES = /\/assets\/routes-[\w-]+\.js|\/src\/routes\.tsx/;
const PACK = /\/assets\/install-[\w-]+\.js|\/src\/fixtures\/install\.ts/;

const FAILED = 'This screen could not load';

/** How long the connection is gone. Less than the first wait before a further try (lib/lazyRoute.tsx). */
const OUTAGE_MS = 400;

/** Counts the times the page itself is loaded. */
function countLoads(page: Page): () => number {
  let loads = 0;
  page.on('request', (request) => {
    if (request.isNavigationRequest() && request.frame() === page.mainFrame()) loads += 1;
  });
  return () => loads;
}

async function expectApp(page: Page) {
  await expect(page.locator('main, nav, form').first()).toBeVisible({ timeout: 20_000 });
  await expect(page.getByRole('alert').filter({ hasText: /could not load|went wrong/ })).toHaveCount(0);
}

for (const [name, chunk] of [['the route tree', ROUTES], ['a fixture pack', PACK]] as const) {
  test(`${name} that a brief outage hits recovers by itself`, async ({ page }) => {
    const loads = countLoads(page);
    if (chunk === PACK) {
      await page.route('**/config.js', async (route) => {
        const response = await route.fetch();
        const body = `${await response.text()}\n;Object.assign(window.__FORGE_CONFIG__, { FIXTURES_SCENARIO: 'shop' });`;
        await route.fulfill({ response, body });
      });
    } else {
      await mockAppsBackend(page);
    }
    // Every request of a moment, not one: Vite preloads the chunk before it
    // imports it, and an outage takes both.
    let failures = 0;
    let since = 0;
    await page.route(chunk, (route) => {
      since ||= Date.now();
      if (Date.now() - since > OUTAGE_MS) return route.continue();
      failures += 1;
      return route.abort('internetdisconnected');
    });

    await page.goto('/');
    await expectApp(page);
    expect(failures, 'the chunk did fail').toBeGreaterThan(0);
    expect(loads(), 'at most one reload').toBeLessThanOrEqual(2);
  });
}

test('a route tree that stays missing reloads once, says so, and loads from the button', async ({ page }) => {
  // A budget, not a wait: the page is loaded four times, which a busy machine makes slow.
  test.setTimeout(90_000);
  const loads = countLoads(page);
  await mockAppsBackend(page);
  let gone = true;
  // What the static host answers for a file an earlier build had.
  await page.route(ROUTES, (route) =>
    gone ? route.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><title>Reliant</title>' }) : route.continue(),
  );

  await page.goto('/');
  await expect(page.getByRole('heading', { name: FAILED })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByText(/Check your connection, then reload/)).toBeVisible();
  // A loop would reload at once.
  await page.waitForTimeout(2_000);
  expect(loads(), 'one reload, and no loop').toBe(2);

  await page.getByRole('button', { name: 'Reload' }).click();
  await expect.poll(loads).toBe(3);
  await expect(page.getByRole('heading', { name: FAILED })).toBeVisible({ timeout: 20_000 });
  expect(loads(), 'the button reloads once').toBe(3);

  gone = false;
  await page.getByRole('button', { name: 'Reload' }).click();
  await expectApp(page);
});
