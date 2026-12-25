// Connecting to Trakt, against made-up answers: nothing here reaches Trakt.
import { expect, test, type Page } from '@playwright/test'

import { watch } from './shared'

const link = { name: 'ann_on_trakt', linked_at: 1, last_sync_at: Math.floor(Date.now() / 1000) - 600, pulled: 1, pushed: 1204, needs_reconnect: false, retry_at: 0, error: '', syncing: false, started: true, direction: 'both', preview: null as null | { send: number; take: number }, reviews: [] as { side: string; count: number; titles: string[] }[] }
type Link = typeof link

async function trakt(page: Page, first: { ready?: boolean; link?: Link | null }) {
  const state = { ready: true, has_app: true, link: null as Link | null, ...first }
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
  await page.route('**/api/v1/me/trakt/preview', (r) => {
    calls.push('preview')
    if (state.link) state.link = { ...state.link, preview: { send: 1204, take: 37 } }
    return r.fulfill({ status: 202 })
  })
  await page.route('**/api/v1/me/trakt/direction', (r) => {
    const { direction } = r.request().postDataJSON()
    calls.push(`direction ${direction}`)
    if (state.link) state.link = { ...state.link, started: true, direction }
    return r.fulfill({ status: 204 })
  })
  await page.route('**/api/v1/me/trakt/review', (r) => {
    const { side, go } = r.request().postDataJSON()
    calls.push(`${side} ${go}`)
    if (state.link) state.link = { ...state.link, reviews: state.link.reviews.filter((v) => v.side !== side) }
    return r.fulfill({ status: 204 })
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

test('the first sync says what it would do and waits to be told which way', async ({ page }) => {
  const problems = watch(page)
  const { state, calls } = await trakt(page, { link: { ...link, started: false, last_sync_at: 0 } })
  await page.goto('/settings/account')
  const box = section(page)
  await expect(box.getByText('Looking at your Trakt history. Nothing is changed or sent.')).toBeVisible()
  await expect(box.getByRole('button', { name: 'Sync now' })).toHaveCount(0)
  await expect(box.getByRole('button', { name: 'Start syncing' })).toHaveCount(0)
  state.link = { ...state.link!, preview: { send: 1204, take: 37 } }
  await expect(box.getByRole('radio', { name: /^Both ways/ })).toBeChecked()
  await expect(box.getByText('Sends 1,204 marks to Trakt and brings 37 marks here. Later changes go both ways.')).toBeVisible()
  await expect(box.getByText('It takes nothing off, here or on Trakt.')).toBeVisible()
  await box.getByRole('radio', { name: /^From Trakt only/ }).check()
  expect(calls).toEqual([])
  await box.getByRole('button', { name: 'Start syncing' }).click()
  await expect(box.getByText('From Trakt only.')).toBeVisible()

  await box.getByRole('button', { name: 'Change direction' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('button', { name: 'Change', exact: true })).toBeDisabled()
  await dialog.getByRole('radio', { name: /^To Trakt only/ }).check()
  await dialog.getByRole('button', { name: 'Change', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(box.getByText('To Trakt only.')).toBeVisible()
  expect(calls).toEqual(['direction from', 'preview', 'direction to'])
  expect(problems).toEqual([])
})

test('many changes at once are asked about first', async ({ page }) => {
  const reviews = [
    { side: 'here', count: 143, titles: ['Alien', 'Brazil', 'Casablanca', 'Dune', 'Eraserhead'] },
    { side: 'there', count: 60, titles: ['The Wire'] },
  ]
  const { calls } = await trakt(page, { link: { ...link, reviews } })
  await page.goto('/settings/account')
  const gone = section(page).getByRole('group', { name: 'Gone from Trakt' })
  await expect(gone.getByText('Trakt no longer lists 143 things you had watched. Unmark them in Marrow?')).toBeVisible()
  await expect(gone.getByText(/Eraserhead and others\./)).toBeVisible()
  await gone.getByRole('button', { name: 'Keep them' }).click()
  await expect(gone).toHaveCount(0)
  const mine = section(page).getByRole('group', { name: 'Unmarked in Marrow' })
  await expect(mine.getByText('You unmarked 60 things in Marrow. Remove them from Trakt?')).toBeVisible()
  await mine.getByRole('button', { name: 'Remove from Trakt' }).click()
  await expect(mine).toHaveCount(0)
  expect(calls).toEqual(['here false', 'there true'])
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
  Object.assign(state, { ready: false, link })
  await page.reload()
  await expect(box.getByText(/switched Trakt off/)).toBeVisible()
  await expect(box.getByRole('button', { name: 'Sync now' })).toBeDisabled()
})

test('a connection made with another app asks to be made again', async ({ page }) => {
  await trakt(page, { link: { ...link, needs_reconnect: true, error: 'this connection was made with a different Trakt app, which Marrow no longer uses. Connect again to carry on' } })
  await page.goto('/settings/account')
  const box = section(page)
  await expect(box.getByRole('alert')).toHaveText('This connection was made with a different Trakt app, which Marrow no longer uses. Connect again to carry on.')
  await expect(box.getByRole('button', { name: 'Connect again' })).toBeEnabled()
})

test('a copy built without Trakt says so, and offers no app of your own', async ({ page }) => {
  // The real server: a build made for tests has no Trakt app.
  const problems = watch(page)
  const missing = "Trakt is only available in Marrow's official downloads. This copy was built without it."
  await page.goto('/settings/account')
  await expect(section(page).getByText(missing)).toBeVisible()
  await expect(section(page).getByRole('button')).toHaveCount(0)
  await page.goto('/settings/trakt')
  await expect(page.getByText(missing)).toBeVisible()
  await expect(page.getByText('Built-in Trakt app No').first()).toBeVisible()
  await expect(page.getByLabel('Client ID')).toHaveCount(0)
  const offer = page.getByRole('switch', { name: 'Offer Trakt' })
  await expect(offer).toBeChecked()
  await offer.click()
  await expect(offer).not.toBeChecked()
  await page.reload()
  await expect(offer).not.toBeChecked()
  await offer.click()
  await expect(offer).toBeChecked()
  expect(problems).toEqual([])
})

test('with the app built in there is only the switch', async ({ page }) => {
  const sent: unknown[] = []
  await page.route('**/api/v1/settings/trakt', (r) => {
    if (r.request().method() === 'PUT') sent.push(r.request().postDataJSON())
    return r.fulfill({ json: { enabled: sent.length === 0, built_in: true } })
  })
  await page.goto('/settings/trakt')
  await expect(page.getByText('Built-in Trakt app Yes').first()).toBeVisible()
  await expect(page.getByText('nothing to set up here').first()).toBeVisible()
  await expect(page.getByText(/own Trakt app/)).toHaveCount(0)
  await page.getByRole('switch', { name: 'Offer Trakt' }).click()
  await expect(page.getByRole('switch', { name: 'Offer Trakt' })).not.toBeChecked()
  expect(sent).toEqual([{ enabled: false }])
})
