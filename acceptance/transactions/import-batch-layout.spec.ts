import { expect, test, type Page } from '@playwright/test'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, signin } from '../fixtures/state.mjs'

function summary(index: number) {
  const year = index < 10 ? 2030 : 2031
  const month = index < 10 ? index + 3 : index - 9
  const date = `${year}-${String(month).padStart(2, '0')}-16`
  const startMonth = month === 1 ? 12 : month - 1
  const startYear = month === 1 ? year - 1 : year
  const start = `${startYear}-${String(startMonth).padStart(2, '0')}-17`
  const closing = -(398500 - index * 100.5)
  return {
    state: index === 5 ? 'needs_look' : 'ready',
    reason: index === 5 ? 'Rows are 12.00 off the total.' : undefined,
    statement_date: date,
    period_start: start,
    period_end: date,
    new_count: index % 5 === 4 ? 2 : 1,
    closing_balance: String(closing),
    currency: 'USD',
  }
}

function pendingRows(accountID: number) {
  return Array.from({ length: 15 }, (_, index) => {
    const month = index < 10 ? index + 3 : index - 9
    const year = index < 10 ? 2030 : 2031
    return {
      id: 500 + index,
      account_id: accountID,
      status: 'extracted',
      phase: 'preview',
      source: 'pdf',
      file_name: `loan-${year}-${String(month).padStart(2, '0')}.pdf`,
      dispatch_state: 'received',
      rows_total: 2,
      created_at: '2026-07-01T00:00:00Z',
      updated_at: '2026-07-01T00:00:01Z',
      summary: summary(index),
    }
  })
}

async function assertLayout(page: Page) {
  await expectNoOverflow(page)
  const dialog = page.getByRole('dialog')
  const fits = await dialog.evaluate((el) => {
    const box = el as HTMLElement
    const list = box.querySelector('[aria-label="Pending statements"]') as HTMLElement | null
    return {
      dialogOverflow: box.scrollWidth - box.clientWidth,
      listOverflow: list ? list.scrollWidth - list.clientWidth : 0,
    }
  })
  expect(fits.dialogOverflow).toBeLessThanOrEqual(0)
  expect(fits.listOverflow).toBeLessThanOrEqual(0)
  await expect(dialog.getByRole('button', { name: 'Import 14 statements' })).toBeInViewport({ ratio: 1 })
  await expect(dialog.getByText('Ready').first()).toBeVisible()
  await expect(dialog.getByText('Needs a look')).toBeVisible()
  await expect(dialog.getByText('−$398,500.00')).toBeVisible()
  // Status and money never clip inside their row.
  const clipped = await dialog.evaluate((el) => {
    const nodes = Array.from(el.querySelectorAll('span')).filter((s) => /Ready|Needs a look|closing|\$/.test(s.textContent ?? ''))
    return nodes.filter((s) => s.scrollWidth > s.clientWidth + 1).map((s) => s.textContent)
  })
  expect(clipped).toEqual([])
}

test('fifteen pending statements fit at desktop and phone widths with the save button in reach', async ({ page }, testInfo) => {
  const suite = `import-batch-layout-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite })
  const cookie = await signin(user.email, user.password)
  const account = await call(cookie, 'POST', '/accounts', {
    name: 'QA Batch Mortgage', institution_slug: 'manual', account_type: 'loan', currency: 'USD',
  })
  const rows = pendingRows(account.data.id)
  await page.route('**/api/v1/imports?account_id=*', (route) => route.fulfill({
    status: 200, contentType: 'application/json',
    body: JSON.stringify({ data: [], total: 0, active: rows, failed: [] }),
  }))
  const mobile = testInfo.project.name.startsWith('mobile')
  await page.setViewportSize({ width: mobile ? 390 : 1280, height: mobile ? 844 : 900 })
  await signIn(page, user.email, user.password)
  await page.goto(`/accounts/${account.data.id}`)
  await expect(page.getByText('15 statements to review')).toBeVisible()
  await page.getByRole('button', { name: 'Review statements' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('region', { name: 'Pending statements' })).toBeVisible()
  await assertLayout(page)
  await page.screenshot({ path: testInfo.outputPath(`batch-${testInfo.project.name}-top.png`) })
  // The footer stays in reach after scrolling through all fifteen rows.
  await dialog.getByRole('button', { name: /loan-2031-05\.pdf · Ready/ }).scrollIntoViewIfNeeded()
  await assertLayout(page)
  await page.screenshot({ path: testInfo.outputPath(`batch-${testInfo.project.name}-bottom.png`) })
  await deleteThrowawayUsers(suite)
})
