import { expect, test, type Page } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, signin } from '../fixtures/state.mjs'

// The cards on Insights keep their place once shown: What stands out is
// decided before the first card, and the net-worth placeholder is as tall as
// what replaces it. Fixed charges and the summary arrive late on purpose.
// Desktop and a 390 wide phone (#1294).

const ticks = (page: Page) => page.evaluate(() => {
  const out: Record<string, number> = {}
  for (const el of document.querySelectorAll('main section[aria-label]')) {
    const label = el.getAttribute('aria-label')!
    if (label === 'Spending drill-down' || label === 'What stands out details') continue
    out[label] = Math.round(el.getBoundingClientRect().top + window.scrollY)
  }
  return out
})

const expectSameTops = (before: Record<string, number>, after: Record<string, number>) => {
  expect(Object.keys(after).sort()).toEqual(Object.keys(before).sort())
  for (const label of Object.keys(before)) {
    expect(Math.abs(after[label] - before[label]), `${label} top moved \
before=${JSON.stringify(before)} after=${JSON.stringify(after)}`).toBeLessThanOrEqual(1)
  }
}

async function delayUntilCardsShown(page: Page) {
  let releaseSummary!: () => void
  const summaryGate = new Promise<void>((resolve) => (releaseSummary = resolve))
  const wait = (ms: number) => new Promise((done) => setTimeout(done, ms))
  await page.route('**/dashboard/recurring*', async (route) => {
    await wait(1000)
    await route.continue()
  })
  await page.route('**/dashboard/summary*', async (route) => {
    await wait(1000)
    await summaryGate
    await route.continue()
  })
  return {
    releaseSummary: () => releaseSummary(),
    cleanup: async () => {
      await page.unroute('**/dashboard/recurring*')
      await page.unroute('**/dashboard/summary*')
    },
  }
}

async function newUserAccount(suite: string) {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite })
  const cookie = await signin(user.email, user.password)
  const account = (await call(cookie, 'POST', '/accounts', {
    name: 'Still Cards Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })).data.id as number
  const cats = ((await call(cookie, 'GET', '/categories')).data as { id: number; slug: string; name: string; is_system: boolean; parent_id?: number }[])
    .filter((c) => c.is_system && !c.parent_id)
  const groceries = cats.find((c) => c.slug === 'groceries')!
  return { user, cookie, account, groceries }
}

const monthDay = (offset: number, day: number) => {
  const now = new Date()
  return new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + offset, day)).toISOString().slice(0, 10)
}

test('cards already shown keep their top edges while fixed charges and summary arrive late', async ({ page }, testInfo) => {
  if (testInfo.project.name.startsWith('mobile')) await page.setViewportSize({ width: 390, height: 844 })
  const { user, cookie, account, groceries } = await newUserAccount(`still-cards-${testInfo.project.name}`)
  // An older month gives a comparison, last month is the baseline and this
  // month both spends more and goes over budget, so What stands out has facts.
  for (const [offset, amount] of [[-2, '300.00'], [-1, '100.00'], [0, '400.00']] as const) {
    await call(cookie, 'POST', '/transactions', {
      account_id: account, amount: `-${amount}`, description: `Still cards ${offset}`,
      transaction_date: monthDay(offset, 1), source: 'csv', category_id: groceries.id,
    })
  }
  await call(cookie, 'POST', '/budgets', { category_id: groceries.id, period: 'monthly', amount: '50.00' })

  await signIn(page, user.email, user.password)
  const delayed = await delayUntilCardsShown(page)
  const summary = page.waitForResponse('**/dashboard/summary*')
  await page.goto('/insights')
  // The first cards are here while the summary is still held back.
  await expect(page.getByRole('region', { name: 'What stands out' })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Spending', exact: true })).toBeVisible()
  const shown = await ticks(page)
  expect(Object.keys(shown)).toEqual(expect.arrayContaining(['What stands out', 'Net worth', 'Cash flow', 'Spending', 'Budgets']))
  delayed.releaseSummary()
  await summary
  await expect(page.locator('[data-filling]')).toHaveCount(0)
  await expect(page.getByRole('region', { name: 'What stands out' })).toBeVisible()
  expectSameTops(shown, await ticks(page))
  await delayed.cleanup()
})

test('with nothing to say the cards do not move when the delayed parts arrive', async ({ page }, testInfo) => {
  if (testInfo.project.name.startsWith('mobile')) await page.setViewportSize({ width: 390, height: 844 })
  const { user, cookie, account, groceries } = await newUserAccount(`still-cards-quiet-${testInfo.project.name}`)
  // One ordinary purchase before today with no earlier spending, no budget
  // and no regular charge: What stands out has nothing to add. Dating it
  // before today keeps a reading before today's on the first of a month, when
  // day 1 of this month is today.
  const yesterday = new Date(Date.now() - 86_400_000).toISOString().slice(0, 10)
  await call(cookie, 'POST', '/transactions', {
    account_id: account, amount: '-24.00', description: 'Quiet month',
    transaction_date: yesterday, source: 'csv', category_id: groceries.id,
  })

  await signIn(page, user.email, user.password)
  const delayed = await delayUntilCardsShown(page)
  const summary = page.waitForResponse('**/dashboard/summary*')
  await page.goto('/insights')
  await expect(page.getByRole('region', { name: 'Spending', exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'What stands out' })).toHaveCount(0)
  const shown = await ticks(page)
  delayed.releaseSummary()
  await summary
  await expect(page.locator('[data-filling]')).toHaveCount(0)
  await expect(page.getByRole('region', { name: 'What stands out' })).toHaveCount(0)
  expectSameTops(shown, await ticks(page))
  await delayed.cleanup()
})
