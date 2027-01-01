import { expect, test, type Page } from '@playwright/test'
import { mkdir, stat } from 'node:fs/promises'
import { join } from 'node:path'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, get, post, signin } from '../fixtures/state.mjs'

function datesAroundToday() {
  const now = new Date()
  const y = now.getUTCFullYear()
  const m = now.getUTCMonth()
  const pad = (n: number) => String(n).padStart(2, '0')
  const firstOfMonth = `${y}-${pad(m + 1)}-01`
  const payments = Array.from({ length: 9 }, (_, i) => {
    const d = new Date(Date.UTC(y, m - i, 1))
    return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-01`
  })
  return { y, m, firstOfMonth, payments }
}

async function createLoan(cookie: string, name: string, balance: string, terms: Record<string, string>, openingDate = '2026-01-01') {
  const created = await post(cookie, '/accounts', {
    name, institution_slug: 'manual', account_type: 'loan', currency: 'USD',
  })
  const id = created.data.id as number
  await call(cookie, 'POST', `/accounts/${id}/balance`, { balance, as_of: openingDate })
  await call(cookie, 'POST', `/accounts/${id}/loan/terms`, terms)
  return id
}

function moneyValue(text: string) {
  return Number(text.replace(/[$,]/g, ''))
}

test('loan account opens on a compact Overview, keeps its ledger on the Transactions tab and previews extra payments', async ({ page }, testInfo) => {
  test.setTimeout(180_000)
  const suite = `loan-overview-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const cookie = await signin(user.email, user.password)
  const mobile = testInfo.project.name.startsWith('mobile')
  try {
    const { y, firstOfMonth, payments } = datesAroundToday()
    const account = await createLoan(cookie, 'QA Mortgage', '-400000', {
      effective_on: firstOfMonth, rate: '5.5', rate_type: 'variable', rate_changes_on: '2031-10-01',
      principal_and_interest: '2600', escrow: '640', matures_on: `${y + 21}-12-01`,
    }, `${y}-01-01`)
    const id = account as number
    for (const [i, date] of payments.entries()) {
      await call(cookie, 'POST', `/accounts/${id}/loan/payments`, {
        date, total: '3240', principal: String(766 + i * 3), interest: String(1834 - i * 3), escrow: '640',
      })
    }
    const loan = (await get(cookie, `/accounts/${id}/loan`)).data
    expect(loan.payments).toHaveLength(9)
    expect(loan.projection.schedule.length).toBeGreaterThan(240)

    await page.setViewportSize({ width: mobile ? 390 : 1280, height: mobile ? 844 : 900 })
    await signIn(page, user.email, user.password)
    await page.goto('/accounts')
    await page.getByRole('link', { name: 'QA Mortgage' }).click()
    await expect(page).toHaveURL(new RegExp(`/accounts/${id}$`))
    await expect(page.getByRole('heading', { name: 'QA Mortgage' })).toBeVisible()
    await expect(page.getByLabel('Account views').getByRole('link', { name: 'Overview' })).toHaveAttribute('aria-current', 'page')
    await expect(page.getByLabel('Account views').getByRole('link', { name: 'Transactions' })).toHaveAttribute('href', `/accounts/${id}/transactions`)
    await expect(page.getByLabel('Loan summary')).toBeVisible()
    await expect(page.getByRole('region', { name: 'Transaction list' })).toHaveCount(0)

    const summary = page.getByLabel('Loan summary')
    const summaryText = await summary.innerText()
    const parts = [...summaryText.matchAll(/\$[\d,]+\.\d{2} (principal|interest|escrow)/g)]
    expect(parts.length).toBeGreaterThanOrEqual(3)
    const total = summaryText.match(/\$[\d,]+\.\d{2}/)![0]
    const sum = parts.reduce((acc, match) => acc + moneyValue(match[0].split(' ')[0]), 0)
    expect(sum, 'next payment total equals its parts').toBe(moneyValue(total))
    expect(summaryText).toContain('Variable')
    expect(summaryText).toContain('Variable rate: estimate assumes the current rate')

    await expectNoOverflow(page)
    if (!mobile) {
      const height = await page.evaluate(() => document.documentElement.scrollHeight)
      expect(height, 'desktop Overview with 9 payments and a 21 year schedule fits 1400px').toBeLessThanOrEqual(1400)
    }
    const reportDir = join(process.cwd(), 'reports', 'loan-overview')
    await mkdir(reportDir, { recursive: true })
    const shot = join(reportDir, `overview-${testInfo.project.name}.png`)
    await page.screenshot({ path: shot, fullPage: true })
    expect((await stat(shot)).size).toBeGreaterThan(0)

    // Transactions tab only has the ledger and survives refresh and Back.
    await page.getByLabel('Account views').getByRole('link', { name: 'Transactions' }).click()
    await expect(page).toHaveURL(new RegExp(`/accounts/${id}/transactions$`))
    await expect(page.getByRole('region', { name: 'Transaction list' })).toBeVisible()
    await expect(page.getByLabel('Loan summary')).toHaveCount(0)
    await expect(page.getByText('Balance until payoff')).toHaveCount(0)
    await page.reload()
    await expect(page).toHaveURL(new RegExp(`/accounts/${id}/transactions$`))
    await expect(page.getByLabel('Account views').getByRole('link', { name: 'Transactions' })).toHaveAttribute('aria-current', 'page')
    await expect(page.getByRole('region', { name: 'Transaction list' })).toBeVisible()
    await page.goBack()
    await expect(page).toHaveURL(new RegExp(`/accounts/${id}$`))
    await expect(page.getByLabel('Loan summary')).toBeVisible()

    // A transaction link opens the Transactions tab focused on that row.
    const txList = (await get(cookie, `/transactions?account_id=${id}`)).data
    const txID = txList[0].id as number
    await page.goto(`/accounts/${id}?transaction=${txID}`)
    await expect(page).toHaveURL(new RegExp(`/accounts/${id}/transactions\\?transaction=${txID}$`))
    await expect(page.getByText(`Showing transaction #${txID}.`)).toBeVisible()
    await expect(page.getByLabel('Account views').getByRole('link', { name: 'Transactions' })).toHaveAttribute('aria-current', 'page')
    await expect(page.getByLabel('Loan summary')).toHaveCount(0)

    // Extra payment preview: a result, an extra line and no ledger changes.
    await page.goto(`/accounts/${id}`)
    await expect(page.getByLabel('Loan summary')).toBeVisible()
    const before = (await get(cookie, `/accounts/${id}/loan`)).data
    await page.getByRole('button', { name: 'Try extra payments' }).click()
    await expect(page.getByRole('button', { name: 'Try extra payments' })).toHaveAttribute('aria-expanded', 'true')
    await expect(page.getByText(/Nothing is saved/)).toBeVisible()
    const linesBefore = await page.locator('.recharts-line-curve').count()
    expect(linesBefore).toBe(2)
    await page.getByLabel('Extra each month').fill('500')
    await page.getByRole('button', { name: 'Calculate' }).click()
    await expect(page.getByText(/Paid off /)).toBeVisible()
    await expect(page.getByText(/sooner/)).toBeVisible()
    await expect(page.getByText(/saves/)).toBeVisible()
    await expect.poll(() => page.locator('.recharts-line-curve').count()).toBe(3)
    const slider = page.getByRole('slider', { name: 'Balance until payoff' })
    await slider.focus()
    await page.keyboard.press('Home')
    for (let i = 0; i < 30; i++) {
      if (((await slider.getAttribute('aria-valuetext')) ?? '').includes('with extra payments')) break
      await page.keyboard.press('ArrowRight')
    }
    await expect(slider).toHaveAttribute('aria-valuetext', /with extra payments/)
    const after = (await get(cookie, `/accounts/${id}/loan`)).data
    expect(after.payments).toEqual(before.payments)
    expect(after.current_terms).toEqual(before.current_terms)
    await page.getByLabel('Extra each month').fill('')
    await expect(page.getByText(/Paid off /)).toHaveCount(0)
    await expect.poll(() => page.locator('.recharts-line-curve').count()).toBe(2)

    // Show all, edit, add and delete payments; this year's total and next payment follow.
    const paymentsCard = page.getByRole('region', { name: 'Payments' })
    const showAll = paymentsCard.getByRole('button', { name: 'Show all 9 payments' })
    await expect(showAll).toHaveAttribute('aria-expanded', 'false')
    await showAll.click()
    await expect(paymentsCard.getByRole('button', { name: 'Show fewer of 9 payments' })).toHaveAttribute('aria-expanded', 'true')
    await expect(paymentsCard.getByRole('button', { name: /^Payment on / })).toHaveCount(9)
    const yearTotalBefore = await paymentsCard.getByRole('row', { name: new RegExp(`${y} (so far|total)`) }).innerText()
    const nextBefore = await summary.innerText()

    const editDate = payments[0]
    await paymentsCard.getByRole('button', { name: `Payment on ${editDate}` }).click()
    await paymentsCard.getByRole('button', { name: 'Edit payment' }).click()
    await page.getByLabel('Principal').fill('700')
    await page.getByRole('button', { name: 'Save payment' }).click()
    await expect.poll(async () => paymentsCard.getByRole('row', { name: new RegExp(`${y} (so far|total)`) }).innerText()).not.toBe(yearTotalBefore)
    await expect.poll(async () => summary.innerText()).not.toBe(nextBefore)

    await paymentsCard.getByRole('button', { name: 'Add payment' }).click()
    // On the 1st the seeded payment already sits on today, so use yesterday (the last day of the previous month).
    const addDay = new Date()
    if (addDay.getUTCDate() === 1) addDay.setUTCDate(0)
    const addDate = `${addDay.getUTCFullYear()}-${String(addDay.getUTCMonth() + 1).padStart(2, '0')}-${String(addDay.getUTCDate()).padStart(2, '0')}`
    await page.getByLabel('Payment date').fill(addDate)
    await page.getByLabel('Principal').fill('100')
    await page.getByLabel('Interest').fill('50')
    await page.getByRole('button', { name: 'Save payment' }).click()
    await expect(paymentsCard.getByRole('button', { name: 'Show fewer of 10 payments' })).toBeVisible()
    const added = paymentsCard.getByRole('button', { name: `Payment on ${addDate}` })
    await expect(added).toBeVisible()
    page.once('dialog', (dialog) => dialog.accept())
    await added.click()
    await paymentsCard.getByRole('button', { name: 'Delete payment' }).click()
    await expect(paymentsCard.getByRole('button', { name: 'Show fewer of 9 payments' })).toBeVisible()
    await expect(paymentsCard.getByRole('button', { name: `Payment on ${addDate}` })).toHaveCount(0)

    // Keyboard reaches the folded rows and tells open from closed.
    const schedule = page.getByRole('button', { name: /^Payment schedule/ })
    const terms = page.getByRole('button', { name: /^Loan terms/ })
    await expect(schedule).toHaveAttribute('aria-expanded', 'false')
    await expect(terms).toHaveAttribute('aria-expanded', 'false')
    await schedule.focus()
    await page.keyboard.press('Enter')
    await expect(schedule).toHaveAttribute('aria-expanded', 'true')
    await expect(page.getByText(/Open a year to see each month/)).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(schedule).toHaveAttribute('aria-expanded', 'false')
    await terms.focus()
    await page.keyboard.press('Enter')
    await expect(terms).toHaveAttribute('aria-expanded', 'true')
    await expect(page.getByRole('heading', { name: 'Current terms' })).toBeVisible()
    await expect(page.getByText(/rate_type|matures on/)).toHaveCount(0)
    await page.getByRole('button', { name: 'Add term' }).click()
    await expect(page.getByText('Add a term')).toBeVisible()
    await page.getByRole('button', { name: 'Cancel' }).click()
    await expectNoOverflow(page)
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})

test('loan cases explain missing terms, interest-only, credit lines, paid off and no payments in light and dark at desktop and phone widths', async ({ page }, testInfo) => {
  test.setTimeout(300_000)
  const suite = `loan-states-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const cookie = await signin(user.email, user.password)
  const mobile = testInfo.project.name.startsWith('mobile')
  const reportDir = join(process.cwd(), 'reports', 'loan-overview')
  await mkdir(reportDir, { recursive: true })
  try {
    const { y, firstOfMonth } = datesAroundToday()
    const base = { effective_on: firstOfMonth, matures_on: `${y + 21}-12-01` }
    const accounts = {
      'missing-rate': await createLoan(cookie, 'Missing rate', '-300000', { ...base, principal_and_interest: '2000', escrow: '350' }, `${y}-01-01`),
      'missing-payment': await createLoan(cookie, 'Missing payment', '-300000', { ...base, rate: '6', rate_type: 'fixed', escrow: '350' }, `${y}-01-01`),
      'interest-only': await createLoan(cookie, 'Interest only', '-300000', { ...base, rate: '6', rate_type: 'fixed', escrow: '350', interest_only_until: `${y + 1}-06-01` }, `${y}-01-01`),
      'credit-line': await createLoan(cookie, 'Credit line', '-20000', { ...base, rate: '7', rate_type: 'variable', credit_limit: '50000' }, `${y}-01-01`),
      'no-payments': await createLoan(cookie, 'No payments', '-300000', { ...base, rate: '5', rate_type: 'fixed', principal_and_interest: '2000', escrow: '0' }, `${y}-01-01`),
      'paid-off': await (async () => {
        const id = await createLoan(cookie, 'Paid off', '-1000', { ...base, rate: '5', rate_type: 'fixed', principal_and_interest: '1000', matures_on: `${y}-12-01` }, `${y}-01-01`)
        await call(cookie, 'POST', `/accounts/${id}/loan/payments`, { date: firstOfMonth, total: '1000', principal: '1000', interest: '0' })
        return id
      })(),
    }
    const expectations: Record<string, string> = {
      'missing-rate': 'Missing interest rate',
      'missing-payment': 'Missing monthly payment',
      'interest-only': 'Interest-only through',
      'credit-line': 'No fixed payment',
      'no-payments': 'No payments recorded yet',
      'paid-off': 'Paid off',
    }
    await page.setViewportSize({ width: mobile ? 390 : 1280, height: mobile ? 844 : 900 })
    await signIn(page, user.email, user.password)
    for (const [state, id] of Object.entries(accounts)) {
      for (const theme of ['light', 'dark'] as const) {
        await page.evaluate((value) => window.localStorage.setItem('offbook.theme', value), theme)
        await page.goto(`/accounts/${id}`)
        if (theme === 'dark') await expect(page.locator('html')).toHaveClass(/\bdark\b/)
        else await expect(page.locator('html')).not.toHaveClass(/\bdark\b/)
        await expect(page.getByLabel('Loan summary')).toBeVisible()
        await expect(page.getByText(expectations[state]).first()).toBeVisible()
        if (state === 'missing-rate' || state === 'missing-payment' || state === 'credit-line') {
          await expect(page.getByRole('button', { name: 'Fill in terms' }).first()).toBeVisible()
        }
        if (state === 'no-payments' || state === 'paid-off') {
          await expect(page.getByRole('button', { name: 'Add payment' })).toBeVisible()
        }
        await expectNoOverflow(page)
        const file = join(reportDir, `state-${state}-${testInfo.project.name}-${theme}.png`)
        await page.screenshot({ path: file, fullPage: true })
        expect((await stat(file)).size).toBeGreaterThan(0)
      }
    }
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})

test('other account kinds keep their tabs, default page and old links', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  const suite = `loan-other-kinds-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const cookie = await signin(user.email, user.password)
  try {
    const checking = (await post(cookie, '/accounts', { name: 'QA Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD', balance: '1000' })).data.id as number
    const card = (await post(cookie, '/accounts', { name: 'QA Card', institution_slug: 'manual', account_type: 'credit_card', currency: 'USD', balance: '-200' })).data.id as number
    const brokerage = (await post(cookie, '/accounts', { name: 'QA Brokerage', institution_slug: 'manual', account_type: 'investment', currency: 'USD', balance: '5000' })).data.id as number
    await signIn(page, user.email, user.password)
    for (const [id, hasHoldings] of [[checking, false], [card, false], [brokerage, true]] as const) {
      await page.goto(`/accounts/${id}/transactions`)
      await expect(page).toHaveURL(new RegExp(`/accounts/${id}$`))
      await expect(page.getByLabel('Account views').getByRole('link', { name: 'Transactions' })).toHaveAttribute('aria-current', 'page')
      await expect(page.getByLabel('Account views').getByRole('link', { name: 'Overview' })).toHaveCount(0)
      await expect(page.getByLabel('Account views').getByRole('link', { name: 'Holdings' })).toHaveCount(hasHoldings ? 1 : 0)
      await expect(page.getByLabel('Account views').getByRole('link', { name: 'Reconciliation' })).toHaveCount(1)
      await page.goto(`/accounts/${id}?transaction=999`)
      await expect(page).toHaveURL(new RegExp(`/accounts/${id}\\?transaction=999$`))
      await expect(page.getByText('Showing transaction #999.')).toBeVisible()
    }
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})

test('on a phone, Fill in terms and editing a payment bring the form into view and focus its first field', async ({ page }, testInfo) => {
  test.skip(!testInfo.project.name.startsWith('mobile'), 'phone width only')
  test.setTimeout(120_000)
  const suite = `loan-forms-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const cookie = await signin(user.email, user.password)
  try {
    const { y, firstOfMonth, payments } = datesAroundToday()
    const id = await createLoan(cookie, 'QA Loan Forms', '-300000', {
      effective_on: firstOfMonth, principal_and_interest: '2000', escrow: '350', matures_on: `${y + 21}-12-01`,
    }, `${y}-01-01`)
    for (const date of payments) {
      await call(cookie, 'POST', `/accounts/${id}/loan/payments`, {
        date, total: '2350', principal: '850', interest: '1150', escrow: '350',
      })
    }
    await page.setViewportSize({ width: 390, height: 844 })
    await signIn(page, user.email, user.password)
    await page.goto(`/accounts/${id}`)
    await expect(page.getByLabel('Loan summary')).toBeVisible()

    const expectOnScreen = async (field: ReturnType<Page['getByLabel']>) => {
      await expect(field).toBeFocused()
      await expect.poll(async () => {
        const box = await field.boundingBox()
        const viewport = page.viewportSize()
        if (!box || !viewport) return false
        const mid = box.y + box.height / 2
        return mid >= 0 && mid <= viewport.height
      }, { message: 'focused field is scrolled into view' }).toBe(true)
    }

    // Fill in terms opens the folded Loan terms form far below the button.
    await page.getByRole('button', { name: 'Fill in terms' }).first().click()
    await expect(page.getByText('Add a term')).toBeVisible()
    await expectOnScreen(page.getByLabel('Effective date'))

    // Edit in the expanded Show all list opens the payment form above the list.
    const card = page.getByRole('region', { name: 'Payments' })
    await card.getByRole('button', { name: 'Show all 9 payments' }).click()
    const oldest = card.getByRole('button', { name: `Payment on ${payments[8]}` })
    await oldest.scrollIntoViewIfNeeded()
    await oldest.click()
    const edit = card.getByRole('button', { name: 'Edit payment' })
    await edit.scrollIntoViewIfNeeded()
    await edit.click()
    await expect(page.getByText('Correct a payment')).toBeVisible()
    await expectOnScreen(page.getByLabel('Payment date'))
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})
