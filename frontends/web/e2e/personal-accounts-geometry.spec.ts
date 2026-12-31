import { expect, test, type Locator } from '@playwright/test';
import { mockMobileBackend } from './mobileMocks';

// Override only the account RPC at the existing browser harness's network
// boundary. The rest of Settings and the real account components stay intact.
const longIdentity = 'a-very-long-personal-account-identity-for-the-engineering-team@example.com';
const windows = [
  { name: '5h', label: '5-hour', usedFraction: 0.03, lengthSeconds: '18000' },
  { name: '7d', label: 'Weekly', usedFraction: 1, lengthSeconds: '604800' },
  { name: '7d_fable', label: 'Weekly · Fable', usedFraction: 0, lengthSeconds: '604800' },
];
const accounts = [
  { id: 'limited', provider: 'claude', providerDisplayName: 'Claude', authKind: 1, label: longIdentity, planDisplay: 'Max 5×', status: 2, limitedWindow: '7d', limitedUntil: '2099-12-31T17:00:00Z', windows, usageSource: 1 },
  { id: 'signed-out', provider: 'claude', providerDisplayName: 'Claude', authKind: 1, label: 'reconnect@example.com', priority: 1, status: 4, needsSignInReason: 'The sign-in expired.', windows: [] },
  { id: 'codex', provider: 'codex', providerDisplayName: 'ChatGPT', authKind: 1, label: 'chatgpt@example.com', planDisplay: 'Pro', status: 1, windows: [
    { name: 'primary', label: 'Weekly', usedFraction: 0.31, lengthSeconds: '604800' },
    { name: 'secondary', label: 'Secondary', usedFraction: 0, lengthSeconds: '604800' },
  ], usageSource: 1 },
];

type Box = { x: number; y: number; width: number; height: number };
async function box(locator: Locator): Promise<Box> {
  await expect(locator).toBeVisible();
  const result = await locator.boundingBox();
  expect(result, `missing box for ${locator}`).not.toBeNull();
  return result!;
}
function inside(inner: Box, outer: Box) {
  const epsilon = 1;
  return inner.x >= outer.x - epsilon && inner.y >= outer.y - epsilon &&
    inner.x + inner.width <= outer.x + outer.width + epsilon && inner.y + inner.height <= outer.y + outer.height + epsilon;
}
function intersects(a: Box, b: Box) {
  return a.x < b.x + b.width - 1 && b.x < a.x + a.width - 1 &&
    a.y < b.y + b.height - 1 && b.y < a.y + a.height - 1;
}

for (const contentWidth of [320, 420, 800]) {
  const phone = contentWidth === 320;
  test(`personal accounts remain usable without overlap at ${contentWidth}px content width`, async ({ page }) => {
    await page.setViewportSize(phone ? { width: 375, height: 844 } : { width: 1600, height: 1000 });
    // Cover both palettes; the reported overlap occurred in dark mode.
    await page.addInitScript(theme => localStorage.setItem('appearance.theme', theme), contentWidth === 420 ? 'light' : 'dark');
    await mockMobileBackend(page);
    await page.route('**/reliant.v1.ProviderAccountService/ListProviderAccounts', route =>
      route.fulfill({ contentType: 'application/json', body: JSON.stringify({ accounts }) }));
    await page.goto(phone ? '/m/settings?section=ai' : '/settings/ai');
    const list = page.getByTestId('account-list');
    // No 5s expect on the cold load: a starved runner's phone route outlasts it.
    // `evaluate` waits for the list, and the checks below assert it visible.
    // Change available content width, not the viewport: settings can be in a
    // narrow split pane even on a desktop viewport.
    await list.evaluate((el, width) => { el.style.width = `${width}px`; el.style.maxWidth = '100%'; }, contentWidth);
    const rows = page.getByTestId('account-row');
    await expect(rows).toHaveCount(3);
    const limited = rows.filter({ has: page.getByText(longIdentity, { exact: true }) });
    const signedOut = rows.filter({ hasText: 'reconnect@example.com' });
    const codex = rows.filter({ hasText: 'chatgpt@example.com' });
    for (const [row, identity, count] of [[limited, longIdentity, 3], [codex, 'chatgpt@example.com', 2]] as const) {
      const meters = row.getByTestId('usage-meters');
      await expect(meters.getByRole('img')).toHaveCount(count);
      const rowBox = await box(row);
      const meterBox = await box(meters);
      const parts = await Promise.all([
        meters,
        row.getByText(identity, { exact: true }),
        row.getByTestId('account-plan'),
        row.getByRole('button', { name: /^Details for / }),
        row.getByRole('button', { name: /^Actions for / }),
      ].map(box));
      for (const [i, part] of parts.entries()) {
        expect(inside(part, rowBox)).toBe(true);
        for (const other of parts.slice(i + 1)) expect(intersects(part, other)).toBe(false);
      }
      const meterBoxes = await Promise.all((await meters.getByRole('img').all()).map(box));
      for (const [i, meter] of meterBoxes.entries()) {
        expect(inside(meter, meterBox)).toBe(true);
        for (const other of meterBoxes.slice(i + 1)) expect(intersects(meter, other)).toBe(false);
      }
    }
    await expect(limited.getByRole('img', { name: 'Weekly 100% used' })).toBeVisible();
    await expect(limited.getByRole('img', { name: 'Weekly · Fable 0% used' })).toBeVisible();
    await expect(codex.getByRole('img', { name: 'Secondary 0% used' })).toBeVisible();
    for (const card of await list.getByTestId('provider-card').all()) {
      expect(inside(await box(card), await box(list))).toBe(true);
      expect(await card.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
    }
    // Bounding boxes alone miss text hidden inside an ellipsis or clipped span.
    await expect.poll(() => limited.getByText(longIdentity, { exact: true }).evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
    const status = limited.getByTestId('account-status');
    await expect.poll(() => status.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
    const statusBox = await box(status);
    expect(intersects(statusBox, await box(limited.getByText(longIdentity, { exact: true })))).toBe(false);
    expect(inside(statusBox, await box(limited))).toBe(true);
    expect(intersects(statusBox, await box(limited.getByTestId('usage-meters')))).toBe(false);
    expect(intersects(statusBox, await box(limited.getByRole('button', { name: /^Details for / })))).toBe(false);
    const reconnect = signedOut.getByRole('button', { name: 'Reconnect', exact: true });
    const reconnectBox = await box(reconnect);
    expect(inside(reconnectBox, await box(signedOut))).toBe(true);
    expect(intersects(reconnectBox, await box(signedOut.getByRole('button', { name: /^Details for / })))).toBe(false);
    expect(intersects(reconnectBox, await box(signedOut.getByRole('button', { name: /^Actions for / })))).toBe(false);
    await limited.getByRole('button', { name: /^Actions for / }).click();
    await expect(page.getByRole('menuitem', { name: 'Rename' })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(page.getByRole('menu', { name: `${longIdentity} actions` })).toBeHidden();
    await expect(list).toBeVisible();
    const details = limited.getByRole('button', { name: /^Details for / });
    await details.click();
    await expect(details).toHaveAttribute('aria-expanded', 'true');
    const detail = limited.locator('[data-row-detail="true"]');
    await expect(detail).toBeVisible();
    expect(inside(await box(detail), await box(limited))).toBe(true);
    await expect(detail.getByRole('button', { name: /refresh/i })).toBeVisible();
    await details.click();
    await expect(details).toHaveAttribute('aria-expanded', 'false');
    await reconnect.click();
    await expect(page.getByText('Reconnect reconnect@example.com', { exact: true })).toBeVisible();
  });
}
