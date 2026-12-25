// Calendar, Wanted, Home, Discover and Requests, on made-up data: a fresh
// install has none, and there is no TMDB key to fetch any with.
import { expect, test, type Page } from '@playwright/test'

const pad = (n: number) => String(n).padStart(2, '0')
const iso = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
const now = new Date()
const today = iso(now)

const airing = (n: number, more = {}) => ({ date: today, kind: 'episode', item_id: n, media_type: 'tv', title: `Show ${n}`, season: 1, episode: 2, episode_title: 'The Middle One', status: 'wanted', monitored: true, ...more })
const calendar = [airing(1), airing(2, { status: 'available' }), airing(3, { status: 'downloading' }), airing(4), airing(5), { date: today, kind: 'digital', item_id: 9, media_type: 'movie', title: 'A Film', status: 'wanted', monitored: true }]

const mockCalendar = (page: Page) => page.route('**/api/v1/calendar?*', (r) => r.fulfill({ json: calendar }))

test('the calendar has a full day list, three views and filters it remembers', async ({ page }) => {
  await mockCalendar(page)
  await page.goto('/calendar')
  // State is in the name of each entry, not only its colour.
  await expect(page.getByRole('link', { name: 'Show 2 1x02, The Middle One, In the library' })).toBeVisible()
  await page.getByRole('link', { name: 'Show 3 1x02, The Middle One, Downloading' }).focus()
  await expect(page.getByText('Downloading', { exact: true })).toHaveCount(2) // the key and the tip
  await expect(page.getByRole('link', { name: /A Film/ })).toHaveCount(0)
  await page.getByRole('button', { name: /^See all 6 on/ }).click()
  await expect(page.getByRole('dialog').getByRole('link')).toHaveCount(6)
  await page.keyboard.press('Escape')

  await page.getByRole('radio', { name: 'Films' }).click()
  await expect(page.getByRole('link', { name: /^A Film, Digital/ })).toBeVisible()
  await expect(page.getByRole('link', { name: /^Show/ })).toHaveCount(0)
  await page.getByRole('radio', { name: 'Week' }).click()
  await expect(page.locator('h2[aria-live]')).toContainText(' to ')
  await page.reload()
  await expect(page.getByRole('radio', { name: 'Films' })).toBeChecked()
  await expect(page.getByRole('radio', { name: 'Week' })).toBeChecked()
  await page.getByRole('radio', { name: 'List' }).click()
  await expect(page.getByRole('heading', { level: 3, name: /\(today\)/ })).toBeVisible()
})

test('the calendar moves with the arrow keys and jumps to a month', async ({ page }) => {
  await mockCalendar(page)
  await page.goto('/calendar')
  const title = page.locator('h2[aria-live]')
  const first = (await title.textContent()) ?? ''
  await page.locator('body').press('ArrowRight')
  await expect(title).not.toHaveText(first)
  await page.locator('body').press('ArrowLeft')
  await expect(title).toHaveText(first)
  // Not while typing.
  const box = page.getByRole('searchbox', { name: 'Search films and series' })
  await box.fill('ab')
  await box.press('ArrowLeft')
  await expect(title).toHaveText(first)
  await title.getByRole('button').click()
  await page.getByRole('button', { name: 'Next year' }).click()
  await page.getByRole('button', { name: `March ${now.getFullYear() + 1}` }).click()
  await expect(title).toHaveText(`March ${now.getFullYear() + 1}`)
})

test('wanted groups episodes, filters in the address, searches and stops in place', async ({ page }) => {
  const asked: string[] = []
  const posted: [string, unknown][] = []
  const row = (id: number, title: string, more = {}) => ({ item_id: id, media_type: 'movie', title, year: 2020, last_search_at: null, count: 1, date: '2020-01-01', episode_id: null, ...more })
  const around = { kind: 'missing', missing: 130, cutoff: 2 }
  await page.route('**/api/v1/wanted/titles?*', (r) => {
    const q = new URL(r.request().url()).searchParams
    asked.push(q.toString())
    const rows = q.get('offset') === '0' ? [row(1, 'Long Show', { media_type: 'tv', count: 3 }), ...Array.from({ length: 99 }, (_, i) => row(i + 2, `Film ${i + 2}`))] : [row(200, 'The Last Film')]
    return r.fulfill({ json: { ...around, rows, total: 103, titles: 101 } })
  })
  await page.route('**/api/v1/wanted?*', (r) =>
    r.fulfill({ json: { ...around, total: 3, titles: 1, rows: [1, 2, 3].map((n) => row(1, 'Long Show', { media_type: 'tv', episode_id: 10 + n, season_number: 2, episode_number: n, episode_title: '' })) } }),
  )
  for (const path of ['**/api/v1/library/1/episodes/12/search', '**/api/v1/wanted/unmonitor', '**/api/v1/wanted/search']) {
    await page.route(path, (r) => {
      posted.push([new URL(r.request().url()).pathname.replace('/api/v1', ''), r.request().postDataJSON()])
      return r.fulfill({ json: { grabbed: [], note: 'no matching releases were found', films: 0, episodes: 3, ...(path.endsWith('wanted/search') ? { started: 101 } : {}) } })
    })
  }
  await page.goto('/wanted')
  await page.getByRole('button', { name: 'Load more' }).click()
  await expect(page.getByRole('link', { name: 'The Last Film' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Load more' })).toHaveCount(0)

  await page.getByRole('button', { name: 'Show 3 episodes of Long Show' }).click()
  await page.getByRole('button', { name: 'Search for Long Show 2x02' }).click()
  await expect(page.getByText('no matching releases were found').first()).toBeVisible()
  // Several episodes at once are confirmed first.
  await page.getByRole('button', { name: 'Stop monitoring Long Show', exact: true }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Stop monitoring' }).click()
  await expect(page.getByText('Stopped monitoring 3 episodes').first()).toBeVisible()
  await page.getByRole('checkbox', { name: 'Select Film 2', exact: true }).check()
  await page.getByRole('button', { name: 'Search 1 selected' }).click()
  await expect.poll(() => posted).toEqual([
    ['/library/1/episodes/12/search', { upgrades: false }],
    ['/wanted/unmonitor', { kind: 'missing', item_ids: [1], episode_ids: [] }],
    ['/wanted/search', { item_ids: [2], episode_ids: [], upgrades: false }],
  ])

  await page.getByLabel('Filter by title').fill('long')
  // Straight after one another: none of the three may undo another.
  await page.getByRole('radio', { name: 'Series' }).click()
  await page.getByLabel('Sort by').selectOption('searched')
  await expect(page.getByRole('radio', { name: 'Series' })).toBeChecked()
  await expect(page.getByLabel('Filter by title')).toHaveValue('long')
  await expect(page).toHaveURL(/type=tv/)
  await expect(page).toHaveURL(/q=long/)
  await expect(page).toHaveURL(/sort=searched/)
  await expect.poll(() => asked.at(-1)).toBe('kind=missing&sort=searched&limit=100&offset=0&type=tv&q=long')
  await page.reload()
  await expect(page.getByLabel('Filter by title')).toHaveValue('long')
  await expect(page.getByRole('radio', { name: 'Series' })).toBeChecked()
})

test('home shows what is downloading and coming up, and hides both when there is nothing', async ({ page }) => {
  await page.goto('/')
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Downloading now' })).toHaveCount(0)
  await expect(page.getByRole('heading', { name: 'Coming up' })).toHaveCount(0)

  await mockCalendar(page)
  const item = (id: number, status: string, more = {}) => ({ id, media_item_id: 1, release_title: `Release ${id}`, item_title: `Title ${id}`, status, paused: false, progress: 0.25, ...more })
  await page.route('**/api/v1/queue', (r) => r.fulfill({ json: [item(1, 'imported'), item(2, 'queued'), ...[3, 4, 5, 6, 7].map((n) => item(n, 'downloading', { paused: n === 3 }))] }))
  await page.route('**/api/v1/library?sort=added', (r) =>
    r.fulfill({
      json: [
        { id: 1, media_type: 'movie', title: 'One', year: 2020, poster_url: '', status: 'wanted', monitored: true, episode_have: 0, size_bytes: 0 },
        { id: 2, media_type: 'movie', title: 'Two', year: 2020, poster_url: '', status: 'wanted', monitored: false, episode_have: 0, size_bytes: 0 },
        { id: 3, media_type: 'tv', title: 'Three', year: 2020, poster_url: '', status: 'available', monitored: true, episode_have: 12, size_bytes: 5 * 1024 ** 3 },
      ],
    }),
  )
  await page.route('**/api/v1/wanted/count', (r) => r.fulfill({ json: { titles: 1, missing: 4 } }))
  await page.reload()
  await expect(page.getByRole('list', { name: 'Your library' }).getByRole('listitem')).toHaveText(['2 films', '1 series', '12 episodes', '5.00 GB in all', '1 still wanted'])
  await expect(page.getByRole('progressbar')).toHaveCount(5)
  await expect(page.getByText('Paused · 25%').first()).toBeVisible()
  await expect(page.getByRole('link', { name: 'See all 6' })).toBeVisible()
  await expect(page.getByRole('heading', { level: 3, name: 'Today' })).toBeVisible()
})

test('discover browses lists and genres, pages, and comes back to the same place', async ({ page }) => {
  await page.route('**/api/v1/metadata/genres?*', (r) => r.fulfill({ json: [{ id: 28, name: 'Action' }] }))
  let added = false
  await page.route('**/api/v1/library', (r) => {
    added = true
    return r.fulfill({ json: { id: 6, created: true } })
  })
  await page.route('**/api/v1/metadata/search?*', (r) => r.fulfill({ json: [{ media_type: 'movie', tmdb_id: 4, title: 'Mine', year: 2020, rating: 7, poster_url: '', overview: '', library_id: 5, library_status: 'available', library_monitored: false, library_ended: false }] }))
  await page.route('**/api/v1/metadata/browse?*', (r) => {
    const q = new URL(r.request().url()).searchParams
    const p = Number(q.get('page'))
    const one = (id: number, library: number | null) => ({ media_type: 'movie', tmdb_id: id, title: `${q.get('list')}${q.get('genre') ?? ''} ${id}`, year: 2020, rating: 7.84, poster_url: '', overview: '', library_id: library, library_status: library && 'available', library_monitored: library && true, library_ended: false })
    // The last film of page 1 turns up again on page 2.
    return r.fulfill({ json: { page: p, total_pages: 2, results: (p === 1 ? [one(1, added ? 6 : null), one(4, 5), one(2, null)] : [one(2, null), one(3, null)]).filter((d) => !d.library_id || q.get('hide_known') !== '1') } })
  })
  await page.goto('/discover')
  // What is in the library is left out, unless asked for.
  await expect(page.getByRole('button', { name: /trending 1 .*7\.8/ })).toBeVisible()
  await expect(page.getByRole('link', { name: /trending 4/ })).toHaveCount(0)
  // A title added from here goes at once.
  await page.getByRole('button', { name: /trending 1 / }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Add to library' }).click()
  await expect(page.getByRole('button', { name: /trending 1 / })).toHaveCount(0)
  await expect(page.getByRole('button', { name: /trending 2/ })).toBeVisible()

  await page.getByRole('switch', { name: 'Show what I already have' }).click()
  await page.getByRole('button', { name: 'Top rated' }).click()
  await expect(page).toHaveURL(/list=top_rated/)
  await page.getByRole('button', { name: 'Load more' }).click()
  await expect(page.getByRole('button', { name: /top_rated \d/ })).toHaveCount(2)
  await expect(page.getByRole('button', { name: 'Load more' })).toHaveCount(0)
  await page.getByRole('link', { name: /top_rated 4/ }).click()
  await expect(page).toHaveURL(/\/library\/5/)
  await page.goBack()
  await expect(page.getByRole('heading', { name: 'Top rated films' })).toBeVisible()
  await expect(page.getByRole('button', { name: /top_rated 3/ })).toBeVisible()

  await page.getByLabel('Genre').selectOption({ label: 'Action' })
  await expect(page.getByRole('heading', { name: 'Action films' })).toBeVisible()
  await page.reload()
  await expect(page.getByRole('link', { name: /genre28 4/ })).toBeVisible()
  await page.getByRole('switch', { name: 'Show what I already have' }).click()
  await expect(page.getByRole('link', { name: /genre28 4/ })).toHaveCount(0)
  // A search still finds what is already here, and links to it.
  await page.getByLabel('Search for a film or series').fill('mine')
  await expect(page.getByRole('link', { name: /Mine/ })).toHaveAttribute('href', '/library/5')
  // Labelled as it is on the Films page, monitored or not.
  await expect(page.getByRole('link', { name: /Mine/ })).toContainText('AvailableUnmonitored')
  await expect(page).toHaveURL(/q=mine/)
})

test('requests filter by state, and approving all stops when nothing more can work', async ({ page }) => {
  const request = (id: number, status: string) => ({ id, user_id: 1, media_type: 'movie', tmdb_id: id, title: `Asked ${id}`, year: 2020, poster_url: '', seasons: [], status, media_item_id: null, note: '', created_at: 1, requested_by: 'Sam', library_status: null })
  await page.route('**/api/v1/requests', (r) => r.fulfill({ json: [request(1, 'pending'), request(2, 'pending'), request(3, 'pending'), request(4, 'pending'), request(5, 'denied')] }))
  const tried: string[] = []
  await page.route('**/api/v1/requests/*/approve', (r) => {
    const id = r.request().url().split('/').at(-2)!
    tried.push(id)
    if (id === '2') return r.fulfill({ status: 409, json: { error: 'excluded' } })
    if (id === '3') return r.fulfill({ status: 412, json: { error: 'no key' } })
    return r.fulfill({ json: { ok: true } })
  })
  await page.goto('/requests')
  await page.getByRole('button', { name: 'Denied (1)' }).click()
  await expect(page.getByText('Asked 5 (2020)').first()).toBeVisible()
  await expect(page.getByText('Asked 1 (2020)')).toHaveCount(0)
  await page.getByRole('button', { name: 'Needs a decision (4)' }).click()
  await page.getByRole('button', { name: 'Approve all 4' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Approve all' }).click()
  await expect(page.getByText('Stopped before the end').first()).toBeVisible()
  expect(tried).toEqual(['1', '2', '3'])
})

test('these pages fit a phone', async ({ page }) => {
  await mockCalendar(page)
  await page.setViewportSize({ width: 390, height: 800 })
  for (const path of ['/', '/calendar', '/wanted', '/discover', '/requests']) {
    await page.goto(path)
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    expect(await page.locator('#main').evaluate((el) => el.scrollWidth - el.clientWidth), path).toBeLessThanOrEqual(0)
  }
  // No room for a grid: the calendar is a list.
  await page.goto('/calendar')
  await expect(page.getByRole('heading', { level: 3, name: /\(today\)/ })).toBeVisible()
})
