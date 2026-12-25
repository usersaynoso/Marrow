// The Activity page and the side menu's download counter. The lists are
// stubbed: filling them for real needs a download client and an indexer.
import { expect as base, test, type Page } from '@playwright/test'

import { watch } from './shared'

// Software WebGL makes a page load slow on a busy machine.
const expect = base.configure({ timeout: 15_000 })

const now = Math.floor(Date.now() / 1000)
const row = (id: number, over: Record<string, unknown> = {}) => ({
  id, media_item_id: id, episode_ids: [], episode_label: '', release_title: `Release.${id}`, protocol: 'torrent', size_bytes: 1024 ** 3, score: 0, status: 'downloading', paused: false,
  client_id: 1, client_name: 'qBittorrent', client_kind: 'qbittorrent', client_item_id: `h${id}`, indexer_name: 'Indexer', progress: 0.5, quarantine_reason: '', error: '',
  stalled_since: null, added_at: now - 7200, updated_at: now, item_title: `Title ${id}`, media_type: 'movie', speed: null, eta: null, ...over,
})

async function stubQueue(page: Page, rows: () => unknown[]) {
  const sent: Record<string, unknown>[] = []
  await page.route('**/api/v1/queue', (r) => r.fulfill({ json: rows() }))
  await page.route('**/api/v1/queue/bulk', (r) => {
    const body = r.request().postDataJSON()
    sent.push(body)
    return r.fulfill({ json: { done: body.ids.length, skipped: 0, failed: 0 } })
  })
  return sent
}

test('the queue sums itself up, filters, and acts on several downloads', async ({ page }) => {
  const problems = watch(page)
  const sent = await stubQueue(page, () => [
    row(1, { speed: 1024 ** 2, eta: 600 }),
    row(2, { speed: 1024 ** 2, eta: 1200, episode_ids: [1, 2], episode_label: 'S02E05-E06' }),
    row(3, { paused: true, status: 'queued' }),
    row(4, { client_id: 2, client_name: 'Folder', client_kind: 'blackhole', paused: true }),
    row(5, { status: 'failed', error: 'no seeds' }),
    row(6, { status: 'imported' }),
  ])
  await page.goto('/activity')
  await expect(page.getByText(/^2 downloading · 2 paused · 2\.00 MB\/s · 1\.00 GB left · all done in about 20m$/)).toBeVisible()
  await expect(page.getByText('S02E05-E06').first()).toBeVisible()

  // Pause and resume all leave out the watch folder.
  await page.getByRole('button', { name: 'Pause all' }).click()
  await expect(page.getByText('2 downloads paused').first()).toBeVisible()
  await page.getByRole('button', { name: 'Resume all' }).click()
  await expect(page.getByText('1 download resumed').first()).toBeVisible()
  expect(sent).toEqual([{ action: 'pause', ids: [1, 2] }, { action: 'resume', ids: [3] }])

  // The filters combine, and are kept in the address.
  await page.getByRole('button', { name: 'Paused (2)' }).click()
  await page.getByRole('button', { name: 'Folder (1)' }).click()
  await expect(page).toHaveURL(/state=paused&client=2/)
  await expect(page.getByRole('row')).toHaveCount(2)
  await page.reload()
  await expect(page.getByRole('row')).toHaveCount(2)
  await page.getByRole('button', { name: 'Downloading (0)' }).click()
  await page.getByRole('button', { name: 'Show everything' }).click()
  await expect(page.getByRole('row')).toHaveCount(7)

  // One click replaces a failed download.
  await page.getByRole('button', { name: 'Never grab this release again, and look for another' }).click()
  await expect(page.getByText('Looking for another release').first()).toBeVisible()
  expect(sent.at(-1)).toEqual({ action: 'retry', ids: [5] })

  // Several at once, with the choice the single remove has.
  await page.getByRole('checkbox', { name: 'Select Release.1' }).check()
  await page.getByRole('checkbox', { name: 'Select Release.6' }).check()
  await expect(page.getByText('2 selected').first()).toBeVisible()
  await page.getByRole('group', { name: 'Selected downloads' }).getByRole('button', { name: 'Remove' }).click()
  const dialog = page.getByRole('dialog', { name: 'Remove 2 downloads?' })
  await dialog.getByLabel('Never grab these releases again, and look for others').check()
  await dialog.getByRole('button', { name: 'Remove' }).click()
  await expect(dialog).toHaveCount(0)
  expect(sent.at(-1)).toEqual({ action: 'remove', ids: [1, 6], blocklist: true })
  expect(problems).toEqual([])
})

test('the side menu counts downloads on every page, and keeps up', async ({ page }) => {
  let rows: unknown[] = [row(1), row(2), row(3, { status: 'queued' }), row(4, { status: 'stalled' }), row(5, { paused: true }), row(6, { status: 'imported' }), row(7, { status: 'failed' }), row(8, { status: 'quarantined' })]
  await stubQueue(page, () => rows)
  // The event stream, answering once with a queue event after the first list is in.
  let served = 0
  await page.route('**/api/v1/events', async (r) => {
    if (served++ > 0) return r.abort()
    await expect(page.getByRole('link', { name: 'Activity' })).toContainText('downloading')
    rows = [row(2)]
    return r.fulfill({ contentType: 'text/event-stream', body: 'event: queue\ndata: {"op":"imported","id":1}\n\n' })
  })
  await page.goto('/calendar')
  const link = page.getByRole('link', { name: /^Activity/ })
  await expect(link).toHaveAccessibleName(/^Activity\s*, 1 downloading$/)
})

test('the counter names each kind, hides at nought, and is in the phone menu', async ({ page }) => {
  let rows: unknown[] = [row(1), row(2), row(3, { status: 'queued' }), row(4, { status: 'stalled' }), row(5, { paused: true }), row(6, { status: 'imported' })]
  await stubQueue(page, () => rows)
  await page.setViewportSize({ width: 390, height: 800 })
  await page.goto('/calendar')
  await page.getByRole('button', { name: 'Open menu' }).click()
  const link = page.getByRole('dialog', { name: 'Menu' }).getByRole('link', { name: /^Activity/ })
  await expect(link).toHaveAccessibleName(/^Activity\s*, 2 downloading, 1 queued, 1 paused, 1 stalled$/)
  rows = [row(6, { status: 'imported' })]
  await page.reload()
  await page.getByRole('button', { name: 'Open menu' }).click()
  await expect(link).toHaveAccessibleName('Activity')
})

test('a viewer has no counter and never asks for the queue', async ({ page }) => {
  await page.route('**/api/v1/status', async (r) => {
    const res = await r.fetch()
    const body = await res.json()
    if (body.user) body.user.role = body.user.account.role = 'viewer'
    return r.fulfill({ response: res, json: body })
  })
  let asked = 0
  await page.route('**/api/v1/queue', (r) => (asked++, r.fulfill({ json: [row(1)] })))
  await page.goto('/calendar')
  await expect(page.getByRole('link', { name: 'Calendar' })).toBeVisible()
  await expect(page.getByRole('heading', { level: 1, name: 'Calendar' })).toBeVisible()
  await expect(page.getByRole('link', { name: /^Activity/ })).toHaveCount(0)
  expect(asked).toBe(0)
})

test('the history filters on the server and loads more, and tabs work with Back', async ({ page }) => {
  const asked: string[] = []
  const entry = (id: number) => ({ id, media_item_id: 1, event: 'grabbed', release_title: `Old.Release.${id}`, size_bytes: 0, score: 0, details: {}, created_at: now, item_title: 'A Film', episode_label: '', can_block: true, blocked: id === 249 })
  await page.route('**/api/v1/history/events?*', (r) => r.fulfill({ json: { grabbed: 250, failed: 3 } }))
  await page.route('**/api/v1/history?*', (r) => {
    const p = new URL(r.request().url()).searchParams
    asked.push(p.toString())
    const from = Number(p.get('before') ?? 251) - 1
    return r.fulfill({ json: Array.from({ length: Math.min(from, Number(p.get('limit'))) }, (_, i) => entry(from - i)) })
  })
  const blocked: string[] = []
  await page.route('**/api/v1/history/*/block', (r) => (blocked.push(r.request().url()), r.fulfill({ status: 204 })))
  await stubQueue(page, () => [])
  await page.goto('/activity')
  await page.getByText('History', { exact: true }).click()
  await expect(page).toHaveURL(/\/activity\?tab=history$/)
  await expect(page.getByRole('row')).toHaveCount(101)
  await page.getByRole('button', { name: 'Load more' }).click()
  await expect(page.getByRole('row')).toHaveCount(201)
  await page.getByRole('button', { name: 'Load more' }).click()
  await expect(page.getByRole('row')).toHaveCount(251)
  await expect(page.getByRole('button', { name: 'Load more' })).toHaveCount(0)

  await page.getByRole('button', { name: /^Block this release/ }).first().click()
  await expect(page.getByText('Release blocked').first()).toBeVisible()
  expect(blocked[0]).toContain('/history/250/block')

  await page.getByRole('button', { name: 'Failed (3)' }).click()
  await page.getByLabel('Filter by title or release').fill('matrix')
  await expect(page).toHaveURL(/tab=history&event=failed&q=matrix/)
  await expect.poll(() => asked.at(-1)).toBe('limit=101&event=failed&q=matrix')
  await page.goBack()
  await expect(page.getByText('Nothing is downloading').first()).toBeVisible()
})

test('filters set in quick succession are all kept', async ({ page }) => {
  await stubQueue(page, () => Array.from({ length: 12 }, (_, i) => row(i + 1, i % 2 ? { status: 'failed' } : { client_id: 2, client_name: 'Other' })))
  await page.goto('/activity')
  await expect(page.getByRole('row')).toHaveCount(13)
  // In one go, before the page can draw the first of them.
  await page.evaluate(() => {
    const press = (text: string) => [...document.querySelectorAll('button')].find((b) => b.textContent?.includes(text))?.click()
    press('Failed (6)')
    press('qBittorrent (6)')
  })
  await expect(page).toHaveURL(/state=failed&client=1$/)
  await expect(page.getByRole('row')).toHaveCount(7)
})

test('the history says when a file has gone, why and by whom', async ({ page }) => {
  const entry = (id: number, event: string, details: Record<string, unknown>, over = {}) => ({ id, media_item_id: 1, event, release_title: 'A.Film.1080p', size_bytes: 1024 ** 3, score: 0, details, created_at: now, item_title: 'A Film', episode_label: '', can_block: false, blocked: false, gone: false, in_trash: false, ...over })
  await page.route('**/api/v1/history/events?*', (r) => r.fulfill({ json: { imported: 1, deleted: 2, purged: 1 } }))
  await page.route('**/api/v1/history?*', (r) =>
    r.fulfill({
      json: [
        entry(4, 'purged', { reason: 'its time in the trash was up' }),
        entry(3, 'deleted', { reason: 'deleted', by: 'leo', blocked: true, trash_until: now }, { in_trash: true }),
        entry(2, 'deleted', { reason: 'gone from disk, but not deleted in Marrow' }),
        entry(1, 'imported', {}, { gone: true }),
        entry(0, 'deleted', { reason: 'deleted', by: 'leo', trash_until: now }),
      ],
    }),
  )
  await page.goto('/activity?tab=history')
  await expect(page.getByRole('row').nth(1)).toContainText('Deleted for good')
  await expect(page.getByRole('row').nth(2)).toContainText('Deleted and blocked')
  await expect(page.getByRole('row').nth(2)).toContainText('1.00 GB · deleted by leo, in the trash until')
  // One that has since left the trash is not said to be there still.
  await expect(page.getByRole('row').nth(5)).toContainText(/deleted by leo, moved to the trash$/)
  await expect(page.getByRole('row').nth(4)).toContainText('No longer in the library')
  await expect(page.getByRole('button', { name: 'Deleted (2)' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Deleted for good (1)' })).toBeVisible()
})

test('clearing the blocklist asks first', async ({ page }) => {
  const calls: string[] = []
  await page.route('**/api/v1/blocklist**', (r) => {
    if (r.request().method() === 'DELETE') return calls.push('clear'), r.fulfill({ status: 204 })
    return r.fulfill({ json: [1, 2, 3].map((id) => ({ id, media_item_id: null, release_title: `Bad.${id}`, reason: 'fake', created_at: now, item_title: null })) })
  })
  await page.route('**/api/v1/blocklist/allow', (r) => (calls.push(r.request().postData() ?? ''), r.fulfill({ json: { allowed: 2 } })))
  await page.goto('/activity?tab=blocklist')
  await page.getByRole('checkbox', { name: 'Select Bad.1' }).check()
  await page.getByRole('checkbox', { name: 'Select Bad.3' }).check()
  await page.getByRole('button', { name: 'Allow 2 again' }).click()
  await expect(page.getByText('2 releases allowed again').first()).toBeVisible()
  await page.getByRole('button', { name: 'Clear all' }).click()
  expect(calls).toEqual(['{"ids":[1,3]}'])
  await page.getByRole('dialog').getByRole('button', { name: 'Clear all' }).click()
  await expect(page.getByText('Blocklist cleared').first()).toBeVisible()
  expect(calls).toHaveLength(2)
})
