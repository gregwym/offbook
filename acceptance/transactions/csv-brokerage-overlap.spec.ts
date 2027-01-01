import { expect, test, type Page } from '@playwright/test'
import { randomBytes } from 'node:crypto'
import { signIn } from '../fixtures/session.mjs'
import { expectInViewport, expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin, withQAClient } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { withoutAI } from '../fixtures/statementAI.mjs'
import { readAgain } from '../fixtures/importFile.mjs'

// A brokerage account that a bank connection keeps, and the owner's CSV of the
// same account (#1203). The bank has the recent trades and dividends already.
// The preview gives the result first, asks nothing that it can settle, and
// asks about a trade only when its cash differs by more than a fee. Desktop and a narrow phone.

withoutAI(test)

type Client = { query: (sql: string, values: unknown[]) => Promise<{ rows: { id: string }[] }> }

const reportDay = '2026-11-20'
const cashFlows = [
  ['2026-11-04', 'Dividend A', '12.10'], ['2026-11-05', 'Dividend B', '8.40'],
  ['2026-11-06', 'Dividend C', '3.25'], ['2026-11-12', 'Interest', '0.75'],
]

async function brokerage(suite: string) {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite })
  const cookie = await signin(user.email, user.password)
  const tag = randomBytes(3).toString('hex').toUpperCase()
  const [one, two] = [`QO${tag}`, `QT${tag}`]
  for (const symbol of [one, two]) await post(cookie, '/assets/ensure', { symbol, kind: 'equity', display_name: symbol })
  const account = (await post(cookie, '/accounts', { name: 'Overlap Brokerage', institution_slug: 'manual', account_type: 'investment', currency: 'USD' })).data.id as number
  const trades = [
    ['2026-11-04', 'Reinvest A', one, '0.121', '-12.10'], ['2026-11-05', 'Reinvest B', two, '0.168', '-8.40'], ['2026-11-06', 'Reinvest C', one, '0.0325', '-3.25'],
    ['2026-10-25', 'Buy A', one, '2', '-200.00'], ['2026-10-25', 'Buy B', two, '3', '-150.00'],
  ]
  await withQAClient(async (client: Client) => {
    const id = async (sql: string, values: unknown[]) => (await client.query(sql, values)).rows[0].id
    const asset = Object.fromEntries(await Promise.all([one, two, 'USD'].map(async (symbol) =>
      [symbol, await id('SELECT id FROM assets WHERE symbol = $1 AND kind = $2', [symbol, symbol === 'USD' ? 'fiat' : 'equity'])])))
    // description_clean is set as for any imported flow. Without it the server's
    // one-time cleanup, 30 seconds after its start, changes these rows and a
    // preview taken before that must be reviewed again.
    const book = (symbol: string, kind: string, amount: string, day: string, name: string, pair?: string) => id(
      `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description, transfer_pair_id, description_clean)
       VALUES ($1, $2, $3, $4, $5, $6, 'plaid', $7, $8, $9) RETURNING id`, [user.id, account, asset[symbol], kind, amount, day, name, pair ?? null, kind === 'flow' ? name : null])
    for (const [day, name, symbol, units, cash] of trades) {
      const shares = await book(symbol, 'trade_leg', units, day, `BANK ${name}`)
      const money = await book('USD', 'trade_leg', cash, day, `BANK ${name}`, shares)
      await client.query('UPDATE transactions SET transfer_pair_id = $1 WHERE id = $2', [money, shares])
    }
    for (const [day, name, amount] of cashFlows) await book('USD', 'flow', amount, day, `BANK ${name}`)
    // What the bank held on the report day, and the opening worked out from it.
    for (const [symbol, held, opening] of [[one, '10', '7.8465'], [two, '4', '0.832'], ['USD', '100', '449.25']]) {
      const report = await id(
        `INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
         VALUES ($1, $2, $3, $4, $5, 'plaid') RETURNING id`, [user.id, account, asset[symbol], held, `${reportDay}T18:00:00Z`])
      await client.query(
        `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description, caused_by_observation_id)
         VALUES ($1, $2, $3, 'opening_balance', $4, '2026-10-25', 'system', 'Opening balance', $5)`, [user.id, account, asset[symbol], opening, report])
      await client.query('INSERT INTO positions (user_id, account_id, asset_id, quantity) VALUES ($1, $2, $3, $4)', [user.id, account, asset[symbol], held])
    }
  })
  const file = (cashOf: (name: string, cash: string) => string = (_, cash) => cash) => [
    'Date,Description,Activity,Symbol,Quantity,Amount',
    '2026-09-01,Deposit from bank,Deposit,,,3000.00',
    `2026-09-04,Early buy,Buy,${one},3,-300.00`,
    '2026-09-30,Early interest,Interest,,,1.25',
    ...trades.map(([day, name, symbol, units, cash]) => `${day},${name},Buy,${symbol},${units},${cashOf(name, cash)}`),
    ...cashFlows.map(([day, name, amount]) => `${day},${name},${name.split(' ')[0]},,,${amount}`),
  ].join('\n')
  const held = async () => {
    const { data } = await get(cookie, `/accounts/${account}`)
    return Object.fromEntries(data.positions.map((p: { symbol: string; quantity: string }) => [p.symbol, Number(p.quantity)]))
  }
  return { user, cookie, account, one, two, file, held }
}

async function preview(page: Page, body: string) {
  await accountAction(page, 'Import transactions', 'Overlap Brokerage')
  const dialog = page.getByRole('dialog')
  await dialog.locator('input[type=file]').setInputFiles({ name: 'activity.csv', mimeType: 'text/csv', buffer: Buffer.from(body) })
  await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
  return dialog
}

test('a CSV that overlaps the bank asks nothing and keeps the balances', async ({ page }, testInfo) => {
  const { user, cookie, account, one, two, file, held } = await brokerage(`overlap-${testInfo.project.name}`)
  const before = await held()
  expect(before).toEqual({ [one]: 10, [two]: 4, USD: 100 })
  await signIn(page, user.email, user.password)
  await page.goto('/accounts')
  const dialog = await preview(page, file())

  const result = dialog.getByRole('region', { name: 'Import result' })
  await expect(result).toContainText('3 new')
  await expect(result).toContainText('9 in your ledger already')
  await expect(result).toContainText('Today’s balances stay the same.')
  await expect(result).toContainText('Nothing to decide.')
  // No question is open anywhere, and what was settled is folded.
  await expect(dialog.getByRole('region', { name: 'Already in your ledger?' })).toHaveCount(0)
  await expect(dialog.getByRole('combobox', { name: /Handle|Balance for|Activity for|Adjustment/ })).toHaveCount(0)
  await expectInViewport(page, result)
  await expectNoOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('overlap-result.png'), fullPage: true })
  for (const title of ['9 lines are in your ledger already', '3 lines fill in the past', 'Past balances', 'Something read wrong?']) {
    const fold = dialog.locator('details').filter({ has: page.locator('summary', { hasText: title }) })
    await expect(fold).not.toHaveAttribute('open', '')
    await fold.locator('summary').click()
    await fold.scrollIntoViewIfNeeded()
    await expectNoOverflow(page)
  }
  const past = dialog.locator('details').filter({ hasText: 'Past balances' })
  await expect(past).toContainText(`${one}Starting balance: 7.8465`)
  await expect(past).not.toContainText('Asset #')
  await page.screenshot({ path: testInfo.outputPath('overlap-details.png'), fullPage: true })

  await dialog.getByRole('button', { name: 'Import 3 new' }).click()
  await expect(dialog).toBeHidden()
  expect(await held()).toEqual(before)

  await preview(page, file())
  await readAgain(page)
  await expect(result).toContainText('0 new')
  await expect(result).toContainText('12 in your ledger already')
  await expect(dialog.getByRole('button', { name: 'Import 0 new', exact: true })).toBeDisabled()

  const entry = dialog.getByRole('region', { name: 'Import history' }).getByRole('listitem').filter({ hasText: 'activity.csv', hasNotText: 'Preview ready' })
  await entry.getByRole('button', { name: 'Undo import' }).click()
  await entry.getByRole('button', { name: 'Yes, undo import' }).click()
  await expect(entry).toContainText(/Undone/)
  expect(await held()).toEqual(before)
  const names = (await get(cookie, `/transactions?account_id=${account}&limit=50`)).data.map((t: { description: string }) => t.description)
  expect(names).not.toContain('Deposit from bank')
})

test('a trade with different cash is the only question, and one answer settles it', async ({ page }, testInfo) => {
  const { user, file, held } = await brokerage(`overlap-ask-${testInfo.project.name}`)
  const before = await held()
  await signIn(page, user.email, user.password)
  await page.goto('/accounts')
  // Buy A differs by a fee, which needs no answer.
  const cash: Record<string, string> = { 'Buy A': '-201.00', 'Buy B': '-160.00' }
  const dialog = await preview(page, file((name, printed) => cash[name] ?? printed))

  const result = dialog.getByRole('region', { name: 'Import result' })
  await expect(result).toContainText('1 waiting for you')
  await expect(result).toContainText('1 thing to decide below. The rest is ready.')
  const question = dialog.getByRole('region', { name: 'Already in your ledger?' })
  await expect(question).toContainText('the same units on this day with different cash')
  const answer = question.getByRole('combobox', { name: /Handle line/ })
  await expect(answer).toHaveCount(1)
  await expect(question.getByRole('checkbox')).toHaveCount(0)
  await answer.scrollIntoViewIfNeeded()
  await expectInViewport(page, answer)
  await expectNoOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('overlap-question.png'), fullPage: true })

  await answer.selectOption({ index: 1 })
  await expect(result).toContainText('Nothing to decide.')
  await expect(result).toContainText('9 in your ledger already')
  // The answer stays where it was given.
  await expect(answer).not.toHaveValue('0')
  await dialog.getByRole('button', { name: 'Import 3 new' }).click()
  await expect(dialog).toBeHidden()
  expect(await held()).toEqual(before)
})

test('an order that the bank has only a part of adds the rest', async ({ page }, testInfo) => {
  const { user, two, file, held } = await brokerage(`overlap-part-${testInfo.project.name}`)
  const before = await held()
  await signIn(page, user.email, user.password)
  await page.goto('/accounts')
  const whole = file().replace(`Buy B,Buy,${two},3,-150.00`, `Buy B,Buy,${two},5,-250.00`)
  const dialog = await preview(page, whole)

  const result = dialog.getByRole('region', { name: 'Import result' })
  await expect(result).toContainText('4 new')
  await expect(result).toContainText('8 in your ledger already')
  await expect(result).toContainText('Today’s balances stay the same.')
  await expect(result).toContainText('Nothing to decide.')
  const line = dialog.getByRole('row').filter({ hasText: 'Buy B' })
  await expect(line).toContainText('The file has 5. Your ledger has 3 of them already, so this adds the rest.')
  await expect(line).toContainText(`2 ${two}`)
  await expect(line).toContainText('−$100.00')
  await line.scrollIntoViewIfNeeded()
  await expectNoOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('overlap-part.png'), fullPage: true })
  await dialog.getByRole('button', { name: 'Import 4 new' }).click()
  await expect(dialog).toBeHidden()
  expect(await held()).toEqual(before)

  await preview(page, whole)
  await readAgain(page)
  await expect(result).toContainText('0 new')
  await expect(result).toContainText('12 in your ledger already')
})

test('a stock split keeps the balances and the text below the table is no error', async ({ page }, testInfo) => {
  const { user, cookie, account, two, file, held } = await brokerage(`overlap-split-${testInfo.project.name}`)
  const before = await held()
  await signIn(page, user.email, user.password)
  await page.goto('/accounts')
  const dialog = await preview(page, [file(),
    `2026-09-10,Example fund split ratio 2:1,Stock split,${two},0.4,0.00`,
    `2026-09-11,Example fund unit change,Misc,${two},0.2,0.00`,
    ',"Example prices may be delayed, see the terms.",,,,', ',Second line of the terms,,,,'].join('\n'))

  const result = dialog.getByRole('region', { name: 'Import result' })
  await expect(result).toContainText('4 new')
  await expect(result).toContainText('1 waiting for you')
  await expect(result).not.toContainText('skipped')
  await expect(dialog).not.toContainText('no date')
  await expect(dialog).toContainText('14 rows read')
  const notes = dialog.locator('details').filter({ has: page.locator('summary', { hasText: '2 lines are notes, not transactions' }) })
  await expect(notes).not.toHaveAttribute('open', '')
  const answer = dialog.getByRole('combobox', { name: 'Activity for line 15' })
  await answer.scrollIntoViewIfNeeded()
  await expectNoOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('split-question.png'), fullPage: true })

  await answer.selectOption({ label: 'Stock split' })
  await expect(result).toContainText('5 new')
  await expect(result).toContainText('Today’s balances stay the same.')
  await expect(result).toContainText('Nothing to decide.')
  await notes.locator('summary').click()
  await notes.scrollIntoViewIfNeeded()
  await expect(notes).toContainText('see the terms.')
  await expectNoOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('split-notes.png'), fullPage: true })

  await dialog.getByRole('button', { name: 'Import 5 new' }).click()
  await expect(dialog).toBeHidden()
  expect(await held()).toEqual(before)
  const { data } = await get(cookie, `/transactions?account_id=${account}&limit=50`)
  const { data: categories } = await get(cookie, '/categories')
  const slug = (id: number) => categories.find((c: { id: number }) => c.id === id)?.slug
  const splits = data.filter((t: { category_id: number }) => slug(t.category_id) === 'stock-splits')
  expect(splits.map((t: { amount: string; transaction_date: string }) => `${t.transaction_date.slice(0, 10)} ${Number(t.amount)}`).sort()).toEqual(['2026-09-10 0.4', '2026-09-11 0.2'])

  await page.goto(`/investments?period=custom&from=2026-09-01&to=2026-11-20&account=${account}`)
  await expectNoOverflow(page)
})
