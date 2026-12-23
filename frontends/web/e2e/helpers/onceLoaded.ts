import type { Page } from '@playwright/test';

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
 * last script or stylesheet that arrived instead of from the start.
 *
 *   await onceLoaded(page, (t) => expect(card).toBeVisible(t));
 */
export async function onceLoaded(page: Page, check: (within: { timeout: number }) => Promise<void>): Promise<void> {
  let last = Date.now();
  const arrived = (request: { resourceType(): string }) => {
    if (['document', 'script', 'stylesheet'].includes(request.resourceType())) last = Date.now();
  };
  page.on('requestfinished', arrived);
  try {
    for (;;) {
      try {
        return await check(TRY);
      } catch (err) {
        if (page.isClosed() || Date.now() - last > QUIET_MS) throw err;
      }
    }
  } finally {
    page.off('requestfinished', arrived);
  }
}
