import { expect, test } from '@playwright/test'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, get, post, signin } from '../fixtures/state.mjs'
import { withStatementAI } from '../fixtures/statementAI.mjs'
import { syntheticPhoto } from '../fixtures/synthetic-statement.mjs'

// A loan account with hand-entered terms and a hand-entered payment shows its
// schedule and balance on desktop and the narrow mobile project (#1242).
test('loan account page shows terms, schedule, payments and yearly totals', async ({ page }, testInfo) => {
  const suite = `loan-page-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  try {
    const cookie = await signin(user.email, user.password)
    const today = new Date().toISOString().slice(0, 10)
    const created = await post(cookie, '/accounts', { name: 'Home loan', institution_slug: 'manual', account_type: 'loan', currency: 'USD', balance: '-300000' })
    const id = created.data.id as number
    await call(cookie, 'POST', `/accounts/${id}/loan/terms`, { effective_on: today, rate: '6', rate_type: 'fixed', principal_and_interest: '2398.20', escrow: '500', matures_on: '2057-01-01' })
    await call(cookie, 'POST', `/accounts/${id}/loan/payments`, { date: today, principal: '500', interest: '1500' })
    const loan = await get(cookie, `/accounts/${id}/loan`)
    expect(loan.data.principal).toBe('299500')
    expect(loan.data.projection.payoff_date).toBeTruthy()
    expect(loan.data.payments).toHaveLength(1)

    await signIn(page, user.email, user.password)
    await page.goto(`/accounts/${id}`)
    await expect(page.getByRole('heading', { name: 'Home loan' })).toBeVisible()
    const overview = page.getByLabel('Loan summary')
    await expect(overview).toContainText('Next payment')
    await expect(overview).toContainText('6.00%')
    await expect(overview).toContainText('Fixed')
    await expect(overview).toContainText('$2,898.20')
    const payments = page.getByRole('region', { name: 'Payments' })
    await expect(payments).toContainText(`${today.slice(0, 4)} so far`)
    await expect(payments).toContainText('$500.00')
    await expectNoOverflow(page)
    await page.screenshot({ path: process.env.SHOT ? `${process.env.SHOT}-loan-${testInfo.project.name}.png` : testInfo.outputPath('loan.png'), fullPage: true })
    await page.getByRole('button', { name: /^Loan terms/ }).click()
    await expect(page.getByRole('heading', { name: 'Current terms' })).toBeVisible()
    await page.getByRole('button', { name: 'Add term' }).click()
    await expect(page.getByText('Principal and interest only — not taxes, insurance or escrow.')).toBeVisible()
    await page.getByRole('button', { name: 'Add payment' }).click()
    await expect(page.getByRole('button', { name: 'Save payment' })).toBeVisible()
    await expectNoOverflow(page)
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})

test('loan statement preview shows terms and payment breakdown without overflow', async ({ page }, testInfo) => {
  test.setTimeout(360_000)
  const suite = `loan-preview-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const cookie = await signin(user.email, user.password)
  const created = await post(cookie, '/accounts', { name: 'Home loan preview', institution_slug: 'manual', account_type: 'loan', currency: 'USD' })
  const id = created.data.id as number
  const answer = {
    statement: { institution: 'Example Mortgage', account_type: 'loan', currency: 'USD', page_count: 1, period_start: '2026-03-01', period_end: '2026-03-31', closing_date: '2026-03-31' },
    pages: [{ page: 1, kind: 'transactions', rows_count: 1, complete: true }],
    rows: [{ date: '2026-03-15', amount: '500.00', description: 'Principal payment', confidence: 0.99, page: 1, source_text: '2026-03-15 Principal payment 500.00', source_locator: 'p1:line 1' }],
    summary: { opening: '-300000', net: '500', closing: '-299500' },
    closing_balance: '-299500', statement_date: '2026-03-31',
    loan: {
      rate: '6', rate_type: 'fixed', effective_on: '2026-04-01', principal_and_interest: '2398.20', escrow: '500', matures_on: '2057-01-01',
      payments: [{ date: '2026-03-15', total: '2000', principal: '500', interest: '1500', escrow: '', fees: '', unapplied: '' }],
    },
  }
  await withStatementAI(suite, cookie, async ({ answer: configure }) => {
    await configure({ statement: answer })
    await signIn(page, user.email, user.password)
    await page.goto(`/accounts/${id}`)
    await page.getByRole('button', { name: 'Import', exact: true }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('File', { exact: true }).setInputFiles({ name: 'loan.png', mimeType: 'image/png', buffer: syntheticPhoto(suite) })
    await dialog.getByRole('button', { name: 'Send & preview' }).click()
    await expect(dialog.getByRole('region', { name: 'Loan terms and payments' })).toBeVisible({ timeout: 30_000 })
    await expect(dialog.getByRole('region', { name: 'Loan terms and payments' })).toContainText('6%')
    await expect(dialog.getByRole('region', { name: 'Loan terms and payments' })).toContainText('$2,398.20')
    await expect(dialog.getByRole('region', { name: 'Loan terms and payments' })).toContainText('$2,000.00')
    await expectNoOverflow(page)
    await page.screenshot({ path: process.env.SHOT ? `${process.env.SHOT}-preview-${testInfo.project.name}.png` : testInfo.outputPath('preview.png'), fullPage: true })
  })
})
