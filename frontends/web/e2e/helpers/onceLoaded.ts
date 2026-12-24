import type { Page, Request } from '@playwright/test';

/** How long the page may load nothing before a failing check is the app's failure. */
const QUIET_MS = 20_000;
/** One try of a check. */
const TRY = { timeout: 1_000 };

/** For a spec whose checks go through onceLoaded: they end a stuck test, long before this does. */
export const LOADING_TEST_TIMEOUT_MS = 180_000;

/**
 * Runs `check` until it passes, for as long as the page is still loading its
 * code. A first page load is some 500 scripts, and a click or a redirect can
 * bring more. On a starved machine they take longer than any fixed limit that
 * is still worth waiting for on a broken page, so the limit counts from the
 * last script or stylesheet that arrived instead of from the start. Requests
 * already in flight count too: a large chunk can take longer than the quiet
 * window to download. The test timeout still bounds a request that never ends.
 *
 *   await onceLoaded(page, (t) => expect(card).toBeVisible(t));
 */
export async function onceLoaded(
  page: Page,
  check: (within: { timeout: number }) => Promise<void>,
  navigate?: () => Promise<unknown>,
): Promise<void> {
  let last = Date.now();
  const pending = new Set<Request>();
  const started = (request: Request) => {
    if (['document', 'script', 'stylesheet'].includes(request.resourceType())) pending.add(request);
  };
  const arrived = (request: Request) => {
    if (['document', 'script', 'stylesheet'].includes(request.resourceType())) {
      pending.delete(request);
      last = Date.now();
    }
  };
  page.on('request', started);
  page.on('requestfinished', arrived);
  page.on('requestfailed', arrived);
  try {
    // Subscribe before navigating so even the initial chunks are tracked.
    await navigate?.();
    for (;;) {
      try {
        return await check(TRY);
      } catch (err) {
        if (page.isClosed() || (pending.size === 0 && Date.now() - last > QUIET_MS)) throw err;
      }
    }
  } finally {
    page.off('request', started);
    page.off('requestfinished', arrived);
    page.off('requestfailed', arrived);
  }
}
