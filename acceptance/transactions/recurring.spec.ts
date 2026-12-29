import { expect, test } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, get, post, signin } from '../fixtures/state.mjs'
import { accountAction } from '../fixtures/accountRow.mjs'
import { withoutAI } from '../fixtures/statementAI.mjs'

// Recurring charges you can trust (#653). A statement CSV holds three
// subscriptions: one whose price went up halfway through, one still
// running, and a gym that stopped six months ago. Insights lists the two
// live ones at their current price with a monthly total, and the gym under
// "No longer charging" with no cost. Throwaway user; runs under both the
// desktop and the narrow mobile project.

withoutAI(test)

test.describe('recurring charges', () => {
  test('a price change keeps the subscription, a stopped one is set apart', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `recurring-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    await post(cookie, '/accounts', {
      name: 'Subs Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })
    const ago = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString().slice(0, 10)
    const csv = [
      'Date,Description,Amount',
      ...[150, 120, 90].map((d) => `${ago(d)},STREAMFLIX,-9.99`),
      ...[60, 30, 0].map((d) => `${ago(d)},STREAMFLIX,-15.49`),
      ...[62, 31, 1].map((d) => `${ago(d)},TUNEBOX MUSIC,-10.99`),
      ...[240, 210, 180].map((d) => `${ago(d)},IRONWORKS GYM,-40.00`),
      `${ago(2)},CORNER GROCER,-54.20`,
    ].join('\n')

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    await accountAction(page, 'Import transactions')
    await page.locator('select').first().selectOption({ label: 'Subs Checking' })
    await page.locator('input[type=file]').setInputFiles({ name: 'subs.csv', mimeType: 'text/csv', buffer: Buffer.from(csv) })
    await page.getByRole('button', { name: 'Preview', exact: true }).click()
    await page.getByRole('button', { name: 'Import 13 new' }).click()
    await expect(page.getByText('Import transactions', { exact: true })).toBeHidden()

    // The API is the exact record: current-run figures and status.
    type Item = { merchant: string, cadence: string, occurrences: number, last_amount: string, monthly_equivalent: string, status: string }
    const items = (await get(cookie, '/dashboard/recurring')).data as Item[]
    const find = (re: RegExp) => items.find((i) => re.test(i.merchant))
    expect(find(/streamflix/i)).toMatchObject({ cadence: 'monthly', occurrences: 3, last_amount: '15.49', monthly_equivalent: '15.49', status: 'active' })
    expect(find(/tunebox/i)).toMatchObject({ cadence: 'monthly', occurrences: 3, last_amount: '10.99', status: 'active' })
    expect(find(/ironworks/i)).toMatchObject({ cadence: 'monthly', status: 'lapsed' })
    expect(find(/grocer/i)).toBeUndefined()

    await page.goto('/insights')
    const heading = page.getByRole('heading', { name: 'Recurring charges' })
    await heading.scrollIntoViewIfNeeded()
    // Monthly charges cost exactly their amount: 15.49 + 10.99.
    await expect(page.getByTestId('recurring-total')).toContainText(/26\.48.*\/mo across 2 charges/)

    const active = page.getByRole('list', { name: 'Active recurring charges' })
    await expect(active.getByRole('listitem')).toHaveCount(2)
    await expect(active.getByRole('listitem').filter({ hasText: /streamflix/i })).toContainText('$15.49/mo')
    await expect(active.getByRole('listitem').filter({ hasText: /tunebox/i })).toContainText('10.99')
    await expect(active).not.toContainText(/ironworks/i)

    await page.getByRole('button', { name: 'Recurring charge details' }).click()
    const details = page.getByRole('dialog', { name: 'Recurring charges' })
    const stopped = details.getByRole('list', { name: 'Recurring charges that stopped' })
    await expect(details.getByRole('heading', { name: 'No longer charging' })).toBeVisible()
    const gym = stopped.getByRole('listitem').filter({ hasText: /ironworks/i })
    await expect(gym).toContainText('40.00')
    await expect(gym).toContainText('last on')
    await expect(gym).not.toContainText('/mo')
    // Friendly dates, never raw ISO.
    await expect(details).not.toContainText(/\d{4}-\d{2}-\d{2}/)

    await stopped.scrollIntoViewIfNeeded()
    await testInfo.attach(`${testInfo.project.name}-recurring`, { body: await page.screenshot(), contentType: 'image/png' })
    await testInfo.attach(`${testInfo.project.name}-recurring-viewport`, { body: await page.screenshot(), contentType: 'image/png' })
    await expectNoOverflow(page)
  })
})
