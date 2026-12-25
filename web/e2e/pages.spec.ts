import { expect, test } from '@playwright/test'

import { pages, watch } from './shared'

test('every page opens in glass mode without errors', async ({ page }) => {
  // Headless Chromium draws WebGL in software, which is slow across twenty pages.
  test.setTimeout(240_000)
  const problems = watch(page)
  for (const [path, heading] of pages) {
    await page.goto(path)
    await expect(page.getByRole('heading', { level: 1, name: heading }), path).toBeVisible()
    await expect(page.getByText('Page not found'), path).toHaveCount(0)
    // The browser tab says which page this is.
    const name = path === '/' ? 'Home' : path.startsWith('/settings/') ? `${heading} - Settings` : heading
    await expect(page, path).toHaveTitle(`${name} - Marrow`)
  }
  // No metadata key is set in a fresh install: those refusals are expected.
  expect(problems.filter((p) => !p.includes('412'))).toEqual([])
})

test('the main flows of a fresh install', async ({ page }) => {
  // A backup can be made and shows in the list.
  await page.goto('/settings/backups')
  await page.getByRole('button', { name: 'Back up now' }).click()
  await expect(page.getByText('Made by hand').first()).toBeVisible()

  // Health reports on the install.
  await page.goto('/settings/health')
  await expect(page.getByText('Database', { exact: true }).first()).toBeVisible()
  await expect(page.getByText(/sound, schema/).first()).toBeVisible()

  // The calendar moves between months.
  await page.goto('/calendar')
  const title = page.locator('h2[aria-live]')
  const first = await title.textContent()
  await page.getByRole('button', { name: 'Next month' }).click()
  await expect(title).not.toHaveText(first ?? '')
  await page.getByRole('button', { name: 'Today' }).click()
  await expect(title).toHaveText(first ?? '')

  // An unknown address says so.
  await page.goto('/no-such-page')
  await expect(page.getByText('Page not found').first()).toBeVisible()
  await expect(page).toHaveTitle('Page not found - Marrow')
})

test('a settings section opens at its top, with the list still in view', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 520 })
  await page.goto('/settings/account')
  const main = page.locator('#main')
  await main.evaluate((el) => el.scrollTo(0, el.scrollHeight))
  expect(await main.evaluate((el) => el.scrollTop)).toBeGreaterThan(0)

  // The list of sections stays on screen however far the page has scrolled.
  const about = page.getByRole('link', { name: 'About', exact: true })
  await about.scrollIntoViewIfNeeded()
  await about.click()
  await expect(page.getByRole('heading', { level: 1, name: 'About' })).toBeInViewport()
  await expect(about).toBeInViewport()
})

test('an update comes with every step, and each command can be copied', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  const problems = watch(page)
  const release = { version: '0.1.8', beta: true, page: 'https://example.test/r', published: '2026-12-26T10:00:00Z', file: '', file_url: '', file_size: 0, docker_pull: 'docker pull ghcr.io/usersaynoso/marrow:0.1.8' }
  const compose = { title: 'If you use Docker Compose', steps: [{ text: 'Fetch the new image.', command: 'docker compose pull' }, { text: 'Make the container again from it and start it.', command: 'docker compose up -d' }] }
  const run = { title: 'If you started Marrow with docker run', steps: [{ text: 'Remove it.', command: 'docker rm marrow' }, { text: 'Start Marrow with the same command as before.', command: '' }] }
  let latest: object = { ...release, how: { intro: 'Fetching a new image does not change a container that is already running.', guides: [compose, run] } }
  await page.route('**/api/v1/updates', (r) => r.fulfill({ json: { current: '0.1.7', channel: 'beta', checked_at: Math.floor(Date.now() / 1000), latest, available: true, error: '', notes: [] } }))
  await page.goto('/settings/about')
  await expect(page.getByText('Marrow 0.1.8 is out. You have 0.1.7.').first()).toBeVisible()
  await expect(page.getByText('does not change a container that is already running').first()).toBeVisible()
  const lists = page.locator('section').filter({ has: page.getByRole('heading', { name: 'Updates', exact: true }) }).locator('ol')
  await expect(lists).toHaveCount(2)
  await expect(page.getByRole('heading', { name: 'If you use Docker Compose' })).toBeVisible()
  await expect(lists.nth(0).getByRole('listitem')).toHaveCount(2)
  await expect(lists.nth(1).getByRole('button')).toHaveCount(1)
  for (const command of ['docker compose pull', 'docker compose up -d', 'docker rm marrow']) {
    await page.getByRole('button', { name: `Copy ${command}`, exact: true }).click()
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(command)
  }
  await expect(page.getByText('Marrow updates its own database the first time the new version starts').first()).toBeVisible()
  await expect(page.getByRole('link', { name: 'More about updating' })).toHaveAttribute('href', /docs\/updating\.md$/)

  // A program on this computer has one list, and its file to download.
  latest = { ...release, docker_pull: '', file: 'Marrow.dmg', file_url: 'https://example.test/d', file_size: 20_000_000, how: { intro: '', guides: [{ title: '', steps: [{ text: 'Quit Marrow.', command: '' }] }] } }
  await page.reload()
  await expect(lists.getByText('Quit Marrow.')).toBeVisible()
  await expect(page.getByRole('button', { name: /^Download 0\.1\.8/ })).toBeVisible()
  // And a release with nothing for it says so.
  latest = { ...release, docker_pull: '', how: null }
  await page.reload()
  await expect(page.getByText('no ready-made download for this computer').first()).toBeVisible()
  await expect(lists).toHaveCount(0)
  expect(problems).toEqual([])
})

test('changing a password needs it typed twice, and says so while typing', async ({ page }) => {
  await page.goto('/settings/account')
  const change = page.getByRole('button', { name: 'Change password' })
  await expect(change).toBeDisabled()
  await page.getByLabel('New password', { exact: true }).fill('abc')
  await expect(page.getByText('Use at least 4 characters.').first()).toBeVisible()
  await page.getByLabel('New password', { exact: true }).fill('abcd')
  await page.getByLabel('Confirm new password').fill('abce')
  await expect(page.getByText('The passwords do not match.').first()).toBeVisible()
  await expect(change).toBeDisabled()
  await page.getByLabel('Confirm new password').fill('abcd')
  await expect(page.getByText('The passwords do not match.')).toHaveCount(0)
  await expect(change).toBeEnabled()
})

test('a ready-made indexer is added with one click, and Music is not in the menu', async ({ page }) => {
  await page.goto('/settings/indexers')
  await expect(page.getByRole('heading', { name: 'Ready-made indexers' })).toBeVisible()
  await page.getByRole('button', { name: 'Add The Pirate Bay' }).click()
  await expect(page.getByText('The Pirate Bay added').first()).toBeVisible()
  await expect(page.getByRole('button', { name: 'Add The Pirate Bay' })).toHaveCount(0)
  await expect(page.getByRole('cell', { name: 'The Pirate Bay' })).toBeVisible()

  await expect(page.getByRole('link', { name: 'Films' })).toBeVisible()
  await expect(page.getByRole('link', { name: /Music/ })).toHaveCount(0)
  await expect(page.getByText('Soon', { exact: true })).toHaveCount(0)
})

test('the side menu has a search box that lists results underneath', async ({ page }) => {
  await page.goto('/calendar')
  const box = page.getByRole('searchbox', { name: 'Search films and series' })
  await expect(box).toBeVisible()
  await box.fill('zzqqxx')
  const results = page.getByRole('region', { name: 'Search results' })
  await expect(results.getByText('Nothing found for "zzqqxx".')).toBeVisible()
  // Clearing puts the menu back as it was.
  await page.getByRole('button', { name: 'Clear search' }).click()
  await expect(results).toHaveCount(0)
  await expect(box).toHaveValue('')

  // Things that can be clicked show a pointer.
  expect(await page.getByRole('button', { name: 'Sign out' }).evaluate((el) => getComputedStyle(el).cursor)).toBe('pointer')
})

test('deleting a file offers to block its release, ticked to begin with', async ({ page }) => {
  const film = (monitored: boolean, grabbed: boolean) => ({
    item: { id: 1, media_type: 'movie', tmdb_id: 1, title: 'A Film', year: 2026, poster_url: '', backdrop_url: '', overview: '', status: 'available', monitored, preset_id: null, runtime_seconds: 6000, release_date: '2026-01-01', series_status: '', genres: [], aliases: [] },
    seasons: [],
    files: [{ id: 7, episode_id: null, storage_key: 'Films/A Film (2026)/A Film.mkv', size_bytes: 1e9, container: 'mkv', codec: '', audio_codec: '', resolution: 1080, source: 'webrip', release_group: '', release_title: 'A.Film.2026.1080p', duration_seconds: 0, grabbed }],
    history: [],
  })
  let detail = film(true, true)
  const deleted: string[] = []
  await page.route('**/api/v1/library/1', (r) => r.fulfill({ json: detail }))
  await page.route('**/api/v1/library/1/links', (r) => r.fulfill({ json: [] }))
  await page.route('**/api/v1/files/7/subtitles', (r) => r.fulfill({ json: [] }))
  await page.route('**/api/v1/files/7?*', (r) => {
    deleted.push(new URL(r.request().url()).search)
    return r.fulfill({ status: 204 })
  })
  const open = async () => {
    await page.goto('/library/1')
    await page.getByRole('button', { name: 'File, subtitles and download' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  }
  const confirm = () => page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()

  await open()
  await expect(page).toHaveTitle('A Film - Marrow')
  await expect(page.getByLabel('Never grab this release again, and look for another')).toBeChecked()
  await confirm()
  await expect(page.getByText('Deleted, and the release is blocked').first()).toBeVisible()

  // Unticked, it is an ordinary delete.
  await open()
  await page.getByLabel('Never grab this release again, and look for another').uncheck()
  await confirm()
  await expect(page.getByText('Moved to the trash').first()).toBeVisible()
  expect(deleted).toEqual(['?blocklist=true', '?blocklist=false'])

  // Not monitored: nothing is looked for, so the box does not promise it.
  detail = film(false, true)
  await open()
  await expect(page.getByLabel('Never grab this release again', { exact: true })).toBeChecked()

  // A file Marrow did not download has no release to block.
  detail = film(true, false)
  await open()
  await expect(page.getByText('Send this file to the trash?').first()).toBeVisible()
  await expect(page.getByRole('checkbox')).toHaveCount(0)
})
