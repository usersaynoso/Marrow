import { expect, test } from '@playwright/test'

import { adminState } from '../playwright.config'
import { admin, html, watch } from './shared'

test('first run: the wizard creates the admin and signs them in', async ({ page }) => {
  const problems = watch(page)
  await page.goto('/')
  await expect(page).toHaveURL(/\/setup$/)
  // Nothing behind the wizard is reachable yet.
  expect((await page.request.get('/api/v1/library?type=movie')).status()).toBe(401)

  await page.getByLabel('Username').fill(admin.username)
  await page.getByLabel('Password', { exact: true }).fill('abc')
  await page.getByLabel('Confirm password').fill('abc')
  await expect(page.getByText('Use at least 4 characters.').first()).toBeVisible()
  await page.getByLabel('Password', { exact: true }).fill(admin.password)
  await page.getByLabel('Confirm password').fill(admin.password + 'x')
  await expect(page.getByText('The passwords do not match.').first()).toBeVisible()
  await page.getByLabel('Confirm password').fill(admin.password)
  await page.locator('form button[type=submit]').click()

  await expect(page.getByRole('link', { name: 'Home' })).toBeVisible()
  await expect(page).not.toHaveURL(/setup/)
  await expect(html(page)).toHaveAttribute('data-glass', /liquid|flat/)
  // Setup cannot be run twice.
  expect((await page.request.post('/api/v1/setup', { data: { username: 'second', password: 'another-long-password' }, headers: { 'X-Requested-With': 'marrow' } })).status()).toBeGreaterThanOrEqual(400)
  await page.context().storageState({ path: adminState })
  expect(problems).toEqual([])
})
