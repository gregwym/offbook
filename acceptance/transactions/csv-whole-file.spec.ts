import { expect, test, type Page } from '@playwright/test'
import { randomBytes } from 'node:crypto'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, deleteThrowawayUsers, get, post, signin, withQAClient } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { readAgain } from '../fixtures/importFile.mjs'
import { withStatementAI } from '../fixtures/statementAI.mjs'

// One brokerage file with everything that used to need the owner (#1203): lines
// that move nothing, cash rounded to the cent, one line for two bank trades,
// new stocks and funds, and a company with a new ticker. Three files say the
// same in three ways. Nothing is left to decide, and only what is new counts.

type Client = { query: (sql: string, values: unknown[]) => Promise<{ rows: { id: string }[] }> }
type Codes = { held: string; other: string; fund: string; stock: string; old: string; now: string }

async function brokerage(suite: string, parts: number[]) {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  await withQAClient((client: Client) => client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id]))
  const cookie = await signin(user.email, user.password)
  const tag = randomBytes(3).toString('hex').toUpperCase()
  const codes: Codes = { held: `QH${tag}`, other: `QO${tag}`, fund: `QF${tag}`, stock: `QS${tag}`, old: `QA${tag}`, now: `QZ${tag}` }
  for (const symbol of [codes.held, codes.other]) await post(cookie, '/assets/ensure', { symbol, kind: 'equity', display_name: symbol })
  const account = (await post(cookie, '/accounts', { name: 'Whole File Brokerage', institution_slug: 'manual', account_type: 'investment', currency: 'USD' })).data.id as number
  await withQAClient(async (client: Client) => {
    const id = async (sql: string, values: unknown[]) => (await client.query(sql, values)).rows[0].id
    const asset = Object.fromEntries(await Promise.all([codes.held, codes.other, 'USD'].map(async (symbol) =>
      [symbol, await id('SELECT id FROM assets WHERE symbol = $1 AND kind = $2', [symbol, symbol === 'USD' ? 'fiat' : 'equity'])])))
    const book = (symbol: string, amount: string, day: string, name: string, pair?: string) => id(
      `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description, transfer_pair_id)
       VALUES ($1, $2, $3, 'trade_leg', $4, $5, 'plaid', $6, $7) RETURNING id`, [user.id, account, asset[symbol], amount, day, name, pair ?? null])
    // The bank lists an order that filled in parts, and cash to 4 places.
    const fills = [
      ...parts.map((units, i) => ['2026-11-04', `BANK fill ${i + 1}`, codes.held, String(units), (-100 * units - [0.0049, 0.0021, 0.003][i]).toFixed(4)]),
      ['2026-11-05', 'BANK reinvest', codes.other, '0.168', '-8.4049'],
    ]
    const cash = 500 - fills.reduce((sum, fill) => sum + Number(fill[4]), 0)
    for (const [day, name, symbol, units, cash] of fills) {
      const shares = await book(symbol, units, day, name)
      const money = await book('USD', cash, day, name, shares)
      await client.query('UPDATE transactions SET transfer_pair_id = $1 WHERE id = $2', [money, shares])
    }
    for (const [symbol, held, opening] of [[codes.held, '20', '12.75'], [codes.other, '4', '3.832'], ['USD', '500', cash.toFixed(4)]]) {
      const report = await id(
        `INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source)
         VALUES ($1, $2, $3, $4, '2026-11-20T18:00:00Z', 'plaid') RETURNING id`, [user.id, account, asset[symbol], held])
      await client.query(
        `INSERT INTO transactions (user_id, account_id, asset_id, kind, amount, transaction_date, source, description, caused_by_observation_id)
         VALUES ($1, $2, $3, 'opening_balance', $4, '2026-10-25', 'system', 'Opening balance', $5)`, [user.id, account, asset[symbol], opening, report])
      await client.query('INSERT INTO positions (user_id, account_id, asset_id, quantity) VALUES ($1, $2, $3, $4)', [user.id, account, asset[symbol], held])
    }
  })
  const held = async () => {
    const { data } = await get(cookie, `/accounts/${account}`)
    return Object.fromEntries(data.positions.filter((p: { quantity: string }) => Number(p.quantity)).map((p: { symbol: string; quantity: string }) => [p.symbol, Number(p.quantity)]))
  }
  return { user, cookie, codes, held }
}

async function preview(page: Page, body: string) {
  await accountAction(page, 'Import transactions', 'Whole File Brokerage')
  const dialog = page.getByRole('dialog')
  await dialog.locator('input[type=file]').setInputFiles({ name: 'whole.csv', mimeType: 'text/csv', buffer: Buffer.from(body) })
  await expect(dialog.getByRole('region', { name: /column help/i })).toContainText('every redacted line of this file')
  await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
  return dialog
}

// parts are the trades that the bank lists for the 7.25 units of the file.
type Style = { parts: number[]; file: (c: Codes) => string[]; mapping?: Record<string, unknown>; activities?: { line: number; activity: string }[] }

const styles: Record<string, Style> = {
  // Units and cash both have signs. Lines that move nothing print 0.00.
  signed: {
    parts: [4, 2.25, 1],
    file: (c) => [
      'Date,Description,Activity,Symbol,Security,Quantity,Amount',
      `2026-09-01,You bought,Buy,${c.old},Old Harbor Robotics Inc,35,-350.00`,
      `2026-09-10,You sold,Sell,${c.now},New Harbor Robotics Inc,-35,385.00`,
      `2026-09-11,You bought,Buy,${c.fund},Quiet Lake Index Fund,4.25,-85.00`,
      `2026-09-12,You bought,Buy,${c.stock},Paper Kite Bakery Inc,5,-50.00`,
      `2026-11-04,You bought,Buy,${c.held},Northern Bicycle Works Inc,7.25,-725.01`,
      `2026-11-05,Dividend reinvested,Reinvestment,${c.other},Blue Fern Tea Inc,0.168,-8.40`,
      `2026-11-06,Foreign tax withheld,Tax,${c.other},Blue Fern Tea Inc,0,0.00`,
      '2026-11-06,Record date of the payment,Information,,,,0.00',
      '"Prices may be delayed, see the terms.",,,,,,',
    ],
  },
  // Units have no sign, cash has brackets, and nothing is printed as dashes.
  // The words are none that a rule knows.
  brackets: {
    parts: [7, 0.25],
    file: (c) => [
      'Statement of activity for Example Account',
      '',
      'Trade Dt,Settled,What happened,Ticker,Security,Units,Price,Net Cash',
      `09/14/2026,09/15/2026,Acquired,${c.old},Old Harbor Robotics Inc,35,10.00,($350.00)`,
      `09/21/2026,09/22/2026,Disposed,${c.now},New Harbor Robotics Inc,35,11.00,$385.00`,
      `09/22/2026,09/23/2026,Acquired,${c.fund},Quiet Lake Index Fund,4.25,20.00,($85.00)`,
      `09/23/2026,09/24/2026,Acquired,${c.stock},Paper Kite Bakery Inc,5,10.00,($50.00)`,
      `11/04/2026,11/05/2026,Acquired,${c.held},Northern Bicycle Works Inc,7.25,100.00,($725.01)`,
      `11/05/2026,11/06/2026,Acquired,${c.other},Blue Fern Tea Inc,0.168,50.03,($8.40)`,
      `11/06/2026,11/06/2026,Withheld abroad,${c.other},Blue Fern Tea Inc,--,--,--`,
      '11/06/2026,11/06/2026,Notice,--,Record date of the payment,--,--,--',
      '',
      'Questions? Write to us.',
    ],
    mapping: { date: 'Trade Dt', date_format: 'MM/DD/YYYY', description: 'Security', amount: 'Net Cash', debit: '', credit: '', activity: 'What happened', symbol: 'Ticker', quantity: 'Units', balance: '' },
    activities: [4, 6, 7, 8, 9].map((line) => ({ line, activity: 'buy' })).concat({ line: 5, activity: 'sell' }),
  },
  // Another language, day first, and one column for money out and one for in.
  columns: {
    parts: [3.625, 3.625],
    file: (c) => [
      'Fecha,Concepto,Valor,Nombre del valor,Titulos,Cargo,Abono',
      `14/09/2026,Compra,${c.old},Old Harbor Robotics Inc,35,350.00,`,
      `21/09/2026,Venta,${c.now},New Harbor Robotics Inc,35,,385.00`,
      `22/09/2026,Compra,${c.fund},Quiet Lake Index Fund,4.25,85.00,`,
      `23/09/2026,Compra,${c.stock},Paper Kite Bakery Inc,5,50.00,`,
      `04/11/2026,Compra,${c.held},Northern Bicycle Works Inc,7.25,725.01,`,
      `05/11/2026,Compra,${c.other},Blue Fern Tea Inc,0.168,8.40,`,
      `06/11/2026,Impuesto en origen,${c.other},Blue Fern Tea Inc,0,0.00,0.00`,
      '06/11/2026,Aviso,,Fecha de registro,,,',
      'Fin del extracto,,,,,,',
    ],
    mapping: { date: 'Fecha', date_format: 'DD/MM/YYYY', description: 'Nombre del valor', amount: '', debit: 'Cargo', credit: 'Abono', activity: 'Concepto', symbol: 'Valor', quantity: 'Titulos', balance: '' },
    activities: [2, 4, 5, 6, 7].map((line) => ({ line, activity: 'buy' })).concat({ line: 3, activity: 'sell' }),
  },
}

for (const [name, style] of Object.entries(styles)) {
  test(`a file with ${name} asks nothing and adds only what is new`, async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    const suite = `whole-${name}-${testInfo.project.name}`
    const { user, cookie, codes, held } = await brokerage(suite, style.parts)
    await withStatementAI(suite, cookie, async (ai) => {
      await ai.answer({
        ...(style.mapping && { csv_mapping: style.mapping, csv_activities: style.activities }),
        csv_assets: [{ symbol: codes.old, kind: 'equity' }, { symbol: codes.now, kind: 'equity' }, { symbol: codes.stock, kind: 'equity' }, { symbol: codes.fund, kind: 'fund' }],
        csv_same: [{ old: codes.old, now: codes.now }],
      })
      const before = await held()
      const after = { ...before, [codes.fund]: 4.25, [codes.stock]: 5 }
      const file = style.file(codes).join('\n')
      await signIn(page, user.email, user.password)
      await page.goto('/accounts')
      const dialog = await preview(page, file)

      const result = dialog.getByRole('region', { name: 'Import result' })
      await expect(result).toContainText('Nothing to decide.')
      await expect(result).toContainText('4 new')
      await expect(result).toContainText('2 in your ledger already')
      await expect(result).not.toContainText('skipped')
      await expect(result.getByRole('listitem')).toHaveCount(2)
      await expect(result).toContainText(`${codes.fund} 0 → 4.25`)
      await expect(result).toContainText(`${codes.stock} 0 → 5`)
      await expect(dialog.getByRole('region', { name: 'Renamed securities' })).toContainText(`${codes.old} is now ${codes.now} · read by AI · saved as ${codes.now}`)
      await expect(dialog.getByRole('region', { name: 'Below zero' })).toHaveCount(0)
      const types = dialog.getByRole('region', { name: 'Asset type for new symbols' })
      await types.getByText('3 new symbols have their asset type · read by AI').click()
      await expect(types.getByLabel(`Asset type for ${codes.fund}`)).toHaveValue('fund')
      if (!style.mapping) await expect(types).toContainText('Quiet Lake Index Fund')
      await expect(dialog.getByText('3 lines are notes, not transactions')).toBeVisible()
      expect(await ai.asked()).toEqual(style.mapping ? ['csv_mapping', 'csv_file'] : ['csv_file'])
      await expectNoOverflow(page)
      await page.screenshot({ path: testInfo.outputPath(`whole-${name}.png`), fullPage: true })

      await dialog.getByRole('button', { name: 'Import 4 new' }).click()
      await expect(dialog).toBeHidden()
      expect(await held()).toEqual(after)
      expect((await get(cookie, '/assets?kind=equity')).data.map((a: { symbol: string }) => a.symbol)).not.toContain(codes.old)

      await preview(page, file)
      await readAgain(page)
      await expect(result).toContainText('0 new')
      await expect(result).toContainText('6 in your ledger already')
      await expect(result).toContainText('Nothing to decide.')
      await expect(dialog.getByRole('button', { name: 'Import 0 new', exact: true })).toBeDisabled()
    })
  })
}

test('a sale of units that the account never had is a warning, and the owner says why', async ({ page }, testInfo) => {
  test.setTimeout(180_000)
  const suite = `whole-below-${testInfo.project.name}`
  const { user, cookie, codes, held } = await brokerage(suite, [6, 1.25])
  await withStatementAI(suite, cookie, async (ai) => {
    await ai.answer({ csv_assets: [{ symbol: codes.old, kind: 'equity' }, { symbol: codes.now, kind: 'equity' }] })
    const before = await held()
    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    const dialog = await preview(page, styles.signed.file(codes).slice(0, 3).join('\n'))
    const result = dialog.getByRole('region', { name: 'Import result' })
    await expect(result).toContainText('1 thing to decide below.')
    const below = dialog.getByRole('region', { name: 'Below zero' })
    await expect(below).toContainText(`After this import, ${codes.now} is at -35.`)
    const why = below.getByLabel(`Why ${codes.now} is below zero`)
    await why.scrollIntoViewIfNeeded()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('below-zero.png'), fullPage: true })

    await why.selectOption({ label: `Yes, it is the same security as ${codes.old}` })
    await expect(result).toContainText('Nothing to decide.')
    await expect(below).toHaveCount(0)
    await expect(dialog.getByRole('region', { name: 'Renamed securities' })).toContainText(`${codes.old} is the same security as ${codes.now}`)
    await dialog.getByRole('button', { name: `Keep ${codes.old} and ${codes.now} apart` }).click()
    await why.selectOption({ label: 'No, and below zero is right' })
    await expect(result).toContainText('Nothing to decide.')
    expect(await ai.asked()).toEqual(['csv_file'])

    await why.selectOption({ label: `Yes, it is the same security as ${codes.old}` })
    await expect(below).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Import 2 new' }).click()
    await expect(dialog).toBeHidden()
    expect(await held()).toEqual(before)
  })
})

test('money in a currency that nobody can place is a question, not money of the account', async ({ page }, testInfo) => {
  test.setTimeout(180_000)
  const suite = `whole-currency-${testInfo.project.name}`
  const { user, cookie, codes, held } = await brokerage(suite, [7.25])
  await withStatementAI(suite, cookie, async (ai) => {
    // AI sees the column with the codes and cannot say what they are about.
    await ai.answer({
      csv_mapping: { date: 'Date', date_format: 'YYYY-MM-DD', description: 'Description', amount: 'Amount', activity: 'Activity', symbol: 'Symbol', quantity: 'Quantity' },
      csv_assets: [{ symbol: codes.fund, kind: 'fund' }],
    })
    const before = await held()
    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    const dialog = await preview(page, [
      'Date,Description,Activity,Symbol,Quantity,Amount,Listed in',
      `2026-09-11,Quiet Lake Index Fund,Buy,${codes.fund},4.25,-85.00,EUR`,
    ].join('\n'))
    await expect(dialog.getByText('Choose below which currency its amounts are in.')).toBeVisible()
    await expect(dialog.getByRole('combobox', { name: 'Amount', exact: true })).toHaveValue('Amount')
    const currency = dialog.getByLabel('Currency of the amounts (optional)')
    await currency.scrollIntoViewIfNeeded()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('currency-question.png'), fullPage: true })

    // AI reads the lines after the answer, so the type is no second question.
    await currency.selectOption({ label: 'All in USD' })
    await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(dialog.getByRole('button', { name: 'Import 1 new' })).toBeEnabled()
    expect(await ai.asked()).toEqual(['csv_mapping', 'csv_file'])

    // The preview is there; other columns are a click away.
    const editColumns = async () => {
      const fold = dialog.locator('details').filter({ has: page.locator('summary', { hasText: 'Something read wrong?' }) })
      if (await fold.getAttribute('open') === null) await fold.locator('summary').click()
      await fold.getByRole('button', { name: 'Edit columns' }).click()
    }
    await editColumns()
    await currency.selectOption({ label: 'Listed in' })
    await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(dialog.getByRole('button', { name: 'Import 0 new', exact: true })).toBeDisabled()

    await editColumns()
    await currency.selectOption({ label: 'All in USD' })
    await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
    await dialog.getByRole('button', { name: 'Import 1 new' }).click()
    await expect(dialog).toBeHidden()
    expect(await held()).toEqual({ ...before, [codes.fund]: 4.25 })
    // Changed columns are read again, and the columns are asked about only once.
    const asked = await ai.asked()
    expect(asked.filter((kind) => kind === 'csv_mapping')).toHaveLength(1)
    expect(asked.at(-1)).toBe('csv_file')
  })
})
