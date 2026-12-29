import { expect, test } from '@playwright/test';

import { PROJECT, mockAppsBackend } from './appsMocks';

// REL-51: on the page of a project with nothing deployed, the deploy block
// under the tab row lay over it, so a click on a tab landed on the block. Only
// a real layout shows it: the clicks here go where the pointer is.

test('every tab of an undeployed project opens on a click', async ({ page }) => {
  await mockAppsBackend(page, { environments: [] });
  await page.goto('/projects', { waitUntil: 'domcontentloaded' });
  await page.getByRole('link', { name: `Open ${PROJECT.name}` }).click({ timeout: 15_000 });
  await expect(page.getByTestId('project-deploy')).toBeVisible({ timeout: 15_000 });

  for (const tab of ['workspaces', 'overview', 'settings']) {
    await page.getByTestId(`project-tab-${tab}`).click({ timeout: 5_000 });
    await expect(page.getByTestId(`project-tab-${tab}`)).toHaveAttribute('aria-current', 'page');
  }
});
