import { randomBytes } from 'node:crypto'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { accountAction } from '../fixtures/accountRow.mjs'
import { expectNoClipping, expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { createThrowawayUser, post, signin, withQAClient } from '../fixtures/state.mjs'

// Hiding an account (ADR 0059): one click takes it out of the pages, the
// bank's other account stays, and one click brings it back as it was. What
// every read leaves out is covered by backend/internal/router/hidden_account_test.go.

const BANK = 'QA Sample Bank'
const HIDDEN = 'QA Joint Card'

async function shot(page: Page, testInfo: TestInfo, name: string) {
  await expectNoOverflow(page)
  await expectNoClipping(page, name)
  await page.screenshot({ path: testInfo.outputPath(`${name}.png`), fullPage: true, animations: 'disabled' })
}

test('hide an account, find it hidden, and show it again', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `hidden-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const account = async (name: string, account_type: string, balance: string) =>
    (await post(cookie, '/accounts', { name, institution_slug: 'manual', account_type, currency: 'USD', balance })).data.id as number
  const checking = await account('QA Checking', 'checking', '2000')
  const card = await account(HIDDEN, 'credit_card', '-450')
  const item = `qa-hidden-${randomBytes(6).toString('hex')}`
  await withQAClient(async (client) => {
    await client.query(
      `INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc, institution_name, status, last_sync_status, last_synced_at)
       VALUES ($1, $2, '\\x00'::bytea, $3, 'active', 'ok', NOW())`, [user.id, item, BANK])
    await client.query('UPDATE accounts SET plaid_item_id = $1 WHERE id = ANY($2)', [item, [checking, card]])
  })
  for (const [id, name, amount] of [[checking, 'Corner Cafe', '-12'], [card, 'Harbor Bistro', '-45']] as const) {
    await post(cookie, '/transactions', { account_id: id, amount, transaction_date: new Date().toISOString().slice(0, 10), description: name, merchant_name: name })
  }

  await signIn(page, user.email, user.password)
  await page.goto('/accounts')
  const summary = page.getByLabel('Accounts summary')
  await expect(summary).toContainText('Liabilities')
  const before = await summary.innerText()

  await page.getByRole('button', { name: `Manage ${HIDDEN}`, exact: true }).click()
  await expect(page.getByRole('menuitem', { name: 'Hide account' })).toBeVisible()
  await shot(page, testInfo, '1-menu')
  await page.getByRole('menuitem', { name: 'Hide account' }).click()
  const section = page.getByText('Hidden accounts (1)')
  await expect(section).toBeVisible()
  await expect(page.getByRole('link', { name: HIDDEN, exact: true })).toHaveCount(0)
  await expect(page.getByRole('link', { name: 'QA Checking', exact: true })).toBeVisible()
  await expect(summary).not.toContainText('Liabilities−')
  await expect(page.getByText(HIDDEN)).toBeHidden() // the section starts closed
  await shot(page, testInfo, '2-hidden')

  await section.click()
  await expect(page.getByRole('listitem').filter({ hasText: HIDDEN })).toContainText(`${BANK} · Still syncing`)
  await shot(page, testInfo, '3-hidden-open')

  await page.goto('/transactions')
  await expect(page.getByText('Corner Cafe').first()).toBeVisible()
  await expect(page.getByText('Harbor Bistro')).toHaveCount(0)
  await page.goto(`/transactions?account_id=${card}`)
  await expect(page).toHaveURL(/\/transactions$/)
  await expect(page.getByText('Corner Cafe').first()).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)

  await page.goto('/settings/institutions')
  await expect(page.getByText(`Hidden: ${HIDDEN}`)).toBeVisible()
  await shot(page, testInfo, '4-settings')

  // An old link, or another tab that still lists the account.
  await page.goto(`/accounts/${card}`)
  await expect(page.getByText('This account is hidden and still syncing.')).toBeVisible()
  await expect(page.getByText('Harbor Bistro')).toHaveCount(0)
  await shot(page, testInfo, '5-old-link')
  await page.getByRole('button', { name: 'Show account' }).click()
  await expect(page.getByText('Harbor Bistro').first()).toBeVisible()

  // From the account's own page, then back from the list.
  await page.getByRole('button', { name: `Manage ${HIDDEN}`, exact: true }).click()
  await page.getByRole('menuitem', { name: 'Hide account' }).click()
  await expect(page).toHaveURL(/\/accounts$/)
  await page.getByText('Hidden accounts (1)').click()
  await page.getByRole('button', { name: `Show ${HIDDEN}` }).click()
  await expect(page.getByRole('link', { name: HIDDEN, exact: true })).toBeVisible()
  await expect(page.getByText(/Hidden accounts/)).toHaveCount(0)
  await expect.poll(() => summary.innerText()).toBe(before)
  await accountAction(page, 'Edit account', HIDDEN)
  await expect(page.getByRole('dialog').getByRole('checkbox', { name: 'Active' })).toHaveCount(0)
  await shot(page, testInfo, '6-edit')
})
