import { expect, test, type BrowserContext, type Page, type Worker } from '@playwright/test';

import { mockAppsBackend } from './appsMocks';
import { PHONE } from './mobileMocks';

// Push notifications with the real worker (public/push-notifications/sw.js) in
// a real browser: turned on from settings, a push delivered to the worker, its
// notification clicked. Two ends are stood in for, because they are outside the
// browser: the vendor's push service (PushManager.subscribe answers with a made
// up address, and DevTools delivers the push), and the person's click, which
// is dispatched in the worker. A browser lets only a real click focus or open
// a window, so those two calls are recorded; which window is chosen, and where
// it navigates, is the real thing.

// The whole browser, headless: Playwright's default headless shell denies
// every notification permission. `playwright install chromium` brings both.
test.use({ channel: 'chromium' });

const ACME = { id: 'org_acme', name: 'Acme', slug: 'acme', role: 'owner', isOwner: true, isDefault: true };
const SIDE = { id: 'org_side', name: 'Side Project', slug: 'side', role: 'member', isOwner: false, isDefault: false };
const LOADED = { timeout: 20_000 };
const WORKER = '/push-notifications/sw.js';

interface Recorded {
  recorded: { shown: string[]; opened: string[]; focused: string[] };
}

async function signedIn(page: Page): Promise<void> {
  await mockAppsBackend(page, {
    person: true,
    orgRoutes: true,
    orgs: [ACME, SIDE],
    environmentsByOrg: { org_acme: [], org_side: [] },
    projectsByOrg: { org_acme: [], org_side: [] },
  });
  // Without a yes, a GTM page sends the person home.
  await page.route('**/reliant.v1.GtmService/GetGtmAccess**', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ enabled: true }) }),
  );
}

/** Install the worker as the app does, and record what a click may do only for a person. */
async function installWorker(page: Page): Promise<Worker> {
  const context = page.context();
  const started = context.serviceWorkers().find((w) => w.url().endsWith(WORKER)) ?? context.waitForEvent('serviceworker');
  await page.evaluate((url) => navigator.serviceWorker.register(url, { scope: '/push-notifications/', updateViaCache: 'none' }).then(() => {}), WORKER);
  const worker = await started;
  await worker.evaluate(() => {
    const scope = self as unknown as Recorded & Pick<typeof globalThis, 'setTimeout'> & { clients: { openWindow: unknown }; WindowClient: { prototype: { focus: unknown } } };
    scope.recorded = { shown: [], opened: [], focused: [] };
    // Noted once it is really shown: asking for the list any earlier can lose it.
    const show = ServiceWorkerRegistration.prototype.showNotification;
    ServiceWorkerRegistration.prototype.showNotification = async function (title, options) {
      await show.call(this, title, options);
      scope.recorded.shown.push(title);
    };
    // The worker waits 0.4s for a window's answer; a loaded test machine can take longer.
    const wait = scope.setTimeout.bind(scope);
    scope.setTimeout = ((run: () => void) => wait(run, 10_000)) as typeof scope.setTimeout;
    scope.clients.openWindow = async (url: string) => void scope.recorded.opened.push(url);
    scope.WindowClient.prototype.focus = async function (this: { url: string }) {
      scope.recorded.focused.push(this.url);
    };
  });
  return worker;
}

const recorded = (worker: Worker) => worker.evaluate(() => (self as unknown as Recorded).recorded);

/** Deliver a push as the browser would on receiving one from its push service. */
async function deliver(context: BrowserContext, page: Page, data: string): Promise<void> {
  const cdp = await context.newCDPSession(page);
  const registration = new Promise<string>((resolve) => {
    cdp.on('ServiceWorker.workerRegistrationUpdated', ({ registrations }) => {
      const ours = registrations.find((r) => r.scopeURL.endsWith('/push-notifications/') && !r.isDeleted);
      if (ours) resolve(ours.registrationId);
    });
  });
  await cdp.send('ServiceWorker.enable');
  await cdp.send('ServiceWorker.deliverPushMessage', { origin: new URL(page.url()).origin, registrationId: await registration, data });
}

/** Push `path`, wait for its notification, and click it. */
async function pushAndClick(page: Page, worker: Worker, path: string): Promise<void> {
  const before = (await recorded(worker)).shown;
  await deliver(page.context(), page, JSON.stringify({ id: `msg:${path}`, title: 'An agent is waiting for your answer', path }));
  await expect.poll(async () => (await recorded(worker)).shown, LOADED).toEqual([...before, 'An agent is waiting for your answer']);
  await worker.evaluate(async () => {
    const scope = self as unknown as {
      registration: ServiceWorkerRegistration;
      NotificationEvent: new (type: string, init: { notification: Notification }) => Event;
      dispatchEvent: (event: Event) => boolean;
    };
    const [notification] = await scope.registration.getNotifications();
    scope.dispatchEvent(new scope.NotificationEvent('notificationclick', { notification }));
  });
}

test.beforeEach(async ({ context }) => {
  await context.grantPermissions(['notifications']);
});

// A server with no VAPID key: as it answers, nothing can be turned on.
for (const [name, use, url] of [
  ['a computer', { viewport: { width: 1280, height: 800 } }, '/settings/notifications'],
  ['a phone', PHONE, '/m/settings?section=notifications'],
] as const) {
  test.describe(`with no key on the server, on ${name}`, () => {
    test.use(use);

    test('settings say so and offer nothing to turn on', async ({ page }) => {
      await signedIn(page);
      await page.route('**/reliant.v1.PushService/ListPushDevices**', (route) =>
        route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({}) }),
      );
      await page.goto(url);
      const section = page.getByTestId('push-devices');
      await expect(section.getByText('Push notifications are not set up on this server.')).toBeVisible(LOADED);
      await expect(section.getByRole('button')).toHaveCount(0);
      expect(await page.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).length)).toBe(0);
    });
  });
}

test.describe('on a computer', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('a click opens the page in its own org, in the window that is open', async ({ page }) => {
    await signedIn(page);
    await page.goto('/o/acme/projects');
    await expect(page.getByTestId('org-switcher-name')).toHaveText('Acme', LOADED);
    const worker = await installWorker(page);
    // The worker controls no page, so it cannot affect how one loads.
    expect(await page.evaluate(() => navigator.serviceWorker.controller)).toBeNull();

    await pushAndClick(page, worker, '/o/org_side/projects');
    await expect(page).toHaveURL(/\/o\/side\/projects$/, LOADED);
    await expect(page.getByTestId('org-switcher-name')).toHaveText('Side Project', LOADED);
    expect((await recorded(worker)).opened).toEqual([]);
    expect((await recorded(worker)).focused).toHaveLength(1);

    // A link with a query keeps it through the org switch, and clicked again
    // finds the window it opened: typing there no longer matters.
    await pushAndClick(page, worker, '/o/org_acme/inbox?projects=all');
    await expect(page).toHaveURL(/\/o\/acme\/inbox\?projects=all$/, LOADED);
    await page.evaluate(() => {
      const field = document.createElement('textarea');
      field.setAttribute('data-testid', 'draft');
      document.body.append(field);
    });
    await page.getByTestId('draft').fill('half a message');
    await pushAndClick(page, worker, '/o/org_acme/inbox?projects=all');
    await expect.poll(async () => (await recorded(worker)).focused.length, LOADED).toBe(3);
    expect((await recorded(worker)).opened).toEqual([]);
  });

  test('a window with something typed stays where it is, in its org', async ({ page }) => {
    await signedIn(page);
    await page.goto('/o/acme/projects');
    await expect(page.getByTestId('org-switcher-name')).toHaveText('Acme', LOADED);
    const worker = await installWorker(page);
    // Any field of the page: what counts is that the person typed in it.
    await page.evaluate(() => {
      const field = document.createElement('textarea');
      field.setAttribute('data-testid', 'draft');
      document.body.append(field);
    });
    await page.getByTestId('draft').fill('half a message');

    await pushAndClick(page, worker, '/o/org_side/projects');
    await expect.poll(async () => (await recorded(worker)).opened, LOADED).toEqual(['/o/org_side/projects']);
    await expect(page).toHaveURL(/\/o\/acme\/projects$/);
    await expect(page.getByTestId('org-switcher-name')).toHaveText('Acme');
  });

  test('while the last person\'s sign-out is unfinished their pushes show nothing, and reconnecting finishes it', async ({ page }) => {
    await signedIn(page);
    // Offline, as this browser's own half sees it: neither way of ending the subscription works.
    await page.addInitScript(() => {
      const { getSubscription } = PushManager.prototype;
      const { unregister } = ServiceWorkerRegistration.prototype;
      const offline = () => localStorage.getItem('test-offline') !== null;
      PushManager.prototype.getSubscription = function () {
        return offline() ? Promise.reject(new Error('offline')) : getSubscription.call(this);
      };
      ServiceWorkerRegistration.prototype.unregister = function () {
        return offline() ? Promise.reject(new Error('offline')) : unregister.call(this);
      };
    });
    // The last person's visit needs the origin, not the app: loading it twice took a busy machine the whole test's time.
    await page.route('**/before', (route) => route.fulfill({ contentType: 'text/html', body: '<!doctype html>' }));
    await page.goto('/before');
    const worker = await installWorker(page);
    // It would end the registration itself, and be gone before it could be asked what it showed.
    await worker.evaluate(() => {
      const scope = self as unknown as Recorded & { released: number };
      scope.released = 0;
      ServiceWorkerRegistration.prototype.unregister = async () => (scope.released += 1) > 0;
    });
    await page.evaluate(() => {
      localStorage.setItem('test-offline', '1');
      localStorage.setItem('reliant-push-device', JSON.stringify({ userId: 'user_before', deviceId: 'dev_0' }));
    });

    // The next person's page: the one before them is let go of, which fails.
    await page.goto('/o/acme/projects');
    const pending = () => page.evaluate(() => [localStorage.getItem('reliant-push-device'), localStorage.getItem('reliant-push-release')]);
    await expect.poll(pending, LOADED).toEqual([null, '1']);
    const silent = () =>
      page.evaluate(
        () =>
          new Promise((resolve) => {
            const open = indexedDB.open('reliant-push', 1);
            open.onupgradeneeded = () => open.result.createObjectStore('state');
            open.onsuccess = () => {
              const read = open.result.transaction('state').objectStore('state').get('silent');
              read.onsuccess = () => resolve(read.result);
              open.result.close();
            };
          }),
      );
    await expect.poll(silent, LOADED).toBe(true);
    await deliver(page.context(), page, JSON.stringify({ id: 'm-1', title: 'For the person before', path: '/inbox' }));
    await expect.poll(() => worker.evaluate(() => (self as unknown as { released: number }).released), LOADED).toBe(1);
    expect((await recorded(worker)).shown).toEqual([]);

    await page.evaluate(() => {
      localStorage.removeItem('test-offline');
      window.dispatchEvent(new Event('online'));
    });
    await expect.poll(pending, LOADED).toEqual([null, null]);
    expect(await page.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).length)).toBe(0);
  });

  test('turning it on in settings asks, subscribes and registers this browser', async ({ page }) => {
    await signedIn(page);
    const registered: Record<string, unknown>[] = [];
    await page.route('**/reliant.v1.PushService/**', (route) => {
      const body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
      const device = { id: 'dev_1', label: String(registered[0]?.label ?? body.label), createdAt: new Date().toISOString() };
      if (route.request().url().endsWith('/RegisterPushDevice')) registered.push(body);
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(
          route.request().url().includes('/ListPushDevices')
            ? { available: true, vapidPublicKey: 'BAQE', devices: registered.length > 0 ? [device] : [] }
            : { device },
        ),
      });
    });
    await page.addInitScript(() => {
      const key = new Uint8Array([4, 5]).buffer;
      PushManager.prototype.subscribe = async () =>
        ({ endpoint: 'https://push.example/made-up', options: {}, getKey: () => key, unsubscribe: async () => true }) as unknown as PushSubscription;
    });
    await page.goto('/settings/notifications');
    const section = page.getByTestId('push-devices');
    await section.getByRole('button', { name: 'Turn on for this device' }).click(LOADED);
    await expect(section.getByText('(this device)')).toBeVisible(LOADED);
    expect(registered).toEqual([expect.objectContaining({ endpoint: 'https://push.example/made-up', p256dh: 'BAU', auth: 'BAU', vapidPublicKey: 'BAQE' })]);
    expect(await page.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).map((r) => new URL(r.scope).pathname))).toEqual(['/push-notifications/']);
  });
});

test.describe('on a phone', () => {
  test.use(PHONE);

  test('a click opens the page\'s phone twin, and a GTM page as it is, in its org', async ({ page }) => {
    await signedIn(page);
    await page.goto('/m/chats');
    // Started: the list has named its scope. A window still starting may not
    // answer in time, and the worker then opens another.
    await expect(page).toHaveURL(/\/m\/chats\?projects=all$/, LOADED);
    const worker = await installWorker(page);

    await pushAndClick(page, worker, '/o/org_side/inbox?projects=all');
    await expect(page).toHaveURL(/\/m\/inbox\?projects=all$/, LOADED);
    // The phone's pages name no org in their URL; the tab's org is what they show.
    await expect.poll(() => page.evaluate(() => sessionStorage.getItem('reliant.activeOrg.user_apps')), LOADED).toBe('org_side');

    await pushAndClick(page, worker, '/o/org_acme/gtm/strategy');
    // The page itself: it has no phone twin. The projects on screen come along, as from any page.
    await expect(page.getByTestId('gtm-strategy')).toBeVisible(LOADED);
    await expect(page).toHaveURL(/\/o\/acme\/gtm\/strategy\?projects=all$/);
    expect((await recorded(worker)).opened).toEqual([]);
  });
});
