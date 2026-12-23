import { expect, test } from '@playwright/test';

// A voice call's microphone is read on the browser's audio thread
// (components/Voice/micProcessor.ts, an AudioWorklet module). Read on the
// page's own thread, 100 to 400 ms of what the person said was gone each time
// the page was busy, and the voice misheard them. So, on fixture data with a
// fake voice socket: a page that is blocked while the person speaks loses no
// sample, and the module loads under the app's Content-Security-Policy.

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

type VoiceWindow = {
  /** The context's sample count at the end of each frame the worklet posted. */
  __mic: number[];
  __voice: { sent: number; server(event: object): void } | null;
};

test.use({
  permissions: ['microphone'],
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'] },
});

test('a busy page loses nothing the person says on a call', async ({ page }) => {
  test.setTimeout(60_000);
  const cspViolations: string[] = [];
  page.on('console', (message) => {
    if (message.type() === 'error' && /Content Security Policy/i.test(message.text())) cspViolations.push(message.text());
  });
  await page.route('**/config.js', (route) =>
    route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(CONFIG)};` }),
  );
  await page.addInitScript(() => {
    const w = window as unknown as VoiceWindow & { __forgeFixtures: object };
    w.__forgeFixtures = { now: Date.now(), overlays: ['chat-voice', 'empty-reads'] };
    w.__mic = [];
    w.__voice = null;
    const RealNode = window.AudioWorkletNode;
    window.AudioWorkletNode = class extends RealNode {
      constructor(...args: ConstructorParameters<typeof RealNode>) {
        super(...args);
        this.port.addEventListener('message', (e: MessageEvent<{ end: number }>) => w.__mic.push(e.data.end));
      }
    };
    window.WebSocket = new Proxy(window.WebSocket, {
      construct(Real, args: [string, string[]]) {
        if (!String(args[0]).includes('/v1/voice/session')) return new Real(...args);
        const socket = {
          readyState: 1,
          onmessage: null as ((ev: { data: string }) => void) | null,
          send: (data: unknown) => void (w.__voice!.sent += data instanceof ArrayBuffer ? 1 : 0),
          close: () => undefined,
        };
        w.__voice = { sent: 0, server: (event) => socket.onmessage?.({ data: JSON.stringify(event) }) };
        return socket;
      },
    });
  });

  await page.goto('/new');
  await page.getByTestId('voice-mic-button').first().click({ timeout: 30_000 });
  await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice);
  await page.evaluate(() => {
    const { __voice: voice } = window as unknown as VoiceWindow;
    voice!.server({ type: 'session', session_id: 's1', think_model: 'm', think_tag: 'fast', stt_model: 'stt', tts_model: 'tts', resumed: false });
    voice!.server({ type: 'ready' });
  });
  const frames = () => page.evaluate(() => (window as unknown as VoiceWindow).__mic.length);
  await expect.poll(frames, { message: 'the worklet hands over the microphone' }).toBeGreaterThan(5);

  const before = await page.evaluate(() => {
    const { __mic, __voice } = window as unknown as VoiceWindow;
    const at = { mic: __mic.length, sent: __voice!.sent };
    const until = performance.now() + 400;
    while (performance.now() < until) {
      // The page is busy.
    }
    return at;
  });
  await expect.poll(frames).toBeGreaterThan(before.mic + 10);

  const after = await page.evaluate(() => {
    const { __mic, __voice } = window as unknown as VoiceWindow;
    return { ends: [...__mic], sent: __voice!.sent };
  });
  const steps = after.ends.slice(1).map((end, i) => end - after.ends[i]);
  expect(new Set(steps), 'samples from the end of one frame to the end of the next').toEqual(new Set([1024]));
  expect(after.sent - before.sent, 'every frame goes to the voice server').toBe(after.ends.length - before.mic);
  expect(cspViolations, 'no Content-Security-Policy violations').toEqual([]);
});
