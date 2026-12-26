import { expect, test, type Page } from '@playwright/test';
import { steadyMicrophone } from './helpers/steadyMicrophone';

// The composer's buttons while someone dictates and the agent runs, in a real
// browser on fixture data, with a fake voice socket. DICTATION_SHOTS=<dir>
// saves a picture of each state.

const CONFIG = {
  AUTH_MODE: 'cloud',
  API_URL: 'https://api.e2e.invalid',
  CONTROL_PLANE_API_URL: 'https://cp.e2e.invalid',
  APP_URL: 'https://app.e2e.invalid',
  GATEWAY_URL: 'https://gw.e2e.invalid',
  SUPABASE_URL: 'https://e2e.supabase.co',
  SUPABASE_ANON_KEY: 'e2e-anon-key',
  ENVIRONMENT: 'e2e',
  FIXTURES_SCENARIO: 'shop',
  FIXTURES_READ_ONLY: 'false',
};

type VoiceWindow = { __voice: ((event: object) => void) | null; __paused?: string[] };

const SHOTS = process.env.DICTATION_SHOTS;

test.use({
  permissions: ['microphone'],
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'] },
});

/** A chat whose agent runs. */
async function open(page: Page): Promise<void> {
  await page.route('**/config.js', (route) => route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(CONFIG)};` }));
  await page.route('**/v1/voice/session/dictation', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', headers: { 'Access-Control-Allow-Origin': '*' }, body: '{"type":"dictation_capabilities","protocol":1}' }),
  );
  await page.addInitScript(() => {
    const w = window as unknown as VoiceWindow & { __forgeFixtures: object };
    w.__forgeFixtures = { now: Date.now(), overlays: ['chat-voice', 'empty-reads'] };
    w.__voice = null;
    window.WebSocket = new Proxy(window.WebSocket, {
      construct(Real, args: [string, string[]]) {
        if (!String(args[0]).includes('/v1/voice/session')) return new Real(...args);
        const socket = { readyState: 1, onopen: null as (() => void) | null, onmessage: null as ((ev: { data: string }) => void) | null, send: () => undefined, close: () => undefined };
        w.__voice = (event) => socket.onmessage?.({ data: JSON.stringify(event) });
        setTimeout(() => socket.onopen?.());
        return socket;
      },
    });
  });
  await page.goto('/c/shop-chat-cart-totals');
}

const server = (page: Page, event: object) => page.evaluate((e) => (window as unknown as VoiceWindow).__voice!(e), event);

for (const [name, use] of [
  ['phone', { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true }],
  ['desktop', { viewport: { width: 1280, height: 800 } }],
] as const) {
  test.describe(name, () => {
    test.use(use);

    // Also catches dictation being dropped when the chat's project loads after the mic tap: a failure right after mic.click() is that, not a flake.
    test('dictating while the agent runs: Done and Queue, and no Stop until it is over', async ({ page }) => {
      test.setTimeout(90_000);
      const shot = async (state: string) => {
        if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}-${state}.png` });
      };
      await page.addInitScript(steadyMicrophone);
      await open(page);
      const mic = page.getByTestId('dictate-button');
      const stop = page.getByTestId('stop-button');
      const send = page.getByTestId('send-button');
      const queue = page.getByTestId('queue-send-button');
      const box = page.getByTestId('chat-input');
      await expect(stop).toBeVisible({ timeout: 30_000 });
      await shot('1-before');

      await mic.click();
      await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice);
      await expect(page.getByTestId('dictation-bar')).toContainText('Recording');
      await expect(mic).toHaveAccessibleName('Done');
      await expect(send).toBeDisabled();
      await expect(stop).toHaveCount(0);
      await shot('2-recording-empty');

      await server(page, { type: 'final', text: 'Also check the tests.' });
      await expect(box).toHaveValue('Also check the tests.');
      await expect(queue).toBeEnabled();
      await expect(mic).toHaveAccessibleName('Done');
      await expect(stop).toHaveCount(0);
      await expect(send).toHaveCount(0);
      await shot('3-recording-words');

      await mic.click();
      await server(page, { type: 'done', reason: 'stopped' });
      await expect(page.getByTestId('dictation-bar')).toHaveCount(0);
      await expect(mic).toHaveAccessibleName('Dictate');
      await expect(stop).toBeVisible();
      await expect(queue).toBeEnabled();
      await expect(box).toHaveValue('Also check the tests.');
      await shot('4-after');
    });

    if (name === 'desktop')
      test('Escape drops the dictation, and held down leaves the agent running', async ({ page }) => {
        test.setTimeout(90_000);
        await open(page);
        await expect(page.getByTestId('stop-button')).toBeVisible({ timeout: 30_000 });
        await page.getByTestId('chat-input').click();
        await page.getByTestId('dictate-button').click();
        await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice);
        await server(page, { type: 'final', text: 'Never mind.' });
        await expect(page.getByTestId('chat-input')).toHaveValue('Never mind.');
        for (let i = 0; i < 4; i++) await page.keyboard.down('Escape'); // held: the later ones repeat
        await page.keyboard.up('Escape');
        await expect(page.getByTestId('dictation-bar')).toHaveCount(0);
        await expect(page.getByTestId('chat-input')).toHaveValue('');
        await expect(page.getByTestId('stop-button')).toBeVisible();
        expect(await page.evaluate(() => (window as unknown as VoiceWindow).__paused ?? [])).toEqual([]);
      });
  });
}
