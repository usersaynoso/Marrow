import { expect, test, type Page } from '@playwright/test'

// A title's own page, with the server's answers made up so that every state
// can be shown at once. Dates are counted from today.

const day = (n: number) => {
  const d = new Date()
  d.setDate(d.getDate() + n)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}
const episode = (id: number, season: number, number: number, status: string, air: string, monitored = true) => ({ id, season_number: season, episode_number: number, dvd_season: null, dvd_episode: null, absolute_number: null, title: `Episode ${id}`, overview: `What happens in ${id}.`, air_date: air, runtime_seconds: 2700, monitored, status })
const file = (id: number, ep: number | null, key: string) => ({ id, episode_id: ep, storage_key: key, size_bytes: 1024 ** 3, container: 'mkv', codec: 'h264', audio_codec: 'aac', resolution: 1080, source: 'webdl', release_group: 'GRP', release_title: `Release.${id}`, duration_seconds: 0, grabbed: true, created_at: 1700000000 })
const item = { id: 1, media_type: 'tv', tmdb_id: 11, tvdb_id: 22, imdb_id: 'tt0033', title: 'A Series', original_title: 'Une série', original_language: 'fr', year: 2020, poster_url: '', backdrop_url: '', overview: '', status: 'partial', monitored: true, preset_id: null, runtime_seconds: 2700, release_date: '2020-01-01', series_status: 'continuing', root_path: '/tv', folder: 'A Series (2020)', monitor_mode: 'all', ordering_type: 'aired', specials_enabled: false, season_packs_first: false, genres: ['Drama', 'Crime', 'Mystery', 'War'], aliases: [], last_search_at: Math.floor(Date.now() / 1000) - 7300 }
const series = () => ({
  item: { ...item },
  seasons: [
    { id: 1, season_number: 1, title: 'Season 1', monitored: true, episodes: [episode(101, 1, 1, 'available', '2020-01-01'), episode(102, 1, 2, 'available', '2020-01-08', false)] },
    { id: 2, season_number: 2, title: 'Season 2', monitored: true, episodes: [episode(201, 2, 1, 'available', day(-21)), episode(202, 2, 2, 'wanted', day(-14)), episode(203, 2, 3, 'wanted', day(-7)), episode(204, 2, 4, 'unreleased', day(7))] },
  ],
  // One file holds both episodes of the first season.
  files: [file(1, 101, '/tv/A Series (2020)/Season 01/one.mkv'), file(2, 102, '/tv/A Series (2020)/Season 01/one.mkv'), file(3, 201, '/tv/A Series (2020)/Season 02/two.mkv')],
  history: Array.from({ length: 8 }, (_, i) => ({ id: i, event: 'grabbed', release_title: `Old.${i}`, size_bytes: 1, score: 0, details: '{}', created_at: 1700000000 })),
})

async function serve(page: Page, detail: object, downloads: object[] = [], neighbours: object = { previous: null, next: null }) {
  await page.route('**/api/v1/library/1', (r) => (r.request().method() === 'PATCH' ? r.fallback() : r.fulfill({ json: detail })))
  await page.route('**/api/v1/library/1/links', (r) => r.fulfill({ json: [] }))
  await page.route('**/api/v1/library/1/downloads', (r) => r.fulfill({ json: downloads }))
  await page.route('**/api/v1/library/1/neighbours', (r) => r.fulfill({ json: neighbours }))
}
/** Opens the title. Software-drawn glass can make a first load slow, so only that is given longer. */
async function open(page: Page) {
  await page.goto('/library/1')
  await expect(page.getByRole('heading', { level: 1, name: 'A Series' })).toBeVisible({ timeout: 20_000 })
}
const row = (page: Page, title: string) => page.getByRole('listitem').filter({ has: page.getByRole('button', { name: title }) })

test('a series page shows its facts, its downloads and its episodes', async ({ page }) => {
  const queue = [
    { id: 5, episode_ids: [202], release_title: 'A.Series.S02E02', size_bytes: 1024 ** 3, status: 'downloading', paused: false, progress: 0.427, reason: '' },
    { id: 6, episode_ids: [102], release_title: 'A.Series.S01E02', size_bytes: 1024 ** 3, status: 'quarantined', paused: false, progress: 1, reason: 'Probably a sample.' },
    { id: 7, episode_ids: [203], release_title: 'A.Series.S02E03', size_bytes: 1024 ** 3, status: 'failed', paused: false, progress: 0.5, reason: 'Nobody to download from.', updated_at: Math.floor(Date.now() / 1000) - 7300 },
  ]
  await serve(page, series(), queue)
  await page.route('**/api/v1/events', (r) => r.fulfill({ contentType: 'text/event-stream', body: `event: queue\ndata: ${JSON.stringify({ op: 'progress', id: 5, item: 1, speed: 5 * 1024 ** 2, eta: 720 })}\n\n` }))
  await open(page)

  // The header.
  await expect(page.getByText('Original title: Une série').first()).toBeVisible()
  await expect(page.getByText('French').first()).toBeVisible()
  await expect(page.getByText(/Drama · Crime · Mystery · War/).first()).toBeVisible()
  await expect(page.getByText(/^S02E04, the /).first()).toBeVisible()
  await expect(page.getByText(/^S02E03, the /).first()).toBeVisible()
  await expect(page.getByText('/tv/A Series (2020)', { exact: true }).first()).toBeVisible()
  await expect(page.getByText('2h ago', { exact: true }).first()).toBeVisible()
  await expect(page.getByText('2.00 GB', { exact: true }).first()).toBeVisible() // the shared file is counted once
  for (const [name, url] of [['TMDB', 'https://www.themoviedb.org/tv/11'], ['IMDb', 'https://www.imdb.com/title/tt0033/'], ['TVDB', 'https://www.thetvdb.com/dereferrer/series/22']]) {
    const link = page.getByRole('link', { name })
    await expect(link).toHaveAttribute('href', url)
    await expect(link).toHaveAttribute('target', '_blank')
    await expect(link).toHaveAttribute('rel', 'noreferrer noopener')
  }

  // The downloads, with the speed from the event stream.
  await expect(page.getByRole('progressbar', { name: 'A.Series.S02E02 progress' })).toHaveAttribute('aria-valuenow', '42')
  await expect(page.getByText('42% · 5.00 MB/s · 12m left · 1.00 GB').first()).toBeVisible()
  await expect(page.getByText('Probably a sample.').first()).toBeVisible()
  await expect(page.getByRole('link', { name: 'Open Activity' })).toBeVisible()
  await expect(row(page, 'Episode 202').getByText('Downloading 42%')).toBeVisible()
  // One that failed says so, and leaves its episode wanted.
  await expect(page.getByText('Failed', { exact: true }).first()).toBeVisible()
  await expect(page.getByText('Nobody to download from.').first()).toBeVisible()
  await expect(page.getByText('1.00 GB · 2h ago').first()).toBeVisible()
  await expect(row(page, 'Episode 203').getByText('Wanted')).toBeVisible()

  // Only the episode that is neither here nor on its way is searched for.
  const asked = page.waitForRequest((r) => r.url().endsWith('/library/1/search'))
  await page.route('**/api/v1/library/1/search', (r) => r.fulfill({ status: 202, json: { started: true } }))
  await page.getByRole('button', { name: 'Search for 1 missing episode' }).click()
  expect((await asked).postDataJSON()).toEqual({ upgrades: false })

  // Seasons.
  await expect(page.getByRole('button', { name: /Season 2 1 of 3 · 1.00 GB · 1 still to air/ })).toHaveAttribute('aria-expanded', 'true')
  await expect(page.getByRole('button', { name: /Season 1 2 of 2 · 1.00 GB · 1 monitored/ })).toHaveAttribute('aria-expanded', 'false')
  await expect(page.getByRole('button', { name: 'Stop monitoring this season' })).toHaveCount(1)
  const rest = page.waitForRequest((r) => r.url().endsWith('/seasons/1'))
  await page.route('**/api/v1/library/1/seasons/1', (r) => r.fulfill({ json: {} }))
  await page.getByRole('button', { name: 'Some episodes are monitored. Monitor the whole season' }).click()
  expect((await rest).postDataJSON()).toEqual({ monitored: true })
  await page.getByRole('button', { name: 'Expand all' }).click()
  await expect(row(page, 'Episode 101')).toBeVisible()
  await page.getByRole('button', { name: 'Collapse all' }).click()
  await expect(row(page, 'Episode 201')).toHaveCount(0)

  // An episode opens to its story and its file.
  await page.getByRole('button', { name: /^Season 2/ }).click()
  const first = page.getByRole('button', { name: 'Episode 201' })
  await first.click()
  await expect(first).toHaveAttribute('aria-expanded', 'true')
  await expect(page.getByText('What happens in 201.').first()).toBeVisible()
  await expect(page.getByText('/tv/A Series (2020)/Season 02/two.mkv').first()).toBeVisible()
  await expect(page.getByText('1080p WEB-DL · h264 · aac · GRP · 1.00 GB').first()).toBeVisible()
  await expect(page.getByText(/From Release.3 · Added the \d+\w+ of November 2023/).first()).toBeVisible()

  // A long history waits to be asked for.
  await expect(page.getByRole('columnheader', { name: 'Event' })).toHaveCount(0)
  await page.route('**/api/v1/history?*', (r) => r.fulfill({ json: [{ id: 1, media_item_id: 1, event: 'grabbed', release_title: 'Old.One', size_bytes: 1, score: 0, details: null, created_at: 1700000000, item_title: null }] }))
  await page.getByRole('button', { name: 'Show 8 events' }).click()
  await expect(page.getByText('Old.One').first()).toBeVisible()
})

test('a title page answers to E, M and R, but not while typing', async ({ page }) => {
  const detail = series()
  await serve(page, detail)
  const asked: string[] = []
  await page.route('**/api/v1/library/1', (r) => {
    if (r.request().method() !== 'PATCH') return r.fallback()
    asked.push('patch')
    Object.assign(detail.item, r.request().postDataJSON())
    return r.fulfill({ json: detail })
  })
  await page.route('**/api/v1/library/1/refresh', (r) => (asked.push('refresh'), r.fulfill({ json: detail })))
  await open(page)
  await expect(page.getByRole('heading', { level: 1, name: 'A Series' })).toBeVisible()

  await page.keyboard.press('m')
  await expect(page.getByText('Marrow is not looking for this.').first()).toBeVisible()
  // The notice can take it back.
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect(page.getByText('Marrow is not looking for this.')).toHaveCount(0)
  expect(asked.splice(0)).toEqual(['patch', 'patch'])
  expect(detail.item.monitored).toBe(true)
  await page.keyboard.press('r')
  await expect(page.getByText('Metadata refreshed').first()).toBeVisible()
  expect(asked).toEqual(['refresh'])

  // Typing, a held modifier and an open window all come first.
  await page.getByRole('searchbox', { name: 'Search films and series' }).pressSequentially('mre')
  await page.getByRole('searchbox', { name: 'Search films and series' }).blur()
  await page.keyboard.press('Shift+M')
  await page.keyboard.press('e')
  const drawer = page.getByRole('dialog', { name: 'Edit A Series' })
  await expect(drawer).toBeVisible()
  await page.keyboard.press('m')
  await page.keyboard.press('Escape')
  await expect(drawer).toHaveCount(0)
  expect(asked).toEqual(['refresh'])
})

test('keyboard shortcuts can be switched off in Settings', async ({ page }) => {
  await serve(page, series())
  await open(page)
  const edit = page.getByRole('button', { name: 'Edit', exact: true })
  await expect(edit).toHaveAttribute('title', 'Edit (E)')
  await expect(edit).toHaveAttribute('aria-keyshortcuts', 'e')
  await page.getByRole('link', { name: 'Turn them off in Settings' }).click()
  const toggle = page.getByRole('switch', { name: /Keyboard shortcuts/ })
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')

  // Kept after a reload, with no mention of the keys and nothing listening.
  await open(page)
  await expect(page.getByText('Keyboard shortcuts are off.').first()).toBeVisible()
  await expect(edit).toHaveAttribute('title', 'Edit')
  await expect(edit).not.toHaveAttribute('aria-keyshortcuts')
  await page.keyboard.press('e')
  await page.waitForTimeout(300)
  await expect(page.getByRole('dialog')).toHaveCount(0)

  await page.getByRole('link', { name: 'Turn them on in Settings' }).click()
  await toggle.click()
  await open(page)
  await expect(edit).toBeVisible()
  await page.keyboard.press('e')
  await expect(page.getByRole('dialog', { name: 'Edit A Series' })).toBeVisible()
})

test('arrows step to the titles either side, and each opens afresh', async ({ page }) => {
  await serve(page, series(), [], { previous: null, next: { id: 2, title: 'B Series' } })
  const other = series()
  Object.assign(other.item, { id: 2, title: 'B Series' })
  await page.route('**/api/v1/library/2', (r) => r.fulfill({ json: other }))
  await page.route('**/api/v1/library/2/links', (r) => r.fulfill({ json: [] }))
  await page.route('**/api/v1/library/2/downloads', (r) => r.fulfill({ json: [] }))
  await page.route('**/api/v1/library/2/neighbours', (r) => r.fulfill({ json: { previous: { id: 1, title: 'A Series' }, next: null } }))
  await open(page)
  await page.getByRole('button', { name: 'Collapse all' }).or(page.getByRole('button', { name: 'Expand all' })).click()
  await expect(page.getByRole('button', { name: 'Collapse all' })).toBeVisible()
  await expect(page.getByRole('link', { name: /^Previous series/ })).toHaveCount(0)
  await page.getByRole('link', { name: 'Next series: B Series' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'B Series' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Expand all' })).toBeVisible()
  await page.getByRole('link', { name: 'Previous series: A Series' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'A Series' })).toBeVisible()
})
