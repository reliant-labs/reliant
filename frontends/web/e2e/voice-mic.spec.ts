import { expect, test, type Locator, type Page } from '@playwright/test';
import { steadyMicrophone } from './helpers/steadyMicrophone';

// Dictation in a composer, in a real browser. Its microphone (a call's is the
// same) is read on the browser's audio thread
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
  __voice: { sent: number[][]; settings: boolean; server(event: object): void } | null;
};

/** The microphone's samples count from 0 to this and start again. */
const NUMBERS = 32_000;

test.use({
  permissions: ['microphone'],
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'] },
});

/** `late`: the microphone module is held back in the page until __letModuleIn(); Playwright does not route a worklet's request. */
async function open(page: Page, { late = false, at = '/new', overlays = [] }: { late?: boolean; at?: string; overlays?: string[] }): Promise<void> {
  await page.route('**/config.js', (route) =>
    route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(CONFIG)};` }),
  );
  await page.route('**/v1/voice/session/dictation', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', headers: { 'Access-Control-Allow-Origin': '*' }, body: '{"type":"dictation_capabilities","protocol":1}' }),
  );
  await page.addInitScript(({ numbers, late, overlays }) => {
    const w = window as unknown as VoiceWindow & { __forgeFixtures: object };
    w.__forgeFixtures = { now: Date.now(), overlays: ['chat-voice', 'empty-reads', ...overlays] };
    w.__voice = null;
    const addModule = AudioWorklet.prototype.addModule;
    AudioWorklet.prototype.addModule = async function (...args) {
      if (late) await new Promise<void>((resolve) => Object.assign(window, { __letModuleIn: resolve }));
      await addModule.apply(this, args);
      Object.assign(window, { __moduleIn: true });
    };
    AudioContext.prototype.createMediaStreamSource = function () {
      Object.assign(window, { __micContext: this });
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
          onopen: null as (() => void) | null,
          onmessage: null as ((ev: { data: string }) => void) | null,
          send: (data: unknown) => {
            if (data instanceof ArrayBuffer) w.__voice!.sent.push([...new Int16Array(data)]);
            else if (JSON.parse(String(data)).type === 'settings') w.__voice!.settings = true;
          },
          close: () => undefined,
        };
        w.__voice = { sent: [], settings: false, server: (event) => socket.onmessage?.({ data: JSON.stringify(event) }) };
        setTimeout(() => socket.onopen?.());
        return socket;
      },
    });
  }, { numbers: NUMBERS, late, overlays });
  await page.goto(at);
}

async function dictate(page: Page, at: { late: boolean; at?: string; overlays?: string[] }): Promise<void> {
  await open(page, at);
  const mic = page.getByTestId('dictate-button').first();
  await mic.hover({ timeout: 30_000 });
  if (!at.late) await page.waitForFunction(() => '__moduleIn' in window);
  await mic.click();
  await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice);
}

const server = (page: Page, event: object) => page.evaluate((e) => (window as unknown as VoiceWindow).__voice!.server(e), event);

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

test('a busy page loses nothing the person says', async ({ page }) => {
  test.setTimeout(60_000);
  const cspViolations: string[] = [];
  page.on('console', (message) => {
    if (message.type() === 'error' && /Content Security Policy/i.test(message.text())) cspViolations.push(message.text());
  });
  await dictate(page, { late: false });
  await expect.poll(() => sentFrames(page), { message: 'the microphone is sent' }).toBeGreaterThan(5);
  await keepBusy(page);
  expect(await jumps(page, 0)).toEqual([]);
  expect(cspViolations, 'no Content-Security-Policy violations').toEqual([]);
});

test('with the microphone module late it starts without it and goes on without it', async ({ page }) => {
  test.setTimeout(60_000);
  await dictate(page, { late: true });
  await expect.poll(() => sentFrames(page), { message: 'the microphone is sent before the module is there' }).toBeGreaterThan(5);
  await page.evaluate(() => (window as unknown as { __letModuleIn(): void }).__letModuleIn());
  const whenLetIn = await sentFrames(page);
  await expect.poll(() => sentFrames(page)).toBeGreaterThan(whenLetIn + 20);
});

test('words go in at the cursor while the person types, and undo takes them out again', async ({ page }) => {
  test.setTimeout(60_000);
  await page.addInitScript(steadyMicrophone);
  await dictate(page, { late: false });
  const box = page.getByTestId('chat-input').first();
  const caret = () => box.evaluate((el: HTMLTextAreaElement) => [el.selectionStart, el.selectionEnd]);

  await box.click();
  await page.keyboard.type('Plan:');
  await server(page, { type: 'partial', text: 'call jon' });
  await expect(box).toHaveValue('Plan: call jon');
  expect(await caret()).toEqual([14, 14]);

  // Typing before the words leaves the caret there while they change.
  await page.keyboard.press('Home');
  await page.keyboard.type('My ');
  await server(page, { type: 'final', text: 'Call John.' });
  await expect(box).toHaveValue('My Plan: Call John.');
  expect(await caret()).toEqual([3, 3]);

  await page.getByTestId('dictate-button').first().click();
  await server(page, { type: 'done', reason: 'stopped' });
  await expect(page.getByTestId('dictation-bar')).toHaveCount(0);
  await expect(box).toBeFocused();
  await page.keyboard.press('ControlOrMeta+z');
  await expect(box).toHaveValue('My Plan:');
  await page.keyboard.press('ControlOrMeta+Shift+z');
  await expect(box).toHaveValue('My Plan: Call John.');
});

test('Escape takes the words out and leaves what was selected and typed', async ({ page }) => {
  test.setTimeout(60_000);
  await dictate(page, { late: false });
  const box = page.getByTestId('chat-input').first();
  await box.click();
  await page.keyboard.type('keep this');
  await server(page, { type: 'final', text: 'And that.' });
  await expect(box).toHaveValue('keep this And that.');
  await page.keyboard.press('Escape');
  await expect(box).toHaveValue('keep this');
  await expect(page.getByTestId('dictation-bar')).toHaveCount(0);
});

test('Send while recording waits for the last words, then sends them', async ({ page }) => {
  test.setTimeout(60_000);
  await page.addInitScript(steadyMicrophone);
  await dictate(page, { late: false });
  const box = page.getByTestId('chat-input').first();
  await server(page, { type: 'partial', text: 'say hello to' });
  await expect(box).toHaveValue('say hello to');
  await page.getByTestId('send-button').first().click();
  await expect(page.getByTestId('send-button').first()).toHaveAccessibleName(/Waiting for your last words/);
  await expect(box).toHaveValue('say hello to');
  await server(page, { type: 'final', text: 'Say hello to Priya.' });
  await server(page, { type: 'done', reason: 'stopped' });
  await expect(page.getByText('Say hello to Priya.').first()).toBeVisible();
  await expect(page.getByTestId('dictation-bar')).toHaveCount(0);
});

test('sound lost while recording: the person is told, and Send leaves the words to be checked first', async ({ page }) => {
  test.setTimeout(60_000);
  await dictate(page, { late: false });
  await expect.poll(() => sentFrames(page)).toBeGreaterThan(5);
  // The browser's audio thread stands still, as on a computer that has no time for it.
  const stoodStillAt = await page.evaluate(async () => {
    await (window as unknown as { __micContext: AudioContext }).__micContext.suspend();
    return performance.now();
  });
  await page.waitForFunction((from) => performance.now() - from > 900, stoodStillAt);
  await page.evaluate(() => (window as unknown as { __micContext: AudioContext }).__micContext.resume());
  const whenBack = await sentFrames(page);
  await expect.poll(() => sentFrames(page)).toBeGreaterThan(whenBack + 40);
  const box = page.getByTestId('chat-input').first();
  await server(page, { type: 'partial', text: 'say to' });
  await page.getByTestId('send-button').first().click();
  await server(page, { type: 'final', text: 'Say to Priya.' });
  await server(page, { type: 'done', reason: 'stopped' });
  await expect(page.getByRole('alert').filter({ hasText: 'Some words may be missing.' })).toBeVisible();
  await expect(box).toHaveValue('Say to Priya.');
  await page.getByTestId('send-button').first().click();
  await expect(page.getByTestId('dictation-bar')).toHaveCount(0);
  await expect(page.getByText('Say to Priya.').first()).toBeVisible();
});

test('in a chat whose machine is offline: dictation needs none', async ({ page }) => {
  test.setTimeout(60_000);
  await dictate(page, { late: false, at: '/c/shop-chat-tax-rates', overlays: ['daemons-offline'] });
  const box = page.getByTestId('chat-input').first();
  await server(page, { type: 'final', text: 'Try the tests again.' });
  await expect(box).toHaveValue('Try the tests again.');
});

test('a call from the Phone row takes the microphone from a dictation', async ({ page }) => {
  test.setTimeout(60_000);
  await dictate(page, { late: false });
  await server(page, { type: 'final', text: 'Half a thought.' });
  await expect(page.getByTestId('voice-mic-button')).toHaveCount(0);
  await page.getByTestId('nav-phone-call').click();
  await expect(page.getByTestId('call-screen')).toBeVisible();
  await expect(page.getByTestId('dictation-bar')).toHaveCount(0);
  await expect(page.getByTestId('dictate-button')).toHaveCount(0);
  await page.getByTestId('voice-hang-up').click();
  await expect(page.getByTestId('voice-hang-up')).toHaveCount(0);
  // The call has a chat of its own; the words wait in the draft they were spoken into.
  await page.getByRole('link', { name: /new chat/i }).or(page.getByRole('button', { name: /new chat/i })).first().click();
  await expect(page.getByTestId('chat-input').first()).toHaveValue('Half a thought.');
});

const voiceSocket = (page: Page) => page.evaluate(() => !!(window as unknown as VoiceWindow).__voice);

test('Phone lists the calls, calls only when asked, with every machine offline, and calls again in the same chat', async ({ page }) => {
  test.setTimeout(90_000);
  await open(page, { at: '/phone', overlays: ['daemons-offline'] });
  await expect(page.getByTestId('phone-chats').getByRole('listitem')).toHaveCount(4, { timeout: 30_000 });
  // They are nowhere else.
  await expect(page.getByTestId('nav-slot-chat-list')).not.toContainText('Test for expired discount codes');
  await expect(page.getByTestId('nav-phone-needs-you')).toBeVisible();
  expect(await voiceSocket(page), 'opening the page calls nobody').toBe(false);

  await page.getByTestId('phone-call').click();
  await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice);
  await expect(page).toHaveURL(/shop-chat-voice/);
  await expect(page.getByTestId('call-screen')).toBeVisible();
  await expect(page.getByTestId('nav-phone-on-call')).toBeVisible();
  await page.getByTestId('voice-hang-up').click();
  await expect(page.getByTestId('nav-phone-call')).toBeVisible();

  await page.getByTestId('nav-phone').click();
  await expect(page.getByTestId('phone-chats').getByRole('listitem')).toHaveCount(5);
  await page.getByTestId('phone-chats').getByRole('link').first().click();
  await expect(page).toHaveURL(/shop-chat-voice/);
  await page.getByRole('button', { name: 'Call again' }).click();
  await expect(page.getByTestId('voice-hang-up')).toBeVisible();
  await expect(page).toHaveURL(/shop-chat-voice/);
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test('Phone is in the menu; its Call button calls and closes the menu', async ({ page }) => {
    test.setTimeout(90_000);
    await open(page, { at: '/phone', overlays: ['daemons-offline'] });
    await expect(page).toHaveURL(/\/m\/phone/, { timeout: 30_000 });
    await expect(page.getByTestId('phone-chats').getByRole('listitem')).toHaveCount(4);
    await page.getByRole('button', { name: /menu/i }).first().click();
    await page.getByTestId('nav-phone-call').click();
    await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice);
    await expect(page.getByTestId('nav-phone')).toBeHidden();
    await page.getByTestId('voice-hang-up').click();
  });
});

/** A call from the Phone page, on its own chat's page. */
async function onCall(page: Page, overlays: string[] = []): Promise<void> {
  await open(page, { at: '/phone', overlays });
  await call(page);
}

/** Calls from the Phone page, and the server answers: the app gives up on a call that nobody answers for 15 s. */
async function call(page: Page): Promise<void> {
  await page.evaluate(() => Object.assign(window, { __voice: null })); // an earlier call's
  await page.getByTestId('phone-call').click({ timeout: 30_000 });
  await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice, undefined, { timeout: 30_000 });
  await connects(page);
  await expect(page).toHaveURL(/shop-chat-voice/, { timeout: 30_000 });
  await expect(page.getByTestId('voice-hang-up')).toBeVisible();
}

/** The server takes the call. As the real one, it is ready only once it has the call's settings: the tools come with them. */
async function connects(page: Page): Promise<void> {
  await server(page, { type: 'session', session_id: 's1', input_sample_rate: 16_000, output_sample_rate: 24_000, max_session_seconds: 1_800, resumed: false });
  await page.waitForFunction(() => (window as unknown as VoiceWindow).__voice!.settings, undefined, { timeout: 30_000 });
  await server(page, { type: 'ready' });
}

/** Whether the person sees it: nothing lies over its middle. */
const onTop = (page: Page, testId: string) =>
  page.getByTestId(testId).evaluate((el) => {
    const box = el.getBoundingClientRect();
    return el.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
  });

/**
 * Presses Retry on an earlier call that is not saved. The server takes its words again from that click on, not
 * before: the app tries again by itself too, and once that has saved them the button is gone.
 */
async function retrySaving(unsaved: Locator): Promise<void> {
  await unsaved.evaluate((row) => {
    const id = row.getAttribute('data-testid');
    document.addEventListener('click', (e) => {
      if ((e.target as Element).closest(`[data-testid="${id}"] button`)) Object.assign(window, { __saveDown: false });
    }, { capture: true });
  });
  await unsaved.getByRole('button', { name: 'Retry' }).click({ timeout: 5_000 }); // refused if anything lies over it
}

/** Goes to a page of the app without a load, which would end the call. */
const goTo = (page: Page, path: string) =>
  page.evaluate((to) => {
    history.pushState({}, '', to);
    dispatchEvent(new PopStateEvent('popstate'));
  }, path);

for (const [where, size] of [['desktop', { width: 1280, height: 800 }], ['phone', { width: 390, height: 844 }]] as const) {
  test.describe(`a page that is one card in place of everything (${where})`, () => {
    test.use({ viewport: size, ...(where === 'phone' ? { hasTouch: true, isMobile: true } : {}) });

    test('leaves the call to be seen and hung up', async ({ page }) => {
      test.setTimeout(90_000);
      await onCall(page);
      await goTo(page, '/o/not-theirs/inbox');
      await expect(page.getByTestId('org-access-denied')).toBeVisible({ timeout: 30_000 });
      await expect.poll(() => onTop(page, 'voice-call-status')).toBe(true);
      await page.getByTestId('voice-hang-up').click({ timeout: 5_000 }); // refused if anything lies over it
      await expect(page.getByTestId('voice-hang-up')).toHaveCount(0);
      await expect(page.getByTestId('org-access-denied')).toBeVisible();
    });

    test('shows the call and, beside it, that an earlier one is not saved', async ({ page }) => {
      test.setTimeout(90_000);
      await onCall(page);
      await page.evaluate(() => Object.assign(window, { __saveDown: true }));
      await server(page, { type: 'user_turn', turn_id: 1, text: 'Remember this.', eager: false });
      await page.getByTestId('voice-hang-up').click();
      await goTo(page, where === 'phone' ? '/m/phone' : '/phone');
      await call(page);
      await goTo(page, '/o/not-theirs/inbox');
      await expect(page.getByTestId('org-access-denied')).toBeVisible({ timeout: 30_000 });
      const unsaved = page.getByTestId('voice-earlier-unsaved');
      await expect(unsaved).toContainText('Keep this page open, or what was said is lost.', { timeout: 30_000 });
      expect(await onTop(page, 'voice-earlier-unsaved')).toBe(true);
      expect(await onTop(page, 'voice-hang-up')).toBe(true);
      await page.getByTestId('voice-hang-up').click({ timeout: 5_000 });
      await retrySaving(unsaved);
      await expect(unsaved).toHaveCount(0);
    });
  });
}

test.describe('Get started, on another page than the call', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('stays above everything the call shows there, as a pill and open', async ({ page }) => {
    test.setTimeout(120_000);
    const guide = page.getByTestId('setup-guide');
    const over = async (testId: string) => {
      const [above, row] = [await guide.boundingBox(), await page.getByTestId(testId).boundingBox()];
      return !!above && !!row && above.y + above.height <= row.y;
    };
    const bothWays = async (testId: string) => {
      await expect(guide).toHaveAttribute('data-state', 'collapsed');
      await expect.poll(() => over(testId)).toBe(true);
      await page.getByTestId('setup-guide-toggle').click();
      await expect(guide).toHaveAttribute('data-state', 'expanded');
      await expect.poll(() => over(testId)).toBe(true);
    };
    await onCall(page, ['setup-guide-collapsed']);
    await page.evaluate(() => Object.assign(window, { __saveDown: true }));
    await server(page, { type: 'user_turn', turn_id: 1, text: 'Remember this.', eager: false });
    await goTo(page, '/phone');
    await bothWays('voice-away-bar');
    await page.getByTestId('voice-hang-up').click({ timeout: 5_000 }); // refused if anything lies over it

    // The next call, with a second row above its own: the first one's words are not saved.
    await call(page);
    await goTo(page, '/phone');
    await expect(page.getByTestId('voice-away-bar')).toBeVisible({ timeout: 30_000 });
    const unsaved = page.getByTestId('voice-earlier-unsaved');
    await expect(unsaved.getByRole('button', { name: 'Retry' })).toBeVisible({ timeout: 30_000 });
    await bothWays('voice-earlier-unsaved');
    await retrySaving(unsaved);
    await expect(unsaved).toHaveCount(0);
    await page.getByTestId('voice-return').click({ timeout: 5_000 });
    await expect(page).toHaveURL(/shop-chat-voice/);
  });
});

test.describe('Escape during a call', () => {
  /** A call that is listening. */
  async function listening(page: Page): Promise<void> {
    await onCall(page);
    await expect(page.getByTestId('voice-call-status')).toHaveText('Listening');
  }
  const box = (page: Page) => page.getByTestId('chat-input').first();
  const hangUp = (page: Page) => page.getByTestId('voice-hang-up');
  async function agentAtWork(page: Page): Promise<void> {
    await server(page, { type: 'user_turn', turn_id: 1, text: 'Write that test.', eager: false });
    await server(page, { type: 'tool_call', turn_id: 1, id: 'c1', name: 'spawn', arguments: '{"preset":"general","prompt":"Write a test."}' });
    await expect(page.getByRole('button', { name: /Open thread/ })).toBeVisible({ timeout: 15_000 });
  }
  const paused = (page: Page) => page.evaluate(() => (window as unknown as { __paused?: string[] }).__paused ?? []);
  /** One press, with the repeats a held key sends. */
  async function holdEscape(page: Page): Promise<void> {
    await page.keyboard.down('Escape');
    for (let i = 0; i < 6; i++) {
      await page.waitForTimeout(50);
      await page.keyboard.down('Escape');
    }
    await page.keyboard.up('Escape');
  }

  test('hangs up from the empty box, and with text in it never does', async ({ page }) => {
    test.setTimeout(90_000);
    await listening(page);
    await box(page).click();
    await page.keyboard.type('half a line');
    await page.keyboard.press('Escape');
    await page.keyboard.press('Escape');
    await expect(hangUp(page)).toBeVisible();
    await expect(box(page)).toHaveValue('half a line');
    await box(page).fill('');
    await page.keyboard.press('Escape');
    await expect(hangUp(page)).toHaveCount(0);
  });

  test('one press, held down, hangs up and leaves the agent running; the next one stops the agent', async ({ page }) => {
    test.setTimeout(90_000);
    await listening(page);
    await agentAtWork(page);
    await box(page).click();
    await holdEscape(page);
    await expect(hangUp(page)).toHaveCount(0);
    await expect(page.getByRole('button', { name: /^stop/i }).first()).toBeVisible(); // still at work
    expect(await paused(page)).toEqual([]);
    await page.keyboard.press('Escape');
    await expect.poll(() => paused(page)).toHaveLength(1);
  });

  test('closes an open menu first, and hangs up on the next press', async ({ page }) => {
    test.setTimeout(90_000);
    await listening(page);
    await box(page).click();
    await page.keyboard.type('/');
    await expect(page.locator('[data-slash-menu-open="true"]')).toHaveCount(1);
    await page.keyboard.press('Escape');
    await expect(page.locator('[data-slash-menu-open="true"]')).toHaveCount(0);
    await expect(hangUp(page)).toBeVisible();
    await box(page).fill('');
    await page.keyboard.press('Escape');
    await expect(hangUp(page)).toHaveCount(0);
  });

  test('held down to close what is open, does no more than that', async ({ page }) => {
    test.setTimeout(90_000);
    await listening(page);
    await agentAtWork(page);
    const slashMenu = page.locator('[data-slash-menu-open="true"]');
    for (const [open, layer] of [
      [() => page.getByTestId('nav-find').click(), page.locator('[data-modal-open="true"]')],
      [() => box(page).press('/'), slashMenu],
      [() => page.getByRole('heading', { level: 1, name: /^Voice call/ }).click(), page.getByRole('textbox', { name: 'Chat title' })],
    ] as const) {
      await box(page).fill('');
      await box(page).click();
      await open();
      await expect(layer).toHaveCount(1);
      await holdEscape(page);
      await expect(layer).toHaveCount(0);
      await expect(hangUp(page)).toBeVisible();
      expect(await paused(page)).toEqual([]);
    }
    await box(page).fill('');
    await page.keyboard.press('Escape');
    await expect(hangUp(page)).toHaveCount(0);
  });
});

test.describe('what floats over a page leaves the call\'s buttons free', () => {
  /** A click is refused while anything lies over the button. */
  const press = (page: Page, testId: string, position?: { x: number; y: number }) => page.getByTestId(testId).click({ timeout: 5_000, position });
  const muted = (page: Page) => expect(page.getByTestId('voice-mute')).toHaveAttribute('aria-pressed', 'true');

  test.describe('on a desktop', () => {
    test.use({ viewport: { width: 1280, height: 800 } });

    test('the workflow builder\'s Chat, as a button and open', async ({ page }) => {
      test.setTimeout(90_000);
      await onCall(page);
      await goTo(page, '/workflow/nightly-ci-triage');
      const inputs = page.locator('[data-tour="workflow-inputs"]');
      await expect(inputs).toBeVisible({ timeout: 30_000 });
      await expect(page.getByTestId('voice-away-bar')).toBeVisible();
      await inputs.click();
      await expect(page.getByTitle('Chat', { exact: true })).toHaveText('Chat');
      await press(page, 'voice-mute');
      await muted(page);
      await page.setViewportSize({ width: 1024, height: 800 });
      await page.getByTitle('Chat', { exact: true }).click();
      await expect(page.getByTestId('chat-input')).toBeVisible();
      await press(page, 'voice-hang-up');
      await expect(page.getByTestId('voice-hang-up')).toHaveCount(0);
    });

    test('a clone being queued', async ({ page }) => {
      test.setTimeout(90_000);
      await onCall(page, ['clone-queueing']);
      await goTo(page, '/projects');
      await expect(page.getByTestId('voice-away-bar')).toBeVisible();
      await page.getByRole('button', { name: /add project/i }).first().click({ timeout: 30_000 });
      await page.getByTestId('add-project-clone').click();
      await page.getByPlaceholder('https://github.com/org/repo').fill('https://github.com/acme/tools');
      await page.keyboard.press('Enter');
      await expect(page.getByText(/^Queueing tools for/)).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(page.getByTestId('add-project-dialog')).toHaveCount(0);
      await expect(page.getByText(/^Queueing tools for/)).toBeVisible();
      await press(page, 'voice-return');
      await expect(page).toHaveURL(/shop-chat-voice/);
    });
  });

  test.describe('the workflows offer to someone who came for them', () => {
    const offered = (page: Page) =>
      page.addInitScript(() => {
        localStorage.setItem('reliant.landing_journey', JSON.stringify({ journey: 'workflows', at: Date.now() }));
        sessionStorage.setItem('reliant.forge_journey', '1');
      });

    test('on a desktop', async ({ page }) => {
      test.setTimeout(90_000);
      await page.setViewportSize({ width: 1280, height: 800 });
      await offered(page);
      await onCall(page);
      await goTo(page, '/phone');
      await expect(page.getByTestId('voice-away-bar')).toBeVisible();
      await expect(page.getByTestId('forge-workflows-offer')).toBeVisible();
      await press(page, 'voice-hang-up', { x: 8, y: 8 }); // the part it lay over
      await expect(page.getByTestId('voice-hang-up')).toHaveCount(0);
    });

    test.describe('on a phone', () => {
      test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

      test('in the call\'s own chat', async ({ page }) => {
        test.setTimeout(90_000);
        await offered(page);
        await onCall(page);
        await expect(page.getByTestId('forge-workflows-offer')).toBeVisible();
        await press(page, 'voice-mute');
        await muted(page);
        await press(page, 'voice-hang-up');
        await expect(page.getByTestId('voice-hang-up')).toHaveCount(0);
      });
    });
  });

  test.describe('a message on a phone', () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

    test('that stays until it is dismissed', async ({ page }) => {
      test.setTimeout(90_000);
      await page.route('**/version.json*', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ version: '99.0.0', commit: 'feedface' }) }));
      await onCall(page);
      await expect(page.getByText('A new version of Reliant is available')).toBeVisible();
      await page.getByTestId('call-keyboard').click();
      await expect(page.getByTestId('call-screen')).toHaveAttribute('data-layout', 'slim'); // the buttons are at the top
      await press(page, 'voice-mute');
      await muted(page);
      await goTo(page, '/m/phone');
      await expect(page.getByTestId('voice-away-bar')).toBeVisible();
      await press(page, 'voice-mute');
      await expect(page.getByTestId('voice-mute')).toHaveAttribute('aria-pressed', 'false');
      await press(page, 'voice-hang-up');
      await expect(page.getByTestId('voice-hang-up')).toHaveCount(0);
    });
  });
});
