import { expect, test } from '@playwright/test'
import { accountAction } from '../fixtures/accountRow.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, get, signin } from '../fixtures/state.mjs'
import { withStatementAI } from '../fixtures/statementAI.mjs'
import { syntheticPhoto } from '../fixtures/synthetic-statement.mjs'

// Three synthetic monthly statements sent together stay in the open list while
// they are read, then save in one click (#1251).
const monthly = (periodStart: string, periodEnd: string, opening: string, closing: string, labels: [string, string]) => {
  const mm = periodStart.slice(5, 7)
  return {
    statement: {
      institution: 'Example Bank', account_type: 'checking', currency: 'USD', page_count: 1,
      period_start: periodStart, period_end: periodEnd, closing_date: periodEnd,
    },
    pages: [{ page: 1, kind: 'transactions', rows_count: 2, complete: true }],
    rows: [
      { date: `${periodStart.slice(0, 8)}05`, amount: '-4.50', description: labels[0], confidence: 0.98, page: 1, source_text: `${mm}/05 ${labels[0]} -4.50` },
      { date: `${periodStart.slice(0, 8)}10`, amount: '100.00', description: labels[1], confidence: 0.98, page: 1, source_text: `${mm}/10 ${labels[1]} 100.00` },
    ],
    summary: { opening, net: '95.50', closing },
    closing_balance: closing, statement_date: periodEnd,
  }
}

const statements = [
  monthly('2026-01-01', '2026-01-31', '1000.00', '1095.50', ['January Coffee', 'January Payroll']),
  monthly('2026-02-01', '2026-02-28', '1095.50', '1191.00', ['February Coffee', 'February Payroll']),
  monthly('2026-03-01', '2026-03-31', '1191.00', '1286.50', ['March Coffee', 'March Payroll']),
]

const accountName = 'QA Batch Refresh'

test('several statements finish in the open list and save in one click', async ({ page }, testInfo) => {
  test.setTimeout(180_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const suite = `import-batch-refresh-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const cookie = await signin(user.email, user.password)
  const account = await call(cookie, 'POST', '/accounts', {
    name: accountName, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })
  const id = account.data.id as number
  await withStatementAI(suite, cookie, async ({ answer }) => {
    await answer({ delay_ms: 3000, statements })
    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    await accountAction(page, 'Import transactions', accountName)
    const dialog = page.getByRole('dialog')
    await expect(dialog).toBeVisible()
    await dialog.getByLabel('File', { exact: true }).setInputFiles([
      { name: 'january.png', mimeType: 'image/png', buffer: syntheticPhoto('batch-january') },
      { name: 'february.png', mimeType: 'image/png', buffer: syntheticPhoto('batch-february') },
      { name: 'march.png', mimeType: 'image/png', buffer: syntheticPhoto('batch-march') },
    ])
    await dialog.getByRole('button', { name: /Send 3 files to ai-mock:8099/ }).click()

    const list = dialog.getByRole('region', { name: 'Pending statements' })
    await expect(list).toBeVisible()
    await expect(list.getByText('Reading…')).toHaveCount(3)
    await expect(dialog.getByRole('button', { name: 'Import 0 statements' })).toBeDisabled()

    // The window stays open and each row finishes on its own.
    await expect(dialog.getByRole('button', { name: 'Import 3 statements' })).toBeEnabled({ timeout: 30_000 })
    await expect(list.getByRole('button', { name: / · Ready$/ })).toHaveCount(3)
    await expect(list.getByText('Reading…')).toHaveCount(0)

    await dialog.getByRole('button', { name: 'Import 3 statements' }).click()
    await expect(dialog.getByText('Imported 3 statements. Nothing left to look at.')).toBeVisible({ timeout: 30_000 })
    await expect(list.getByText('Imported')).toHaveCount(3)

    const flow = (await get(cookie, `/transactions?account_id=${id}&limit=100`)).data
      .filter((t: { kind: string }) => t.kind === 'flow')
      .map((t: { description: string }) => t.description)
      .sort()
    expect(flow).toEqual([
      'February Coffee', 'February Payroll',
      'January Coffee', 'January Payroll',
      'March Coffee', 'March Payroll',
    ])
    expect((await get(cookie, `/accounts/${id}`)).data.balance).toBe('1286.5')
    // Each statement now keeps its printed opening beside its closing.
    const checkpoints = (await get(cookie, `/accounts/${id}/reconciliation`)).data.checkpoints
    expect(checkpoints).toHaveLength(6)
    for (const checkpoint of checkpoints) expect(Number(checkpoint.difference)).toBe(0)
  })
})
