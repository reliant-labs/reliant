import { expect, test } from '@playwright/test'

import { installHarness } from './harness'

const WORKSPACE = { overlays: ['project-pickers'] }

test('Add project opens directly from the all-projects Overview', { tag: ['@desktop', '@mobile'] }, async ({ page }) => {
  await installHarness(page, WORKSPACE)
  await page.goto('/projects?projects=all')
  // The Projects page's Home: the blended Overview of every project, Add project in its header.
  const overview = page.locator('[data-testid="projects-page"][data-mode="home"]')
  const add = overview.getByRole('button', { name: 'Add project' })
  await add.click()
  const dialog = page.getByRole('dialog', { name: 'Add project' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByText('Start without a repo')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(add).toBeVisible()
  await expect(overview.getByRole('link', { name: 'Browse all projects' })).toBeVisible()
  await expect(page).toHaveURL(/\/projects\?projects=all$/)
})

test('Agents can add a project and still use the same switcher to select one', { tag: ['@desktop', '@mobile'] }, async ({ page, isMobile }) => {
  await installHarness(page, WORKSPACE)
  await page.goto(isMobile ? '/m/chats?projects=all' : '/?projects=all')
  if (isMobile) await page.getByRole('button', { name: /^Open menu/ }).click()
  const trigger = page.getByTestId('shell-project-switcher')
  await expect(trigger).toHaveAccessibleName(/All projects/)
  await trigger.click()
  const switcher = page.getByRole('dialog', { name: 'Switch scope' })
  const docs = switcher.getByRole('option', { name: 'docs' })
  await expect(docs).toBeVisible()
  const add = switcher.getByRole('button', { name: 'Add project' })
  if (isMobile) await add.tap()
  else await add.press('Enter')
  const dialog = page.getByRole('dialog', { name: 'Add project' })
  await expect(dialog).toBeVisible()
  await expect(switcher).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(trigger).toBeFocused()

  await trigger.click()
  await docs.click()
  await expect(switcher).toHaveCount(0)
  if (isMobile) await expect(page).toHaveURL(/\/m\/chats\?projects=shop-proj-docs$/)
  else await expect(page).toHaveURL(/\/project\/shop-proj-docs(?:\?|$)/)
})
