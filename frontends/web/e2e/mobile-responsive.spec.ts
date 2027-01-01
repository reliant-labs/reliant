import { test, expect } from '@playwright/test';
import { mockMobileBackend } from './mobileMocks';
import { COMPOSER_WORKFLOWS } from './helpers/composerFixtures';
import { LOADING_TEST_TIMEOUT_MS, onceLoaded } from './helpers/onceLoaded';
import { expectNoPageOverflow, expectReachable } from './helpers/responsive';

test('composer wire fixtures retain required inputs, toolbar controls and tagged groups', () => {
  const workflow = (name: string) => COMPOSER_WORKFLOWS.find(item => item.workflow.name === name)!.workflow;
  expect(workflow('agent').inputs).toMatchObject({ mode: { enumInput: { enumValues: ['manual', 'auto', 'plan'], base: { ui: 'toolbar' } } } });
  expect(workflow('review-request').inputs).toMatchObject({ repository: { stringInput: { base: { required: true, example: 'reliant-labs/reliant' } } } });
  expect(workflow('parallel-compete').inputs).toMatchObject({ implementer: { groupInput: { presets: { tag: 'agent', default: 'general' } } } });
  expect(workflow('build-workflow').inputs).toMatchObject({ ask: { booleanInput: { default: true, base: { ui: 'toolbar' } } } });
});

test('Chat options expose canonical agent settings and editable thinking levels', async ({ page }) => {
  await mockMobileBackend(page);
  await page.goto('/m/new');
  await page.getByRole('button', { name: 'Chat options', exact: true }).click();
  const sheet = page.getByRole('dialog', { name: 'Chat options' });
  await expect(sheet).toBeVisible();
  await expect(page.getByText('Agent', { exact: true }).first()).toBeVisible();
  await page.getByRole('button', { name: /^All settings/ }).click();
  await expect(page.getByText('Execution Mode', { exact: true })).toBeVisible();
  // "auto" is the mode's default, not a listed choice (#2203).
  for (const mode of ['manual', 'plan']) {
    await expect(page.getByRole('button', { name: mode, exact: true })).toBeVisible();
  }
  await expect(page.getByRole('button', { name: 'auto', exact: true })).toHaveCount(0);
  // In the sheet: at a wide container the composer's priority+ row shows its
  // own Preset control beside it.
  await expect(sheet.getByRole('button', { name: /^Preset/ })).toBeVisible();
  await page.getByRole('dialog').getByRole('button', { name: /^Model / }).click();
  const thinking = page.getByRole('combobox');
  await expect(thinking).toBeVisible();
  await expect(thinking.locator('option')).toHaveText(['Auto (high)', 'Low', 'Medium', 'High', 'X-High']);
  await thinking.selectOption('high');
  await expect(thinking).toHaveValue('high');
  // Pages push inside the one sheet: Back twice returns to its root, and the
  // Model row (the model's only home on touch, D1) shows the same choice.
  await page.getByRole('button', { name: 'Back', exact: true }).click();
  await page.getByRole('button', { name: 'Back', exact: true }).click();
  await sheet.getByRole('button', { name: /^Model/ }).click();
  await expect(page.getByRole('combobox')).toHaveValue('high');
  await page.getByRole('button', { name: 'Back', exact: true }).click();
  await page.getByRole('button', { name: /^All settings/ }).click();
  await sheet.getByRole('button', { name: /^Preset/ }).click();
  await sheet.getByRole('button', { name: /^researcher/ }).click();
  await expect(sheet.getByRole('button', { name: 'Preset researcher', exact: true })).toBeVisible();
  await expectNoPageOverflow(page);
});

test('navigation dialog traps focus, closes on Escape, and restores focus', async ({ page }, info) => {
  await mockMobileBackend(page);
  // A top-level phone screen: the drawer (the one shell's nav, U6 3/16) opens
  // at its top level, with the Inbox. At the chat list it opens drilled into Agents.
  await page.goto('/m/inbox');
  const open = page.getByRole('button', { name: /Open menu/ });
  await expectReachable(open, !!info.project.use.hasTouch);
  await open.click();
  const dialog = page.getByRole('dialog', { name: 'Navigation' });
  await expect(dialog).toBeVisible();
  await expect.poll(() => dialog.evaluate(el => el.contains(document.activeElement))).toBe(true);
  const count = await dialog.locator('a[href], button, input, select, textarea, [tabindex="0"]').count();
  for (let i = 0; i <= count; i++) {
    await page.keyboard.press('Tab');
    await expect.poll(() => dialog.evaluate(el => el.contains(document.activeElement))).toBe(true);
  }
  await expectNoPageOverflow(page);
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(open).toBeFocused();
  await open.click();
  const inbox = dialog.getByRole('link', { name: /^Inbox/ });
  await expectReachable(inbox, !!info.project.use.hasTouch);
  await inbox.click();
  await expect(page.getByRole('heading', { name: 'Inbox', exact: true })).toBeVisible();
  await expectNoPageOverflow(page);
});

// Page text cannot be selected on a phone (a message is a long-press surface),
// so a part is picked in a text field, where the system's own handles work.
test('Reply to part quotes the text picked in the dialog', async ({ page }, info) => {
  test.setTimeout(LOADING_TEST_TIMEOUT_MS);
  await mockMobileBackend(page);
  await page.goto('/m/chats/chat_a');
  const composer = page.getByTestId('chat-input');
  await onceLoaded(page, (t) => expect(composer).toBeEditable(t));
  await composer.fill('Typed so far');
  // The row under the last message, or its sheet: with touch the page is the phone's.
  await page.getByRole('button', { name: 'Message actions' }).last().click();
  await page.getByRole('button', { name: 'Reply to part', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Reply to part of this message' });
  const field = dialog.getByRole('textbox', { name: 'Message text' });
  await expect(field).toBeVisible();
  const text = await field.inputValue();
  const part = text.slice(0, 11);
  await field.evaluate((el: HTMLTextAreaElement) => {
    el.focus();
    el.setSelectionRange(0, 11);
  });
  const reply = dialog.getByRole('button', { name: 'Reply with selection' });
  await expectReachable(reply, !!info.project.use.hasTouch);
  if (process.env.REPLY_SHOTS) await page.screenshot({ path: `${process.env.REPLY_SHOTS}/3-part-${info.project.name}.png` });
  await expectNoPageOverflow(page);
  await reply.click();
  await expect(dialog).toBeHidden();
  await expect(composer).toHaveValue(`Typed so far\n\n> ${part.trim()}\n\n`);
});
