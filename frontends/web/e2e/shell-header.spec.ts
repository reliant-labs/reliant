import { expect, test } from '@playwright/test';

import { mockAppsBackend } from './appsMocks';

// The nav's top row holds the Reliant mark, the org and the scope. Since the
// mark joined it (reliant#5027) the scope's label was cut ("3 projec…") at the
// nav's default width. Only a real layout shows it.

test('"All projects" is not cut at the default nav width', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mockAppsBackend(page);
  await page.goto('/projects?projects=all', { waitUntil: 'domcontentloaded' });
  const label = page.getByTestId('shell-project-name');
  await expect(label).toHaveText('All projects', { timeout: 15_000 });
  await expect(page.getByTestId('shell-scope-brand')).toBeVisible();
  await expect(page.getByTestId('org-switcher-name')).toHaveText('Acme');
  await page.evaluate(() => document.fonts.ready);
  expect(await label.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
});
