import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'
import { closeTx, openTx, txRow } from '../fixtures/transactionRow.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { withoutAI } from '../fixtures/statementAI.mjs'

// Cleaned merchant names (#588). A statement CSV lists one café under two
// store numbers. After import both rows lead with the same readable name
// (the bank string stays visible), and Insights → Spending → Merchants shows the
// café once with both amounts summed. Throwaway user; runs under both the
// desktop and the narrow mobile project.

withoutAI(test)

test.describe('cleaned merchant names', () => {
  test('one café under two store numbers is one merchant', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `merchant-clean-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    await post(cookie, '/accounts', {
      name: 'Clean Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })
    const now = new Date()
    // Stay within the current month and not after today, so the journey holds on the first days of a month.
    const day = (n: number) =>
      `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-${String(Math.min(n, now.getUTCDate())).padStart(2, '0')}`
    const csv = [
      'Date,Description,Amount',
      `${day(1)},SQ *BLUE BTL 0412,-6.50`,
      `${day(2)},SQ *BLUE BTL 0415,-7.25`,
      `${day(3)},TST* JOE'S PIZZA #22,-18.40`,
    ].join('\n')

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    await accountAction(page, 'Import transactions')
    await page.locator('select').first().selectOption({ label: 'Clean Checking' })
    await page.locator('input[type=file]').setInputFiles({ name: 'cafe.csv', mimeType: 'text/csv', buffer: Buffer.from(csv) })
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await page.getByRole('button', { name: 'Import 3 new' }).click()
    await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()

    // The list leads with the cleaned name; opening a row shows the raw bank
    // string.
    await page.goto('/transactions')
    for (const raw of ['SQ *BLUE BTL 0412', 'SQ *BLUE BTL 0415']) {
      await expect(txRow(page, raw).getByText('Blue Btl', { exact: true })).toBeVisible()
      await expect((await openTx(page, raw)).getByText(raw, { exact: true })).toBeVisible()
      await closeTx(page)
    }
    await expect(txRow(page, "TST* JOE'S PIZZA #22").getByText("Joe's Pizza", { exact: true })).toBeVisible()
    await testInfo.attach(`${testInfo.project.name}-cleaned-list`, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await expectNoOverflow(page)

    // Top merchants: one café row, both visits, summed exactly.
    await page.goto('/insights')
    await page.getByRole('button', { name: 'Merchants', exact: true }).click()
    const merchants = page.getByRole('list', { name: 'Top merchants' })
    const cafe = merchants.getByRole('listitem').filter({ hasText: 'Blue Btl' })
    await expect(cafe).toHaveCount(1)
    await expect(cafe).toContainText('×2')
    await expect(cafe).toContainText('13.75')
    await expect(merchants.getByRole('listitem').filter({ hasText: "Joe's Pizza" })).toContainText('18.40')
    await expect(merchants.getByRole('listitem')).toHaveCount(2)
    await merchants.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-top-merchants`, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await expectNoOverflow(page)

    const top = (await get(cookie, '/dashboard/top-merchants?limit=20')).data as { merchant: string, amount: string, count: number }[]
    expect(top.find((m) => m.merchant === 'Blue Btl')).toMatchObject({ amount: '13.75', count: 2 })
  })
})
