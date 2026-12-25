import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { call, createThrowawayUser, get, post, savePrice, signin, withQAClient } from '../fixtures/state.mjs'

// Household half of the missing-exchange-rate journey (#601; personal is
// #599). A household owner shares a USD account and a foreign-currency
// account with no FX rate on file, and keeps a second foreign account
// private. /h/insights must flag net worth partial, name only the shared
// currency ("No exchange rate yet: HUF → USD"), never the private one, and a
// saved rate must complete the household headline to the cent. Rates are
// instance-wide reference data, so each project uses its own currencies, none
// shared with transactions/fx-rate.spec.ts. Runs under desktop and mobile.

test.describe('household missing exchange rate', () => {
  test('partial household net worth names the shared currency until its rate arrives', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const mobile = testInfo.project.name.startsWith('mobile')
    // HUF 100,000 at 0.0028 = 280.00; PLN 1,000 at 0.25 = 250.00.
    const fx = mobile
      ? { ccy: 'PLN', balance: '1000.00', rate: '0.25', total: '1,250.00', priv: 'RON' }
      : { ccy: 'HUF', balance: '100000.00', rate: '0.0028', total: '1,280.00', priv: 'BGN' }
    const householdID = await withQAClient(async (client) => {
      const r = await client.query(
        "INSERT INTO households (name, created_at, updated_at) VALUES ('FX Household', NOW(), NOW()) RETURNING id",
      )
      return Number(r.rows[0].id)
    })
    const user = await createThrowawayUser({ suite: `hhfx-${testInfo.project.name}`, householdID, role: 'owner' })
    const cookie = await signin(user.email, user.password)
    const usd = await post(cookie, '/accounts', {
      name: 'HH Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD', balance: '1000.00',
    })
    const foreign = await post(cookie, '/accounts', {
      name: `HH ${fx.ccy} Savings`, institution_slug: 'manual', account_type: 'savings', currency: fx.ccy, balance: fx.balance,
    })
    await post(cookie, '/accounts', {
      name: `Private ${fx.priv} Stash`, institution_slug: 'manual', account_type: 'savings', currency: fx.priv, balance: '500.00',
    })
    await call(cookie, 'PUT', `/accounts/${usd.data.id}/shares`, { household_id: householdID, visibility: 'balance_only' })
    await call(cookie, 'PUT', `/accounts/${foreign.data.id}/shares`, { household_id: householdID, visibility: 'balance_only' })
    const before = (await get(cookie, '/dashboard/summary?scope=household')).data
    test.skip(before.net_worth_complete, `${fx.ccy} already has a fresh rate on this instance`)
    expect(before.net_worth_unpriced.map((u: { symbol: string }) => u.symbol)).toEqual([fx.ccy])

    await signIn(page, user.email, user.password)
    await page.goto('/h/insights')
    const band = page.getByRole('region', { name: 'Net worth', exact: true })
    await expect(band).toContainText('1,000.00')
    await expect(band.getByText('partial', { exact: true }).first()).toBeVisible()
    await expect(band).toContainText(`No exchange rate yet: ${fx.ccy} → USD`)
    // The private account's currency is never named in household scope.
    await expect(page.locator('body')).not.toContainText(fx.priv)
    await expectNoOverflow(page)
    await testInfo.attach('h-insights-needs-rate', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    await savePrice({ symbol: fx.ccy, kind: 'fiat', price: fx.rate })
    await page.reload()
    await expect(band).toContainText(fx.total)
    await expect(band.getByText(/No exchange rate/)).toHaveCount(0)
    await testInfo.attach('h-insights-complete', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    const after = (await get(cookie, '/dashboard/summary?scope=household')).data
    expect(after.net_worth_complete).toBe(true)
    expect(after.net_worth_unpriced).toEqual([])
    expect(Number(after.net_worth)).toBeCloseTo(Number(fx.total.replace(',', '')), 6)
  })
})
