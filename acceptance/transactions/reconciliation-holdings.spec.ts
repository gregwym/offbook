import { randomBytes } from 'node:crypto'
import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping, expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, savePrice, signin, withQAClient } from '../fixtures/state.mjs'

// A bank can list one stock grant by grant. No balance is recorded for such a
// holding, so Reconciliation adds its rows up and sets what has vested beside
// the ledger. The combined figure is only for reading: it never offers an
// adjustment, while a holding with a report of its own still does.

const DAY = 24 * 60 * 60 * 1000
const ago = (days: number) => new Date(Date.now() - days * DAY)
const date = (when: Date) => when.toISOString().slice(0, 10)

test('a brokerage account is compared holding by holding', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `recon-parts-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const account = (await post(cookie, '/accounts', {
    name: 'QA Stock Plan', institution_slug: 'manual', account_type: 'investment', currency: 'USD',
  })).data.id as number
  const asset: Record<string, number> = {}
  for (const symbol of ['QRPA', 'QRPB', 'QRPC']) {
    asset[symbol] = (await post(cookie, '/assets/ensure', { symbol, kind: 'equity', display_name: symbol })).data.id
    await savePrice({ symbol, kind: 'equity', price: '10.00' })
  }
  // The phone width that the page was designed at.
  if (page.viewportSize()!.width < 768) await page.setViewportSize({ width: 390, height: 844 })
  const reported = ago(1)
  const grants = [[35, 35], [9, 0], [6, 0]].map(([quantity, vested]) => ({ quantity: `${quantity}`, vested_quantity: `${vested}`, vesting_state: 'complete' }))
  await withQAClient(async (client: { query: (sql: string, values: unknown[]) => Promise<{ rows: { id: string }[] }> }) => {
    const item = `qa-recon-${randomBytes(6).toString('hex')}`
    const { rows } = await client.query(
      `INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc, institution_name, status, last_sync_status, last_synced_at)
       VALUES ($1, $2, '\\x00'::bytea, 'QA Plan Bank', 'active', 'ok', NOW()) RETURNING id`, [user.id, item])
    await client.query('UPDATE accounts SET plaid_item_id = $1, plaid_account_id = $2 WHERE id = $3', [item, `${item}-account`, account])
    await client.query(
      `INSERT INTO plaid_holding_links (account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, as_of, present,
        quantity, parts, vested_quantity, unvested_quantity, unknown_quantity, vesting_state, stock_plan)
       VALUES ($1, $2, 'qa-grants', 'QRPA', 'QA Grants', $3, false, $4, true, 50, $5, 35, 15, 0, 'complete', false)`,
      [account, rows[0].id, asset.QRPA, reported, JSON.stringify(grants)])
    await client.query(
      `INSERT INTO holding_vesting_evidence (user_id, account_id, asset_id, as_of, source, quantity, vested_quantity, unvested_quantity, unknown_quantity, currency, state, stock_plan)
       VALUES ($1, $2, $3, $4, 'plaid', 50, 35, 15, 0, 'USD', 'complete', false)`, [user.id, account, asset.QRPA, reported])
    // The bank says every day that the plan holds no cash.
    for (let days = 1; days <= 11; days++) {
      await client.query(
        `INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
         SELECT $1, $2, id, 0, $3, 'plaid' FROM assets WHERE symbol = 'USD' AND kind = 'fiat'`, [user.id, account, ago(days)])
    }
  })

  await signIn(page, user.email, user.password)
  const open = () => page.goto(`/accounts/${account}/reconciliation`)
  const line = (symbol: string) => page.getByLabel(`${symbol} ledger and report`)
  const shot = async (name: string) => {
    await expectNoOverflow(page)
    await expectNoClipping(page, name)
    await page.evaluate(() => window.scrollTo(0, 0))
    await page.screenshot({ path: testInfo.outputPath(`${name}.png`), fullPage: true })
  }

  // Only the bank's report: the cash row can match, the stock cannot be compared.
  await open()
  await expect(line('QRPA')).toContainText('35 vested shares')
  await expect(line('QRPA')).toContainText('50 total · 15 unvested')
  await expect(line('QRPA')).toContainText('No transactions')
  await expect(line('QRPA')).toContainText('Can’t compare yet')
  await expect(page.getByText('Import a statement with QRPA transactions to compare the 35 vested shares.')).toBeVisible()
  await expect(page.getByRole('region', { name: 'RSUs' })).toContainText('Not in your balance')
  await expect(page.getByRole('region', { name: 'RSUs' })).toContainText('15 unvested')
  await expect(line('USD')).toContainText('Matched')
  await expect(page.getByText('Matched', { exact: true }).filter({ visible: true })).toHaveCount(1)
  await expect(page.getByText('Vested shares and cash')).toBeVisible()
  const history = page.getByText(/^Balance history \(11\)/)
  await expect(page.getByRole('button', { name: 'View reports' })).toBeHidden()
  await shot('bank-only')

  // Reports that repeat one balance take one line until they are opened.
  await history.click()
  await expect(page.getByText('USD cash · $0.00 unchanged')).toBeVisible()
  await shot('history')
  await page.getByRole('button', { name: 'View reports' }).click()
  const each = page.viewportSize()!.width < 768
    ? page.getByRole('list', { name: 'Recorded balances' }).getByRole('listitem')
    : page.getByRole('table').locator('tbody').getByRole('row')
  await expect(each).toHaveCount(12)
  await shot('history-open')

  // Two shares too many on the ledger, beside one holding that matches and one
  // that its owner reported and can settle.
  await withQAClient(async (client: { query: (sql: string, values: unknown[]) => Promise<unknown> }) => {
    for (const [symbol, quantity] of [['QRPA', 37], ['QRPB', 12], ['QRPC', 5]] as const) {
      await client.query(
        `INSERT INTO transactions (user_id, account_id, asset_id, amount, description, transaction_date, source) VALUES ($1, $2, $3, $4, $5, $6, 'csv')`,
        [user.id, account, asset[symbol], quantity, `QA ${symbol} shares`, date(ago(20))])
    }
    for (const [symbol, quantity] of [['QRPB', 12], ['QRPC', 8]] as const) {
      await client.query(
        `INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source) VALUES ($1, $2, $3, $4, $5, 'statement')`,
        [user.id, account, asset[symbol], quantity, `${date(ago(2))}T00:00:00Z`])
    }
  })
  await open()
  await expect(page.getByText('2 differences')).toBeVisible()
  await expect(line('QRPA')).toContainText('37 shares')
  await expect(line('QRPA')).toContainText('−2 shares')
  await expect(line('QRPA')).toContainText('More in your ledger')
  await expect(page.getByText('Review QRPA transactions. This report can’t be used to post an adjustment.')).toBeVisible()
  await expect(line('QRPB')).toContainText('Matched')
  await expect(line('QRPC')).toContainText('+3 shares')
  // One holding can be settled, and it is not the one listed in parts.
  await expect(page.getByRole('button', { name: 'Preview adjustment' })).toHaveCount(1)
  await expect(page.getByRole('button', { name: 'Preview all adjustments' })).toHaveCount(0)
  await shot('differences')

  await page.getByRole('button', { name: 'Preview adjustment' }).click()
  await expect(page.getByText(/^Add 3 QRPC shares on /)).toBeVisible()
  await shot('preview')
  await page.getByRole('button', { name: 'Confirm adjustment' }).click()
  await expect(line('QRPC')).toContainText('Matched')
  await expect(page.getByText('1 difference', { exact: true })).toBeVisible()

  // Reading the page recorded nothing for the holding listed in parts.
  const { checkpoints } = (await get(cookie, `/accounts/${account}/reconciliation`)).data as { checkpoints: { asset_id: number }[] }
  expect(checkpoints.filter((cp) => cp.asset_id === asset.QRPA)).toHaveLength(0)
})
