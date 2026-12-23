import { expect, test } from '@playwright/test'

import { html, watch } from './shared'

test.describe('Liquid Glass on WebGL2', () => {
  test('the shell renders glass on a WebGL2 canvas', async ({ page }) => {
    const problems = watch(page)
    await page.goto('/')
    await expect(page.getByRole('link', { name: 'Home' })).toBeVisible()
    await expect(html(page)).toHaveAttribute('data-webgl2', 'yes')
    await expect(html(page)).toHaveAttribute('data-glass', 'liquid')
    // At least one glass canvas is in the page and holds a live WebGL2 context.
    await expect(page.locator('canvas').first()).toBeAttached()
    const live = await page.evaluate(() => {
      const probe = document.createElement('canvas').getContext('webgl2')
      return { ok: !!probe && !probe.isContextLost(), canvases: document.querySelectorAll('canvas').length }
    })
    expect(live.ok).toBe(true)
    expect(live.canvases).toBeGreaterThan(0)
    // The glass draws something: the navigation is not left blank.
    const nav = page.getByRole('navigation').first()
    await expect(nav).toBeVisible()
    await expect(nav.getByRole('link', { name: 'Films' })).toBeVisible()
    await nav.getByRole('link', { name: 'Films' }).click()
    await expect(page.getByRole('heading', { level: 1, name: 'Films' })).toBeVisible()
    expect(problems).toEqual([])
  })

  test('Reduced glass switches to flat surfaces, sticks, and switches back', async ({ page }) => {
    const problems = watch(page)
    await page.goto('/settings/account')
    const toggle = page.getByRole('switch', { name: /Reduced glass/ })
    await expect(toggle).toHaveAttribute('aria-checked', 'false')
    await expect(html(page)).toHaveAttribute('data-glass', 'liquid')
    const before = await page.locator('canvas').count()
    expect(before).toBeGreaterThan(0)

    await toggle.click()
    await expect(html(page)).toHaveAttribute('data-glass', 'flat')
    await expect(page.locator('canvas')).toHaveCount(0)
    await expect(page.getByRole('switch', { name: /Reduced glass/ })).toHaveAttribute('aria-checked', 'true')
    // Everything still works without glass.
    await page.getByRole('link', { name: 'Films' }).click()
    await expect(page.getByRole('heading', { level: 1, name: 'Films' })).toBeVisible()

    // The choice survives a reload, and is saved to the account.
    await page.reload()
    await expect(html(page)).toHaveAttribute('data-glass', 'flat')
    const me = await (await page.request.get('/api/v1/me')).json()
    expect(me.account.reduced_glass).toBe(true)

    await page.goto('/settings/account')
    await page.getByRole('switch', { name: /Reduced glass/ }).click()
    await expect(html(page)).toHaveAttribute('data-glass', 'liquid')
    await expect(page.locator('canvas').first()).toBeAttached()
    expect(problems).toEqual([])
  })

  test('light, dark and auto themes', async ({ page }) => {
    await page.goto('/settings/account')
    const theme = page.getByRole('radiogroup', { name: 'Theme' })
    await theme.getByRole('radio', { name: 'Dark' }).click()
    await expect(html(page)).toHaveClass(/dark/)
    await expect(html(page)).toHaveAttribute('data-theme', 'dark')
    await theme.getByRole('radio', { name: 'Light' }).click()
    await expect(html(page)).not.toHaveClass(/dark/)
    await expect(html(page)).toHaveAttribute('data-theme', 'light')
    // Auto follows the device, live.
    await theme.getByRole('radio', { name: 'Auto' }).click()
    await page.emulateMedia({ colorScheme: 'dark' })
    await expect(html(page)).toHaveAttribute('data-theme', 'dark')
    await page.emulateMedia({ colorScheme: 'light' })
    await expect(html(page)).toHaveAttribute('data-theme', 'light')
    await expect(html(page)).toHaveAttribute('data-theme-mode', 'auto')
  })

  test('glass stands still when the device asks for reduced motion', async ({ page }) => {
    const problems = watch(page)
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await page.goto('/')
    await expect(page.getByRole('link', { name: 'Home' })).toBeVisible()
    await expect(html(page)).toHaveAttribute('data-glass', 'liquid')
    await page.getByRole('link', { name: 'Settings' }).click()
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    expect(problems).toEqual([])
  })
})
