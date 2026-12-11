import { expect, test } from '@playwright/test'
import { createThrowawayUser, request, signin } from '../fixtures/state.mjs'

test('transaction rows share the page scroll and fit on a phone', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE ??= 'qa'
  const user = await createThrowawayUser({ suite: `tx-scroll-${testInfo.project.name}` })
  const cookie = await signin(user.email, user.password)
  const post = async (path: string, body: unknown) => {
    const { res, json } = await request(path, { method: 'POST', cookie, body })
    expect(res.ok, `seed ${path}: HTTP ${res.status}`).toBe(true)
    return json.data
  }

  const accountName = 'Checking with external reference ' + '1234567890'.repeat(6)
  const account = await post('/accounts', {
    name: accountName, institution_slug: 'manual', account_type: 'checking', currency: 'USD',
  })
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
  if (mobile) await page.getByRole('button', { name: 'Open menu' }).click()
  await page.getByRole('link', { name: 'Transactions' }).click()

  const main = page.getByRole('main')
  const heading = main.getByRole('heading', { name: 'Transactions' })
  const firstRow = main.getByRole('row').filter({ hasText: longMerchant })
  const next = main.getByRole('button', { name: 'Next', exact: true })
  await expect(firstRow).toBeVisible()
  await expect(firstRow).toContainText('12.50')
  const atTop = await heading.evaluate((el) => el.getBoundingClientRect().top)
  const metrics = () => main.evaluate((el) => {
    const doc = document.documentElement
    const table = el.querySelector('table')?.parentElement
    if (!table) throw new Error('Expected the transaction table')
    return {
      documentX: doc.scrollWidth - doc.clientWidth,
      documentY: doc.scrollHeight - doc.clientHeight,
      windowY: window.scrollY,
      mainX: el.scrollWidth - el.clientWidth,
      mainY: el.scrollHeight - el.clientHeight,
      mainTop: el.scrollTop,
      tableX: table.scrollWidth - table.clientWidth,
      tableY: table.scrollHeight - table.clientHeight,
    }
  })

  const initial = await metrics()
  await testInfo.attach('initial-scroll-metrics', { body: JSON.stringify(initial), contentType: 'application/json' })
  expect.soft(initial.documentY, 'the document has no second scrollbar').toBe(0)
  expect.soft(initial.tableY, 'the table grows with its rows').toBe(0)
  expect(initial.mainY, 'the page has enough rows to scroll').toBeGreaterThan(0)
  expect.soft(initial.documentX, 'the document fits the viewport').toBe(0)
  expect.soft(initial.mainX, 'the page fits the viewport').toBe(0)
  if (mobile) {
    expect.soft(initial.tableX, 'the merchant and amount fit the phone layout').toBe(0)
  } else {
    expect(initial.tableX, 'wide desktop columns can be scrolled locally').toBeGreaterThan(0)
  }

  await page.mouse.move(viewport.width * 0.75, viewport.height * 0.65)
  await page.mouse.wheel(0, 100_000)
  await expect.poll(async () => (await metrics()).mainTop).toBeGreaterThan(0)
  await expect(next).toBeInViewport()
  await page.mouse.wheel(0, -100_000)
  await expect.poll(async () => (await metrics()).mainTop).toBe(0)
  await expect(heading).toBeInViewport()
  expect(await heading.evaluate((el) => el.getBoundingClientRect().top)).toBe(atTop)

  const afterUp = await main.evaluate(async (el) => {
    window.scrollBy(0, 350)
    await new Promise(requestAnimationFrame)
    const atTop = { window: window.scrollY, main: el.scrollTop }
    window.scrollTo(0, 0)
    return atTop
  })
  expect.soft(afterUp, 'no outer scroll remains when the list is back at the top').toEqual({ window: 0, main: 0 })

  const filters = main.getByRole('button', { name: 'Filters', exact: true })
  if (mobile) await filters.click()
  await main.getByRole('combobox', { name: 'Account', exact: true }).selectOption({ label: accountName })
  await expect(main.getByRole('heading', { name: accountName })).toBeVisible()
  if (mobile) {
    await main.getByRole('button', { name: /^Filters/ }).click()
    await expect(main.getByRole('button', { name: `Remove filter Account: ${accountName}` })).toBeInViewport()
    const filtered = await metrics()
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
