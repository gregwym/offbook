import { expect, test, type Page } from '@playwright/test'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { createThrowawayUser } from '../fixtures/state.mjs'

// Journey for holding prices: what was paid for a holding is its cost, not its
// worth, so a new buy waits for a daily price. A month-old daily price keeps
// counting and shows how old it is. Setting a price from Insights replaces it.
// Throwaway user and a run-unique ticker, since prices are instance-wide
// reference data. Runs under desktop and mobile.

test.describe('holding prices', () => {
  test('a buy needs a daily price, an old one counts with its date and Set price replaces it', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `price-${testInfo.project.name}` })
    const cookie = await apiSignin(user.email, user.password)
    const symbol = `QP${Date.now().toString(36).toUpperCase()}${testInfo.project.name.startsWith('mobile') ? 'M' : 'D'}`
    const acct = await api(cookie, '/accounts', {
      name: 'Price Brokerage', institution_slug: 'manual', account_type: 'investment', currency: 'USD', balance: '1000.00',
    })
    const asset = await api(cookie, '/assets/ensure', { symbol, kind: 'equity' })
    const monthAgo = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString().slice(0, 10)
    await api(cookie, `/accounts/${acct.data.id}/trades`, {
      kind: 'buy', asset_id: asset.data.id, quantity: '2', price: '30.00', trade_date: monthAgo,
    })

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    const row = page.getByRole('row').filter({ hasText: 'Price Brokerage' })
    // Only the 940 cash counts: the 30 paid per share is not a daily price.
    await expect(row).toContainText('940.00')
    await expect(row.getByText(/Needs a price/)).toContainText(symbol)
    await expectNoOverflow(page)

    // A daily price from a month ago: 940 cash + 2 × 40 = 1,020.
    await api(cookie, `/assets/${asset.data.id}/prices`, { price: '40.00', as_of: monthAgo })
    await page.reload()
    await expect(row).toContainText('1,020.00')
    await expect(row).toContainText('Oldest price')
    await expect(row.getByText('partial', { exact: true })).toHaveCount(0)
    await expect(row.getByText(/Needs a price/)).toHaveCount(0)
    await expectNoOverflow(page)
    await testInfo.attach('accounts-old-price', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    await page.goto('/insights')
    const band = page.locator('section', { hasText: 'Net worth' }).first()
    await expect(band).toContainText('1,020.00')
    await expect(band).toContainText('Oldest price')
    const setPrice = page.getByRole('button', { name: 'Set price', exact: true })
    await expectInViewport(page, setPrice)
    await setPrice.click()
    const dialog = page.getByRole('dialog', { name: 'Set price' })
    await dialog.getByPlaceholder('e.g. MYFUND').fill(symbol)
    await dialog.getByPlaceholder('100.00').fill('50.25')
    await expectNoOverflow(page)
    await dialog.getByRole('button', { name: 'Set price' }).click()
    await expect(dialog).toHaveCount(0)

    // 940 cash + 2 × 50.25 = 1,040.50, priced today.
    await expect(band).toContainText('1,040.50')
    await expect(band).not.toContainText('Oldest price')
    await page.goto('/accounts')
    await expect(row).toContainText('1,040.50')
    await expect(row).not.toContainText('Oldest price')
    await testInfo.attach('accounts-priced', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    const accounts = (await get(cookie, '/accounts')).data as { id: number; balance_complete: boolean; unpriced_assets: unknown[] }[]
    const a = accounts.find((x) => x.id === acct.data.id)!
    expect(a.balance_complete).toBe(true)
    expect(a.unpriced_assets).toEqual([])
  })
})

async function apiSignin(email: string, password: string) {
  const res = await fetch(`${acceptanceAPIURL()}/auth/signin`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ email, password }),
  })
  if (!res.ok) throw new Error(`signin ${res.status}`)
  return res.headers.get('set-cookie')!.split(';')[0]
}

async function get(cookie: string, path: string) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, { headers: { cookie } })
  if (!res.ok) throw new Error(`${path} ${res.status} ${await res.text()}`)
  return res.json()
}

async function api(cookie: string, path: string, body: unknown) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, {
    method: 'POST', headers: { 'content-type': 'application/json', cookie }, body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`${path} ${res.status} ${await res.text()}`)
  return res.json()
}

async function signIn(page: Page, email: string, password: string) {
  await page.goto('/signin')
  await page.getByLabel(/email/i).fill(email)
  await page.getByLabel(/password/i).fill(password)
  await page.getByRole('button', { name: /sign in/i }).click()
  await page.waitForURL(/\/insights|\/h\/insights|\/accounts/)
}

async function expectNoOverflow(page: Page) {
  const o = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth + 1)
  expect(o, 'no horizontal overflow').toBe(false)
}

async function expectInViewport(page: Page, loc: ReturnType<Page['getByRole']>) {
  await expect(loc).toBeVisible()
  const box = await loc.boundingBox()
  const vw = page.viewportSize()!.width
  expect(box, 'element rendered').not.toBeNull()
  expect(box!.x, 'left edge on screen').toBeGreaterThanOrEqual(0)
  expect(box!.x + box!.width, 'right edge on screen').toBeLessThanOrEqual(vw)
}
