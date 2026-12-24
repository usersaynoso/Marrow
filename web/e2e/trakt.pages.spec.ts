// Connecting to Trakt, against made-up answers: nothing here reaches Trakt.
import { expect, test, type Page } from '@playwright/test'

import { watch } from './shared'

const link = { name: 'ann_on_trakt', linked_at: 1, last_sync_at: Math.floor(Date.now() / 1000) - 600, pulled: 1, pushed: 1204, needs_reconnect: false, retry_at: 0, error: '', syncing: false }
type Link = typeof link

async function trakt(page: Page, first: { ready?: boolean; off?: boolean; link?: Link | null }) {
  const state = { ready: true, off: false, has_app: true, link: null as Link | null, ...first }
  const calls: string[] = []
  await page.route('**/api/v1/me/trakt', (r) => {
    if (r.request().method() === 'DELETE') {
      calls.push('disconnect')
      state.link = null
      return r.fulfill({ status: 204 })
    }
    return r.fulfill({ json: state })
  })
  await page.route('**/api/v1/me/trakt/link', (r) => {
    calls.push('begin')
    return r.fulfill({ json: { id: `try-${calls.length}`, user_code: 'ABCD1234', verification_url: 'https://auth.trakt.tv/activate', expires_in: 600, interval: 1 } })
  })
  await page.route('**/api/v1/me/trakt/sync', (r) => {
    calls.push('sync')
    return r.fulfill({ status: 202 })
  })
  return { state, calls }
}

const section = (page: Page) => page.locator('section').filter({ has: page.getByRole('heading', { name: 'Trakt', exact: true }) })

test('someone connects to Trakt with a code, syncs and disconnects', async ({ page }) => {
  const problems = watch(page)
  const { state, calls } = await trakt(page, {})
  let asked = 0
  await page.route('**/api/v1/me/trakt/link/check', (r) => {
    asked++
    if (asked > 2) state.link = link
    return r.fulfill({ json: { linked: asked > 2 } })
  })
  await page.goto('/settings/account')
  const box = section(page)
  await expect(box.getByText('Not connected')).toBeVisible()
  await expect(box.getByText('not endorsed or certified by Trakt')).toBeVisible()
  await box.getByRole('button', { name: 'Connect' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('ABCD1234')).toBeVisible()
  await expect(dialog.getByRole('link', { name: 'Open Trakt' })).toHaveAttribute('href', 'https://auth.trakt.tv/activate')
  await expect(dialog.getByText(/The code lasts another 9:5\d/)).toBeVisible()
  await expect(dialog).toHaveCount(0)
  await expect(box.getByText('ann_on_trakt')).toBeVisible()
  await expect(box.getByText('Last synced 10m ago. 1 mark came from Trakt and 1,204 marks went to it so far.')).toBeVisible()

  await box.getByRole('button', { name: 'Sync now' }).click()
  await expect(box.getByText(/^Syncing now/)).toBeVisible()
  await expect(box.getByText(/^Last synced/)).toBeVisible()

  await box.getByRole('button', { name: 'Disconnect' }).click()
  await expect(dialog.getByText(/Everything marked as watched stays marked/)).toBeVisible()
  await dialog.getByRole('button', { name: 'Disconnect' }).click()
  await expect(box.getByText('Not connected')).toBeVisible()
  expect(calls).toEqual(['begin', 'sync', 'disconnect'])
  expect(problems).toEqual([])
})

test('a refused code says why and offers another', async ({ page }) => {
  const { calls } = await trakt(page, {})
  await page.route('**/api/v1/me/trakt/link/check', (r) => r.fulfill({ status: 410, json: { error: 'Trakt turned this down' } }))
  await page.goto('/settings/account')
  await section(page).getByRole('button', { name: 'Connect' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('alert')).toContainText('Trakt turned this down.')
  await expect(dialog.getByText('ABCD1234')).toHaveCount(0)
  await dialog.getByRole('button', { name: 'Get a new code' }).click()
  await expect.poll(() => calls.length).toBe(2)
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(dialog).toHaveCount(0)
})

test('trouble with a connection is said in plain words', async ({ page }) => {
  const { state } = await trakt(page, { link: { ...link, needs_reconnect: true, error: 'Trakt no longer accepts this connection. Connect again to carry on' } })
  await page.goto('/settings/account')
  const box = section(page)
  await expect(box.getByText('Needs reconnecting')).toBeVisible()
  await expect(box.getByRole('alert')).toHaveText('Trakt no longer accepts this connection. Connect again to carry on.')
  await expect(box.getByRole('button', { name: 'Connect again' })).toBeEnabled()
  await expect(box.getByRole('button', { name: 'Sync now' })).toHaveCount(0)
  Object.assign(state, { ready: false, off: true, link })
  await page.reload()
  await expect(box.getByText(/switched Trakt off/)).toBeVisible()
  await expect(box.getByRole('button', { name: 'Sync now' })).toBeDisabled()
})

test('an admin adds an app of their own when there is none', async ({ page }) => {
  // The real server: a build made for tests has no Trakt app.
  const problems = watch(page)
  await page.goto('/settings/account')
  await expect(section(page).getByText('Trakt needs an app set up')).toBeVisible()
  await section(page).getByRole('link', { name: 'Set it up' }).click()
  await expect(page.getByText('has no Trakt app of its own')).toBeVisible()
  await expect(page.getByRole('link', { name: 'trakt.tv/oauth/applications/new' })).toBeVisible()
  await expect(page.getByLabel('Redirect URI')).toHaveValue('urn:ietf:wg:oauth:2.0:oob')
  await page.getByLabel('Client ID').fill('my-own-app')
  await page.getByLabel('Client secret (optional)').fill('a-secret-of-mine')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByLabel('Client secret (optional)')).toHaveValue('********')
  await page.goto('/settings/account')
  await expect(section(page).getByRole('button', { name: 'Connect' })).toBeVisible()
  await page.goto('/settings/trakt')
  await page.getByLabel('Client ID').fill('')
  await expect(page.getByText('will have to connect again')).toBeVisible()
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('has no Trakt app of its own')).toBeVisible()
  expect(problems).toEqual([])
})
