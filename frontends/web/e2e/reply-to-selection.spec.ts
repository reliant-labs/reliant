import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { DEPLOY_CHAT } from './appsMocks';
import { mockChatSnapshot, openDeployChat } from './helpers/chatSnapshot';
import { LOADING_TEST_TIMEOUT_MS, onceLoaded } from './helpers/onceLoaded';

// Replying to a part of a message, with a real selection in a real browser:
// the menu on it, where it sits, and the quote in the composer. The phone's
// way, "Reply to part", is in mobile-responsive.spec.ts.
// REPLY_SHOTS=<dir> saves a picture of each state.

test.setTimeout(LOADING_TEST_TIMEOUT_MS);
test.use({ viewport: { width: 1280, height: 800 }, permissions: ['clipboard-read', 'clipboard-write'] });

const SHOTS = process.env.REPLY_SHOTS;
const shot = async (page: Page, name: string) => {
  if (SHOTS) await page.screenshot({ path: path.join(SHOTS, `${name}.png`) });
};

const FIRST = 'The importer reads the whole file into memory before it checks the header.';
const SECOND = 'You do not need a new setting for this. Reading in chunks of 1 MB is enough.';
const ANSWER = [FIRST, SECOND, '```go\nfunc readHeader(r io.Reader) error\n```', 'I can make that change now.'].join('\n\n');

async function openChat(page: Page) {
  const chatId = DEPLOY_CHAT.id;
  const createdAt = '2026-10-01T00:00:00Z';
  await mockChatSnapshot(page, [
    { id: 'msg_1', chatId, thread: chatId, seq: 1n, role: 1, createdAt, contentBlocks: [{ id: 'b1', index: 0, type: 1, content: 'Why does the import fail on large files?' }] },
    { id: 'msg_2', chatId, thread: chatId, seq: 2n, role: 2, createdAt, contentBlocks: [{ id: 'b2', index: 0, type: 1, content: ANSWER }] },
    { id: 'msg_3', chatId, thread: chatId, seq: 3n, role: 1, createdAt, contentBlocks: [{ id: 'b3', index: 0, type: 1, content: '> The header check runs in\n>\n> ```go\n> func readHeader(r io.Reader) error\n> ```\n\nCan this return the bad line number too?' }] },
    { id: 'msg_4', chatId, thread: chatId, seq: 4n, role: 2, createdAt, contentBlocks: [{ id: 'b4', index: 0, type: 1, content: 'Yes. It can wrap the error with the line and the column.' }] },
  ]);
  await page.goto('/', { waitUntil: 'domcontentloaded' });
  await openDeployChat(page);
  await onceLoaded(page, (t) => expect(page.getByText(SECOND)).toBeVisible(t));
  await onceLoaded(page, (t) => expect(page.getByTestId('chat-input')).toBeEditable(t));
}

/** Drags across a paragraph, as a person does. */
async function dragAcross(page: Page, text: string) {
  const box = (await page.getByText(text).boundingBox())!;
  await page.mouse.move(box.x + 1, box.y + 5);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2, box.y + box.height - 5, { steps: 5 });
  await page.mouse.move(box.x + box.width - 1, box.y + box.height - 5, { steps: 5 });
  await page.mouse.up();
}

const menu = (page: Page) => page.getByRole('dialog', { name: 'Selected text' });
const selected = (page: Page) => page.evaluate(() => window.getSelection()?.toString() ?? '');

test('Reply on selected text quotes it below what is typed', async ({ page }) => {
  await openChat(page);
  const composer = page.getByTestId('chat-input');
  await composer.fill('One more thing about the import:');
  await dragAcross(page, SECOND);
  await expect(menu(page)).toBeVisible();
  await shot(page, '1-menu');

  // Clear of the text it is about, and the selection is still there.
  const box = (await menu(page).boundingBox())!;
  const line = (await page.getByText(SECOND).boundingBox())!;
  expect(box.y + box.height).toBeLessThanOrEqual(line.y + 1);
  const picked = await selected(page);
  expect(picked).toContain('Reading in chunks');

  await menu(page).getByRole('button', { name: 'Reply' }).click();
  await expect(composer).toHaveValue(`One more thing about the import:\n\n> ${picked.trim()}\n\n`);
  await expect(composer).toBeFocused();
  await page.keyboard.type('Why 1 MB?');
  await expect(composer).toHaveValue(/\n\nWhy 1 MB\?$/);
  await shot(page, '2-quoted');
});

test('Copy and the copy key both take the selection', async ({ page }) => {
  await openChat(page);
  await dragAcross(page, SECOND);
  const picked = await selected(page);
  await menu(page).getByRole('button', { name: 'Copy' }).click();
  await expect(menu(page).getByRole('button', { name: 'Copied' })).toBeVisible();
  expect((await page.evaluate(() => navigator.clipboard.readText())).trim()).toBe(picked.trim());
  expect(await selected(page)).toBe(picked);

  // The menu covers the line above its text until it closes by itself.
  await expect(menu(page)).toBeHidden();
  await page.evaluate(() => navigator.clipboard.writeText(''));
  await dragAcross(page, FIRST);
  await expect(menu(page)).toBeVisible();
  await page.keyboard.press('ControlOrMeta+c');
  expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('reads the whole file');
});

test('the focus-the-chat key replies to selected text', async ({ page }) => {
  await openChat(page);
  await dragAcross(page, SECOND);
  await page.keyboard.press('ControlOrMeta+l');
  await expect(page.getByTestId('chat-input')).toHaveValue(/^> .*Reading in chunks/);
});

test('a sent quote is shown as a quote, with its code as code', async ({ page }) => {
  await openChat(page);
  const bubble = page.locator('.user-message-content').last();
  await expect(bubble.locator('blockquote pre')).toHaveText(/func readHeader/);
  await expect(bubble).toContainText('Can this return the bad line number too?');
});
