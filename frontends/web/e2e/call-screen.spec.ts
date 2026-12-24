import { expect, test, type Page } from '@playwright/test';

// The call's own page (components/Voice/CallScreen.tsx) in a real browser, on
// fixture data with a fake voice socket: the rings and the live transcript on
// one screen, in every state of a call, on a desktop, in a narrow window and
// on a phone. CALL_SHOTS=<dir> saves a picture of each state.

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

type CallWindow = { __call: { sockets: Array<{ onmessage: ((e: { data: unknown }) => void) | null; onclose: ((e: { code: number }) => void) | null }> } };

const SHOTS = process.env.CALL_SHOTS;

/** When every call here is made. The page's clock runs on from it. */
const NOW = Date.UTC(2026, 10, 18, 15, 30, 0);

test.describe.configure({ timeout: 150_000 });

test.use({
  permissions: ['microphone'],
  launchOptions: { args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream', '--autoplay-policy=no-user-gesture-required'] },
});

const server = (page: Page, ...events: object[]) =>
  page.evaluate((es) => es.forEach((e) => (window as unknown as CallWindow).__call.sockets.at(-1)!.onmessage?.({ data: JSON.stringify(e) })), events);

/** Sound for the voice to play: the call is speaking for as long. */
const plays = (page: Page, ms: number) =>
  page.evaluate((length) => {
    const samples = new Int16Array(24 * length);
    for (let i = 0; i < samples.length; i++) samples[i] = 6000 * Math.sin(i / 9) * (0.6 + 0.4 * Math.sin(i / 2400));
    (window as unknown as CallWindow).__call.sockets.at(-1)!.onmessage?.({ data: samples.buffer });
  }, ms);

const session = (page: Page, resumed = false) => server(page, { type: 'session', session_id: 's', think_model: 'm', think_tag: 'fast', stt_model: 'flux', tts_model: 'aura', max_session_seconds: 1800, resumed });

const says = (page: Page, turn_id: number, text: string) => server(page, { type: 'user_turn', turn_id, text, eager: false });

/** The voice answers; the sound is short, so it is soon listening again. */
async function answers(page: Page, turn_id: number, text: string, ms = 300): Promise<void> {
  await server(page, { type: 'agent_text', turn_id, kind: 'reply', text }, { type: 'audio_start', turn_id, kind: 'reply' });
  await plays(page, ms);
  await server(page, { type: 'agent_done', turn_id });
}

const status = (page: Page) => page.getByTestId('voice-call-status');
const newest = (page: Page) => page.locator('[data-testid="call-line"][data-age="newest"]');
const hangUp = (page: Page) => page.getByTestId('voice-hang-up');

/** What was gliding to a new size or place has arrived. */
const settled = (page: Page) =>
  page.evaluate(() => Promise.all(document.getAnimations().filter((a) => Number.isFinite(a.effect?.getComputedTiming().endTime)).map((a) => a.finished.catch(() => undefined))).then(() => undefined));

/** The transcript is at its end and has stopped growing: its rows are measured, and the page has followed them. */
const atRest = (page: Page) =>
  page.waitForFunction(() => {
    const w = window as unknown as { __rest?: { size: string; since: number } };
    const el = document.querySelector('[data-context="transcript"]')!;
    const size = `${el.scrollHeight}/${el.clientHeight}`;
    const end = el.scrollHeight - el.clientHeight - el.scrollTop <= 4;
    if (!end || w.__rest?.size !== size) w.__rest = { size: end ? size : '', since: 0 };
    return w.__rest!.since++ >= 10;
  }, undefined, { polling: 'raf', timeout: 10_000 });

/** The page has drawn itself `count` more times. */
const frames = (page: Page, count: number) =>
  page.evaluate(async (n) => {
    for (let i = 0; i < n; i++) await new Promise(requestAnimationFrame);
  }, count);

async function picture(page: Page, name: string): Promise<void> {
  if (!SHOTS) return;
  await settled(page);
  await page.screenshot({ path: `${SHOTS}/${name}.png` });
}

/** Calls from the Phone page, and lands on the call's own page. */
async function call(page: Page, theme: 'light' | 'dark', from: (page: Page) => Promise<void> = (p) => p.getByTestId('phone-call').click({ timeout: 60_000 }), chat = /shop-chat-voice/): Promise<void> {
  await page.route('**/config.js', (route) => route.fulfill({ status: 200, contentType: 'text/javascript', body: `window.__FORGE_CONFIG__ = ${JSON.stringify(CONFIG)};` }));
  await page.clock.install({ time: NOW });
  await page.addInitScript(({ mode, now }) => {
    const w = window as unknown as CallWindow & { __forgeFixtures: object };
    localStorage.setItem('appearance.theme', mode);
    w.__forgeFixtures = { now, overlays: ['chat-voice', 'empty-reads'] };
    w.__call = { sockets: [] };
    // The call gives up on a server that takes 15 s. Here the test is the server, and may be slow.
    const setTimer = window.setTimeout;
    window.setTimeout = ((run: TimerHandler, ms?: number, ...args: unknown[]) => (ms === 15_000 ? 0 : setTimer(run, ms, ...args))) as typeof window.setTimeout;
    window.WebSocket = new Proxy(window.WebSocket, {
      construct(Real, args: [string, string[]]) {
        if (!String(args[0]).includes('/v1/voice/session')) return new Real(...args);
        const socket = { readyState: 1, onopen: null as (() => void) | null, onmessage: null, onclose: null, send: () => undefined, close: () => undefined };
        w.__call.sockets.push(socket);
        queueMicrotask(() => socket.onopen?.());
        return socket;
      },
    });
  }, { mode: theme, now: NOW });
  await page.goto('/phone');
  await from(page);
  await expect(page).toHaveURL(chat);
  await expect(page.getByTestId('call-screen')).toBeVisible({ timeout: 30_000 });
  await page.waitForFunction(() => (window as unknown as CallWindow).__call.sockets.length > 0);
}

/** The chat's server takes nothing of what is said, or does again (fixtures/shop/overlays/voice.ts). */
const saveFails = (page: Page, down: boolean) => page.evaluate((on) => Object.assign(window, { __saveDown: on }), down);

/** Nothing of the call is out of sight, covers another part, or has the page scroll sideways, once the rings have made room. */
async function fits(page: Page): Promise<void> {
  const wrong = () => page.evaluate(() => {
    const at = (el: Element) => el.getBoundingClientRect();
    const seen = (el: Element | null): el is Element => !!el && at(el).width > 0 && getComputedStyle(el).visibility !== 'hidden';
    const out: string[] = [];
    for (const id of ['voice-call-status', 'voice-hang-up', 'voice-mute']) {
      const el = [...document.querySelectorAll(`[data-testid="${id}"]`)].filter(seen);
      if (el.length !== 1) out.push(`${id} is there ${el.length} times`);
      for (const r of el.map(at)) if (r.left < 0 || r.top < 0 || r.right > innerWidth + 1 || r.bottom > innerHeight + 1) out.push(`${id} is off the screen`);
    }
    if (document.documentElement.scrollWidth > innerWidth) out.push('the page scrolls sideways');
    const line = document.querySelector('[data-testid="call-line"][data-age="newest"]');
    const bar = document.querySelector('[data-testid="voice-hang-up"]');
    const stage = document.querySelector('[data-testid="call-screen"]');
    if (seen(line) && seen(stage) && stage.getAttribute('data-layout') !== 'wide') {
      if (at(line).bottom > at(bar!).top && at(line).top < at(bar!).bottom && !stage.contains(bar)) out.push('the newest line is under the buttons');
      if (at(line).bottom < at(stage).bottom) out.push('the newest line is under the rings');
    }
    return out;
  });
  await expect.poll(wrong).toEqual([]);
}

const SIZES = [
  ['desktop', 'dark', { viewport: { width: 1440, height: 900 } }],
  ['narrow', 'light', { viewport: { width: 900, height: 700 } }],
  ['phone', 'light', { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true }],
  ['small phone', 'dark', { viewport: { width: 360, height: 640 }, hasTouch: true, isMobile: true }],
] as const;

for (const [name, theme, use] of SIZES) {
  test.describe(name, () => {
    test.use(use);
    const phone = 'isMobile' in use;

    test('a call from connecting to hanging up, all of it on one screen', async ({ page }) => {
      const shot = async (state: string) => {
        await fits(page);
        await picture(page, `${name.replace(' ', '-')}-${theme}-${state}`);
      };
      await call(page, theme);
      const stage = page.getByTestId('call-screen');
      await expect(status(page)).toContainText(/connecting/i);
      await expect(stage).toHaveAttribute('data-layout', name === 'desktop' ? 'wide' : 'stacked');
      await expect(page.getByTestId('voice-call-bar')).toHaveCount(0);
      await expect(page.getByTestId('voice-away-bar')).toHaveCount(0);
      await expect(page.getByTestId('nav-slot-chat-list').getByText('Voice call')).toHaveCount(0);
      await shot('01-connecting');

      await session(page);
      await server(page, { type: 'ready' });
      await expect(status(page)).toHaveText('Listening');
      await expect(page.getByTestId('call-empty')).toHaveText('Start talking. What you say appears here.');
      await shot('02-silence');

      await server(page, { type: 'user_partial', text: 'Does checkout handle an expired' });
      await expect(newest(page)).toContainText('Does checkout handle an expired');
      await expect(page.getByTestId('call-rings')).toHaveAttribute('data-state', 'listening');
      await shot('03-listening');

      await says(page, 2, 'Does checkout handle an expired discount code?');
      await expect(status(page)).toHaveText('Thinking…');
      await expect(newest(page)).toContainText('You');
      await shot('04-thinking');

      const reply = 'Yes. It rejects the code and keeps the cart total as it was.';
      await server(page, { type: 'agent_text', turn_id: 2, kind: 'reply', text: reply }, { type: 'audio_start', turn_id: 2, kind: 'reply' });
      // It speaks until it is cut off below, however slow this machine is.
      await plays(page, 60_000);
      await expect(status(page)).toHaveText('Speaking');
      await expect(newest(page)).toContainText('Reliant');
      await expect(newest(page)).toContainText('It rejects the code');
      await shot('05-speaking');
      await server(page, { type: 'barge_in', turn_id: 2 }, { type: 'turn_cut', turn_id: 2, generated: reply, heard: reply });
      await expect(status(page)).toHaveText('Listening');

      await page.getByTestId('voice-mute').click();
      await expect(status(page)).toHaveText('Muted');
      await expect(page.getByTestId('voice-mute')).toHaveAttribute('aria-pressed', 'true');
      await shot('06-muted');
      await page.getByTestId('voice-mute').click();
      await expect(status(page)).toHaveText('Listening');

      // A long call: the newest line stays where it is, and scrolling up reads back.
      const said = ['Is there a test for that?', 'Not for expired codes. There are tests for valid codes and for codes that were already used.', 'How many places check a code?', 'Two. The cart checks it when you type it in, and checkout checks it again before payment.', 'Do both use the same rule for the date?', 'No. The cart compares days, and checkout compares the exact time.', 'Which one is right?', 'The cart. A code should work until the end of its last day.'];
      for (let i = 0; i < said.length; i += 2) {
        await says(page, 3 + i, said[i]!);
        await answers(page, 3 + i, said[i + 1]!);
      }
      await expect(status(page)).toHaveText('Listening', { timeout: 10_000 });
      await expect(newest(page)).toContainText('until the end of its last day');
      await shot('07-long');
      const transcript = page.locator('[data-context="transcript"]');
      const down = page.getByRole('button', { name: /scroll to bottom/i });
      // A script's scroll says nothing of a reader, and is taken back while the rows are still being measured. "scrolling up" below has the reader's own.
      await settled(page);
      await atRest(page);
      await transcript.evaluate((el) => el.scrollTo(0, 0));
      await expect(page.getByTestId('call-line').filter({ hasText: 'Does checkout handle' })).toBeVisible();
      await expect(down).toBeVisible();
      const reading = await transcript.evaluate((el) => el.scrollTop);
      await says(page, 20, 'Then fix checkout.');
      await expect(page.getByTestId('call-announcer').locator('p').last()).toHaveText('You: Then fix checkout.');
      await frames(page, 3);
      await settled(page);
      expect(Math.abs((await transcript.evaluate((el) => el.scrollTop)) - reading), 'it does not move under someone reading').toBeLessThan(60);
      await picture(page, `${name.replace(' ', '-')}-${theme}-08-reading-back`);
      if (phone) {
        const bar = page.getByTestId('floating-composer-band');
        await expect(bar, 'no words show through between the buttons').toHaveCSS('backdrop-filter', 'none');
        expect(await bar.evaluate((el) => getComputedStyle(el).backgroundColor), 'nor through its colour').not.toMatch(/rgba|\//);
      }
      await down.click();
      await expect(newest(page)).toContainText('Then fix checkout.');
      await expect(newest(page)).toBeInViewport();
      await answers(page, 20, 'On it. I will start an agent.');
      // Each finished line is read out once, and never the whole of it again.
      await expect(page.getByTestId('call-announcer').locator('p')).toHaveCount(5);
      await expect(page.getByTestId('call-announcer').locator('p').last()).toHaveText('Reliant: On it. I will start an agent.');

      // An agent at work, then its question, then its approval.
      await server(page, { type: 'tool_call', turn_id: 21, id: 'c1', name: 'spawn', arguments: JSON.stringify({ preset: 'general', title: 'Discount codes test', prompt: 'Write a test for expired discount codes.' }) });
      await expect(page.getByText('Discount codes test').first()).toBeVisible();
      await expect(page.getByTestId('thinking-indicator'), "the call and the agent's row say it").toHaveCount(0);
      await shot('09-agent-working');

      await server(page, { type: 'tool_call', turn_id: 22, id: 'c2', name: 'spawn_send', arguments: JSON.stringify({ agent_id: 'th-voice-agent', message: 'Ask me what you need.' }) });
      const question = page.getByTestId('call-question');
      await expect(question).toContainText('When does a code stop working?');
      await shot('10-question');
      await question.getByText('At the end of its last day').click();
      await question.getByRole('button', { name: /submit|send|done/i }).click();
      await expect(question).toHaveCount(0);

      // After an agent's own words the voice does nothing more until the person speaks.
      await says(page, 23, 'Push it when it passes.');
      await server(page, { type: 'tool_call', turn_id: 23, id: 'c3', name: 'spawn_send', arguments: JSON.stringify({ agent_id: 'th-voice-agent', message: 'Push it when it passes.' }) });
      await expect(page.getByText('git push origin test/expired-discount-codes')).toBeVisible();
      await shot('11-approval');

      const box = page.getByTestId('chat-input');
      if (phone) {
        await expect(box).toBeHidden();
        await page.getByTestId('call-keyboard').click();
        await expect(box).toBeFocused();
        // The card makes room for the keyboard; one row says it waits, and shows it again.
        await expect(page.getByTestId('permissions-panel')).toHaveCount(0);
        await box.fill('test/expired');
        await shot('12-typing');
        await page.getByTestId('call-cards-away').getByRole('button', { name: 'Show' }).click();
        await expect(page.getByTestId('permissions-panel')).toBeVisible();
        await expect(box, 'what was typed stays in sight').toBeVisible();
        await box.fill('');
        await status(page).click();
        await expect(box).toBeHidden();
      } else {
        await box.fill('test/expired');
        await shot('12-typing');
        await box.fill('');
      }
      await page.getByRole('button', { name: /^Approve/ }).first().click();
      await expect(page.getByTestId('permissions-panel')).toHaveCount(0);

      await page.evaluate(() => (window as unknown as CallWindow).__call.sockets.at(-1)!.onclose?.({ code: 1012 }));
      await expect(status(page)).toContainText(/reconnecting/i);
      await shot('13-reconnecting');
      await expect.poll(() => page.evaluate(() => (window as unknown as CallWindow).__call.sockets.length)).toBeGreaterThan(1);
      await session(page, true);
      await server(page, { type: 'ready' });
      await expect(status(page)).toHaveText('Listening');

      await hangUp(page).click();
      await expect(status(page)).toHaveText('Call ended');
      await expect(hangUp(page)).toHaveCount(0);
      await expect(box, 'the chat is typed in again').toBeVisible();
      await expect(newest(page)).toBeInViewport();
      await picture(page, `${name.replace(' ', '-')}-${theme}-14-ended`);
      await page.getByRole('button', { name: 'Call again' }).click();
      await expect(hangUp(page)).toBeVisible();

      // The server ends it.
      await expect.poll(() => page.evaluate(() => (window as unknown as CallWindow).__call.sockets.length)).toBeGreaterThan(2);
      await session(page);
      await server(page, { type: 'ready' }, { type: 'ended', reason: 'credit_exhausted', message: "You're out of Reliant credit." });
      await page.evaluate(() => (window as unknown as CallWindow).__call.sockets.at(-1)!.onclose?.({ code: 1000 }));
      await expect(page.getByTestId('voice-problem')).toContainText("You're out of Reliant credit.");
      await expect(page.getByRole('button', { name: 'Add credit' })).toBeVisible();
      await picture(page, `${name.replace(' ', '-')}-${theme}-15-no-credit`);
      await page.getByTestId('voice-dismiss').click();
      // Afterwards it is a chat like any other.
      await expect(page.getByTestId('call-screen')).toHaveCount(0);
      await expect(box).toBeVisible();
      await expect(page.getByRole('button', { name: 'Call again' })).toBeVisible();
    });

    test('an earlier call that is not saved has its row, and the call still fits', async ({ page }) => {
      const shot = async (state: string) => {
        await fits(page);
        await picture(page, `${name.replace(' ', '-')}-${theme}-${state}`);
      };
      await call(page, theme);
      await session(page);
      await server(page, { type: 'ready' });
      await expect(status(page)).toHaveText('Listening');
      await saveFails(page, true);
      await says(page, 2, 'Does checkout handle an expired discount code?');
      await answers(page, 2, 'Yes. It rejects the code and keeps the cart total as it was.');
      await expect(status(page)).toHaveText('Listening', { timeout: 10_000 });
      await hangUp(page).click();
      const stage = page.getByTestId('call-screen');
      await expect(stage.getByRole('button', { name: 'Retry saving' })).toBeVisible();
      await picture(page, `${name.replace(' ', '-')}-${theme}-16-not-saved`);

      await stage.getByRole('button', { name: 'Call again' }).click();
      await expect(hangUp(page)).toBeVisible();
      await expect.poll(() => page.evaluate(() => (window as unknown as CallWindow).__call.sockets.length)).toBeGreaterThan(1);
      await session(page);
      await server(page, { type: 'ready' });
      const row = page.getByTestId('voice-earlier-unsaved');
      await expect(row).toContainText("Couldn't save an earlier call yet.");
      await expect(status(page)).toHaveText('Listening');
      await shot('17-earlier-not-saved');

      // With as little room as there is: a card, and on a phone the keyboard too.
      await says(page, 3, 'Write a test for that.');
      await server(page, { type: 'tool_call', turn_id: 3, id: 'c1', name: 'spawn', arguments: JSON.stringify({ preset: 'general', title: 'Discount codes test', prompt: 'Write a test for expired discount codes.' }) });
      await expect(page.getByText('Discount codes test').first()).toBeVisible();
      await says(page, 4, 'Push it when it passes.');
      await server(page, { type: 'tool_call', turn_id: 4, id: 'c2', name: 'spawn_send', arguments: JSON.stringify({ agent_id: 'th-voice-agent', message: 'Push it when it passes.' }) });
      await expect(page.getByRole('button', { name: /^Approve/ }).first()).toBeInViewport({ ratio: 1 });
      await shot('18-earlier-with-approval');
      if (phone) {
        await page.getByTestId('call-keyboard').click();
        await expect(page.getByTestId('chat-input')).toBeInViewport({ ratio: 1 });
        await shot('19-earlier-typing');
      }

      // At once: the app tries again by itself too, and then the button is gone.
      await row.getByRole('button', { name: 'Retry' }).evaluate((button: HTMLElement) => {
        Object.assign(window, { __saveDown: false });
        button.click();
      });
      await expect(row).toHaveCount(0);
      await fits(page);
    });
  });
}

/** One press, with the repeats a held key sends. */
async function holdEscape(page: Page): Promise<void> {
  await page.keyboard.down('Escape');
  for (let i = 0; i < 6; i++) {
    await frames(page, 2);
    await page.keyboard.down('Escape');
  }
  await page.keyboard.up('Escape');
}

async function live(page: Page): Promise<void> {
  await session(page);
  await server(page, { type: 'ready' });
  await expect(status(page)).toHaveText('Listening');
}

for (const [name, theme, use] of SIZES) {
  test.describe(`${name}, more`, () => {
    test.use(use);
    const phone = 'isMobile' in use;
    const shot = (page: Page, state: string) => picture(page, `${name.replace(' ', '-')}-${theme}-${state}`);
    /** The Phone page, once it is the one for this screen: a phone is sent on from the desktop's, and what was open there closes. */
    const phonePage = (page: Page) => expect(page.getByTestId('mobile-phone-screen')).toHaveCount(phone ? 1 : 0, { timeout: 60_000 });
    const paused = (page: Page) => page.evaluate(() => (window as unknown as { __paused?: string[] }).__paused ?? []);
    /** The phone's pages have no keyboard shortcuts (Shortcuts/ShortcutHost.tsx). */
    const end = (page: Page) => (phone ? hangUp(page).click() : page.keyboard.press('Escape'));

    test(phone ? 'Hang up names no key, for there is none' : 'Escape hangs up, after what is open and never over typed words; held down it leaves the agent alone', async ({ page }) => {
      await call(page, theme);
      await live(page);
      if (phone) await expect(hangUp(page)).not.toContainText('Esc');
      else await expect(hangUp(page)).toContainText('Esc');
      await says(page, 2, 'Write a test for expired codes.');
      await server(page, { type: 'tool_call', turn_id: 2, id: 'c1', name: 'spawn', arguments: JSON.stringify({ preset: 'general', title: 'Discount codes test', prompt: 'Write a test for expired discount codes.' }) });
      await expect(page.getByText('Discount codes test').first()).toBeVisible();
      await shot(page, '21-escape');
      if (phone) return;

      const box = page.getByTestId('chat-input');
      await box.click();
      await page.keyboard.type('half a line');
      await holdEscape(page);
      expect(await paused(page)).toEqual([]);
      // With an agent at work two quick presses stop it (lib/escapeToStop.ts), and still not the call.
      await page.keyboard.press('Escape');
      await expect(hangUp(page)).toBeVisible();
      await expect(box).toHaveValue('half a line');

      await box.fill('');
      await page.keyboard.type('/');
      const menu = page.locator('[data-slash-menu-open="true"]');
      await expect(menu).toHaveCount(1);
      await holdEscape(page);
      await expect(menu).toHaveCount(0);
      await expect(hangUp(page)).toBeVisible();
      await box.fill('');

      const dialog = page.locator('[data-modal-open="true"]');
      await page.getByTestId('nav-find').click();
      await expect(dialog).toHaveCount(1);
      await holdEscape(page);
      await expect(dialog).toHaveCount(0);
      await expect(hangUp(page)).toBeVisible();

      const before = await paused(page);
      await holdEscape(page);
      await expect(hangUp(page)).toHaveCount(0);
      await expect(status(page)).toHaveText('Call ended');
      expect(await paused(page), 'the press that hangs up does not stop an agent').toEqual(before);
    });

    test('a call without a project', async ({ page }) => {
      await call(page, theme, async (p) => {
        await phonePage(p);
        await p.getByTestId('phone-project').click({ timeout: 60_000 });
        await p.getByTestId('phone-no-project').click();
        await p.getByTestId('phone-call').click();
      });
      await live(page);
      await says(page, 2, 'What does Stripe take for a card?');
      await answers(page, 2, 'For most cards, 2.9 percent and 30 cents.');
      await expect(status(page)).toHaveText('Listening', { timeout: 10_000 });
      await expect(newest(page)).toContainText('2.9 percent');
      await fits(page);
      await shot(page, '22-no-project');
      if (phone) await page.getByTestId('call-keyboard').click();
      const box = page.getByTestId('chat-input');
      await box.fill('And abroad?');
      await page.getByRole('button', { name: /^Send/ }).click();
      await expect(newest(page)).toContainText('And abroad?');
      await expect(box).toHaveValue('');
      await end(page);
      await expect(status(page)).toHaveText('Call ended');
      await shot(page, '23-no-project-ended');
      // On the call screen, or a few seconds later on the chat's own composer.
      await page.getByRole('button', { name: 'Call again' }).click();
      await expect(hangUp(page)).toBeVisible();
    });

    test('a call in a chat the organization can read', async ({ page }) => {
      await call(page, theme, async (p) => {
        await phonePage(p);
        await p.getByTestId('phone-chats').getByRole('link', { name: /Nov 2/ }).click({ timeout: 60_000 });
        await p.getByRole('button', { name: 'Call again' }).click();
        await expect(p.getByText('Members can read everything said in the call.')).toBeVisible();
        await p.getByTestId('voice-start-shared').click();
      }, /shop-call-old/);
      await live(page);
      await expect(page.getByTestId('voice-call-shared')).toBeVisible();
      await says(page, 2, 'Does checkout handle an expired discount code?');
      await answers(page, 2, 'Yes. It rejects the code and keeps the cart total as it was.');
      await expect(status(page)).toHaveText('Listening', { timeout: 10_000 });
      await expect(newest(page)).toContainText('It rejects the code');
      await fits(page);
      await shot(page, '24-shared');
      await end(page);
      await expect(status(page)).toHaveText('Call ended');
      // On the call screen, or a few seconds later on the chat's own composer.
      await page.getByRole('button', { name: 'Call again' }).click();
      await expect(page.getByTestId('voice-start-shared'), 'it asks again').toBeVisible();
      await shot(page, '25-shared-asks');
    });
  });
}

for (const moment of ['with the mouse wheel', 'in the frame before a new line', 'in the frame of a new line', 'in the frame a line grows', 'before the page has followed the end', 'by touch before the page has followed the end'] as const) {
  test(`scrolling up ${moment} keeps the reader's place`, async ({ page }) => {
    await call(page, 'light');
    await session(page);
    await server(page, { type: 'ready' });
    for (let turn = 2; turn < 8; turn++) {
      await says(page, turn, `Question ${turn}: how many places check a code, and do they all use the same rule for the date?`);
      await answers(page, turn, `Answer ${turn}. The cart checks it when you type it in, and checkout checks it again before payment.`, 100);
    }
    await expect(status(page)).toHaveText('Listening', { timeout: 10_000 });
    await expect(newest(page)).toContainText('Answer 7');
    const transcript = page.locator('[data-context="transcript"]');
    const fromEnd = () => transcript.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop);
    await expect.poll(fromEnd, 'it follows what is said').toBeLessThanOrEqual(4);

    if (moment === 'with the mouse wheel') {
      await transcript.hover();
      await page.mouse.wheel(0, -5000);
    } else await transcript.evaluate((el, when) => {
      const up = () => {
        if (when.startsWith('by touch')) {
          for (const [type, clientY] of [['touchstart', 100], ['touchmove', 400]] as const) el.dispatchEvent(new TouchEvent(type, { bubbles: true, touches: [new Touch({ identifier: 1, target: el, clientX: 50, clientY })] }));
        } else el.dispatchEvent(new WheelEvent('wheel', { deltaY: -5000, bubbles: true }));
        el.scrollTo(0, 0);
      };
      const grown = new MutationObserver(() => {
        grown.disconnect();
        up();
      });
      const says = () => (window as unknown as CallWindow).__call.sockets.at(-1)!.onmessage?.({ data: JSON.stringify({ type: 'user_partial', text: 'And one more thing' }) });
      if (when === 'in the frame before a new line') {
        up();
        says();
      } else if (when.endsWith('before the page has followed the end')) {
        // The words get less room, as when the rings or a card take it: the end is further down at once.
        el.style.maxHeight = `${el.clientHeight - 150}px`;
        if (el.scrollHeight - el.clientHeight - el.scrollTop < 100) throw new Error('the page is not behind');
        up();
      } else {
        // The transcript's new height is written, and nothing has been drawn yet.
        grown.observe(el.firstElementChild!, { attributes: true, attributeFilter: ['style'] });
        if (when === 'in the frame of a new line') says();
        else el.querySelector<HTMLElement>('[data-testid="call-line"][data-age="newest"]')!.style.paddingBottom = '30px';
      }
    }, moment);
    const down = page.getByRole('button', { name: /scroll to bottom/i });
    await expect(down).toBeVisible();
    await says(page, 20, 'Then fix checkout.');
    await expect(page.getByTestId('call-announcer').locator('p').last()).toHaveText('You: Then fix checkout.');
    await expect(page.getByTestId('call-line').filter({ hasText: 'Question 2' })).toBeInViewport();
    await expect(down).toBeVisible();

    await down.click();
    await expect(newest(page)).toContainText('Then fix checkout.');
    await expect(newest(page)).toBeInViewport();
    await answers(page, 20, 'On it. I will start an agent, and tell you when the test for expired codes passes.');
    await expect(newest(page)).toContainText('expired codes passes');
    await expect.poll(fromEnd, 'it follows again').toBeLessThanOrEqual(4);
    await expect(down).toHaveCount(0);
  });
}

for (const [name, theme, use] of SIZES) {
  test.describe(`${name}, starting`, () => {
    test.use(use);
    test('the call is on screen before the server has said what its chat is', async ({ page }) => {
      await page.addInitScript(() => Object.assign(window, { __chatHeld: true }));
      await call(page, theme);
      await live(page);
      await picture(page, `${name.replace(' ', '-')}-${theme}-26-chat-held`);
    });
  });
}

test('the browser asks before a call is lost with its page, and only then', async ({ page }) => {
  const asked: string[] = [];
  page.on('dialog', (d) => {
    asked.push(d.type());
    void d.dismiss();
  });
  await call(page, 'light');
  await live(page);
  await page.close({ runBeforeUnload: true });
  await expect.poll(() => asked).toEqual(['beforeunload']);
  await expect(status(page), 'whoever stays is still on the call').toHaveText('Listening');

  await Promise.all([page.waitForEvent('load'), page.evaluate(() => window.location.reload())]);
  expect(asked, 'the app may reload itself').toHaveLength(1);

  await page.goto('/phone');
  await page.getByTestId('phone-call').click({ timeout: 60_000 });
  await expect(hangUp(page)).toBeVisible({ timeout: 30_000 });
  await hangUp(page).click();
  await expect(hangUp(page)).toHaveCount(0);
  await Promise.all([page.waitForEvent('close'), page.close({ runBeforeUnload: true })]);
  expect(asked, 'nor is there anything to lose after hanging up').toHaveLength(1);
});

test('the rings stand still under reduced motion', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await call(page, 'light');
  await session(page);
  await server(page, { type: 'ready' }, { type: 'agent_text', turn_id: 2, kind: 'reply', text: 'Hello there.' }, { type: 'audio_start', turn_id: 2, kind: 'reply' });
  await plays(page, 60_000);
  await expect(status(page)).toHaveText('Speaking');
  const rings = page.getByTestId('call-rings');
  const drawn = () => rings.evaluate((el) => [el.style.getPropertyValue('--level'), el.getAnimations({ subtree: true }).filter((a) => a.playState === 'running').length]);
  const before = await drawn();
  await frames(page, 20);
  expect(await drawn()).toEqual(before);
  expect(before[1]).toBe(0);
});
