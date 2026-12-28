import { expect, test, type Page } from '@playwright/test'
import { randomBytes } from 'node:crypto'
import { signIn } from '../fixtures/session.mjs'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { createThrowawayUser, post, signin, withQAClient } from '../fixtures/state.mjs'

// Per-connection sync pause and reauthorization reminder delay (#1174). Needs
// no Plaid credentials: the stopped connections are seeded through SQL, and
// nothing here reaches a bank. Throwaway user; desktop and mobile projects.

const PAUSE = 'QA Pause Bank'
const DELAY = 'QA Delay Bank'

test('pauses one connection and puts off the other until its delay has passed', async ({ page, browser }, testInfo) => {
  test.setTimeout(90_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `sync-preferences-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const suffix = randomBytes(6).toString('hex')
  // The delayed bank's last round got its transactions and not its holdings:
  // last_synced_at is today, the last complete sync eight days ago.
  for (const bank of [
    { name: PAUSE, id: `qa-pause-${suffix}`, complete: 4, accounts: [['QA Paused Card', 'checking']] },
    { name: DELAY, id: `qa-delay-${suffix}`, complete: 8, accounts: [['QA Delayed Savings', 'savings'], ['QA Delayed Brokerage', 'investment'], ['QA Delayed Retirement', 'investment']] },
  ]) {
    await withQAClient((client) => client.query(
      `INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc, institution_name, status, last_sync_status,
                                last_synced_at, last_complete_sync_at, last_sync_error)
       VALUES ($1, $2, '\\x00'::bytea, $3, 'active', 'reauth_required', NOW(), NOW() - $4 * INTERVAL '1 day',
               'ITEM_LOGIN_REQUIRED: the login details of this item have changed')`,
      [user.id, bank.id, bank.name, bank.complete],
    ))
    for (const [name, type] of bank.accounts) {
      const acct = await post(cookie, '/accounts', { name, institution_slug: 'manual', account_type: type, currency: 'USD' })
      await withQAClient((client) => client.query('UPDATE accounts SET plaid_item_id = $1 WHERE id = $2', [bank.id, acct.data.id]))
    }
  }

  await signIn(page, user.email, user.password)
  await page.goto('/insights')
  const banner = page.getByRole('status').filter({ hasText: /stopped updating|· Last sync/ })
  await expect(banner).toContainText('2 banks stopped updating')

  await page.goto('/settings/institutions')
  const paused = page.getByRole('group', { name: PAUSE })
  const delayed = page.getByRole('group', { name: DELAY })
  await expect(paused.getByText(/Your bank needs you to sign in again/)).toBeVisible()

  // One press pauses, from the keyboard.
  await page.getByRole('button', { name: `Pause auto-sync for ${PAUSE}` }).press('Enter')
  await expect(paused.getByText('Paused', { exact: true })).toBeVisible()
  await expect(paused.getByText(/Last successful sync/)).toBeVisible()
  await expect(page.getByRole('button', { name: `Resume auto-sync for ${PAUSE}` })).toBeVisible()
  await expect(delayed.getByText('Paused', { exact: true })).toHaveCount(0)

  // A failed save is not shown as done, and the same button tries again.
  const days = page.getByRole('textbox', { name: `Reminder days for ${DELAY}` })
  const save = page.getByRole('button', { name: `Save reminder days for ${DELAY}` })
  await expect(days).toHaveValue('0')
  await page.route('**/api/v1/plaid/items/*/preferences', (route) => route.fulfill({ status: 500, json: { error: 'synthetic failure', code: 'INTERNAL' } }), { times: 1 })
  await days.fill('30')
  await days.press('Enter')
  await expect(delayed.getByRole('alert')).toContainText('Couldn’t save')
  await expect(delayed.getByText('Saved', { exact: true })).toHaveCount(0)
  await expect(delayed.getByText(/Your bank needs you to sign in again/)).toBeVisible()
  await save.click()
  await expect(delayed.getByText('Saved', { exact: true })).toBeVisible()
  await expect(delayed.getByText(/Reminder after/)).toBeVisible()
  await expect(delayed.getByText(/Your bank needs you to sign in again/)).toHaveCount(0)

  // Saved on the server: a reload and another device read the same.
  await page.reload()
  await expect(days).toHaveValue('30')
  await expect(paused.getByText('Paused', { exact: true })).toBeVisible()
  const other = await browser.newContext()
  const second = await other.newPage()
  await signIn(second, user.email, user.password)
  await second.goto('/settings/institutions')
  await expect(second.getByRole('textbox', { name: `Reminder days for ${DELAY}` })).toHaveValue('30')
  await expect(second.getByRole('group', { name: PAUSE }).getByText('Paused', { exact: true })).toBeVisible()
  await other.close()

  const desktop = page.viewportSize()!
  const narrow = testInfo.project.name.startsWith('mobile')
  if (narrow) await page.setViewportSize({ width: 390, height: 844 })
  await expectNoOverflow(page, 'linked institutions')
  await expectNoClipping(page, 'linked institutions with preferences')
  await page.screenshot({ path: testInfo.outputPath('settings-quiet.png'), fullPage: true })

  // Neither bank asks anywhere, and neither passes for up to date.
  await page.goto('/insights')
  await expect(page.getByRole('heading', { name: 'Insights', level: 1 })).toBeVisible()
  await expect(page.getByText('Loading…')).toHaveCount(0)
  await expect(banner).toHaveCount(0)

  await page.goto('/accounts')
  const pausedRow = page.getByRole('row').filter({ hasText: 'QA Paused Card' })
  await expect(pausedRow.getByRole('link', { name: 'Paused', exact: true }).filter({ visible: true })).toHaveCount(1)
  await expect(pausedRow).toContainText('Last successful sync')
  for (const name of ['QA Delayed Savings', 'QA Delayed Brokerage', 'QA Delayed Retirement']) {
    const row = page.getByRole('row').filter({ hasText: name })
    await expect(row.getByRole('link', { name: 'Not updating' }).filter({ visible: true })).toHaveCount(1)
    await expect(row).toContainText('Reminder after')
  }
  await expect(page.getByText(/Needs reauthorization|stale/)).toHaveCount(0)
  await expect(banner).toHaveCount(0)
  await expectNoOverflow(page, 'accounts')
  await expectNoClipping(page, 'accounts with quiet connections')
  await page.screenshot({ path: testInfo.outputPath('accounts-quiet.png'), fullPage: true })

  await pausedRow.getByRole('link', { name: 'QA Paused Card', exact: false }).first().click()
  await page.waitForURL(/\/accounts\/\d+/)
  await expect(page.getByRole('link', { name: 'Paused', exact: true })).toBeVisible()
  await expect(page.getByText(/Needs reauthorization/)).toHaveCount(0)
  await expectNoOverflow(page, 'account detail')
  await page.screenshot({ path: testInfo.outputPath('detail-paused.png') })

  // A shorter delay has already passed: it asks at once, for that bank only.
  await page.setViewportSize(desktop)
  await page.goto('/settings/institutions')
  await days.fill('7')
  await save.click()
  await expect(delayed.getByText(/Your bank needs you to sign in again/)).toBeVisible()
  await page.goto('/insights')
  await expect(banner).toContainText(`${DELAY} · Last sync`)

  // Resume keeps the other choice and brings the paused bank's reminder back.
  await page.goto('/settings/institutions')
  await page.getByRole('button', { name: `Resume auto-sync for ${PAUSE}` }).press('Space')
  await expect(page.getByRole('button', { name: `Pause auto-sync for ${PAUSE}` })).toBeVisible()
  await expect(paused.getByText(/Your bank needs you to sign in again/)).toBeVisible()
  await expect(days).toHaveValue('7')
  await page.goto('/insights')
  await expect(banner).toContainText('2 banks stopped updating')
})

test('treats access that ran out as a needed sign-in before any sync says so', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `sync-lapsed-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const bank = 'QA Lapsed Bank'
  const itemID = `qa-lapsed-${randomBytes(6).toString('hex')}`
  await withQAClient((client) => client.query(
    `INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc, institution_name, status, last_sync_status,
                              last_synced_at, last_complete_sync_at, consent_expires_at, reauth_reminder_days)
     VALUES ($1, $2, '\\x00'::bytea, $3, 'active', 'ok', NOW() - INTERVAL '2 days', NOW() - INTERVAL '2 days',
             NOW() - INTERVAL '1 hour', 7)`,
    [user.id, itemID, bank],
  ))
  const acct = await post(cookie, '/accounts', { name: 'QA Lapsed Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD' })
  await withQAClient((client) => client.query('UPDATE accounts SET plaid_item_id = $1 WHERE id = $2', [itemID, acct.data.id]))

  await signIn(page, user.email, user.password)
  await page.goto('/accounts')
  const row = page.getByRole('row').filter({ hasText: 'QA Lapsed Checking' })
  await expect(row.getByRole('link', { name: 'Not updating' }).filter({ visible: true })).toHaveCount(1)
  await expect(row).toContainText('Reminder after')
  await expect(page.getByText(/Synced|Needs reauthorization/)).toHaveCount(0)
  await expect(page.getByRole('status').filter({ hasText: bank })).toHaveCount(0)

  await page.goto(`/accounts/${acct.data.id}`)
  await expect(page.getByRole('link', { name: 'Not updating' })).toBeVisible()
  await expect(page.getByText(/Reminder after/)).toBeVisible()

  await page.goto('/settings/institutions')
  const connection = page.getByRole('group', { name: bank })
  await expect(connection.getByText(/Not updating until you sign in again .+ Reminder after/)).toBeVisible()
  await expect(connection.getByText(/Synced/)).toHaveCount(0)
  await expectNoOverflow(page, 'linked institutions with lapsed access')

  // With no delay it asks everywhere, though the last sync still says ok.
  await page.getByRole('textbox', { name: `Reminder days for ${bank}` }).fill('0')
  await page.getByRole('button', { name: `Save reminder days for ${bank}` }).click()
  await expect(connection.getByText(/Your bank needs you to sign in again/)).toBeVisible()
  await page.goto('/accounts')
  await expect(row.getByRole('link', { name: 'Needs reauthorization' }).filter({ visible: true })).toHaveCount(1)
  await expect(page.getByRole('status').filter({ hasText: bank })).toContainText('Access expired')
})

async function expectNoOverflow(page: Page, where: string) {
  const extra = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(extra, `${where} scrolls sideways`).toBeLessThanOrEqual(0)
}
