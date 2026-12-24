import { execFileSync } from 'node:child_process'
import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectInViewport, expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'
import { closeTx, openTx, txRow } from '../fixtures/transactionRow.mjs'

// TX-03 (#513): a transaction the bank hasn't posted yet is marked "pending"
// in the list, and the user is told their edits carry over when it posts.
// Pending rows only come from Plaid, so the fixture creates an ordinary row
// through the API and flags it pending in the isolated QA database (the
// pending -> posted carry-over itself is covered by the Go sync test).
// Throwaway user; runs under desktop and mobile projects.

test.describe('pending transactions', () => {
  test('pending chip renders, explains carry-over and fits on mobile', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `pending-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const acct = (await post(cookie, '/accounts', {
      name: 'Pending Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id
    const now = new Date()
    const day = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
    const tx = (description: string, amount: string) =>
      post(cookie, '/transactions', { account_id: acct, amount, description, transaction_date: day, source: 'csv' })
    const pendingID = (await tx('QAPEND Corner Cafe', '-12.50')).data.id as number
    await tx('QAPEND Posted Grocer', '-40.00')
    markPending(pendingID)

    await signIn(page, user.email, user.password)
    await page.goto('/transactions')
    const row = txRow(page, 'QAPEND Corner Cafe')
    const posted = txRow(page, 'QAPEND Posted Grocer')
    await expect(row).toBeVisible()
    const chip = row.getByText('Pending', { exact: true })
    await expect(chip).toBeVisible()
    await expect(posted.getByText('Pending', { exact: true })).toHaveCount(0)
    await expectInViewport(page, chip)
    const drawer = await openTx(page, 'QAPEND Corner Cafe')
    await expectInViewport(page, drawer.getByText(/Your edits will carry over when it posts/))
    await closeTx(page)
    await expectNoOverflow(page)
    await testInfo.attach('pending-row', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // The API carries the flag; ordinary rows default to posted.
    const list = await get(cookie, `/transactions?account_id=${acct}`)
    const apiRow = list.data.find((t: { id: number }) => t.id === pendingID)
    expect(apiRow.pending).toBe(true)
    expect(list.data.find((t: { id: number }) => t.id !== pendingID).pending).toBe(false)
  })
})

// markPending flips the seeded row to pending in the QA database. The QA
// stack publishes Postgres on 15432 (docker-compose.qa.yml).
function markPending(id: number) {
  const url = process.env.ACCEPTANCE_DATABASE_URL ?? 'postgres://offbook:offbook@localhost:15432/offbook_qa'
  execFileSync('psql', [url, '-v', 'ON_ERROR_STOP=1', '-qc', `UPDATE transactions SET pending = true WHERE id = ${Number(id)}`])
}
