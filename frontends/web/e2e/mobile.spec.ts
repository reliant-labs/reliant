import { test, expect, type Page } from '@playwright/test';
import { devHarnessPresent } from './devHarness';
import { LOADING_TEST_TIMEOUT_MS, onceLoaded } from './helpers/onceLoaded';
import { mockMobileBackend, PHONE, STREAM_ERROR_MESSAGE } from './mobileMocks';

// The phone: 390×844, touch. Every surface the desktop sidebar offers must be
// reachable from the mobile drawer, a desktop link must land on its mobile
// twin, and the Inbox must be usable — approve, answer an async question —
// with nothing sideways-scrolling. Against mocked RPCs (mobileMocks.ts); no
// backend, no session. research/MOBILE_AUDIT.md has the audit this pins.

test.use(PHONE);
// The first assertion on a screen goes through onceLoaded: it waits for the
// screen's code, however slowly the machine loads it, not for the app.
test.setTimeout(LOADING_TEST_TIMEOUT_MS);

function collectErrors(page: Page): string[] {
  const errors: string[] = [];
  page.on('pageerror', (error) => {
    // A source build without Supabase keys says so; API-key login does not need them.
    if (!error.message.includes('VITE_SUPABASE_ANON_KEY')) errors.push(error.message);
  });
  return errors;
}

async function noSidewaysScroll(page: Page) {
  const width = await page.evaluate(() => document.documentElement.scrollWidth);
  expect(width).toBeLessThanOrEqual(390);
}

test.describe('mobile surface', () => {
  test('the drawer draws the shell\'s areas, with the Inbox badge, and its Inbox opens the phone Inbox', async ({ page }) => {
    const errors = collectErrors(page);
    await mockMobileBackend(page);
    // A top-level phone screen: the drawer (the one shell's nav, U6 3/16) opens
    // at its top level there. At the chat list it opens drilled into Agents,
    // and on Settings into Settings.
    await page.goto('/m/inbox');

    // Three blocking items in the mocks: the hamburger says so before it is opened.
    const menu = page.getByRole('button', { name: /Open menu, 3 items need you/ });
    await onceLoaded(page, (t) => expect(menu).toBeVisible(t));
    await menu.click();

    const drawer = page.getByRole('dialog', { name: 'Navigation' });
    const nav = drawer.getByRole('navigation', { name: 'Main navigation' });
    const inbox = nav.getByRole('link', { name: /^Inbox/ });
    await onceLoaded(page, (t) => expect(inbox).toHaveAttribute('href', '/inbox', t));
    await expect(inbox).toContainText('3 items need you');
    // Apps are Projects now (U6): the shell's Overview lands there.
    await expect(nav.getByRole('link', { name: /^Overview/ })).toHaveAttribute('href', '/projects');
    await expect(nav.getByRole('link', { name: /^Agents/ })).toBeVisible();
    await expect(drawer.getByRole('link', { name: /^Settings/ })).toBeVisible();

    await inbox.click();
    await onceLoaded(page, (t) => expect(page).toHaveURL(/\/m\/inbox$/, t));
    await onceLoaded(page, (t) => expect(page.getByRole('heading', { level: 1, name: 'Inbox' })).toBeVisible(t));
    expect(errors).toEqual([]);
  });

  test('a desktop Inbox link lands on the mobile Inbox, not the chat list', async ({ page }) => {
    await mockMobileBackend(page);
    await page.goto('/inbox');
    await onceLoaded(page, (t) => expect(page).toHaveURL(/\/m\/inbox$/, t));
  });

  test('a run link opens the run as its chat', async ({ page }) => {
    await mockMobileBackend(page);
    await page.goto('/workflows/runs/chat_a');
    await onceLoaded(page, (t) => expect(page).toHaveURL(/\/m\/chats\/chat_a$/, t));
  });

  test('the Apps console stays on a phone instead of bouncing to the chat list', async ({ page }) => {
    await mockMobileBackend(page);
    await page.goto('/forge');
    await page.waitForTimeout(1500);
    expect(new URL(page.url()).pathname.startsWith('/m/')).toBe(false);
  });

  test('the Inbox approves, and answers an async question, at touch size', async ({ page }) => {
    const errors = collectErrors(page);
    const mock = await mockMobileBackend(page);
    let approved = false;
    await page.route('**/reliant.v1.ApprovalService/Approve*', (route) => {
      approved = true;
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: true }) });
    });
    await page.goto('/m/inbox');

    const approval = page.getByTestId('inbox-item-approval:ap_1');
    const approve = approval.getByRole('button', { name: 'Approve' });
    await onceLoaded(page, (t) => expect(approve).toBeVisible(t));
    const box = await approve.boundingBox();
    expect(box!.height).toBeGreaterThanOrEqual(44);
    await approve.click();
    await expect.poll(() => approved).toBe(true);

    const question = page.getByTestId('inbox-item-question:q_1');
    await expect(question.getByText(/Not blocking/)).toBeVisible();
    await question.getByRole('button', { name: /Answer/ }).click();
    await question.getByRole('radio', { name: /Read replica/ }).click();
    await question.getByRole('button', { name: /Submit/ }).click();
    await expect.poll(() => mock.answered.length).toBe(1);
    expect(mock.answered[0]).toMatchObject({ questionId: 'q_1', action: 'reply' });

    await noSidewaysScroll(page);
    expect(errors).toEqual([]);
  });

  test('every control in the chat timeline and composer is a 44px target', async ({ page }) => {
    await mockMobileBackend(page);
    await page.goto('/m/chats/chat_a');
    await onceLoaded(page, (t) => expect(page.getByTestId('ask-user-card')).toBeVisible(t));
    const small = await page.evaluate(() =>
      Array.from(document.querySelectorAll('button, a[href], [role="button"], [role="radio"], textarea, select'))
        .filter((el) => {
          const r = el.getBoundingClientRect();
          const s = getComputedStyle(el);
          return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.pointerEvents !== 'none' && Number(s.opacity) > 0;
        })
        .filter((el) => {
          const r = el.getBoundingClientRect();
          return r.width < 44 || r.height < 44;
        })
        .map((el) => el.getAttribute('aria-label') || (el as HTMLElement).innerText.trim().slice(0, 30) || el.tagName),
    );
    expect(small).toEqual([]);
    // No text field small enough for iOS to zoom the page into it.
    const fieldFont = await page.getByPlaceholder('Or type your own answer...').evaluate((el) => parseFloat(getComputedStyle(el).fontSize));
    expect(fieldFont).toBeGreaterThanOrEqual(16);
    await noSidewaysScroll(page);
  });

  test('an async question is answered in the timeline, then collapses to one line', async ({ page }) => {
    const mock = await mockMobileBackend(page);
    await page.goto('/m/chats/chat_a');
    const card = page.getByTestId('ask-user-card');
    await onceLoaded(page, (t) => expect(card).toBeVisible(t));
    await card.getByRole('radio', { name: /Login only/ }).click();
    const submit = card.getByRole('button', { name: /Submit/ });
    expect((await submit.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await submit.click();
    await expect.poll(() => mock.answered.length).toBe(1);
    expect(mock.answered[0]).toMatchObject({ questionId: 'q_timeline', action: 'reply' });

    const summary = card.getByTestId('ask-user-summary');
    await onceLoaded(page, (t) => expect(summary).toBeVisible(t));
    await expect(summary).toHaveAttribute('aria-expanded', 'false');
    await expect(summary).toContainText('Should the retry fix cover the signup flow too?');
    await expect(summary).toContainText('Login only');
    expect((await summary.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await summary.click();
    await expect(card.getByTestId('ask-user-answers')).toContainText('Login only');
  });

  test('Diagnostics shows the stream state and copies a report', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await mockMobileBackend(page, { stream: 'unavailable' });
    await page.goto('/m/diagnostics');
    const screen = page.getByTestId('mobile-diagnostics');
    await onceLoaded(page, (t) => expect(screen.getByText('Update stream', { exact: true })).toBeVisible(t));
    // The mocked stream fails, and the failure is recorded on the device.
    await expect(screen.getByTestId('diagnostics-error').filter({ hasText: STREAM_ERROR_MESSAGE }).first()).toBeVisible();
    await screen.getByRole('button', { name: 'Copy diagnostics' }).click();
    await expect(screen.getByRole('button', { name: 'Copied' })).toBeVisible();
    const copied = await page.evaluate(() => navigator.clipboard.readText());
    expect(copied).toContain('Reliant diagnostics');
    expect(copied).toContain('Recent errors');
    await noSidewaysScroll(page);
  });

  test('the console nav is an off-canvas drawer, and nothing scrolls sideways', async ({ page }) => {
    await mockMobileBackend(page);
    await page.goto('/forge-workloads-preview?desktop=1');
    // The console is a page of the app's shell (Forge/__preview__/PreviewShellFrame): its nav is the shell's drawer.
    const nav = page.getByTestId('shell-nav');
    const present = await devHarnessPresent(page, '/forge-workloads-preview', nav);
    test.skip(!present, 'the fixture harness is a dev-build-only route');

    await noSidewaysScroll(page);
    const open = page.getByTestId('shell-nav-toggle');
    await expect(open).toBeVisible();
    await open.click();
    await expect(nav).toHaveAttribute('data-state', 'open');
    await expect(nav.getByRole('link', { name: 'Data' })).toBeVisible();
    // A tap beside the drawer closes it (Escape on a console page leaves the console).
    const viewport = page.viewportSize()!;
    await page.mouse.click(viewport.width - 8, Math.round(viewport.height / 2));
    await expect(nav).toHaveAttribute('data-state', 'closed');
  });
});
