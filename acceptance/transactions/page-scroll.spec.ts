import { expect, test, type Locator, type Page } from '@playwright/test'
import { createThrowawayUser, request, signin } from '../fixtures/state.mjs'

test('account and transaction rows share document scroll and fit on a phone', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE ??= 'qa'
  const user = await createThrowawayUser({ suite: `tx-scroll-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const post = async (path: string, body: unknown) => {
    const { res, json } = await request(path, { method: 'POST', cookie, body })
    expect(res.ok, `seed ${path}: HTTP ${res.status}`).toBe(true)
    return json.data
  }

  const accountName = 'Checking with external reference ' + 'LongAccountIdentifier'.repeat(5)
  const account = await post('/accounts', {
    name: accountName, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })
  for (let row = 0; row < 12; row++) {
    await post('/accounts', {
      name: `Sample account ${row}`, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })
  }
  const longMerchant = 'SyntheticMerchantReference'.repeat(5)
  for (let row = 0; row < 51; row++) {
    await post('/transactions', {
      account_id: account.id,
      amount: '-12.50',
      description: `Scroll fixture ${row}`,
      merchant_name: row === 50 ? longMerchant : undefined,
      transaction_date: new Date(Date.UTC(2026, 0, row + 1)).toISOString().slice(0, 10),
      source: 'csv',
    })
  }

  await page.goto('/signin')
  await page.getByLabel('Email').fill(user.email)
  await page.getByLabel('Password').fill(user.password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await page.waitForURL(/\/(insights|accounts)$/)
  const viewport = page.viewportSize()
  if (!viewport) throw new Error('Expected a browser viewport')
  const mobile = viewport.width < 768
  const navigate = async (name: string) => {
    if (mobile) await page.getByRole('button', { name: 'Open menu' }).click()
    await page.getByRole('link', { name, exact: true }).click()
  }

  await navigate('Accounts')
  const main = page.getByRole('main')
  const accountLink = main.getByRole('link', { name: accountName })
  await expect(accountLink).toBeVisible()
  await expectPageScroll(page, main, 'Accounts', main.getByRole('row').last(), mobile)
  await main.getByRole('button', { name: `Edit ${accountName}` }).click()
  const accountDialog = page.getByRole('dialog', { name: `Edit "${accountName}"` })
  await expect(accountDialog.getByRole('textbox', { name: 'Name' })).toHaveValue(accountName)
  expect(await accountDialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0)
  await accountDialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(accountDialog).toHaveCount(0)

  await navigate('Transactions')
  const firstRow = main.getByRole('row').filter({ hasText: longMerchant })
  const next = main.getByRole('button', { name: 'Next', exact: true })
  await expect(firstRow).toBeVisible()
  await expect(firstRow).toContainText('12.50')
  await expectPageScroll(page, main, 'Transactions', next, mobile)

  await main.getByRole('checkbox', { name: 'Select all transactions on this page' }).check()
  await page.evaluate(() => window.scrollBy(0, 600))
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(300)
  const bulk = main.getByRole('region', { name: 'Bulk actions' })
  await expect(bulk).toBeInViewport()
  if (mobile) {
    const menuBottom = await page.getByRole('button', { name: 'Open menu' }).evaluate((el) => el.getBoundingClientRect().bottom)
    expect(await bulk.evaluate((el) => el.getBoundingClientRect().top)).toBeGreaterThanOrEqual(menuBottom)
  }
  await bulk.getByRole('button', { name: 'Clear' }).click()
  await page.evaluate(() => window.scrollTo(0, 0))

  const filters = main.getByRole('button', { name: 'Filters', exact: true })
  if (mobile) await filters.click()
  await main.getByRole('combobox', { name: 'Account', exact: true }).selectOption({ label: accountName })
  await expect(main.getByRole('heading', { name: accountName })).toBeVisible()
  if (mobile) {
    await main.getByRole('button', { name: /^Filters/ }).click()
    await expect(main.getByRole('button', { name: `Remove filter Account: ${accountName}` })).toBeInViewport()
    const filtered = await scrollMetrics(main)
    await testInfo.attach('filtered-scroll-metrics', { body: JSON.stringify(filtered), contentType: 'application/json' })
    expect.soft(filtered.mainX, 'a long account filter cannot widen the page').toBe(0)
    expect.soft(filtered.documentX, 'a long account filter cannot widen the document').toBe(0)
  }

  await next.click()
  await expect(main.getByRole('row').filter({ hasText: 'Scroll fixture 0' })).toBeVisible()
  const search = main.getByRole('textbox', { name: 'Search' })
  await search.fill('Scroll fixture 50')
  await expect(firstRow).toBeInViewport()
  await expect(next).toHaveCount(0)
  const actions = firstRow.getByRole('button', { name: 'More actions for Scroll fixture 50' })
  await actions.scrollIntoViewIfNeeded()
  await expect(actions).toBeInViewport()
  await actions.click()
  await page.getByRole('menuitem', { name: 'Edit details for Scroll fixture 50' }).click()
  await expect(page.getByRole('dialog', { name: 'Edit details' })).toBeInViewport()
})

async function scrollMetrics(main: Locator) {
  return main.evaluate((el) => {
    const doc = document.scrollingElement
    const table = el.querySelector('table')?.parentElement
    if (!doc || !table) throw new Error('Expected a document and a scrollable table wrapper')
    return {
      documentX: doc.scrollWidth - doc.clientWidth,
      documentY: doc.scrollHeight - doc.clientHeight,
      windowX: window.scrollX,
      windowY: window.scrollY,
      mainX: el.scrollWidth - el.clientWidth,
      mainY: el.scrollHeight - el.clientHeight,
      mainTop: el.scrollTop,
      tableX: table.scrollWidth - table.clientWidth,
      tableY: table.scrollHeight - table.clientHeight,
      tableLeft: table.scrollLeft,
    }
  })
}

async function expectPageScroll(
  page: Page, main: Locator, name: string, end: Locator, mobile: boolean,
) {
  const heading = main.getByRole('heading', { name, exact: true })
  await expect(heading).toBeInViewport()
  const atTop = await heading.evaluate((el) => el.getBoundingClientRect().top)
  const initial = await scrollMetrics(main)
  expect.soft(initial.documentX, `${name} document fits the viewport`).toBe(0)
  expect.soft(initial.mainX, `${name} content fits the viewport`).toBe(0)
  expect.soft(initial.documentY, `${name} can scroll through the document`).toBeGreaterThan(0)
  expect.soft(initial.mainY, `${name} main grows with its content`).toBe(0)
  expect.soft(initial.tableY, `${name} table grows with its rows`).toBe(0)
  if (mobile) {
    expect.soft(initial.tableX, `${name} table fits the phone`).toBe(0)
  } else {
    expect(initial.tableX, `${name} wide columns scroll inside the table`).toBeGreaterThan(0)
    const table = main.getByRole('table')
    await table.evaluate((el) => el.parentElement?.scrollBy(500, 0))
    expect((await scrollMetrics(main)).tableLeft).toBeGreaterThan(0)
    await table.evaluate((el) => el.parentElement?.scrollTo(0, 0))
  }

  const viewport = page.viewportSize()
  if (!viewport) throw new Error('Expected a browser viewport')
  await page.mouse.move(viewport.width * 0.75, viewport.height * 0.65)
  await page.mouse.wheel(0, 100_000)
  await expect.poll(async () => (await scrollMetrics(main)).windowY).toBeGreaterThan(0)
  await expect(end).toBeInViewport()
  expect((await scrollMetrics(main)).mainTop).toBe(0)
  await page.mouse.wheel(0, -100_000)
  await expect.poll(async () => (await scrollMetrics(main)).windowY).toBe(0)
  await expect(heading).toBeInViewport()
  expect(await heading.evaluate((el) => el.getBoundingClientRect().top)).toBe(atTop)

  await main.evaluate((el) => {
    el.scrollTo(400, 350)
    el.querySelector('table')?.parentElement?.scrollTo(0, 350)
    window.scrollBy(400, 0)
  })
  const returned = await scrollMetrics(main)
  expect(returned.windowX).toBe(0)
  expect(returned.windowY).toBe(0)
  expect(returned.mainTop).toBe(0)
}
