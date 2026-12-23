import { expect, test, type Page } from '@playwright/test';

// A voice call's microphone is read on the browser's audio thread
// (components/Voice/microphone.ts, an AudioWorklet module). Read on the page's
// own thread, 100 to 400 ms of what the person said was gone each time the
// page was busy, and the voice misheard them. On fixture data with a fake voice
// socket and a microphone whose samples are numbered, so that one that is
// lost, sent twice or out of order shows.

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
  __voice: { sent: number[][]; server(event: object): void } | null;
};

/** The microphone's samples count from 0 to this and start again. */
const NUMBERS = 32_000;

test.use({
  permissions: ['microphone'],
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'] },
});

async function startCall(page: Page): Promise<void> {
  await page.route('**/config.js', (route) =>
    route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(CONFIG)};` }),
  );
  await page.addInitScript((numbers) => {
    const w = window as unknown as VoiceWindow & { __forgeFixtures: object };
    w.__forgeFixtures = { now: Date.now(), overlays: ['chat-voice', 'empty-reads'] };
    w.__voice = null;
    AudioContext.prototype.createMediaStreamSource = function () {
      const source = this.createBufferSource();
      source.buffer = this.createBuffer(1, numbers, this.sampleRate);
      const samples = source.buffer.getChannelData(0);
      for (let n = 0; n < numbers; n++) samples[n] = (n + 1.5) / 0x7fff;
      source.loop = true;
      source.start();
      return source as unknown as MediaStreamAudioSourceNode;
    };
    window.WebSocket = new Proxy(window.WebSocket, {
      construct(Real, args: [string, string[]]) {
        if (!String(args[0]).includes('/v1/voice/session')) return new Real(...args);
        const socket = {
          readyState: 1,
          onmessage: null as ((ev: { data: string }) => void) | null,
          send: (data: unknown) => {
            if (data instanceof ArrayBuffer) w.__voice!.sent.push([...new Int16Array(data)]);
          },
          close: () => undefined,
        };
        w.__voice = { sent: [], server: (event) => socket.onmessage?.({ data: JSON.stringify(event) }) };
        return socket;
      },
    });
  }, NUMBERS);
  await page.goto('/new');
  await page.getByTestId('voice-mic-button').first().click({ timeout: 30_000 });
  await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice);
  await page.evaluate(() => {
    const { __voice: voice } = window as unknown as VoiceWindow;
    voice!.server({ type: 'session', session_id: 's1', think_model: 'm', think_tag: 'fast', stt_model: 'stt', tts_model: 'tts', resumed: false });
    voice!.server({ type: 'ready' });
  });
}

const sentFrames = (page: Page) => page.evaluate(() => (window as unknown as VoiceWindow).__voice!.sent.length);

/** How many samples are missing between one sent sample and the next, where any are; below 0 where some come again. */
async function jumps(page: Page, fromFrame: number): Promise<number[]> {
  const sent = await page.evaluate((from) => (window as unknown as VoiceWindow).__voice!.sent.slice(from).flat(), fromFrame);
  return sent.slice(1).flatMap((v, i) => {
    const jump = ((((v - sent[i] - 1 + NUMBERS / 2) % NUMBERS) + NUMBERS) % NUMBERS) - NUMBERS / 2;
    return jump === 0 ? [] : [jump];
  });
}

/** The page does nothing else for 400 ms, and then lives on until what was said meanwhile has been sent. */
async function keepBusy(page: Page): Promise<void> {
  const before = await page.evaluate(() => {
    const until = performance.now() + 400;
    while (performance.now() < until) {
      // The page is busy.
    }
    return (window as unknown as VoiceWindow).__voice!.sent.length;
  });
  await expect.poll(() => sentFrames(page)).toBeGreaterThan(before + 10);
}

test('a busy page loses nothing the person says on a call', async ({ page }) => {
  test.setTimeout(60_000);
  const cspViolations: string[] = [];
  page.on('console', (message) => {
    if (message.type() === 'error' && /Content Security Policy/i.test(message.text())) cspViolations.push(message.text());
  });
  await startCall(page);
  await expect.poll(() => sentFrames(page), { message: 'the microphone is sent' }).toBeGreaterThan(5);
  await keepBusy(page);
  expect(await jumps(page, 0)).toEqual([]);
  expect(cspViolations, 'no Content-Security-Policy violations').toEqual([]);
});

test('a call whose microphone module comes late starts without it, and takes it up without repeating or reordering a sample', async ({ page }) => {
  test.setTimeout(60_000);
  let letIn!: () => void;
  const late = new Promise<void>((resolve) => (letIn = resolve));
  await page.route(/micProcessor/, async (route) => {
    await late;
    await route.continue();
  });
  await startCall(page);
  await expect.poll(() => sentFrames(page), { message: 'the microphone is sent before the module is there' }).toBeGreaterThan(5);
  const module = page.waitForResponse(/micProcessor/);
  letIn();
  await (await module).finished();
  const atChange = await sentFrames(page);
  await expect.poll(() => sentFrames(page)).toBeGreaterThan(atChange + 20);
  const afterChange = await sentFrames(page);
  await keepBusy(page);
  expect((await jumps(page, 0)).filter((missing) => missing < 0), 'samples sent again or out of order').toEqual([]);
  expect(await jumps(page, afterChange), 'missing once the worklet reads').toEqual([]);
});
