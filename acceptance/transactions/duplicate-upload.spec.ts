import { expect, test, type Page } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, post, signin } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { readAgain } from '../fixtures/importFile.mjs'
import { withoutAI } from '../fixtures/statementAI.mjs'

// Journey for duplicate statement upload (Daily Driver charter): re-uploading the
// same CSV previews as all-duplicate with nothing importable, and an overlapping
// statement imports only its new rows, so Transactions never double-counts.
// Throwaway user; runs under both the desktop and the narrow mobile project.

const march = ['Date,Description,Amount', '2026-09-01,Dup Coffee,-4.50', '2026-09-02,Dup Grocer,-52.10'].join('\n')
const overlap = [march, '2026-09-03,Dup Payroll,1200.00'].join('\n')

withoutAI(test)

test.describe('duplicate statement upload', () => {
  test('re-upload is all duplicate; overlap imports only new rows', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `dup-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    await post(cookie, '/accounts', {
      name: 'Dup Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')

    // First upload: everything is new.
    await openImport(page)
    await chooseStatement(page, 'march.csv', march)
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(page.getByText('2 new', { exact: true })).toBeVisible()
    await expect(page.getByText(/in your ledger already/)).toHaveCount(0)
    await page.getByRole('button', { name: 'Import 2 new' }).click()
    await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()

    // Same file again: the dialog says so first. Read again, all of it is a
    // duplicate and there is nothing to import.
    await openImport(page)
    await chooseStatement(page, 'march.csv', march)
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await readAgain(page)
    await expect(page.getByText('0 new', { exact: true })).toBeVisible()
    await expect(page.getByText('2 in your ledger already', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Import 0 new', exact: true })).toBeDisabled()
    await expectNoOverflow(page)

    // Overlapping statement: same-day same-amount rows link automatically and only the new row lands.
    await chooseStatement(page, 'overlap.csv', overlap)
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await expect(page.getByText('1 new', { exact: true })).toBeVisible()
    await expect(page.getByText('2 in your ledger already', { exact: true })).toBeVisible()
    // The owner can still override an automatic link from the folded list.
    await page.getByText('2 lines are in your ledger already', { exact: true }).click()
    await expect(page.getByRole('combobox', { name: /Handle line/ })).toHaveCount(2)
    await page.getByRole('button', { name: 'Import 1 new' }).click()
    await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()

    await page.goto('/transactions?period=all')
    for (const d of ['Dup Coffee', 'Dup Grocer', 'Dup Payroll']) await expect(page.getByText(d)).toHaveCount(1)
  })
})

async function openImport(page: Page) {
  await accountAction(page, 'Import transactions')
  await page.locator('select').first().selectOption({ label: 'Dup Checking' })
}

async function chooseStatement(page: Page, name: string, body: string) {
  await page.locator('input[type=file]').setInputFiles({ name, mimeType: 'text/csv', buffer: Buffer.from(body) })
}
