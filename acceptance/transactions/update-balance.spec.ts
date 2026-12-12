import { expect, test, type Page } from '@playwright/test'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { createThrowawayUser } from '../fixtures/state.mjs'

// Journey for manual "Update balance" (#504, Daily Driver gate 4): a manual
// account's balance is set to what the bank reports, the first update anchors
// an opening balance, a later one writes an adjustment that flags the account
// and is explained + acknowledged on the Reconciliation page, and neither
// counts as spending. Throwaway user; runs under desktop and mobile projects.

test.describe('update manual account balance', () => {
  test('update balance, reconcile, acknowledge', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `balance-${testInfo.project.name}` })
    const cookie = await apiSignin(user.email, user.password)
    const acct = await api(cookie, '/accounts', {
      name: 'Balance Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })
    const accountID = acct.data.id as number
    const now = new Date()
    const day1 = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
    const tx = (amount: string, description: string) =>
      api(cookie, '/transactions', { account_id: accountID, amount, description, transaction_date: day1, source: 'csv' })
    await tx('1200.00', 'QA Payroll')
    await tx('-100.00', 'QA Grocer')

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    const row = page.getByRole('row').filter({ hasText: 'Balance Checking' })
    await expect(row).toContainText('1,100.00')
    // #511: the balance, its action, sync state and row actions are on
    // screen at every width, not behind a sideways scroll of the table.
    await expectInViewport(page, row.getByText('1,100.00 USD', { exact: true }))
    await expectInViewport(page, row.getByRole('button', { name: 'Update balance for Balance Checking' }))
    await expectInViewport(page, row.getByRole('button', { name: /Import transactions/ }))
    await expectInViewport(page, row.getByRole('button', { name: /^Edit/ }))
    // #657: Delete sits in the edit dialog, never inline beside Edit.
    await expect(row.getByRole('button', { name: /^Delete/ })).toHaveCount(0)
    await expect(page.getByText('Manage your accounts and PII.')).toHaveCount(0)
    await testInfo.attach('accounts-list', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // First update: no anchor yet, so the difference becomes the opening balance.
    await row.getByRole('button', { name: 'Update balance for Balance Checking' }).click()
    const dialog = page.getByRole('dialog', { name: /Update balance/ })
    const input = dialog.getByLabel('Balance (USD)')
    await expect(input).toHaveValue('1100')
    await expectNoOverflow(page)
    // Validation keeps the dialog open.
    await input.fill('lots')
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(dialog.getByRole('alert')).toContainText('Enter the balance as a number')
    await input.fill('2500.00')
    // #512: the error clears once the field is valid again.
    await expect(dialog.getByRole('alert')).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(dialog.getByRole('status')).toContainText('2,500.00')
    await expect(dialog.getByRole('status')).toContainText(/Offbook added 1,400\.00 USD so your transactions add up to it/)
    await expect(dialog.getByRole('status')).toContainText('recorded as this account’s opening balance')
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('2,500.00')
    // Reported now, not as of midnight UTC (which read "23h ago"), and in
    // the user's words rather than the stored source (#665).
    await expect(row).toContainText(/Reported (just now|\dm ago) by you/)
    await expect(row).not.toContainText('via manual')
    await expect(row.getByText('needs attention')).toHaveCount(0)

    // Second update: a 150.00 shortfall is an adjustment (10% > threshold).
    await row.getByRole('button', { name: 'Update balance for Balance Checking' }).click()
    await input.fill('2350.00')
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(dialog.getByRole('status')).toContainText(/Offbook took off 150\.00 USD so your transactions add up to it/)
    await expect(dialog.getByRole('status')).toContainText('recorded as an adjustment')
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('2,350.00')
    // #697: the reason is visible text naming the amount, the link's name
    // carries the reason and destination, and phones get a ≥40px target.
    const attention = row.getByRole('link', { name: /needs attention.*Unexplained adjustment of 150\.00 USD.*review in Reconciliation/ })
    await expect(attention).toBeVisible()
    expect(await attention.getAttribute('title')).toBeNull()
    const box = await attention.boundingBox()
    expect(box!.height).toBeGreaterThanOrEqual(page.viewportSize()!.width < 768 ? 40 : 16)
    await expectInViewport(page, attention)
    // The reason must not widen the name column and push the balance or its
    // action off a phone screen (#511).
    await expectInViewport(page, row.getByText('2,350.00 USD', { exact: true }))
    await expectInViewport(page, row.getByRole('button', { name: 'Update balance for Balance Checking' }))
    await testInfo.attach('accounts-needs-attention', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // Adjustments and opening balances are not spending.
    const summary = await get(cookie, '/dashboard/summary')
    expect(Number(summary.data.spending)).toBe(100)
    expect(Number(summary.data.income)).toBe(1200)

    // The account summary must keep the review entry usable at narrow widths.
    const mobile = page.viewportSize()!.width < 768
    await page.setViewportSize(mobile ? { width: 320, height: 720 } : { width: 900, height: 768 })
    await page.goto('/insights')
    const insightsAttention = page.getByRole('link', { name: 'needs attention', exact: true })
    await insightsAttention.click()
    await expect(page).toHaveURL(new RegExp(`/accounts/${accountID}/reconciliation$`))
    await expectCheckingReconciliation(page, accountID, 'Balance Checking')
    // #512: plain language, no raw enum names, on every width.
    await expect(page.getByText(/compares it with what your transactions add up/)).toBeVisible()
    await expect(page.getByText('opening_balance')).toHaveCount(0)
    if (mobile) {
      // Stacked cards: every figure, the note input and both buttons are on
      // screen, not clipped behind a sideways-scrolling table.
      await expect(page.getByRole('table')).toHaveCount(0)
      const cards = page.getByRole('list', { name: 'Recorded balances' }).getByRole('listitem')
      await expect(cards.filter({ hasText: 'Opening balance' })).toContainText('You reported')
      const adj = cards.filter({ hasText: 'recorded as an adjustment' })
      await expect(adj).toContainText('2,350.00')
      await expect(adj).toContainText('Your transactions added up to')
      await expect(adj).toContainText('2,500.00')
      await expect(adj).toContainText('150.00')
      for (const t of ['2,350.00', '2,500.00']) await expectInViewport(page, adj.getByText(t))
      await adj.getByRole('button', { name: /mark as reviewed/ }).click()
      await expectInViewport(page, adj.getByLabel('Note'))
      await expectInViewport(page, adj.getByRole('button', { name: 'Mark reviewed' }))
      await expectInViewport(page, adj.getByRole('button', { name: 'Cancel' }))
      await testInfo.attach('reconciliation-acknowledge', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
      await adj.getByLabel('Note').fill('Monthly fee per bank statement')
      await adj.getByRole('button', { name: 'Mark reviewed' }).click()
      await expect(adj).toContainText('Reviewed')
    } else {
      const table = page.getByRole('table')
      const wideTable = await table.evaluate((element) => {
        const wrapper = element.parentElement!
        wrapper.scrollBy(500, 0)
        return { outside: document.scrollingElement!.scrollWidth - innerWidth, inside: wrapper.scrollLeft }
      })
      expect(wideTable.outside).toBe(0)
      expect(wideTable.inside).toBeGreaterThan(0)
      await expect(table.getByRole('columnheader', { name: 'Your transactions' })).toBeVisible()
      await expect(table.getByRole('row').filter({ hasText: 'Opening balance' })).toContainText('You')
      const adj = table.getByRole('row').filter({ hasText: 'Adjustment' })
      await expect(adj).toContainText('2,350.00')
      await expect(adj).toContainText('150.00')
      await adj.getByRole('button', { name: /mark as reviewed/ }).click()
      await page.getByLabel('Note').fill('Monthly fee per bank statement')
      await testInfo.attach('reconciliation-acknowledge', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
      await page.getByRole('button', { name: 'Mark reviewed', exact: true }).click()
      await expect(adj).toContainText('Reviewed')
    }
    await testInfo.attach('reconciliation-reviewed', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await expectNoOverflow(page)

    await page.goto('/accounts')
    await expect(row).toContainText('2,350.00')
    await expect(row.getByText('needs attention')).toHaveCount(0)
    await page.reload()
    await expect(row).toContainText('2,350.00')
  })

  // #704: the starting balance typed when adding a manual account is a
  // reported balance. Reconciliation lists it instead of "No balances recorded
  // yet", Accounts says who reported it, and a later update is explained
  // against it.
  test('starting balance shows in Reconciliation', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `balance-start-${testInfo.project.name}` })
    await signIn(page, user.email, user.password)
    await page.goto('/accounts/add')
    await page.getByRole('button', { name: 'Add manually', exact: true }).click()
    await page.getByLabel('Account name').fill('Start Checking')
    await page.getByLabel('Institution').fill('Ally Bank')
    await page.getByLabel('Current balance (optional)').fill('3200.00')
    await page.getByLabel('Current balance (optional)').press('Enter')
    await expect(page).toHaveURL(/\/accounts$/)

    const row = page.getByRole('row').filter({ hasText: 'Start Checking' })
    await expect(row).toContainText('3,200.00')
    await expect(row).toContainText(/Reported (just now|\dm ago) by you/)
    await expect(row.getByText('needs attention')).toHaveCount(0)

    // The starting balance is the first checkpoint, recorded as the opening balance.
    const cookie = await apiSignin(user.email, user.password)
    const accounts = (await get(cookie, '/accounts')).data as { id: number; name: string }[]
    const accountID = accounts.find((a) => a.name === 'Start Checking')!.id
    await page.goto(`/accounts/${accountID}/reconciliation`)
    await expectCheckingReconciliation(page, accountID, 'Start Checking')
    await expect(page.getByText(/No balances recorded yet/)).toHaveCount(0)
    const mobile = page.viewportSize()!.width < 768
    const opening = mobile
      ? page.getByRole('list', { name: 'Recorded balances' }).getByRole('listitem').filter({ hasText: 'Opening balance' })
      : page.getByRole('table').getByRole('row').filter({ hasText: 'Opening balance' })
    await expect(opening).toContainText('3,200.00')
    await expect(opening).toContainText(mobile ? 'You reported' : 'You')
    await expectNoOverflow(page)
    await testInfo.attach('reconciliation-starting-balance', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // A later update is an adjustment against the starting balance, not a
    // second opening balance.
    await page.goto('/accounts')
    await row.getByRole('button', { name: 'Update balance for Start Checking' }).click()
    const dialog = page.getByRole('dialog', { name: /Update balance/ })
    await dialog.getByLabel('Balance (USD)').fill('3150.00')
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(dialog.getByRole('status')).toContainText(/Offbook took off 50\.00 USD so your transactions add up to it/)
    await expect(dialog.getByRole('status')).toContainText('recorded as an adjustment')
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('3,150.00')
  })

  // #669: a balance for a past day is checked against the transactions up to
  // that day; later spending still counts and today's balance is not reset.
  test('past-dated balance keeps later transactions', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `balance-past-${testInfo.project.name}` })
    const cookie = await apiSignin(user.email, user.password)
    const acct = await api(cookie, '/accounts', {
      name: 'Past Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })
    const accountID = acct.data.id as number
    const day = (offset: number) => {
      const d = new Date()
      d.setUTCDate(d.getUTCDate() - offset)
      return d.toISOString().slice(0, 10)
    }
    const past = day(60)
    const tx = (amount: string, description: string, date: string) =>
      api(cookie, '/transactions', { account_id: accountID, amount, description, transaction_date: date, source: 'csv' })
    await tx('1000.00', 'QA Deposit', past)
    await tx('-100.00', 'QA Grocer', day(50))

    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    const row = page.getByRole('row').filter({ hasText: 'Past Checking' })
    await expect(row).toContainText('900.00')

    const open = async () => {
      await row.getByRole('button', { name: 'Update balance for Past Checking' }).click()
      return page.getByRole('dialog', { name: /Update balance/ })
    }
    // The correct balance on that day: recorded, nothing adjusted.
    let dialog = await open()
    await dialog.getByLabel('Balance (USD)').fill('1000.00')
    await dialog.getByLabel('As of').fill(past)
    await expect(dialog.getByText('Transactions after that date stay as they are.')).toBeVisible()
    await expectNoOverflow(page)
    await testInfo.attach('update-balance-past-form', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    const status = dialog.getByRole('status')
    await expect(status).toContainText('1,000.00')
    await expect(status).toContainText('Balance today is')
    await expect(status).toContainText('900.00')
    await expect(status).toContainText('already add up to this balance')
    await testInfo.attach('update-balance-past-saved', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('900.00')
    // #673: the row says what was reported for that day, not "Reported
    // <day>" under today's 900.00.
    await expect(row).toContainText(/You reported 1,000\.00 USD for [A-Z][a-z]{2} \d{1,2}/)
    await expect(row).not.toContainText(/Reported [A-Z][a-z]{2} \d/)

    // A real discrepancy that day is recorded there (as the first reconciling
    // row, the opening balance); the later −100 still applies.
    dialog = await open()
    await dialog.getByLabel('Balance (USD)').fill('1100.00')
    await dialog.getByLabel('As of').fill(past)
    await dialog.getByRole('button', { name: 'Save balance' }).click()
    await expect(status).toContainText(/Offbook added 100\.00 USD on .+ so your transactions add up to it/)
    await expect(status).toContainText('recorded as this account’s opening balance')
    await expect(status).not.toContainText('an opening balance of')
    await expect(status).not.toContainText('adjustment')
    await expect(status).toContainText('Balance today is')
    await expect(status).toContainText('1,000.00')
    await expectNoOverflow(page)
    await testInfo.attach('update-balance-past-adjusted', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(row).toContainText('1,000.00')
    await page.reload()
    await expect(row).toContainText('1,000.00')
    await expect(row).toContainText(/You reported 1,100\.00 USD for [A-Z][a-z]{2} \d{1,2}/)
    await expectNoOverflow(page)
    await testInfo.attach('accounts-past-reported', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
  })
})

async function expectCheckingReconciliation(page: Page, accountID: number, name: string) {
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible()
  const views = page.getByRole('navigation', { name: 'Account views' })
  await expect(views.getByRole('link', { name: 'Reconciliation' })).toHaveAttribute('aria-current', 'page')
  await expect(views.getByRole('link', { name: 'Transactions' })).toHaveAttribute('href', `/accounts/${accountID}`)
  await expect(views.getByRole('link', { name: 'Holdings' })).toHaveCount(0)
}

async function apiSignin(email: string, password: string) {
  const res = await fetch(`${acceptanceAPIURL()}/auth/signin`, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ email, password }),
  })
  if (!res.ok) throw new Error(`signin ${res.status}`)
  return res.headers.get('set-cookie')!.split(';')[0]
}

async function get(cookie: string, path: string) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, { headers: { cookie } })
  if (!res.ok) throw new Error(`${path} ${res.status} ${await res.text()}`)
  return res.json()
}

async function api(cookie: string, path: string, body: unknown) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, {
    method: 'POST', headers: { 'content-type': 'application/json', cookie }, body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`${path} ${res.status} ${await res.text()}`)
  return res.json()
}

async function signIn(page: Page, email: string, password: string) {
  await page.goto('/signin')
  await page.getByLabel(/email/i).fill(email)
  await page.getByLabel(/password/i).fill(password)
  await page.getByRole('button', { name: /sign in/i }).click()
  await page.waitForURL(/\/insights|\/h\/insights|\/accounts/)
}

async function expectNoOverflow(page: Page) {
  const o = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth + 1)
  expect(o, 'no horizontal overflow').toBe(false)
}

async function expectInViewport(page: Page, loc: ReturnType<Page['getByRole']>) {
  await expect(loc).toBeVisible()
  const box = await loc.boundingBox()
  const vw = page.viewportSize()!.width
  expect(box, 'element rendered').not.toBeNull()
  expect(box!.x, 'left edge on screen').toBeGreaterThanOrEqual(0)
  expect(box!.x + box!.width, 'right edge on screen').toBeLessThanOrEqual(vw)
}
