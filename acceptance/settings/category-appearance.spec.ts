import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { contrastViolations, expectNoClipping, expectNoOverflow } from '../fixtures/layout.mjs'
import {
  call, createThrowawayUser, deleteThrowawayUsers, get, post, request, signin, withQAClient,
} from '../fixtures/state.mjs'

// #1164: custom categories get a stable default color and an administrator can
// preview and save an icon and color. Real QA backend + build; throwaway users
// and synthetic transactions only. Runs under both desktop and mobile projects.

type Cat = { id: number; name: string; slug: string; parent_id: number | null; icon: string | null; color: string | null }

function rgb(hex: string) {
  const value = hex.replace('#', '')
  return [0, 2, 4].map((at) => parseInt(value.slice(at, at + 2), 16))
}

async function styleMentions(locator: import('@playwright/test').Locator, hex: string) {
  const style = (await locator.evaluate((el) => el.getAttribute('style') ?? '')).replace(/\s+/g, '').toLowerCase()
  const [r, g, b] = rgb(hex)
  return style.includes(hex.toLowerCase()) || style.includes(`rgb(${r},${g},${b})`)
}

test.describe('category appearance', () => {
  test('default colors, preview, save, cancel, retry, reload, shared reads and accounting pages', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const suite = `category-appearance-${testInfo.project.name}`
    const user = await createThrowawayUser({ suite, admin: true })
    const reader = await createThrowawayUser({ suite })
    const cookie = await signin(user.email, user.password)
    const readerCookie = await signin(reader.email, reader.password)
    const token = Math.random().toString(36).slice(2, 7)
    const legacyName = `Legacy Look ${token}`
    const alphaName = `Look Alpha ${token}`
    const betaName = `Look Beta ${token}`
    const renamed = `Legacy Renamed ${token}`

    const now = new Date()
    const month = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}`
    const today = `${month}-${String(now.getUTCDate()).padStart(2, '0')}`
    const nextMonthDate = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1))
    const nextMonth = nextMonthDate.toISOString().slice(0, 10)
    const firstDay = `${month}-01`

    const accountID = (await post(cookie, '/accounts', {
      name: `Look Checking ${token}`, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const legacy = (await post(cookie, '/categories', { name: legacyName })).data as Cat
    // Simulate a category created before #1164 existed.
    await withQAClient(async (client) => {
      await client.query('UPDATE categories SET color = NULL, icon = NULL WHERE id = $1', [legacy.id])
    })
    await post(cookie, '/transactions', {
      account_id: accountID, amount: '-12.34', description: `Look Latte ${token}`, transaction_date: today,
      source: 'csv', category_id: legacy.id,
    })
    await post(cookie, '/transactions', {
      account_id: accountID, amount: '-5.00', description: `Look Uncategorized ${token}`, transaction_date: today, source: 'csv',
    })
    await post(cookie, '/categorization-rules', {
      pattern: `Look Latte ${token}`, match_type: 'contains', category_id: legacy.id,
    })
    await post(cookie, '/budgets', { category_id: legacy.id, period: 'monthly', amount: '50.00' })

    const allCategories = async () => (await get(cookie, '/categories')).data as Cat[]
    const byName = async (name: string) => {
      const found = (await allCategories()).find((c) => c.name === name)
      if (!found) throw new Error(`category ${name} missing`)
      return found
    }

    await signIn(page, user.email, user.password)
    await page.goto('/settings/categories')
    const section = page.getByRole('region', { name: 'Categories' })
    await expect(section.getByRole('list', { name: 'Categories' })).toBeVisible()

    // New top-level categories save immediately with a visible default color.
    for (const name of [alphaName, betaName]) {
      await section.getByRole('button', { name: 'New category' }).click()
      const adding = page.getByRole('dialog', { name: 'New category' })
      await adding.getByLabel('Name').fill(name)
      await adding.getByRole('button', { name: 'Create' }).click()
      await expect(section.getByRole('status')).toContainText(`Added “${name}”`)
    }
    const alpha = await byName(alphaName)
    const beta = await byName(betaName)
    for (const c of [alpha, beta]) {
      expect(c.color, `${c.name} has a saved default color`).toMatch(/^#[0-9A-Fa-f]{6}$/)
      const row = section.locator(`[data-category-id="${c.id}"]`)
      await expect(row).toBeVisible()
      expect(await styleMentions(row.locator('span[style]').first(), c.color!)).toBe(true)
    }

    // A legacy uncolored row also shows its stable default, not the neutral Tag.
    const legacyDefault = (await byName(legacyName)).color!
    expect(legacyDefault).toMatch(/^#[0-9A-Fa-f]{6}$/)
    // Choose a swatch that differs from this row's default so the first save
    // is a real color change.
    const firstColorName = legacyDefault.toUpperCase() === '#3B82F6' ? 'Amber' : 'Blue'
    const firstColorHex = legacyDefault.toUpperCase() === '#3B82F6' ? '#F59E0B' : '#3B82F6'
    const legacyRow = () => section.locator(`[data-category-id="${legacy.id}"]`)
    await expect(legacyRow()).toBeVisible()
    expect(await styleMentions(legacyRow().locator('span[style]').first(), legacyDefault)).toBe(true)

    // Open the original editor. Current choices and preview are visible.
    await legacyRow().getByRole('button', { name: `Edit ${legacyName}`, exact: true }).click()
    const dialog = page.getByRole('dialog', { name: `Edit ${legacyName}` })
    const iconGroup = dialog.getByRole('group', { name: 'Icon' })
    const colorGroup = dialog.getByRole('group', { name: 'Color' })
    const preview = dialog.locator('[data-appearance-preview] > span')
    await expect(iconGroup.getByRole('button', { name: 'Tag' })).toHaveAttribute('aria-pressed', 'true')
    await expect(colorGroup.getByText(`Selected: ${legacyDefault.toUpperCase()}`)).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Save' })).toBeVisible()

    // First save only a color swatch.
    await colorGroup.getByRole('button', { name: firstColorName }).click()
    await expect(colorGroup.getByRole('button', { name: firstColorName })).toHaveAttribute('aria-pressed', 'true')
    await expect(colorGroup.getByText(`Selected: ${firstColorHex}`)).toBeVisible()
    expect(await styleMentions(preview, firstColorHex)).toBe(true)
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(section.getByRole('status')).toContainText(`Updated “${legacyName}”`)
    await expect(dialog).toBeHidden()
    expect(await styleMentions(legacyRow().locator('span[style]').first(), firstColorHex)).toBe(true)
    expect(await legacyRow().locator('.lucide-plane').count()).toBe(0)

    // Second open: keyboard picks an icon; a synthetic server failure keeps
    // the preview and lets the person retry without losing the choice.
    await legacyRow().getByRole('button', { name: `Edit ${legacyName}`, exact: true }).click()
    const editor = page.getByRole('dialog', { name: `Edit ${legacyName}` })
    const plane = editor.getByRole('group', { name: 'Icon' }).getByRole('button', { name: 'Plane' })
    await plane.focus()
    await page.keyboard.press('Enter')
    await expect(plane).toHaveAttribute('aria-pressed', 'true')
    await expect(editor.getByText('Selected: Plane')).toBeVisible()
    await expect(editor.locator('[data-appearance-preview] .lucide-plane')).toBeVisible()
    let failNext = true
    const failRoute = async (route: import('@playwright/test').Route) => {
      if (!failNext) return route.continue()
      failNext = false
      return route.fulfill({
        status: 500, contentType: 'application/json',
        body: JSON.stringify({ error: 'Synthetic save failure', code: 'INTERNAL' }),
      })
    }
    await page.route(`**/api/v1/categories/${legacy.id}`, failRoute)
    await editor.getByRole('button', { name: 'Save' }).click()
    await expect(editor.getByRole('alert')).toContainText('Synthetic save failure')
    await expect(plane).toHaveAttribute('aria-pressed', 'true')
    await expect(editor.getByRole('group', { name: 'Color' }).getByRole('button', { name: firstColorName })).toHaveAttribute('aria-pressed', 'true')
    await editor.getByRole('button', { name: 'Save' }).click()
    await expect(section.getByRole('status')).toContainText(`Updated “${legacyName}”`)
    await expect(editor).toBeHidden()
    await page.unroute(`**/api/v1/categories/${legacy.id}`, failRoute)

    // Reload from the server: the saved icon and color are still selected.
    await page.reload()
    await expect(section.getByRole('list', { name: 'Categories' })).toBeVisible()
    await expect(legacyRow().locator('.lucide-plane')).toBeVisible()
    expect(await styleMentions(legacyRow().locator('span[style]').first(), firstColorHex)).toBe(true)
    await legacyRow().getByRole('button', { name: `Edit ${legacyName}`, exact: true }).click()
    const reloaded = page.getByRole('dialog', { name: `Edit ${legacyName}` })
    await expect(reloaded.getByRole('group', { name: 'Icon' }).getByRole('button', { name: 'Plane' })).toHaveAttribute('aria-pressed', 'true')
    await expect(reloaded.getByRole('group', { name: 'Color' }).getByRole('button', { name: firstColorName })).toHaveAttribute('aria-pressed', 'true')
    await expectNoClipping(page, 'category appearance editor')
    await expectNoOverflow(page)
    expect(await contrastViolations(page), 'editor contrast').toEqual([])
    await page.screenshot({ path: testInfo.outputPath(`${testInfo.project.name}-category-editor.png`) })
    // The same controls stay readable in Dark.
    await page.evaluate(() => {
      document.documentElement.classList.add('dark')
      document.documentElement.style.colorScheme = 'dark'
    })
    expect(await contrastViolations(page), 'editor contrast in Dark').toEqual([])
    await page.screenshot({ path: testInfo.outputPath(`${testInfo.project.name}-category-editor-dark.png`) })
    await page.evaluate(() => {
      document.documentElement.classList.remove('dark')
      document.documentElement.style.colorScheme = 'light'
    })

    // Custom color previews immediately, then Cancel discards it and a swatch
    // change saves together with rename and move.
    const custom = reloaded.getByLabel('Custom color')
    await custom.fill('#123456')
    await expect(reloaded.getByRole('group', { name: 'Color' }).getByText('Selected: #123456')).toBeVisible()
    expect(await styleMentions(reloaded.locator('[data-appearance-preview] > span'), '#123456')).toBe(true)
    await reloaded.getByRole('button', { name: 'Cancel' }).click()
    await expect(reloaded).toBeHidden()
    await expect(legacyRow().locator('.lucide-plane')).toBeVisible()
    expect(await styleMentions(legacyRow().locator('span[style]').first(), firstColorHex)).toBe(true)
    const unchanged = await byName(legacyName)
    expect(unchanged).toMatchObject({ icon: 'plane', color: firstColorHex, slug: legacy.slug })

    await legacyRow().getByRole('button', { name: `Edit ${legacyName}`, exact: true }).click()
    const finalEditor = page.getByRole('dialog', { name: `Edit ${legacyName}` })
    await finalEditor.getByRole('group', { name: 'Color' }).getByRole('button', { name: 'Red' }).click()
    await finalEditor.getByLabel('Name').fill(renamed)
    await finalEditor.getByLabel('Group under').selectOption(String(alpha.id))
    await expectNoClipping(page, 'category appearance editor before rename')
    await page.screenshot({ path: testInfo.outputPath(`${testInfo.project.name}-category-editor-red.png`) })
    await finalEditor.getByRole('button', { name: 'Save' }).click()
    await expect(section.getByRole('status')).toContainText(`Updated “${renamed}”`)
    await expect(finalEditor).toBeHidden()

    await page.reload()
    await section.getByRole('button', { name: `Expand ${alphaName}` }).click()
    await expect(legacyRow().locator('.lucide-plane')).toBeVisible()
    expect(await styleMentions(legacyRow().locator('span[style]').first(), '#EF4444')).toBe(true)
    const saved = await byName(renamed)
    expect(saved).toMatchObject({ id: legacy.id, slug: legacy.slug, parent_id: alpha.id, icon: 'plane', color: '#EF4444' })
    await page.screenshot({ path: testInfo.outputPath(`${testInfo.project.name}-settings-after-save.png`) })

    // Another member reads the same saved appearance but sees no edit controls
    // and is refused on a direct write.
    const readerCats = (await get(readerCookie, '/categories')).data as Cat[]
    expect(readerCats.find((c) => c.id === legacy.id)).toMatchObject({ icon: 'plane', color: '#EF4444', parent_id: alpha.id })
    const direct = await request(`/categories/${legacy.id}`, {
      method: 'PATCH', body: { color: '#000000' }, cookie: readerCookie,
    })
    expect(direct.res.status).toBe(403)
    await page.context().clearCookies()
    await signIn(page, reader.email, reader.password)
    await page.goto('/settings/categories')
    await expect(section.getByRole('list', { name: 'Categories' })).toBeVisible()
    await section.getByRole('button', { name: `Expand ${alphaName}` }).click()
    await expect(legacyRow().locator('.lucide-plane')).toBeVisible()
    await expect(legacyRow().getByRole('button', { name: `Edit ${renamed}` })).toHaveCount(0)
    await expect(section.getByRole('button', { name: 'New category' })).toHaveCount(0)

    // Back as the administrator/owner of the book: shared catalog appearance
    // reaches Transactions strips/details/picker, Budgets, Rules, Insights and Reports.
    await page.context().clearCookies()
    await signIn(page, user.email, user.password)
    await page.goto('/transactions')
    const search = page.getByLabel('Search')
    const filtered = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return url.pathname === '/api/v1/transactions' && url.searchParams.get('search') === `Look Latte ${token}`
    })
    await search.fill(`Look Latte ${token}`)
    expect((await filtered).ok()).toBe(true)
    const row = page.getByRole('row').filter({ hasText: renamed }).first()
    await expect(row).toBeVisible()
    const strip = row.locator('.category-strip')
    await expect(strip).toHaveCSS('background-color', 'rgb(239, 68, 68)')
    await expectNoClipping(page, 'transactions after appearance')
    await row.getByRole('button', { name: /^Open / }).click()
    const detail = page.getByRole('dialog').filter({ hasText: renamed })
    await expect(detail.locator('.lucide-plane').first()).toBeVisible()
    await expect(detail.getByText(renamed)).toBeVisible()
    await detail.getByRole('button', { name: 'Close' }).click()
    await expect(detail).toBeHidden()
    await page.goto('/transactions')
    const uncategorizedFiltered = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return url.pathname === '/api/v1/transactions' && url.searchParams.get('search') === `Look Uncategorized ${token}`
    })
    await page.getByLabel('Search').fill(`Look Uncategorized ${token}`)
    expect((await uncategorizedFiltered).ok()).toBe(true)
    const neutralRow = page.getByRole('row').filter({ hasText: 'Uncategorized' }).first()
    await expect(neutralRow).toBeVisible()
    expect(await neutralRow.locator('.category-strip').evaluate((el) => (el as HTMLElement).style.background)).toBe('')

    await page.goto('/budgets')
    const budgetRow = page.getByRole('listitem').filter({ hasText: renamed }).first()
    await expect(budgetRow.locator('.lucide-plane')).toBeVisible()
    expect(await styleMentions(budgetRow.locator('span[style]').first(), '#EF4444')).toBe(true)

    if (testInfo.project.name === 'desktop-chromium') {
      await page.goto('/rules')
      const ruleRow = page.getByRole('listitem').filter({ hasText: `Look Latte ${token}` }).first()
      await expect(ruleRow.locator('.lucide-plane')).toBeVisible()
      expect(await styleMentions(ruleRow.locator('span[style]').first(), '#EF4444')).toBe(true)
    }

    await page.goto('/insights')
    const band = page.getByRole('region', { name: 'Spending', exact: true })
    await band.getByRole('button', { name: 'Spending details' }).click()
    const spendingDetail = page.getByRole('dialog', { name: 'Spending' })
    await spendingDetail.getByRole('button', { name: `Expand ${alphaName}` }).click()
    const insightRow = spendingDetail.getByRole('listitem').filter({ hasText: renamed }).first()
    await expect(insightRow).toBeVisible()
    await expect(insightRow.locator('.lucide-plane')).toBeVisible()
    expect(await styleMentions(insightRow.locator('span[style]').first(), '#EF4444')).toBe(true)

    const spend = (await get(cookie, `/dashboard/spend-by-category?from=${firstDay}&to=${nextMonth}`)).data as Array<{ category_id: number | null; color?: string }>
    expect(spend.find((r) => r.category_id === legacy.id)?.color).toBe('#EF4444')
    const options = (await get(cookie, '/reports/options')).data as { categories: Array<{ key: string; color?: string }> }
    expect(options.categories.find((c) => c.key === `category:${legacy.id}`)?.color).toBe('#EF4444')
    const summary = (await get(cookie, `/reports/summary?from=${firstDay}&to=${nextMonth}&interval=month&group_by=category`)).data as { groups: Array<{ key: string; color?: string }> }
    expect(summary.groups.find((g) => g.key === `category:${legacy.id}`)?.color).toBe('#EF4444')

    await deleteThrowawayUsers(suite)
  })
})
