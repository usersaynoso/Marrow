import { expect, test, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { watch } from './shared'

// Real playback of real files: a film in an MKV, which has to be repackaged,
// and three episodes in WebM, which play as they are. Both use VP9 and Opus,
// because the test browser has no H.264.

const film = 9001
const show = 9002
const episode = (n: number) => 9100 + n // the third is season 2, episode 1
const length = 100
let dir = ''

const hasFFmpeg = (() => {
  try {
    execFileSync('ffmpeg', ['-version'], { stdio: 'ignore' })
    return true
  } catch {
    return false
  }
})()

test.skip(!hasFFmpeg, 'ffmpeg is not installed')
test.describe.configure({ mode: 'serial' })

async function sql(run: (db: import('node:sqlite').DatabaseSync) => void) {
  const { DatabaseSync } = await import('node:sqlite')
  const db = new DatabaseSync(join(readFileSync('e2e/.auth/data-dir', 'utf8'), 'marrow.db'))
  try {
    db.exec('PRAGMA busy_timeout = 5000')
    run(db)
  } finally {
    db.close()
  }
}

test.beforeAll(async () => {
  test.setTimeout(120_000)
  dir = mkdtempSync(join(tmpdir(), 'marrow-e2e-media-'))
  mkdirSync(dir, { recursive: true })
  const one = join(dir, 'one.webm')
  // The test picture counts the seconds, and has a keyframe every 7.3 of them.
  execFileSync('ffmpeg', ['-v', 'error', '-f', 'lavfi', '-i', 'testsrc=size=160x90:rate=10', '-f', 'lavfi', '-i', 'sine=frequency=300', '-t', String(length), '-c:v', 'libvpx-vp9', '-pix_fmt', 'yuv420p', '-deadline', 'realtime', '-cpu-used', '8', '-b:v', '60k', '-g', '73', '-c:a', 'libopus', one])
  for (const f of ['two.webm', 'three.webm', 'film.mkv']) execFileSync('ffmpeg', ['-v', 'error', '-i', one, '-c', 'copy', join(dir, f)])
  writeFileSync(join(dir, 'film.en.srt'), Array.from({ length: 20 }, (_, i) => `${i + 1}\n00:00:${String(i * 3).padStart(2, '0')},000 --> 00:00:${String(i * 3 + 2).padStart(2, '0')},000\nLine ${i + 1}\n`).join('\n'))
  await sql((db) => {
    db.exec(`
      INSERT INTO media_items (id, media_type, title, year, status, root_path, storage_backend_id, added_at, updated_at) VALUES (${film}, 'movie', 'Test Film', 2020, 'available', '${dir}', 1, 1, 1), (${show}, 'tv', 'Test Show', 2020, 'available', '${dir}', 1, 1, 1);
      INSERT INTO seasons (id, media_item_id, season_number) VALUES (9001, ${show}, 1), (9002, ${show}, 2);
      INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, title, status) VALUES (9001, ${show}, 9001, 1, 1, 'First', 'available'), (9002, ${show}, 9001, 1, 2, 'Second', 'available'), (9003, ${show}, 9002, 2, 1, 'Third', 'available'), (9004, ${show}, 9002, 2, 2, 'No file', 'wanted');
      INSERT INTO media_files (id, media_item_id, episode_id, storage_backend_id, storage_key, size_bytes, container, created_at) VALUES
        (${film}, ${film}, NULL, 1, '${dir}/film.mkv', 1000000, 'matroska', 1), (${episode(1)}, ${show}, 9001, 1, '${dir}/one.webm', 1000000, 'webm', 1),
        (${episode(2)}, ${show}, 9002, 1, '${dir}/two.webm', 1000000, 'webm', 1), (${episode(3)}, ${show}, 9003, 1, '${dir}/three.webm', 1000000, 'webm', 1);
      INSERT INTO subtitle_tracks (id, media_file_id, language, format, origin, storage_key, created_at) VALUES (9001, ${film}, 'en', 'srt', 'sidecar', '${dir}/film.en.srt', 1);`)
  })
})

test.afterAll(async () => {
  if (!dir) return
  await sql((db) => db.exec(`PRAGMA foreign_keys = 1; DELETE FROM media_items WHERE id IN (${film}, ${show})`))
  rmSync(dir, { recursive: true, force: true })
})

const now = (page: Page) => page.locator('video').evaluate((v: HTMLVideoElement) => v.currentTime)
const paused = (page: Page) => page.locator('video').evaluate((v: HTMLVideoElement) => v.paused)
const setPosition = (page: Page, file: number, position: number) => page.request.put(`/api/v1/files/${file}/position`, { data: { position, duration: length }, headers: { 'X-Requested-With': 'marrow' } })
const forget = (page: Page, item: number) => page.request.delete(`/api/v1/library/${item}/position`, { headers: { 'X-Requested-With': 'marrow' } })
const playing = async (page: Page, from: number, to = from + 15) => {
  await expect.poll(() => now(page), { timeout: 20_000 }).toBeGreaterThan(from)
  expect(await now(page)).toBeLessThan(to)
}
/** The red channel of the frame on show. */
const picture = (page: Page) =>
  page.locator('video').evaluate((v: HTMLVideoElement) => {
    const c = document.createElement('canvas')
    c.width = 160
    c.height = 90
    const g = c.getContext('2d')!
    g.drawImage(v, 0, 0, 160, 90)
    return [...g.getImageData(0, 0, 160, 90).data].filter((_, i) => i % 4 === 0).join()
  })

test('a repackaging begun part-way shows the right picture at the right time', async ({ page }) => {
  const at = async (file: number) => {
    await page.goto('/')
    await setPosition(page, file, 65)
    await page.goto(`/play/${file}?resume=1`)
    await playing(page, 65)
    await page.locator('video').evaluate(
      (v: HTMLVideoElement) =>
        new Promise<void>((done) => {
          v.pause()
          v.addEventListener('seeked', () => requestAnimationFrame(() => requestAnimationFrame(() => done())), { once: true })
          v.currentTime = 80.55
        }),
    )
    return picture(page)
  }
  // The same film as it is, and repackaged from part-way: the same frame at the same time.
  const begun = page.waitForResponse((r) => r.url().endsWith(`/files/${film}/hls`))
  const repackaged = await at(film)
  const { start } = (await (await begun).json()) as { start: number }
  expect(start).toBeGreaterThan(50)
  expect(start).toBeLessThanOrEqual(65)
  const direct = await at(episode(1))
  const a = repackaged.split(',').map(Number)
  const b = direct.split(',').map(Number)
  expect(new Set(a).size).toBeGreaterThan(5) // it is a picture, not a black screen
  const off = a.reduce((n, v, i) => n + (Math.abs(v - b[i]) > 40 ? 1 : 0), 0)
  expect(off).toBeLessThan(a.length * 0.002)
  await page.goto('/')
  for (const id of [film, show]) await forget(page, id)
})

test('a repackaged film resumes where it was left, and can go back before that', async ({ page }) => {
  const problems = watch(page)
  await page.goto(`/play/${film}`)
  // Nothing is saved yet, so it simply plays.
  await playing(page, 0.5)
  await page.keyboard.press('7')
  await playing(page, 70, 90)
  const paused7 = page.waitForResponse((r) => r.url().endsWith(`/files/${film}/position`) && r.status() === 204)
  await page.keyboard.press('k')
  await paused7
  const at = await now(page)

  // Leave, and come back by way of Home.
  await page.goto('/')
  const resume = page.getByRole('link', { name: /^Resume Test Film from 1:1\d$/ })
  await expect(resume).toBeVisible()
  await page.goto(`/play/${film}`)
  await expect(page.getByText(/You stopped at 1:1\d of 1:40\./).first()).toBeVisible()
  await expect(page.locator('video')).toHaveCount(0)
  await page.getByRole('button', { name: /^Resume from 1:1\d$/ }).click()
  await playing(page, at - 1)
  await page.keyboard.press('k')
  await page.keyboard.press('3')
  await expect.poll(() => now(page), { timeout: 20_000 }).toBeCloseTo(30, 0)

  // From Home it goes straight on, with no question.
  await page.goto('/') // leaving the player saves its place, so leave before changing it
  await setPosition(page, film, 65)
  await page.reload()
  await page.getByRole('link', { name: /^Resume Test Film from 1:05$/ }).click()
  await playing(page, 65)
  // Starting again starts at the beginning.
  await page.goto(`/play/${film}`)
  await page.getByRole('button', { name: 'Start again' }).click()
  await playing(page, 0.5)
  expect(problems).toEqual([])
})

test('one episode leads to the next, across seasons', async ({ page }) => {
  const problems = watch(page)
  await page.goto(`/play/${episode(2)}`)
  await playing(page, 0.3)
  await expect(page.getByRole('button', { name: 'Previous episode' })).toBeVisible()
  const toEnd = () => page.locator('video').evaluate((v: HTMLVideoElement) => void (v.currentTime = v.duration - 0.5))
  await toEnd()
  const card = page.getByRole('group', { name: 'Next episode' })
  await expect(card.getByText('Next: S02E01 Third')).toBeVisible()
  await card.getByRole('button', { name: 'Cancel' }).click()
  await expect(card).toHaveCount(0)
  expect(page.url()).toContain(`/play/${episode(2)}`)
  await toEnd()
  await page.locator('video').evaluate((v: HTMLVideoElement) => v.play())
  await expect(card.getByText(/Playing in \d+ seconds?/)).toBeVisible()
  // Left alone, it moves on by itself.
  await expect(page).toHaveURL(new RegExp(`/play/${episode(3)}$`), { timeout: 15_000 })
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Test Show · S02E01 · Third')
  await playing(page, 0.3)
  // That was the last one with a file.
  await expect(page.getByRole('button', { name: 'Next episode' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Previous episode' }).click()
  await expect(page).toHaveURL(new RegExp(`/play/${episode(2)}$`))

  // Finishing it marked it, and only it.
  await page.goto(`/library/${show}`)
  await page.getByRole('button', { name: /Season 1/ }).first().click()
  await expect(page.getByRole('button', { name: 'Watched. Mark S01E02 as not watched' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Mark S01E01 as watched' })).toBeVisible()
  // By hand, a whole season, with or without files.
  await page.getByRole('button', { name: 'Mark season 2 as watched' }).click()
  await expect(page.getByRole('button', { name: /^Watched\. Mark S02E0\d as not watched$/ })).toHaveCount(2)
  await page.getByRole('button', { name: 'Mark season 2 as not watched' }).click()
  await expect(page.getByRole('button', { name: /^Watched\. Mark S02E0\d as not watched$/ })).toHaveCount(0)
  expect(problems).toEqual([])
})

test('keys work the player once each, wherever the focus is', async ({ page }) => {
  await page.goto(`/play/${episode(1)}`)
  await playing(page, 0.3)
  const video = page.locator('video')
  await page.keyboard.press(' ')
  await expect.poll(() => paused(page)).toBe(true)
  // On the video itself the browser takes the space bar; it must not count twice.
  await video.focus()
  await page.keyboard.press(' ')
  await expect.poll(() => paused(page)).toBe(false)
  await page.keyboard.press('k')
  await expect.poll(() => paused(page)).toBe(true)
  await page.waitForTimeout(300)
  expect(await paused(page)).toBe(true)
  await video.evaluate((v: HTMLVideoElement) => v.blur())
  await page.keyboard.press('5')
  await expect.poll(() => now(page)).toBeCloseTo(length / 2, 0)
  await page.keyboard.press('ArrowRight')
  await expect.poll(() => now(page)).toBeCloseTo(length / 2 + 10, 0)
  await page.keyboard.press('j')
  await expect.poll(() => now(page)).toBeCloseTo(length / 2, 0)
  await page.keyboard.press('m')
  expect(await video.evaluate((v: HTMLVideoElement) => v.muted)).toBe(true)
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('>')
  await expect(page.getByLabel('Speed')).toHaveValue('1.25')
  // A chooser with the focus keeps its own keys.
  await page.getByLabel('Speed').focus()
  await page.keyboard.press('k')
  expect(await paused(page)).toBe(true)
  // A button is pressed by the space bar, and the video is left alone.
  await page.getByRole('button', { name: 'Keyboard shortcuts' }).focus()
  await page.keyboard.press(' ')
  await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toBeVisible()
  await page.keyboard.press('Escape')
  expect(await paused(page)).toBe(true)

  // Volume and speed carry over, and full screen lasts into the next episode.
  await page.keyboard.press('f')
  await expect.poll(() => page.evaluate(() => !!document.fullscreenElement)).toBe(true)
  await page.keyboard.press('n')
  await expect(page).toHaveURL(new RegExp(`/play/${episode(2)}$`))
  await playing(page, 0.3)
  expect(await video.evaluate((v: HTMLVideoElement) => [v.volume, v.playbackRate, v.muted])).toEqual([0.95, 1.25, false])
  expect(await page.evaluate(() => !!document.fullscreenElement)).toBe(true)
  await page.keyboard.press('f')
  await expect.poll(() => page.evaluate(() => !!document.fullscreenElement)).toBe(false)
})

test('subtitles are remembered and can be moved', async ({ page }) => {
  const showing = () => page.locator('video').evaluate((v: HTMLVideoElement) => [...v.querySelectorAll('track')].filter((t) => t.track.mode === 'showing').map((t) => ({ label: t.label, first: t.track.cues?.[0]?.startTime ?? null }))[0])
  await forget(page, film)
  await page.goto(`/play/${film}`)
  await playing(page, 0.3)
  expect(await showing()).toBeUndefined()
  await page.keyboard.press('c')
  await expect(page.getByText('Subtitles: English').first()).toBeVisible()
  await expect.poll(async () => (await showing())?.first).toBe(0)
  const saved = page.waitForResponse((r) => r.url().endsWith('/subtitles/9001') && r.request().method() === 'PATCH')
  await page.getByRole('button', { name: 'Show subtitles 0.5 seconds later' }).click()
  await page.getByRole('button', { name: 'Show subtitles 0.5 seconds later' }).click()
  await expect(page.getByText('Subtitles 1 s later').first()).toBeVisible()
  expect((await showing())?.first).toBe(1)
  expect((await saved).status()).toBe(204)
  // On by themselves next time, moved as they were left.
  await page.reload()
  await playing(page, 0.3)
  await expect.poll(async () => (await showing())?.first).toBe(1)
  await expect(page.getByText('Subtitles 1 s later').first()).toBeVisible()
  await page.keyboard.press('c')
  await page.reload()
  await playing(page, 0.3)
  expect(await showing()).toBeUndefined()

  await page.getByRole('button', { name: /^Details/ }).click()
  await expect(page.getByText('Repackaged for the browser, not re-encoded').first()).toBeVisible()
  await expect(page.getByText('160×90 · VP9').first()).toBeVisible()
})

test('a title can be marked or forgotten from Home and from its page', async ({ page }) => {
  await setPosition(page, film, 65)
  await setPosition(page, episode(1), 70)
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Continue watching' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Resume Test Show S01E01 from 1:10' })).toBeVisible()
  await page.getByRole('button', { name: 'Forget where I was in Test Show' }).click()
  await expect(page.getByRole('link', { name: /Resume Test Show/ })).toHaveCount(0)
  await page.getByRole('button', { name: 'Mark Test Film as watched' }).click()
  await expect(page.getByRole('heading', { name: 'Continue watching' })).toHaveCount(0)
  await page.goto(`/library/${film}`)
  await expect(page.getByRole('button', { name: 'Watched', exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'File, subtitles and download' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Mark as not watched' }).click()
  await expect(page.getByRole('dialog').getByText('You have not watched this')).toBeVisible()
})
