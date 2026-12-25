import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, savePrice, signin } from '../fixtures/state.mjs'

// Journey for holding prices: what was paid for a holding is its cost, not its
// worth, so a new buy waits for a daily price. A month-old daily price keeps
// counting and shows how old it is until a newer one arrives.
// Throwaway user and a run-unique ticker, since prices are instance-wide
// reference data. Runs under desktop and mobile.

test.describe('holding prices', () => {
  test('a buy needs a daily price, an old one counts with its date until a newer one arrives', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `price-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const symbol = `QP${Date.now().toString(36).toUpperCase()}${testInfo.project.name.startsWith('mobile') ? 'M' : 'D'}`
    const acct = await post(cookie, '/accounts', {
      name: 'Price Brokerage', institution_slug: 'manual', account_type: 'investment', currency: 'USD', balance: '1000.00',
    })
    const asset = await post(cookie, '/assets/ensure', { symbol, kind: 'equity' })
    const monthAgo = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString().slice(0, 10)
    await post(cookie, `/accounts/${acct.data.id}/trades`, {
      kind: 'buy', asset_id: asset.data.id, quantity: '2', price: '30.00', trade_date: monthAgo,
    })

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    const row = page.getByRole('row').filter({ hasText: 'Price Brokerage' })
    // Only the 940 cash counts: the 30 paid per share is not a daily price.
    await expect(row).toContainText('940.00')
    await expect(row).toContainText(`No price yet: ${symbol}`)
    await expectNoOverflow(page)

    // A daily price from a month ago: 940 cash + 2 × 40 = 1,020.
    await savePrice({ symbol, kind: 'equity', price: '40.00', asOf: monthAgo })
    await page.reload()
    await expect(row).toContainText('1,020.00')
    await expect(row).toContainText('Oldest price')
    await expect(row.getByText('partial', { exact: true })).toHaveCount(0)
    await expect(row).not.toContainText('No price yet')
    await expectNoOverflow(page)
    await testInfo.attach('accounts-old-price', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    await page.goto('/insights')
    const band = page.getByRole('region', { name: 'Net worth', exact: true })
    await expect(band).toContainText('1,020.00')
    await expect(band).toContainText('Oldest price')

    await savePrice({ symbol, kind: 'equity', price: '50.25' })
    await page.reload()
    // 940 cash + 2 × 50.25 = 1,040.50, priced today.
    await expect(band).toContainText('1,040.50')
    await expect(band).not.toContainText('Oldest price')
    await page.goto('/accounts')
    await expect(row).toContainText('1,040.50')
    await expect(row).not.toContainText('Oldest price')
    await testInfo.attach('accounts-priced', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // 2 × 50.25 less the 60 paid.
    await page.goto(`/accounts/${acct.data.id}/holdings`)
    await expect(page.getByText('since bought')).toContainText('+$40.50 (67.5%)')
    await expect(page.getByRole('row').filter({ hasText: symbol })).toContainText('+$40.50 (67.5%)')
    await expectNoOverflow(page)
    await testInfo.attach('holdings-gain', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    const accounts = (await get(cookie, '/accounts')).data as { id: number; balance_complete: boolean; unpriced_assets: unknown[] }[]
    const a = accounts.find((x) => x.id === acct.data.id)!
    expect(a.balance_complete).toBe(true)
    expect(a.unpriced_assets).toEqual([])
  })
})
