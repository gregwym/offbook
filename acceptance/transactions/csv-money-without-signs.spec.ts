import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, deleteThrowawayUsers, get, post, signin, withQAClient } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { withStatementAI } from '../fixtures/statementAI.mjs'

// A file can print money in and money out alike. What each line was gives the
// direction: the file says it, AI reads it, or the owner chooses. Nothing is
// taken for money in without a word (#1203).
test('money without signs goes the way of its activity, and the owner decides the rest', async ({ page }, testInfo) => {
  test.setTimeout(180_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `csv-unsigned-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  await withQAClient((client: { query: (sql: string, values: unknown[]) => Promise<unknown> }) => client.query('UPDATE users SET is_admin = TRUE WHERE id = $1', [user.id]))
  const cookie = await signin(user.email, user.password)
  const account = (await post(cookie, '/accounts', { name: 'Unsigned Savings', institution_slug: 'manual', account_type: 'checking', currency: 'USD' })).data.id as number
  await withStatementAI(suite, cookie, async (ai) => {
    await ai.answer({
      csv_mapping: { date: 'Effective', description: 'Event', activity: 'Event', amount: 'Sum', money_out: '1.00', money_in: '833.33' },
      csv_activities: [{ line: 3, activity: 'fee' }, { line: 4, activity: 'deposit' }, { line: 5, activity: '' }],
    })
    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    await accountAction(page, 'Import transactions', 'Unsigned Savings')
    const dialog = page.getByRole('dialog')
    await dialog.locator('input[type=file]').setInputFiles({
      name: 'unsigned.csv', mimeType: 'text/csv',
      buffer: Buffer.from('Effective,Event,Sum\n2026-12-01,Dividend,2.00\n2026-12-02,Plan upkeep,1.00\n2026-12-03,Paycheck,833.33\n2026-12-04,Correction,5.00\n'),
    })
    await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(dialog.getByText('3 new', { exact: true })).toBeVisible({ timeout: 20_000 })
    const row = (name: string) => dialog.locator('tbody tr').filter({ hasText: name })
    await expect(row('Dec 1')).toContainText('$2.00')
    await expect(row('Plan upkeep')).toContainText('−$1.00')
    await expect(row('Paycheck')).toContainText('$833.33')
    await expect(row('Correction')).toContainText('prints money without a sign')
    await row('Correction').scrollIntoViewIfNeeded()
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('unsigned-question.png') })

    await dialog.getByLabel('Activity for line 5').selectOption('withdrawal')
    await expect(dialog.getByText('4 new', { exact: true })).toBeVisible()
    await expect(row('Correction')).toContainText('−$5.00')
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath('unsigned-chosen.png') })
    await dialog.getByRole('button', { name: 'Import 4 new' }).click()
    await expect(dialog).toBeHidden()
    expect(await ai.asked()).toEqual(['csv_mapping', 'csv_file'])

    const entries = (await get(cookie, `/transactions?account_id=${account}&limit=50`)).data as Array<{ amount: string }>
    expect(entries.map((entry) => entry.amount).sort()).toEqual(['-1', '-5', '2', '833.33'])
  })
})
