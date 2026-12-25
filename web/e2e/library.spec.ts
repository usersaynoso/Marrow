import { expect, test, type Page } from '@playwright/test'

import { watch } from './shared'

// Adding a title for real needs a TMDB key, so the library's answers are made
// up here. The list the server really sends is covered by the Go tests.
type Row = ReturnType<typeof row>
const row = (id: number, title: string, more: object = {}) => ({
  id, media_type: 'movie', tmdb_id: id, title, year: 2000 + id, poster_url: '', status: 'available', monitored: true, preset_id: 1, runtime_seconds: 6000, release_date: `${2000 + id}-01-01`, series_status: '',
  added_at: 1_700_000_000 + id, episode_count: 0, episode_have: 0, episode_missing: 0, size_bytes: 0, root_path: '/films', storage_backend_id: 1, genres: ['Drama'], ...more,
})

async function seed(page: Page, type: string, rows: Row[]) {
  const patched: unknown[] = []
  await page.route(`**/api/v1/library?type=${type}`, (r) => r.fulfill({ json: rows }))
  await page.route(/\/api\/v1\/library\/\d+$/, async (r) => {
    const found = rows.find((x) => r.request().url().endsWith(`/${x.id}`))!
    if (r.request().method() === 'PATCH') {
      patched.push([found.id, r.request().postDataJSON()])
      if (found.title === 'Refused') return r.fulfill({ status: 409, json: { error: 'Not today' } })
      Object.assign(found, r.request().postDataJSON())
    }
    return r.fulfill({ json: { item: { ...found, overview: '', backdrop_url: '', aliases: [] }, seasons: [], files: [], history: [] } })
  })
  // What a title's own page asks for besides the title itself.
  await page.route(/\/api\/v1\/library\/\d+\/(downloads|neighbours|watched|links)$/, (r) => {
    const what = r.request().url().split('/').pop()
    return r.fulfill({ json: what === 'neighbours' ? { previous: null, next: null } : what === 'watched' ? { watched: [], positions: [] } : [] })
  })
  return patched
}

const films = () => [
  row(1, 'Amélie', { size_bytes: 3e9 }),
  row(2, 'Brazil', { status: 'wanted', monitored: false, genres: ['Comedy'] }),
  row(3, 'Casino', { status: 'wanted', size_bytes: 9e9 }),
  row(4, 'Dune', { monitored: false, size_bytes: 1e9 }),
]
const titles = (page: Page) => page.locator('tbody tr td a')

test('unmonitored films can be picked out, together with a status, and the view survives a visit to a title', async ({ page }) => {
  const problems = watch(page)
  await seed(page, 'movie', films())
  await page.goto('/movies')
  await page.getByRole('button', { name: 'Table', exact: true }).click()
  await expect(titles(page)).toHaveText(['Amélie', 'Brazil', 'Casino', 'Dune'])

  // Brazil is out and not here, but nobody asked for it: that is not wanted.
  await expect(page.getByRole('row', { name: /Brazil/ }).getByRole('cell', { name: 'Unmonitored', exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Wanted 1' }).click()
  await expect(titles(page)).toHaveText(['Casino'])
  await expect(page.getByRole('button', { name: 'Unmonitored 0' })).toBeDisabled()
  await page.getByRole('button', { name: 'All 4' }).click()

  await page.getByRole('button', { name: 'Unmonitored 2' }).click()
  await expect(titles(page)).toHaveText(['Brazil', 'Dune'])
  await expect(page.getByText('Showing 2 of 4 films').first()).toBeVisible()
  // The other filters now count what choosing them would show.
  await expect(page.getByRole('button', { name: 'Wanted 0' })).toBeDisabled()
  await page.getByRole('button', { name: 'Missing, unmonitored 1' }).click()
  await expect(titles(page)).toHaveText(['Brazil'])
  await page.getByRole('button', { name: 'All 2' }).click()
  await page.getByLabel('Sort by').selectOption('size')
  await expect(titles(page)).toHaveText(['Dune', 'Brazil'])
  await page.getByRole('button', { name: /^Order: largest first/ }).click()
  await expect(titles(page)).toHaveText(['Brazil', 'Dune'])

  // Text typed just before leaving counts too.
  await page.getByLabel('Filter films').fill('un')
  await titles(page).filter({ hasText: 'Dune' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Dune' })).toBeVisible()
  await page.goBack()
  await expect(titles(page)).toHaveText(['Dune'])
  await expect(page.getByRole('button', { name: 'Unmonitored 1' })).toHaveAttribute('aria-pressed', 'true')
  await expect(page).toHaveURL(/q=un&monitored=no&sort=size&dir=asc/)

  // The side menu's link starts afresh, but keeps the sort and the layout.
  await page.getByRole('link', { name: 'Films' }).click()
  await expect(titles(page)).toHaveText(['Brazil', 'Dune', 'Amélie', 'Casino'])
  await expect(page.getByLabel('Filter films')).toHaveValue('')
  await page.goto('/movies')
  await expect(page.getByLabel('Sort by')).toHaveValue('size')
  await expect(titles(page).first()).toHaveText('Brazil')
  expect(problems).toEqual([])
})

test('the filter drawer, an empty result, and the keyboard', async ({ page }) => {
  await seed(page, 'movie', films())
  // Nonsense in the address is ignored.
  await page.goto('/movies?status=nope&monitored=maybe&sort=colour&dir=up')
  await expect(page.getByRole('button', { name: 'All 4' })).toHaveAttribute('aria-pressed', 'true')

  await page.getByRole('button', { name: 'Filters', exact: true }).click()
  const drawer = page.getByRole('dialog')
  // One preset and one folder: there is nothing to choose between.
  await expect(drawer.getByRole('combobox')).toHaveCount(1)
  await drawer.getByLabel('Genre').selectOption('Comedy')
  await drawer.getByRole('button', { name: 'Show 1 film' }).click()
  await expect(page.getByRole('link', { name: 'Brazil' })).toBeVisible()
  await page.getByRole('button', { name: 'Remove filter: Comedy' }).click()
  await expect(page.getByText(/^Showing/)).toHaveCount(0)

  await page.keyboard.press('/')
  await expect(page.getByLabel('Filter films')).toBeFocused()
  await page.keyboard.type('amelie')
  await expect(page.getByRole('link', { name: 'Amélie' })).toBeVisible()
  await expect(page.getByText('Showing 1 of 4 films').first()).toBeVisible()
  await page.keyboard.type('/')
  await expect(page.getByText('Nothing matches').first()).toBeVisible()
  await page.getByRole('button', { name: 'Clear filters' }).click()
  await expect(page.getByLabel('Filter films')).toHaveValue('')
  await expect(page.getByRole('link', { name: 'Dune' })).toBeVisible()
})

test('monitoring is switched from a poster and from the table', async ({ page }) => {
  const patched = await seed(page, 'movie', [...films(), row(5, 'Refused')])
  await page.goto('/movies')
  await expect(page.getByRole('button', { name: 'Wanted 1' })).toBeVisible()
  // On a poster the button is beside the link.
  await page.getByRole('link', { name: /Casino/ }).hover()
  await page.getByRole('button', { name: 'Monitor Casino' }).click()
  await expect(page.getByRole('button', { name: 'Monitor Casino' })).toHaveAttribute('aria-pressed', 'false')
  await expect(page).toHaveURL(/\/movies$/)
  // It stops being wanted at once.
  await expect(page.getByRole('button', { name: 'Missing, unmonitored 2' })).toBeVisible()
  await expect(page.getByRole('button', { name: /^Wanted/ })).toHaveCount(0)

  await page.getByRole('button', { name: 'Table', exact: true }).click()
  await page.getByRole('button', { name: 'Monitor Dune' }).click()
  await expect(page.getByText('Monitoring Dune').first()).toBeVisible()
  // A refusal puts it back.
  await page.getByRole('button', { name: 'Monitor Refused' }).click()
  await expect(page.getByText('Not today').first()).toBeVisible()
  await expect(page.getByRole('button', { name: 'Monitor Refused' })).toHaveAttribute('aria-pressed', 'true')
  expect(patched).toEqual([[3, { monitored: false }], [4, { monitored: true }], [5, { monitored: false }]])
})

test('the table sorts by its columns and adds up the disk space on show', async ({ page }) => {
  await seed(page, 'movie', films())
  await page.goto('/movies')
  await page.getByRole('button', { name: 'Table', exact: true }).click()
  const column = page.getByRole('columnheader', { name: 'Disk space' })
  await column.getByRole('button').click()
  await expect(column).toHaveAttribute('aria-sort', 'descending')
  await expect(titles(page)).toHaveText(['Casino', 'Amélie', 'Dune', 'Brazil'])
  await expect(page.getByRole('row', { name: /Casino/ })).toContainText('8.38 GB')
  await expect(page.getByRole('row', { name: /Brazil/ })).toContainText('Nothing yet')
  await expect(page.getByLabel('Sort by')).toHaveValue('size')
  await expect(page.getByText('Disk space used: 12.1 GB').first()).toBeVisible()
  await column.getByRole('button').click()
  await expect(column).toHaveAttribute('aria-sort', 'ascending')
  await expect(titles(page)).toHaveText(['Brazil', 'Dune', 'Amélie', 'Casino'])
  await expect(page).toHaveURL(/sort=size&dir=asc$/)
  // The total follows the filters.
  await page.getByRole('button', { name: 'Unmonitored 2' }).click()
  await expect(page.getByText('Disk space used: 954 MB').first()).toBeVisible()
  for (const name of ['Year', 'Status', 'Monitored', 'Preset', 'Added', 'Title']) {
    const head = page.getByRole('columnheader', { name })
    await head.getByRole('button').click()
    await expect(head).toHaveAttribute('aria-sort', /ascending|descending/)
  }
})

test('many titles are changed at once from the table, and only the ones on show', async ({ page }) => {
  let rows = films()
  await seed(page, 'movie', rows)
  await page.route('**/api/v1/library?type=movie', (r) => r.fulfill({ json: rows }))
  const sent: { ids: number[]; monitored?: boolean; delete?: boolean }[] = []
  await page.route('**/api/v1/library/bulk', (r) => {
    const body = r.request().postDataJSON()
    sent.push(body)
    if (body.delete) {
      rows = rows.filter((x) => !body.ids.includes(x.id))
      return r.fulfill({ json: { deleted: body.ids.length, failures: [] } })
    }
    if (body.monitored !== undefined) rows = rows.map((x) => (body.ids.includes(x.id) ? { ...x, monitored: body.monitored } : x))
    return r.fulfill({ json: body.search ? { searching: true } : { updated: body.ids.length } })
  })
  await page.goto('/movies')
  // From the posters, "Edit many" leads to the table and its tick boxes.
  await page.getByRole('button', { name: 'Edit many' }).click()
  await expect(page.getByText(/selected/)).toHaveCount(0)
  await page.getByLabel('Select Casino').check()
  await page.getByLabel('Select Dune').check()
  await expect(page.getByText('2 selected').first()).toBeVisible()
  await page.getByLabel('Change quality preset').selectOption({ index: 1 })
  await expect(page.getByText('2 updated').first()).toBeVisible()
  expect(sent[0].ids).toEqual([3, 4])

  // Casino is now out of sight: it keeps its tick but nothing happens to it.
  await page.getByRole('button', { name: /^Unmonitored/ }).click()
  await expect(page.getByText('1 selected (1 more hidden by the filters)').first()).toBeVisible()
  await page.getByLabel('Select all').check()
  await expect(page.getByText('2 selected (1 more hidden by the filters)').first()).toBeVisible()
  await page.getByRole('button', { name: 'Search', exact: true }).click()
  await expect(page.getByText('Searching 2 films').first()).toBeVisible()
  expect(sent[1]).toEqual({ ids: [2, 4], search: true })
  await page.getByRole('button', { name: 'Monitor', exact: true }).click()
  await expect(page.getByText('Nothing matches').first()).toBeVisible()
  expect(sent[2]).toEqual({ ids: [2, 4], monitored: true })
  await page.getByRole('button', { name: 'Clear filters' }).click()
  await expect(page.getByText('3 selected').first()).toBeVisible()

  // Removing asks first, then clears the ticks.
  await page.getByLabel('Select Casino').uncheck()
  await page.getByRole('button', { name: 'Remove', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Remove 2 films?' })
  await dialog.getByLabel('Keep import lists from adding them again').check()
  await dialog.getByRole('button', { name: 'Remove 2' }).click()
  await expect(titles(page)).toHaveText(['Amélie', 'Casino'])
  await expect(page.getByText(/selected/)).toHaveCount(0)
  expect(sent[3]).toEqual({ ids: [2, 4], delete: true, delete_files: false, exclude: true })
})

test('someone who can only look sees the table without tick boxes', async ({ page }) => {
  await seed(page, 'movie', films())
  await page.route('**/api/v1/status', async (r) => {
    const res = await r.fetch()
    const body = await res.json()
    if (body.user) body.user.role = 'viewer'
    if (body.account) body.account.role = 'viewer'
    return r.fulfill({ response: res, json: body })
  })
  await page.goto('/movies')
  await page.getByRole('button', { name: 'Table', exact: true }).click()
  await expect(titles(page)).toHaveText(['Amélie', 'Brazil', 'Casino', 'Dune'])
  await expect(page.getByRole('checkbox')).toHaveCount(0)
  await expect(page.getByRole('button', { name: /^Monitor / })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Edit many' })).toHaveCount(0)
})

test('series can be sorted and filtered by what is missing, apart from the films', async ({ page }) => {
  const show = (id: number, title: string, missing: number, ended: boolean) => row(id, title, { media_type: 'tv', episode_count: 10, episode_have: 10 - missing, episode_missing: missing, series_status: ended ? 'ended' : 'continuing' })
  await seed(page, 'tv', [show(1, 'Alpha', 0, true), show(2, 'Bravo', 2, false), show(3, 'Charlie', 7, true)])
  await page.goto('/tv')
  await page.getByRole('button', { name: 'Table', exact: true }).click()
  await page.getByRole('columnheader', { name: 'Episodes' }).getByRole('button').click()
  await expect(titles(page)).toHaveText(['Charlie', 'Bravo', 'Alpha'])
  await page.getByRole('button', { name: 'Filters', exact: true }).click()
  await page.getByLabel('Only series with missing episodes (2)').check()
  await page.getByLabel('Series status').selectOption('ended')
  await page.getByRole('button', { name: 'Show 1 series' }).click()
  await expect(titles(page)).toHaveText(['Charlie'])
  await expect(page).toHaveURL(/series=ended&missing=1&sort=missing$/)

  await seed(page, 'movie', films())
  await page.getByRole('link', { name: 'Films' }).click()
  await expect(page.getByLabel('Sort by')).toHaveValue('title')
  await expect(page.getByRole('button', { name: 'Posters' })).toHaveAttribute('aria-pressed', 'true')
})

test('back from a title returns to the same place in a long list', async ({ page }) => {
  await seed(page, 'movie', Array.from({ length: 600 }, (_, i) => row(i + 1, `Film ${String(i + 1).padStart(3, '0')}`)))
  await page.goto('/movies')
  // Far enough down that more had to be drawn on the way.
  await page.getByRole('link', { name: 'Film 200' }).scrollIntoViewIfNeeded()
  await page.getByRole('link', { name: 'Film 350' }).scrollIntoViewIfNeeded()
  const at = await page.locator('#main').evaluate((el) => el.scrollTop)
  expect(at).toBeGreaterThan(500)
  await page.getByRole('link', { name: 'Film 350' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Film 350' })).toBeVisible()
  await page.goBack()
  await expect(page.getByRole('link', { name: 'Film 350' })).toBeInViewport()
  expect(Math.abs((await page.locator('#main').evaluate((el) => el.scrollTop)) - at)).toBeLessThan(5)
})

test('the table fits a phone, with the disk space in view', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await seed(page, 'movie', films())
  await page.goto('/movies')
  await page.getByRole('button', { name: 'Table', exact: true }).click()
  await expect(page.getByRole('row', { name: /Casino/ }).getByText('8.38 GB')).toBeInViewport()
  expect(await page.locator('table').evaluate((el) => el.parentElement!.scrollWidth - el.parentElement!.clientWidth)).toBeLessThanOrEqual(0)
})

test('a very big library: drawn in steps, quick to filter, and changed in batches', async ({ page }) => {
  const many = Array.from({ length: 4500 }, (_, i) => row(i + 1, `Film ${String(i + 1).padStart(4, '0')}`, { size_bytes: 1e9 }))
  await seed(page, 'movie', many)
  const sizes: number[] = []
  let failAt = 0
  await page.route('**/api/v1/library/bulk', (r) => {
    const body = r.request().postDataJSON()
    sizes.push(body.ids.length)
    if (sizes.length === failAt) return r.fulfill({ status: 500, json: { error: 'The disk is full' } })
    return r.fulfill({ json: body.delete ? { deleted: body.ids.length, failures: [] } : { updated: body.ids.length } })
  })
  await page.goto('/movies')
  await page.getByRole('button', { name: 'Table', exact: true }).click()
  await expect(titles(page)).toHaveCount(200)
  await titles(page).last().scrollIntoViewIfNeeded()
  await expect.poll(() => titles(page).count()).toBeGreaterThan(200)

  // The total and select all cover every title, drawn or not.
  await expect(page.getByText('Disk space used: 4.09 TB')).toBeAttached()
  await page.getByLabel('Select all').check()
  await page.getByRole('button', { name: 'Monitor', exact: true }).click()
  await expect(page.getByText('4500 updated', { exact: true }).first()).toBeVisible()
  expect(sizes).toEqual([2000, 2000, 500])

  // A batch that is refused stops the rest, and says how far it got.
  sizes.length = 0
  failAt = 2
  await page.getByRole('button', { name: 'Remove', exact: true }).click()
  await page.getByRole('dialog', { name: 'Remove 4500 films?' }).getByRole('button', { name: 'Remove 4500' }).click()
  await expect(page.getByText('Stopped after 2000 of 4500').first()).toBeVisible()
  await expect(page.getByText('The disk is full', { exact: true }).first()).toBeVisible()
  expect(sizes).toEqual([2000, 2000])
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()

  // Quick typing after "/" loses nothing.
  await page.getByRole('heading', { level: 1 }).click()
  await page.keyboard.press('/')
  await page.keyboard.type('film 4321')
  await expect(page.getByLabel('Filter films')).toHaveValue('film 4321')
  await expect(titles(page)).toHaveText(['Film 4321'])
})
