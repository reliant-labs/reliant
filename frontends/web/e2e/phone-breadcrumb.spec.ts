import { expect, test, type Page } from '@playwright/test';

import { ENVIRONMENTS, PROJECT, mockAppsBackend } from './appsMocks';
import { PHONE } from './mobileMocks';

// The console's breadcrumb on a phone (Layout/scope/ScopeBreadcrumb.tsx): only
// the current level keeps its name. The levels above it are icons that keep
// their accessible names and still go up; the Project and Service placeholders,
// the page's own trail and the Learn link go, and the nav's drawer has what
// they did. Roles and names are read from the accessibility tree, which leaves
// out what `display: none` hides: jsdom, with no stylesheet, cannot tell.

const LOADED = { timeout: 20_000 };
const DOCS = { ...PROJECT, id: 'proj_docs', name: 'docs-site', path: '/home/workspace/projects/docs-site', forgeProjectName: 'docs-site' };
const GROUP = {
  id: 'grp_shop',
  orgId: 'org_acme',
  createdByUserId: 'user_apps',
  name: 'Shopfront',
  visibility: 'RESOURCE_VISIBILITY_ORG',
  membership: 'PROJECT_GROUP_MEMBERSHIP_EXPLICIT',
  memberProjectIds: [PROJECT.id, DOCS.id],
  memberCount: 2,
  canEdit: false,
};

const bar = (page: Page) => page.getByTestId('scope-breadcrumb');
/** The levels in the bar, by role and accessible name, in order. */
const level = (page: Page, name: string) => bar(page).getByRole('button', { name, exact: true });

async function open(page: Page, path: string, group: Partial<typeof GROUP> = {}): Promise<void> {
  await mockAppsBackend(page, {
    person: true,
    projectsByOrg: { org_acme: [PROJECT, DOCS] },
    environments: ENVIRONMENTS.map((env) => (env.project === 'storefront' ? env : { ...env, project: 'docs-site' })),
  });
  await page.route('**/reliant.v1.ProjectGroupService/ListProjectGroups', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ groups: [{ ...GROUP, ...group }] }) }),
  );
  await page.goto(path);
  await expect(bar(page)).toBeVisible(LOADED);
}

/** The level's own name is on screen in full: its text is neither hidden nor cut. */
async function showsName(page: Page, name: string): Promise<void> {
  const text = level(page, name).getByText(name, { exact: true });
  await expect.poll(() => text.evaluate((el) => el.clientWidth > 1 && el.scrollWidth <= el.clientWidth), LOADED).toBe(true);
}

/** The level is its icon: named, but its text takes no room. */
async function isIcon(page: Page, name: string): Promise<void> {
  await expect(level(page, name)).toBeVisible(LOADED);
  expect(await level(page, name).getByText(name, { exact: true }).evaluate((el) => el.getBoundingClientRect().width)).toBeLessThanOrEqual(1);
}

/**
 * Nothing in the header lies over anything else, and it fits the window. A
 * control's extent is what it draws, not its box: a squeezed button lets its
 * icon and text spill out over its neighbour while the boxes still line up.
 */
async function nothingOverlaps(page: Page): Promise<void> {
  const problems = await page.getByTestId('forge-console-header').evaluate((header) => {
    const drawn = (control: Element) => {
      const range = document.createRange();
      const texts = document.createTreeWalker(control, NodeFilter.SHOW_TEXT);
      const rects = [control.getBoundingClientRect(), ...[...control.querySelectorAll('svg')].map((icon) => icon.getBoundingClientRect())];
      while (control.tagName !== 'SELECT' && texts.nextNode()) {
        // Text that is cut (`truncate`) or kept for a screen reader (`sr-only`) draws inside its own box.
        const clips = getComputedStyle(texts.currentNode.parentElement!).overflowX !== 'visible';
        range.selectNodeContents(texts.currentNode);
        rects.push(clips ? texts.currentNode.parentElement!.getBoundingClientRect() : range.getBoundingClientRect());
      }
      const seen = rects.filter((rect) => rect.width > 1);
      return { left: Math.min(...seen.map((rect) => rect.left)), right: Math.max(...seen.map((rect) => rect.right)) };
    };
    const controls = [...header.querySelectorAll('button, a, select')]
      .filter((el) => el.getBoundingClientRect().width > 0)
      .map((el) => ({ name: el.getAttribute('data-testid') ?? el.tagName, ...drawn(el) }))
      .sort((a, b) => a.left - b.left);
    return controls.flatMap(({ name, right }, i) => {
      const next = controls[i + 1];
      if (next && right > next.left + 0.5) return [`${name} runs into ${next.name}`];
      return right > window.innerWidth ? [`${name} leaves the window`] : [];
    });
  });
  expect(problems).toEqual([]);
}

test.describe('the breadcrumb on a phone', () => {
  test.use(PHONE);

  test('a project keeps its name; All projects is an icon', async ({ page }) => {
    await open(page, '/forge/p/storefront?projects=proj_store');
    await showsName(page, 'storefront');
    await isIcon(page, 'All projects');
    await expect(level(page, 'Service')).toHaveCount(0);
    await expect(bar(page).getByText('Overview')).toBeHidden();
    await expect(page.getByTestId('forge-console-page').getByRole('heading', { level: 1 })).toHaveText('Overview');
    await nothingOverlaps(page);
  });

  test('a service keeps its name; its project is an icon that goes up', async ({ page }) => {
    await open(page, '/forge/p/storefront/services/api?projects=proj_store');
    await showsName(page, 'api');
    await isIcon(page, 'All projects');
    await isIcon(page, 'storefront');
    await nothingOverlaps(page);
    await level(page, 'storefront').tap();
    await expect.poll(() => new URL(page.url()).pathname).toMatch(/\/p\/storefront$/);
    await showsName(page, 'storefront');
  });

  test('a folder keeps its name, and the drawer lists its projects', async ({ page }) => {
    await open(page, '/forge/p/storefront/services?group=grp_shop');
    await showsName(page, 'Shopfront');
    await isIcon(page, 'All projects');
    await expect(level(page, 'Project')).toHaveCount(0);
    await nothingOverlaps(page);

    // The Project placeholder's way in: the drawer's rows for the folder.
    await page.getByTestId('shell-nav-toggle').tap();
    await page.getByTestId(`scope-nav-project-${DOCS.id}`).tap();
    await showsName(page, 'docs-site');
    await isIcon(page, 'Shopfront');
    await nothingOverlaps(page);
    await level(page, 'Shopfront').tap();
    await showsName(page, 'Shopfront');
  });

  test("a folder's Share is in its menu: the bar has no room for it beside the name", async ({ page }) => {
    await open(page, '/forge/p/storefront/services?group=grp_shop');
    await showsName(page, 'Shopfront');
    await expect(page.getByTestId('forge-console-header').getByRole('button', { name: 'Share Shopfront' })).toBeHidden();
    await level(page, 'Shopfront').tap();
    await page.getByTestId('scope-crumb-share-group').tap();
    await expect(page.getByRole('dialog', { name: 'Share projects in Shopfront' })).toBeVisible();
  });

  test('a folder the viewer may edit: Edit folder is its icon, still named, beside the folder', async ({ page }) => {
    await open(page, '/forge/p/storefront/services?group=grp_shop', { canEdit: true });
    const edit = page.getByTestId('forge-console-header').getByRole('button', { name: 'Edit folder', exact: true });
    await expect(edit).toBeVisible(LOADED);
    await expect(level(page, 'Shopfront')).toBeVisible();
    await nothingOverlaps(page);
    await edit.tap();
    await expect(page.getByRole('dialog')).toBeVisible();
  });

  test('a folder narrowed to one app: Edit folder makes room for Show all, and is back after it', async ({ page }) => {
    await open(page, '/forge/p/storefront/services?group=grp_shop&only=storefront', { canEdit: true });
    const header = page.getByTestId('forge-console-header');
    const edit = header.getByRole('button', { name: 'Edit folder', exact: true });
    const showAll = header.getByRole('button', { name: 'Show all 2 apps', exact: true });
    await expect(showAll).toBeVisible(LOADED);
    await expect(edit).toHaveCount(0);
    await nothingOverlaps(page);
    await showAll.tap();
    await expect(edit).toBeVisible();
    await expect(showAll).toHaveCount(0);
    await nothingOverlaps(page);
  });

  test('All projects keeps its name while it is the level on screen', async ({ page }) => {
    await open(page, '/forge/p/storefront/services?projects=all');
    await showsName(page, 'All projects');
    await nothingOverlaps(page);
  });

  test('the docs are in the drawer, under Help', async ({ page }) => {
    await open(page, '/forge/p/storefront?projects=proj_store');
    await expect(page.getByTestId('forge-console-header').getByRole('link', { name: /^Learn about/ })).toHaveCount(0);
    await page.getByTestId('shell-nav-toggle').tap();
    await page.getByTestId('nav-help').tap();
    await expect(page.getByRole('menuitem', { name: 'Docs' })).toBeVisible();
  });
});

test.describe('the breadcrumb on a narrower phone', () => {
  test.use({ ...PHONE, viewport: { width: 360, height: 740 } });

  for (const path of ['/forge/p/storefront?projects=proj_store', '/forge/p/storefront/services/api?projects=proj_store', '/forge/p/storefront/services?group=grp_shop', '/forge/p/storefront/services?group=grp_shop&only=storefront']) {
    test(`nothing overlaps: ${path}`, async ({ page }) => {
      await open(page, path, { canEdit: true });
      await expect(bar(page).getByRole('button').first()).toBeVisible(LOADED);
      await nothingOverlaps(page);
    });
  }
});
