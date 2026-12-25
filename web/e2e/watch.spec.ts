import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'

import { expect as base, test, type Page } from '@playwright/test'

import { FakeQbittorrent } from './qbittorrent'

// Watching a download that has not finished, in the real browser player: the
// real server and ffmpeg, with a stand-in for qBittorrent. The films are VP9
// and Opus because Playwright's Chromium does not decode H.264.

// Decoding video beside the software-drawn interface is slow going.
const expect = base.configure({ timeout: 20_000 })

const box = new FakeQbittorrent()
const films = mkdtempSync(join(tmpdir(), 'marrow-e2e-films-'))
let client = 0
let deluge = 0

function film(name: string, ...extra: string[]): Buffer | null {
  const out = join(films, name)
  try {
    execFileSync('ffmpeg', ['-v', 'error', '-y', '-f', 'lavfi', '-i', 'testsrc=size=320x180:rate=25', '-f', 'lavfi', '-i', 'sine=frequency=440', '-t', '60', '-c:v', 'libvpx-vp9', '-deadline', 'realtime', '-cpu-used', '8', '-g', '50', '-b:v', '600k', '-minrate', '600k', '-maxrate', '600k', '-c:a', 'libopus', '-ac', '2', ...extra, out])
  } catch {
    return null
  }
  return readFileSync(out)
}

function sql(query: string, ...args: (string | number | null)[]) {
  const db = new DatabaseSync(join(readFileSync(new URL('.auth/data-dir', import.meta.url), 'utf8'), 'marrow.db'))
  try {
    db.exec('PRAGMA busy_timeout = 5000; PRAGMA foreign_keys = 1')
    return Number(db.prepare(query).run(...args).lastInsertRowid)
  } finally {
    db.close()
  }
}

const now = () => Math.floor(Date.now() / 1000)
const queue = (clientID: number, hash: string, title: string, item: number | null = null, episodes: number[] = []) =>
  sql(`INSERT INTO queue_items (media_item_id, episode_ids, download_client_id, client_item_id, release_title, protocol, status, added_at, updated_at) VALUES (?, ?, ?, ?, ?, 'torrent', 'downloading', ?, ?)`, item, JSON.stringify(episodes), clientID, hash, title, now(), now())

const at = (page: Page) => page.locator('video').evaluate((v: HTMLVideoElement) => v.currentTime)
const plays = async (page: Page, past: number) => expect.poll(() => at(page), { timeout: 30_000 }).toBeGreaterThan(past)

test.beforeAll(async ({ playwright, baseURL }) => {
  const url = await box.start()
  const api = await playwright.request.newContext({ baseURL, storageState: 'e2e/.auth/admin.json', extraHTTPHeaders: { 'X-Requested-With': 'marrow' } })
  const add = async (name: string, kind: string, address: string) => {
    const r = await api.post('/api/v1/download-clients', { data: { name, kind, enabled: true, priority: 1, config: { url: address, username: 'a', password: 'b' } } })
    expect(r.ok(), await r.text()).toBe(true)
    return ((await r.json()) as { id: number }).id
  }
  client = await add('Watch box', 'qbittorrent', url)
  deluge = await add('Watch deluge', 'deluge', url)
  await api.dispose()
})
test.afterAll(() => {
  sql(`DELETE FROM queue_items`)
  sql(`DELETE FROM media_items WHERE title IN ('Slow Film', 'Pack Show', 'Kept Film')`)
  sql(`DELETE FROM download_clients WHERE name LIKE 'Watch %'`)
  box.stop()
  rmSync(films, { recursive: true, force: true })
})

test('an MKV plays while it downloads, waits when it catches up, and carries on through the import', async ({ page }) => {
  test.setTimeout(120_000)
  const mkv = film('Slow.Film.2024.mkv')
  test.skip(!mkv, 'ffmpeg with VP9 is not installed')
  box.add('aa01', 'Slow.Film.2024.mkv', mkv!)
  box.arrive('aa01', 0, 0.35)
  const item = sql(`INSERT INTO media_items (media_type, title, added_at, updated_at) VALUES ('movie', 'Slow Film', ?, ?)`, now(), now())
  const id = queue(client, 'aa01', 'Slow.Film.2024.1080p', item)
  await page.goto('/activity')
  await page.getByRole('button', { name: 'Watch now: Slow Film' }).click()
  await expect(page).toHaveURL(`/watch/${id}`)
  await expect(page.getByRole('heading', { level: 1, name: 'Slow Film' })).toBeVisible()
  await plays(page, 1)
  await expect(page.getByText('repackaged for the browser, not re-encoded').first()).toBeVisible()
  await expect(page.getByText(/You can skip as far as 0:[12]\d of 1:00/).first()).toBeVisible()

  // Skip to the end of what is here: it waits, and says so.
  const edge = await page.locator('video').evaluate((v: HTMLVideoElement) => (v.currentTime = v.duration - 2) + 2)
  expect(edge).toBeGreaterThan(8)
  expect(edge).toBeLessThan(35)
  await expect(page.getByText('Waiting for more of the download to arrive.').first()).toBeVisible()
  expect(await page.locator('video').evaluate((v: HTMLVideoElement) => v.ended)).toBe(false)

  // More arrives: it moves on by itself, from the same place.
  box.arrive('aa01', 0.35, 0.8)
  await plays(page, edge + 1)
  expect(await at(page)).toBeLessThan(edge + 15)
  await expect(page.getByText('Waiting for more of the download to arrive.')).toHaveCount(0)

  // The rest arrives and it is imported while it plays.
  box.arrive('aa01', 0.8, 1)
  await expect(page.getByText('The whole video has arrived.').first()).toBeVisible()
  const file = sql(`INSERT INTO media_files (media_item_id, storage_backend_id, storage_key, size_bytes, created_at) VALUES (?, 1, ?, ?, ?)`, item, join(box.dir, 'Slow.Film.2024.mkv'), mkv!.length, now())
  sql(`UPDATE queue_items SET status = 'imported' WHERE id = ?`, id)
  await expect(page.getByText('This has finished and is now in your library.')).toBeVisible({ timeout: 25_000 })
  const before = await at(page)
  await plays(page, before + 1)
  await page.getByRole('button', { name: 'Open the library copy' }).click()
  // The library player goes on from there without asking, and then drops ?t= so that a reload does not go back.
  await expect(page).toHaveURL(new RegExp(`/play/${file}(\\?|$)`))
  await plays(page, before + 1)
  await expect(page).toHaveURL(`/play/${file}`)

  // Opened afresh, an imported download is simply the library file.
  await page.goto(`/watch/${id}`)
  await expect(page).toHaveURL(`/play/${file}`)
})

test('an MP4 with its index at the end is played as it is, and waits in the same way', async ({ page }) => {
  test.setTimeout(120_000)
  const mp4 = film('End.Film.2024.mp4')
  test.skip(!mp4, 'ffmpeg with VP9 is not installed')
  box.add('aa02', 'End.Film.2024.mp4', mp4!)
  box.arrive('aa02', 0, 0.15)
  box.arrive('aa02', 0.95, 1) // a torrent's last piece is asked for early
  const id = queue(client, 'aa02', 'End.Film.2024')
  await page.goto(`/watch/${id}`)
  await plays(page, 1)
  await expect(page.getByText('playing the file as it is').first()).toBeVisible()
  await expect(page.getByText('Waiting for more of the download to arrive.')).toBeVisible({ timeout: 30_000 })
  const edge = await at(page)
  expect(edge).toBeLessThan(20)
  box.arrive('aa02', 0.15, 1)
  await plays(page, edge + 1)
})

for (const [hash, name, extra] of [
  ['aa07', 'Web.Film.2024.webm', []],
  ['aa08', 'Front.Film.2024.mp4', ['-movflags', '+faststart']],
] as const)
  test(`${name} is repackaged while it downloads, because a browser would read to its end first`, async ({ page }) => {
    test.setTimeout(90_000)
    const data = film(name, ...extra)
    test.skip(!data, 'ffmpeg with VP9 is not installed')
    box.add(hash, name, data!)
    box.arrive(hash, 0, 0.35)
    await page.goto(`/watch/${queue(client, hash, name)}`)
    await plays(page, 1)
    await expect(page.getByText('repackaged for the browser, not re-encoded').first()).toBeVisible()
  })

test('a playback session that has ended is started again from the same place', async ({ page }) => {
  test.setTimeout(90_000)
  const mkv = film('Idle.Film.2024.mkv')
  test.skip(!mkv, 'ffmpeg with VP9 is not installed')
  box.add('aa09', 'Idle.Film.2024.mkv', mkv!)
  box.arrive('aa09', 0, 0.6)
  let session = ''
  page.on('request', (r) => {
    if (!session && r.url().endsWith('/index.m3u8')) session = r.url()
  })
  await page.goto(`/watch/${queue(client, 'aa09', 'Idle.Film.2024')}`)
  await plays(page, 1)
  await expect(page.getByText(/You can skip as far as 0:[23]\d of 1:00/).first()).toBeVisible()
  await page.locator('video').evaluate((v: HTMLVideoElement) => void (v.currentTime = 15))
  await plays(page, 16)
  // What the server answers after a restart, or once a session sat idle. The
  // new session is the old one here, so it is only refused until asked for again.
  let refused = 0
  await page.route(session, (r) => (refused++, r.fulfill({ status: 410, body: 'this playback session has ended' })))
  await page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/watch/hls'), { timeout: 30_000 })
  await page.unroute(session)
  expect(refused).toBeGreaterThan(0)
  await plays(page, 20)
  await expect(page.getByText('Playback stopped')).toHaveCount(0)
  expect(await at(page)).toBeLessThan(40)
})

test('a film begun while it downloads is carried on later, there or from the library', async ({ page }) => {
  test.setTimeout(150_000)
  const mkv = film('Kept.Film.2024.mkv', '-t', '100')
  test.skip(!mkv, 'ffmpeg with VP9 is not installed')
  box.add('aa10', 'Kept.Film.2024.mkv', mkv!)
  box.arrive('aa10', 0, 0.85)
  const item = sql(`INSERT INTO media_items (media_type, title, added_at, updated_at) VALUES ('movie', 'Kept Film', ?, ?)`, now(), now())
  const id = queue(client, 'aa10', 'Kept.Film.2024.1080p', item)
  await page.goto(`/watch/${id}`)
  await plays(page, 1)

  // The library player's keys and buttons.
  const video = page.locator('video')
  await expect(page.getByText(/You can skip as far as 1:[12]\d of 1:40/).first()).toBeVisible()
  await page.keyboard.press('9')
  await expect(page.getByText('That part has not arrived yet').first()).toBeVisible()
  expect(await at(page)).toBeLessThan(60)
  await page.keyboard.press('7')
  await plays(page, 70)
  await page.getByLabel('Speed').selectOption('0.5')
  expect(await video.evaluate((v: HTMLVideoElement) => v.playbackRate)).toBe(0.5)
  await page.getByLabel('Speed').selectOption('1')
  await page.locator('h1').click()
  const kept = page.waitForResponse((r) => r.url().endsWith(`/library/${item}/position`) && r.status() === 204)
  await page.keyboard.press('k')
  await kept
  expect(await video.evaluate((v: HTMLVideoElement) => v.paused)).toBe(true)

  // Come back while it is still downloading, with the keys switched off.
  await page.evaluate(() => localStorage.setItem('marrow.shortcuts', '0'))
  await page.goto(`/watch/${id}`)
  await expect(page.getByText(/You stopped at 1:1\d of 1:40/).first()).toBeVisible()
  await expect(video).toHaveCount(0)
  await page.getByRole('button', { name: /^Resume from 1:1\d$/ }).click()
  await plays(page, 70)
  await expect(page.getByRole('button', { name: 'Full screen' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Keyboard shortcuts' })).toHaveCount(0)
  await page.locator('h1').click()
  await page.keyboard.press('m')
  await page.keyboard.press('3')
  await page.waitForTimeout(500)
  expect(await video.evaluate((v: HTMLVideoElement) => v.muted)).toBe(false)
  expect(await at(page)).toBeGreaterThan(69)

  // Imported: the library copy knows the place, and ?t= overrides it.
  await page.goto('/')
  box.arrive('aa10', 0.85, 1)
  const file = sql(`INSERT INTO media_files (media_item_id, storage_backend_id, storage_key, size_bytes, created_at) VALUES (?, 1, ?, ?, ?)`, item, join(box.dir, 'Kept.Film.2024.mkv'), mkv!.length, now())
  sql(`UPDATE queue_items SET status = 'imported' WHERE id = ?`, id)
  await page.goto(`/watch/${id}`)
  await expect(page).toHaveURL(`/play/${file}`)
  await expect(page.getByRole('button', { name: /^Resume from 1:1\d$/ })).toBeVisible()
  await page.goto(`/play/${file}?t=40`)
  await plays(page, 40)
  expect(await at(page)).toBeLessThan(60)
  await expect(page).toHaveURL(`/play/${file}`)
})

test('a cancelled download says so instead of ending as if it were whole', async ({ page }) => {
  test.setTimeout(90_000)
  const mkv = film('Gone.Film.2024.mkv')
  test.skip(!mkv, 'ffmpeg with VP9 is not installed')
  box.add('aa03', 'Gone.Film.2024.mkv', mkv!)
  box.arrive('aa03', 0, 0.35)
  const id = queue(client, 'aa03', 'Gone.Film.2024')
  await page.goto(`/watch/${id}`)
  await plays(page, 1)
  box.cancel('aa03')
  await expect(page.getByText('Playback stopped')).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText('Watch box no longer has that download.').first()).toBeVisible()
})

test('waits for the start, and explains a client that cannot be watched early', async ({ page }) => {
  box.add('aa04', 'Later.Film.2024.mkv', Buffer.alloc(200_000, 1))
  const id = queue(client, 'aa04', 'Later.Film.2024')
  await page.goto(`/watch/${id}`)
  await expect(page.getByText('Waiting for the start of the video').first()).toBeVisible()
  await expect(page.getByText('Watch box has not created the file yet.').first()).toBeVisible()

  const other = queue(deluge, 'aa05', 'Deluge.Film.2024')
  await page.goto('/activity')
  await expect(page.getByText('Deluge.Film.2024').first()).toBeVisible()
  await expect(page.getByRole('button', { name: 'Watch now: Later.Film.2024' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Watch now: Deluge.Film.2024' })).toHaveCount(0)
  await page.goto(`/watch/${other}`)
  await expect(page.getByText('This can be watched once it has finished').first()).toBeVisible()
  await expect(page.getByText(/Watch deluge cannot say which parts/).first()).toBeVisible()

  await page.goto('/watch/999999')
  await expect(page.getByText('That download is no longer in the queue.').first()).toBeVisible()
})

test('a season pack is watched one episode at a time, from its page too', async ({ page }) => {
  const item = sql(`INSERT INTO media_items (media_type, title, added_at, updated_at) VALUES ('tv', 'Pack Show', ?, ?)`, now(), now())
  const season = sql(`INSERT INTO seasons (media_item_id, season_number) VALUES (?, 1)`, item)
  const eps = [1, 2].map((n) => sql(`INSERT INTO episodes (media_item_id, season_id, season_number, episode_number, title) VALUES (?, ?, 1, ?, ?)`, item, season, n, `Part ${n}`))
  box.add('aa11', 'Nameless.mkv', Buffer.alloc(200_000, 1))
  const id = queue(client, 'aa11', 'Pack.Show.S01', item, eps)
  await page.goto(`/library/${item}`)
  // Beside the download too, and on a phone only there: the episode rows have no room.
  await expect(page.getByRole('button', { name: 'Watch now: Pack.Show.S01' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Watch now' })).toHaveAttribute('href', `/watch/${id}`)
  if (!(await page.getByRole('button', { name: /Watch S01E02 now/ }).isVisible())) await page.getByRole('button', { name: /Season 1/ }).first().click()
  await expect(page.getByRole('button', { name: /Watch S01E02 now/ })).toBeVisible()
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(page.getByRole('button', { name: /Watch S01E02 now/ })).toBeHidden()
  await expect(page.getByRole('button', { name: 'Watch now: Pack.Show.S01' })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  await page.setViewportSize({ width: 1360, height: 860 })
  await page.getByRole('button', { name: /Watch S01E02 now/ }).click()
  await expect(page).toHaveURL(`/watch/${id}?season=1&episode=2`)
  await expect(page.getByRole('heading', { level: 1, name: 'Pack Show · S01E02 · Part 2' })).toBeVisible()
  await expect(page).toHaveTitle('Pack Show · S01E02 · Part 2 - Marrow')
  // The one file there does not say which episode it is, so it is not played as if it did.
  await expect(page.getByText('Marrow could not tell which file in this download is S01E02.').first()).toBeVisible()
  await page.getByRole('button', { name: 'Nameless.mkv' }).click()
  await expect(page.getByLabel('File, chosen by you')).toHaveValue('Nameless.mkv')
  await page.getByLabel('Episode').selectOption({ label: 'S01E01 · Part 1' })
  await expect(page).toHaveURL(`/watch/${id}?season=1&episode=1`)
  await page.goto(`/watch/${id}`)
  await page.getByRole('link', { name: 'S01E02 Part 2' }).click()
  await expect(page).toHaveURL(`/watch/${id}?season=1&episode=2`)
})
