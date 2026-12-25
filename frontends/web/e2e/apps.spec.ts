import { expect, test, type Page } from '@playwright/test';

import { PROJECT, mockAppsBackend } from './appsMocks';

// Deployed apps as first-class surfaces, against a mocked backend
// (appsMocks.ts): the apps on Projects, the home view, a chat that deployed,
// and onboarding's choice between building an app, connecting a repository
// and just chatting.

// The apps are a filter of Projects (U6, one shell): a project row carries
// its app's chip, and an app with no code here is a row of its own
// (components/Projects/ProjectsPage.tsx, over ProjectService/ListProjectsWithApps).
const catalogRow = (page: Page, key: string) => page.locator(`[data-testid="projects-row"][data-row-key="${key}"]`);

test.describe('Apps', () => {
  test('the retired /apps opens Projects narrowed to the apps, each with its deploy state', async ({ page }) => {
    await mockAppsBackend(page);
    // The index is ready when its rows render; an unrelated Monaco CDN
    // loader can leave the document load event pending (CI trace 40471064815).
    // The retired /apps: Projects, narrowed to the apps (lib/paths/legacy.ts).
    await page.goto('/apps', { waitUntil: 'domcontentloaded' });
    await expect(page).toHaveURL(/\/projects\?show=apps$/, { timeout: 15_000 });
    await expect(page.getByTestId('projects-filter-with_apps')).toHaveAttribute('aria-pressed', 'true');

    // The forge project: its row opens the project, its chip says the app is live.
    const store = catalogRow(page, PROJECT.id);
    await expect(store).toBeVisible({ timeout: 15_000 });
    await expect(store.getByRole('link', { name: 'Open storefront' })).toHaveAttribute('href', `/projects/${PROJECT.id}`);
    await expect(store.getByTestId('app-chip').first()).toHaveAttribute('data-app-state', 'live');
    // An API is not a destination: its URL is never linked here.
    await expect(store.getByRole('link', { name: /calm-heron\.reliantapps\.dev/ })).toHaveCount(0);

    // An app nobody opened as a Reliant project is still listed: the org deployed it.
    const status = catalogRow(page, 'app:status-page');
    await expect(status).toBeVisible();
    await expect(status.getByRole('link', { name: 'Open the status-page app' })).toHaveAttribute('href', '/forge/p/status-page');
  });

  test('the bare /forge lands on the apps', async ({ page }) => {
    await mockAppsBackend(page);
    await page.goto('/forge');
    await expect(page).toHaveURL(/\/projects\?show=apps$/, { timeout: 15_000 });
    await expect(page.getByTestId('projects-page')).toBeVisible();
  });

  test('onboarding offers building an app as a peer of chatting', async ({ page }) => {
    await mockAppsBackend(page, { onboarded: false });
    const plan = encodeURIComponent(JSON.stringify({ compute: 'cloud_free_trial', modelProvider: 'reliant_credits', brief: 'off' }));
    await page.goto(`/onboarding?plan=${plan}`);
    const dialog = page.getByRole('dialog', { name: 'Onboarding setup' });
    await expect(dialog.getByText('What do you want to do first?')).toBeVisible({ timeout: 15_000 });
    await expect(dialog.getByTestId('onboarding-choice-build-app')).toBeVisible();
    await expect(dialog.getByTestId('onboarding-choice-github')).toBeVisible();
    await expect(dialog.getByTestId('onboarding-choice-chat')).toBeVisible();
  });
});
