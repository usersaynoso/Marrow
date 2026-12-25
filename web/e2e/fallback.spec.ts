import { expect, test } from '@playwright/test'

import { html, pages, signIn, watch } from './shared'

// This project runs Chromium with WebGL switched off, as on an old machine,
// a locked-down browser or some remote desktops.
test.describe('CSS fallback without WebGL2', () => {
  test('signing in and the shell work on flat surfaces', async ({ page }) => {
    const problems = watch(page)
    expect(await page.evaluate(() => !!document.createElement('canvas').getContext('webgl2'))).toBe(false)
    await signIn(page)
    await expect(html(page)).toHaveAttribute('data-webgl2', 'no')
    await expect(html(page)).toHaveAttribute('data-glass', 'flat')
    await expect(page.locator('canvas')).toHaveCount(0)
    // Surfaces are real, painted CSS: the navigation has a solid background.
    const bg = await page.getByRole('navigation').first().evaluate((el) => {
      let node: Element | null = el
      while (node) {
        const c = getComputedStyle(node).backgroundColor
        if (c && c !== 'rgba(0, 0, 0, 0)' && c !== 'transparent') return c
        node = node.parentElement
      }
      return ''
    })
    expect(bg).not.toBe('')
    expect(problems).toEqual([])
  })

  test('every page opens without WebGL2', async ({ page }) => {
    const problems = watch(page)
    await signIn(page)
    for (const [path, heading] of pages) {
      await page.goto(path)
      await expect(page.getByRole('heading', { level: 1, name: heading }), path).toBeVisible()
      await expect(page.locator('canvas'), path).toHaveCount(0)
    }
    expect(problems.filter((p) => !p.includes('412'))).toEqual([])
  })

  test('the settings page explains why glass is off, and controls still work', async ({ page }) => {
    await signIn(page)
    await page.goto('/settings/account')
    await expect(page.getByText('This browser has no WebGL2').first()).toBeVisible()
    const theme = page.getByRole('radiogroup', { name: 'Theme' })
    await theme.getByRole('radio', { name: 'Dark' }).click()
    await expect(html(page)).toHaveClass(/dark/)
    await theme.getByRole('radio', { name: 'Light' }).click()
    await expect(html(page)).not.toHaveClass(/dark/)
    // Dialogs and drawers open and close on flat surfaces.
    await page.goto('/settings/notifications')
    await page.getByRole('button', { name: 'Add a notification' }).click()
    const dialog = page.getByRole('dialog')
    await expect(dialog).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(dialog).toHaveCount(0)
  })

  test('a wrong password is refused', async ({ page }) => {
    await page.goto('/login')
    await page.getByLabel('Username').fill('admin')
    await page.getByLabel('Password').fill('not-the-password')
    await page.getByRole('button', { name: /sign in/i }).click()
    await expect(page.getByRole('alert')).toBeVisible()
    await expect(page).toHaveURL(/\/login$/)
  })
})
