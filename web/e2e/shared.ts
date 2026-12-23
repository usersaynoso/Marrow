import { expect, type Page } from '@playwright/test'

export const admin = { username: 'admin', password: 'correct-horse-battery' }

/** Collects console errors and failed requests so a test can insist on none. */
export function watch(page: Page): string[] {
  const problems: string[] = []
  page.on('console', (m) => {
    if (m.type() !== 'error') return
    const text = m.text()
    // The live-updates stream is cut when a page is left; that is not a fault.
    if (text.includes('ERR_INCOMPLETE_CHUNKED_ENCODING') || text.includes('ERR_ABORTED')) return
    problems.push(`console: ${text}`)
  })
  page.on('pageerror', (e) => problems.push(`page error: ${e.message}`))
  page.on('response', (r) => {
    if (r.status() >= 500) problems.push(`${r.status()} ${r.url()}`)
  })
  return problems
}

export const html = (page: Page) => page.locator('html')

export async function signIn(page: Page) {
  await page.goto('/')
  await expect(page).toHaveURL(/\/login$/)
  await page.getByLabel('Username').fill(admin.username)
  await page.getByLabel('Password').fill(admin.password)
  await page.getByRole('button', { name: /sign in/i }).click()
  await expect(page.getByRole('link', { name: 'Home' })).toBeVisible()
}

/** Pages every signed-in admin can open, with the heading each shows. */
export const pages: [string, string | RegExp][] = [
  ['/', /^Good (morning|afternoon|evening), admin$/],
  ['/movies', 'Films'],
  ['/tv', 'Series'],
  ['/calendar', 'Calendar'],
  ['/discover', 'Discover'],
  ['/requests', 'Requests'],
  ['/activity', 'Activity'],
  ['/wanted', 'Wanted'],
  ['/settings/account', 'Account'],
  ['/settings/storage', 'Storage and folders'],
  ['/settings/presets', 'Quality presets'],
  ['/settings/indexers', 'Indexers'],
  ['/settings/clients', 'Download clients'],
  ['/settings/notifications', 'Notifications'],
  ['/settings/remote-access', 'Remote access'],
  ['/settings/backups', 'Backups'],
  ['/settings/health', 'Health'],
  ['/settings/import', 'Bring a library across'],
  ['/settings/users', 'Users'],
  ['/settings/about', 'About'],
]
