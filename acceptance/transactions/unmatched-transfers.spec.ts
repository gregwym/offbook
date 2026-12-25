import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'

// Unmatched transfer hint journey: a reported balance that does not match the
// ledger lists one-sided Transfers-category rows from that period under the
// difference, and the transaction row opens focused. Transactions has no
// Possible transfers entry. Throwaway user; desktop and mobile projects.

test.describe('unmatched transfers on reconciliation', () => {
  test('a one-sided transfer explains a balance difference and opens from the row', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `unmatched-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const cats = (await get(cookie, '/categories')).data as { id: number; slug: string }[]
    const transfer = cats.find((c) => c.slug === 'transfer')
    if (!transfer) throw new Error('category transfer missing')

    const day = (offset: number) => {
      const d = new Date()
      d.setUTCDate(d.getUTCDate() - offset)
      return d.toISOString().slice(0, 10)
    }
    const accountID = (await post(cookie, '/accounts', {
      name: 'Unmatched Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    // First report establishes the opening balance, so a later report leaves
    // a visible difference instead of adjusting the ledger.
    await post(cookie, `/accounts/${accountID}/balance`, { balance: '1000.00', as_of: day(30) })
    const moved = (await post(cookie, '/transactions', {
      account_id: accountID, amount: '-250.00', description: 'QA Move to external',
      transaction_date: day(0), source: 'csv', category_id: transfer.id,
    })).data.id as number
    await post(cookie, `/accounts/${accountID}/balance`, { balance: '500.00' })

    const report = (await get(cookie, `/accounts/${accountID}/reconciliation`)).data
    const latest = report.checkpoints.find((cp: { latest?: boolean }) => cp.latest)
    expect(latest.difference).not.toBe('0')
    expect(latest.unmatched_transfers).toHaveLength(1)
    expect(latest.unmatched_transfers[0].id).toBe(moved)
    expect(latest.unmatched_transfers[0].description).toBe('QA Move to external')

    await signIn(page, user.email, user.password)
    await page.goto(`/accounts/${accountID}/reconciliation`)
    await expect(page.getByRole('heading', { name: 'Transfers with no matching entry on the other side' })).toBeVisible()
    await expect(page.getByText('These may explain the difference. Nothing is changed.')).toBeVisible()
    const row = page.getByRole('listitem').filter({ has: page.getByRole('link', { name: /^Open QA Move to external / }) }).first()
    await expect(row).toContainText('−$250.00')
    await expectNoOverflow(page)
    await snap(page, testInfo, 'reconciliation-unmatched')

    await row.getByRole('link').click()
    await page.waitForURL(new RegExp(`/accounts/${accountID}\\?transaction=${moved}$`))
    await expect(page.getByRole('button', { name: 'Show all transactions' })).toBeVisible()
    const focused = page.locator(`#transaction-${moved}`)
    await expect(focused).toHaveAttribute('data-focused', 'true')
    await expect(focused).toContainText('QA Move to external')
    await snap(page, testInfo, 'transaction-focused')

    await page.goto('/transactions')
    await expect(page.getByText('QA Move to external').locator('visible=true').first()).toBeVisible()
    await expect(page.getByRole('button', { name: /possible transfers/i })).toHaveCount(0)
    await expect(page.getByText(/possible transfers/i)).toHaveCount(0)
  })
})

async function snap(page: Page, testInfo: TestInfo, name: string) {
  await testInfo.attach(name, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
}
