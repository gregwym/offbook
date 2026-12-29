import { expect, test, type Page } from '@playwright/test'
import { randomBytes } from 'node:crypto'
import { signIn } from '../fixtures/session.mjs'
import { expectInViewport, expectNoOverflow } from '../fixtures/layout.mjs'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { readAgain } from '../fixtures/importFile.mjs'
import { withoutAI } from '../fixtures/statementAI.mjs'

// Journey for CSV amount signs (#542). A card export that lists purchases as
// positive is called out in the preview and imports as money out after "Flip
// signs". A bank export with separate debit/credit columns is mapped by hand
// and imports with the right signs. Throwaway user; runs under both the
// desktop and the narrow mobile project.

const visa = [
  'Date,Description,Amount',
  '2026-09-04,Sign Restaurant,54.20',
  '2026-09-05,Sign Grocer,120.35',
  '2026-09-20,Sign Card Payment,-500.00',
].join('\n')

const unionBank = [
  'When,Who,Out,In',
  '2026-09-06,Sign Pharmacy,18.40,',
  '2026-09-15,Sign Payroll,,2100.00',
].join('\n')

withoutAI(test)

test.describe('CSV amount signs', () => {
  test('flip a positive-purchase card export; map separate debit and credit columns', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `signs-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const card = await post(cookie, '/accounts', {
      name: 'Sign Visa', institution_slug: 'manual', account_type: 'credit_card', currency: 'USD',
    })
    const checking = await post(cookie, '/accounts', {
      name: 'Sign Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')

    // Card export with purchases as positive: the preview warns before import.
    await openImport(page, 'Sign Visa')
    await chooseStatement(page, 'visa.csv', visa)
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    const warning = page.getByRole('alert').filter({ hasText: 'Most rows are money in' })
    await expect(warning).toBeVisible()
    await expect(warning).toContainText('Money in $174.55 (2)')
    await expectInViewport(page, page.getByRole('checkbox', { name: 'Flip signs' }))
    await expectNoOverflow(page)
    // #554: every preview column, Status included, sits inside the modal;
    // the page-level overflow check can't see a column clipped inside it.
    const dialog = page.getByRole('dialog')
    const modal = (await dialog.boundingBox())!
    for (const loc of [
      dialog.getByRole('columnheader', { name: 'Status' }),
      dialog.getByRole('columnheader', { name: 'Amount' }),
      dialog.getByText('new', { exact: true }).first(),
      dialog.getByText('Sign Restaurant').locator('visible=true').first(),
    ]) {
      const box = (await loc.boundingBox())!
      expect(box.x, 'preview cell starts inside the modal').toBeGreaterThanOrEqual(modal.x)
      expect(box.x + box.width, 'preview cell ends inside the modal').toBeLessThanOrEqual(modal.x + modal.width)
    }
    await testInfo.attach(`${testInfo.project.name}-sign-warning`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })

    await page.getByRole('checkbox', { name: 'Flip signs' }).check()
    await expect(warning).toBeHidden()
    await expect(page.getByText('Money in $500.00 (1) · Money out $174.55 (2)')).toBeVisible()
    await expect(page.getByRole('checkbox', { name: 'Flip signs' })).toBeChecked()
    await testInfo.attach(`${testInfo.project.name}-sign-flipped`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    // Another column keeps them flipped.
    await page.getByText('Something read wrong?', { exact: true }).click()
    await page.getByRole('button', { name: 'Edit columns' }).click()
    await page.getByRole('combobox', { name: /^How dates are written/ }).selectOption('YYYY-MM-DD')
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(page.getByText('Money in $500.00 (1) · Money out $174.55 (2)')).toBeVisible()
    await page.getByRole('button', { name: 'Import 3 new' }).click()
    await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()
    expect(await amounts(cookie, card.data.id)).toEqual({
      'Sign Restaurant': -54.2, 'Sign Grocer': -120.35, 'Sign Card Payment': 500,
    })

    // Bank export with unrecognized split headers: map them by hand.
    await openImport(page, 'Sign Checking')
    await chooseStatement(page, 'union.csv', unionBank)
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(page.getByText('Map your columns')).toBeVisible()
    await page.getByRole('radio', { name: 'Separate debit & credit columns' }).check()
    await page.getByRole('combobox', { name: /^Date/ }).selectOption('When')
    await page.getByRole('combobox', { name: /^Money out \(debit\)/ }).selectOption('Out')
    await page.getByRole('combobox', { name: /^Money in \(credit\)/ }).selectOption('In')
    await page.getByRole('combobox', { name: /^Description/ }).selectOption('Who')
    await expectNoOverflow(page)
    await testInfo.attach(`${testInfo.project.name}-split-mapping`, {
      body: await page.screenshot({ fullPage: true }), contentType: 'image/png',
    })
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(page.getByText('Money in $2,100.00 (1) · Money out $18.40 (1)')).toBeVisible()
    // How the columns were read waits in the fold at the end.
    await page.getByText('Something read wrong?', { exact: true }).click()
    await expect(page.getByText('“Out” as money out and “In” as money in')).toBeVisible()
    await page.getByRole('button', { name: 'Import 2 new' }).click()
    await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()
    expect(await amounts(cookie, checking.data.id)).toEqual({ 'Sign Pharmacy': -18.4, 'Sign Payroll': 2100 })

    // Re-importing the card file with the same flip is all duplicates.
    await openImport(page, 'Sign Visa')
    await chooseStatement(page, 'visa.csv', visa)
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await readAgain(page)
    await page.getByRole('checkbox', { name: 'Flip signs' }).check()
    await expect(page.getByText('3 in your ledger already', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Import 0 new', exact: true })).toBeDisabled()
  })

  // An export from a place where 1.234,50 is a number, with an option between
  // the shares: the numbers read right, and the option does not become shares.
  test('decimal commas read right, and an option is not its stock', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `format-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const symbol = `QD${randomBytes(3).toString('hex').toUpperCase()}`
    await post(cookie, '/assets/ensure', { symbol, kind: 'equity', display_name: symbol })
    const account = (await post(cookie, '/accounts', { name: 'Sign Broker', institution_slug: 'manual', account_type: 'investment', currency: 'USD' })).data.id
    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    await openImport(page, 'Sign Broker')
    await chooseStatement(page, 'broker.csv', [
      'Date;Description;Activity;Symbol;Quantity;Price;Amount',
      '24/08/2026 09:30:00;Sign deposit;deposit;;;;USD 5.000,00',
      `25/08/2026 10:15:00;Sign shares;buy;${symbol};12,5;98,76;USD -1.234,50`,
      `26/08/2026 11:00:00;CALL Sign 16/10/26 120;sell;${symbol};-2;1,25;USD 249,10`,
    ].join('\n'))
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(page.getByText(`This is an option or another contract on ${symbol}`).locator('visible=true').first()).toBeVisible()
    await expectNoOverflow(page)
    await testInfo.attach(`${testInfo.project.name}-format`, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await page.getByRole('button', { name: 'Import 2 new' }).click()
    await expect(page.getByText('Not imported', { exact: true })).toBeVisible()
    const { data } = await get(cookie, `/accounts/${account}`)
    const held = Object.fromEntries(data.positions.map((p: { symbol: string; quantity: string }) => [p.symbol, Number(p.quantity)]))
    expect(held).toMatchObject({ [symbol]: 12.5, USD: 3765.5 })
  })

  // A file that prints no signs does not say whether units came in or went out.
  test('units without a sign say what to choose', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `unsigned-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    const symbol = `QU${randomBytes(3).toString('hex').toUpperCase()}`
    await post(cookie, '/assets/ensure', { symbol, kind: 'equity', display_name: symbol })
    const account = (await post(cookie, '/accounts', { name: 'Sign Broker', institution_slug: 'manual', account_type: 'investment', currency: 'USD' })).data.id
    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    await openImport(page, 'Sign Broker')
    await chooseStatement(page, 'unsigned.csv', [
      'Date,Description,Activity,Symbol,Quantity,Amount',
      `2026-08-03,Sign shares,buy,${symbol},30,-300.00`,
      `2026-08-10,Sign sale,sell,${symbol},10,110.00`,
      `2026-08-12,Sign moved away,transfer,${symbol},5,`,
    ].join('\n'))
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    const row = page.getByRole('row').filter({ hasText: 'Sign moved away' })
    await expect(row).toContainText('Choose Deposit if these came in or Withdrawal if they went out')
    await expectNoOverflow(page)
    await testInfo.attach(`${testInfo.project.name}-unsigned`, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await page.getByLabel('Activity for line 4').selectOption('withdrawal')
    await page.getByRole('button', { name: 'Import 3 new' }).click()
    await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()
    const { data } = await get(cookie, `/accounts/${account}`)
    const held = Object.fromEntries(data.positions.map((p: { symbol: string; quantity: string }) => [p.symbol, Number(p.quantity)]))
    expect(held).toMatchObject({ [symbol]: 15, USD: -190 })
  })
})

async function amounts(cookie: string, accountID: number) {
  const res = await fetch(`${acceptanceAPIURL()}/transactions?account_id=${accountID}&limit=50`, { headers: { cookie } })
  if (!res.ok) throw new Error(`transactions ${res.status}`)
  const body = await res.json()
  return Object.fromEntries(
    body.data
      .filter((t: { description: string | null }) => t.description?.startsWith('Sign '))
      .map((t: { description: string; amount: string }) => [t.description, Number(t.amount)]),
  )
}

async function openImport(page: Page, account: string) {
  await accountAction(page, 'Import transactions')
  await page.locator('select').first().selectOption({ label: account })
}

async function chooseStatement(page: Page, name: string, body: string) {
  await page.locator('input[type=file]').setInputFiles({ name, mimeType: 'text/csv', buffer: Buffer.from(body) })
}
