import { expect, test } from '@playwright/test'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { call, createThrowawayUser, deleteThrowawayUsers, get, post, signin } from '../fixtures/state.mjs'
import { chooseCategory } from '../fixtures/categoryPicker.mjs'
import { closeTx, openTx } from '../fixtures/transactionRow.mjs'

// #1243 batch 3: a direct payment filed under Fixed assets can pick added
// assets on the transaction or per split line, the flow chart opens Fixed
// assets into one branch per asset plus Other fixed assets, a refund runs the
// other way on the income side without becoming income, and deleting an asset
// moves its payments to Other fixed assets without changing the total or Net.
// Synthetic amounts only; desktop and 390px mobile.
test('direct fixed asset payments choose assets, split, expand the flow chart and keep totals', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  if (testInfo.project.name === 'mobile-chromium') await page.setViewportSize({ width: 390, height: 844 })
  const suite = `fixed-asset-payments-${testInfo.project.name}`
  await deleteThrowawayUsers(suite)
  const user = await createThrowawayUser({ suite, admin: true })
  const shot = async (name: string) => {
    await expectNoOverflow(page)
    await page.screenshot({ path: testInfo.outputPath(`${name}.png`), fullPage: true })
  }
  try {
    const cookie = await signin(user.email, user.password)
    const today = new Date().toISOString().slice(0, 10)
    const now = new Date()
    const from = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`
    const to = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1)).toISOString().slice(0, 10)
    const token = Math.random().toString(36).slice(2, 8)
    const categories = (await get(cookie, '/categories')).data as Array<{ id: number; slug: string; name: string }>
    const categoryID = (slug: string, name: string) => {
      const found = categories.find((c) => c.slug === slug) ?? categories.find((c) => c.name === name)
      if (!found) throw new Error(`category ${slug}/${name} missing`)
      return found.id
    }
    const fixedAssetCategory = categoryID('fixed-assets', 'Fixed assets')
    const incomeCategory = categoryID('income', 'Income')
    const rentCategory = categoryID('rent-mortgage', 'Rent/Mortgage')
    const feesName = `Closing Fees ${token}`
    await post(cookie, '/categories', { name: feesName, parent_id: null })
    const checking = (await post(cookie, '/accounts', {
      name: 'Everyday Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD', balance: '100000',
    })).data.id as number
    const home = (await post(cookie, '/accounts', {
      name: 'Home', account_type: 'fixed_asset', currency: 'USD', balance: '500000', balance_as_of: today,
    })).data.id as number
    const car = (await post(cookie, '/accounts', {
      name: 'Car', account_type: 'fixed_asset', currency: 'USD', balance: '30000', balance_as_of: today,
    })).data.id as number
    const mortgage = (await post(cookie, '/accounts', {
      name: 'Home loan', institution_slug: 'manual', account_type: 'loan', currency: 'USD', balance: '-300000',
      unsecured: false, fixed_asset_account_id: home,
    })).data.id as number
    await post(cookie, '/transactions', {
      account_id: checking, amount: '60000', description: 'Salary', transaction_date: today, source: 'csv', category_id: incomeCategory,
    })
    await post(cookie, '/transactions', {
      account_id: checking, amount: '-3350', description: 'Mortgage payment', transaction_date: today, source: 'csv', category_id: rentCategory,
    })
    await call(cookie, 'POST', `/accounts/${mortgage}/loan/payments`, {
      date: today, principal: '750', interest: '2100', escrow: '500',
    })

    await signIn(page, user.email, user.password)

    // Criterion 1-2: a new payment picks Fixed assets and defaults to "Not added here".
    await page.goto('/transactions')
    await page.getByRole('button', { name: /^Add transaction$/ }).click()
    const add = page.getByRole('dialog', { name: 'Add transaction' })
    await expect(add).toBeVisible()
    await add.getByRole('combobox', { name: 'Account', exact: true }).selectOption(String(checking))
    await chooseCategory(add, 'Category', 'Fixed assets')
    const addAsset = add.getByRole('combobox', { name: 'Fixed asset' })
    const addAssetOptions = await addAsset.locator('option').allTextContents()
    expect(addAssetOptions[0]).toBe('Not added here')
    expect(addAssetOptions).toEqual(expect.arrayContaining(['Home', 'Car']))
    await expect(addAsset).toHaveValue('')
    await add.getByLabel('Amount (negative = spending)').fill('-50000')
    await add.getByLabel('Description').fill('Builder deposit')
    await add.getByLabel('Date').fill(today)
    await shot('1-add-payment-default')
    await add.getByRole('button', { name: 'Create' }).click()
    await expect(add).toBeHidden()
    await expect(page.getByRole('button', { name: 'Open Builder deposit', exact: true })).toBeVisible()

    // Before picking an asset the payment is Other fixed assets, beside the
    // mortgage principal attributed to Home through the loan.
    await page.goto('/reports?tab=cash-flow')
    const report = page.getByRole('region', { name: 'Cash flow report' })
    const totals = page.getByLabel('Report totals', { exact: true })
    await expect(totals).toContainText('$60,000.00')
    await expect(totals).toContainText('$2,600.00')
    await expect(totals).toContainText('Fixed assets$50,750.00')
    await expect(totals).toContainText('+$6,650.00')
    await expect(totals).toContainText('95.7%')
    const beforeSplit = report.getByRole('button', { name: 'Fixed assets $50,750.00, principal' })
    await expect(beforeSplit).toHaveAttribute('aria-expanded', 'false')
    await beforeSplit.click()
    await expect(beforeSplit).toHaveAttribute('aria-expanded', 'true')
    await expect(report.getByRole('button', { name: 'Home $750.00, principal' })).toBeVisible()
    await expect(report.getByRole('button', { name: 'Other fixed assets $50,000.00, principal' })).toBeVisible()
    await shot('2-report-other-and-loan-home')
    await beforeSplit.click()
    await expect(report.getByRole('button', { name: 'Other fixed assets $50,000.00, principal' })).toHaveCount(0)

    // Criterion 2: selecting Home on the payment moves its share without moving totals or Net.
    await page.goto('/transactions')
    const drawer = await openTx(page, 'Builder deposit')
    const drawerAsset = drawer.getByRole('combobox', { name: 'Fixed asset for Builder deposit' })
    await expect(drawerAsset).toHaveValue('')
    await drawerAsset.selectOption(String(home))
    await expect(drawerAsset).toHaveValue(String(home))
    await shot('3-payment-drawer-asset')
    await page.goto('/reports?tab=cash-flow')
    await expect(totals).toContainText('Fixed assets$50,750.00')
    await expect(totals).toContainText('+$6,650.00')
    const afterAsset = report.getByRole('button', { name: 'Fixed assets $50,750.00, principal' })
    await afterAsset.click()
    await expect(report.getByRole('button', { name: 'Home $50,750.00, principal' })).toBeVisible()
    await expect(report.getByRole('button', { name: /^Other fixed assets / })).toHaveCount(0)
    await afterAsset.click()

    // Criterion 3: split 50,000 into Home 30,000, Car 15,000 and fees 5,000.
    await page.goto('/transactions')
    const open = await openTx(page, 'Builder deposit')
    await open.getByRole('button', { name: 'Split Builder deposit', exact: true }).click()
    const split = page.getByRole('dialog', { name: 'Split Builder deposit' })
    await expect(split).toBeVisible()
    const partAsset = (part: number) => split.getByRole('combobox', { name: `Fixed asset for part ${part}` })
    await expect(partAsset(1)).toHaveValue(String(home))
    const partOptions = await partAsset(1).locator('option').allTextContents()
    expect(partOptions[0]).toBe('Not added here')
    expect(partOptions).toEqual(expect.arrayContaining(['Home', 'Car']))
    await split.getByLabel('Amount for part 1').fill('30000')
    await split.getByLabel('Amount for part 2').fill('15000')
    await chooseCategory(split, 'Category for part 2', 'Fixed assets')
    await split.getByRole('combobox', { name: 'Fixed asset for part 2' }).selectOption(String(car))
    await split.getByRole('button', { name: '+ Add part' }).click()
    await split.getByLabel('Amount for part 3').fill('5000')
    await chooseCategory(split, 'Category for part 3', feesName)
    await expect(split.getByRole('combobox', { name: 'Fixed asset for part 3' })).toHaveCount(0)
    await expect(split.getByRole('status')).toHaveText('Fully allocated.')
    await shot('4-split-assets')
    await split.getByRole('button', { name: 'Save split' }).click()
    await expect(split).toBeHidden()
    await closeTx(page)

    // Criterion 4-5: Fixed assets opens into Home and Car, summing to the parent,
    // and the detail rows include both the loan and direct payments.
    await page.goto('/reports?tab=cash-flow')
    await expect(totals).toContainText('$60,000.00')
    await expect(totals).toContainText('$7,600.00')
    await expect(totals).toContainText('Fixed assets$45,750.00')
    await expect(totals).toContainText('+$6,650.00')
    await expect(totals).toContainText('87.3%')
    const parent = report.getByRole('button', { name: 'Fixed assets $45,750.00, principal' })
    await expect(parent).toHaveAttribute('aria-expanded', 'false')
    await expect(report.getByRole('button', { name: 'Home $30,750.00, principal' })).toHaveCount(0)
    await parent.click()
    await expect(parent).toHaveAttribute('aria-expanded', 'true')
    await expect(report.getByRole('button', { name: 'Home $30,750.00, principal' })).toBeVisible()
    await expect(report.getByRole('button', { name: 'Car $15,000.00, principal' })).toBeVisible()
    await expect(report.getByRole('button', { name: /^Other fixed assets / })).toHaveCount(0)
    await expect(report.getByLabel('Selection details')).toContainText('Fixed assets · $45,750.00')
    await shot('5-report-expanded-shares')

    await page.getByLabel('Selection details', { exact: true }).getByRole('button', { name: 'Transactions' }).click()
    const parentDetail = page.getByRole('dialog', { name: 'Fixed assets' })
    await expect(parentDetail).toContainText('Builder deposit')
    await expect(parentDetail).toContainText('Payment received')
    await expect(parentDetail).toContainText('$45,000.00')
    await expect(parentDetail).toContainText('$3,350.00')
    await expect(parentDetail).toContainText('$2,100.00')
    await expect(parentDetail).toContainText('$500.00')
    await expect(parentDetail).toContainText('$45,750.00')
    await shot('6-parent-detail')
    await parentDetail.getByRole('button', { name: 'Back to report' }).click()

    await report.getByRole('button', { name: 'Home $30,750.00, principal' }).click()
    await expect(report.getByLabel('Selection details')).toContainText('Home · $30,750.00')
    await page.getByLabel('Selection details', { exact: true }).getByRole('button', { name: 'Transactions' }).click()
    const homeDetail = page.getByRole('dialog', { name: 'Home' })
    await expect(homeDetail).toContainText('Builder deposit')
    await expect(homeDetail).toContainText('Payment received')
    await expect(homeDetail).toContainText('$30,000.00')
    await expect(homeDetail).toContainText('$3,350.00')
    await expect(homeDetail).toContainText('$30,750.00')
    await homeDetail.getByRole('button', { name: 'Back to report' }).click()

    await report.getByRole('button', { name: 'Car $15,000.00, principal' }).click()
    await expect(report.getByLabel('Selection details')).toContainText('Car · $15,000.00')
    await page.getByLabel('Selection details', { exact: true }).getByRole('button', { name: 'Transactions' }).click()
    const carDetail = page.getByRole('dialog', { name: 'Car' })
    await expect(carDetail).toContainText('Builder deposit')
    await expect(carDetail).toContainText('$15,000.00')
    await carDetail.getByRole('button', { name: 'Back to report' }).click()

    // Criterion 7: How it adds up explains direct payments, Trend keeps Fixed
    // assets as one part, and Insights and the report summary carry the same figures.
    await report.getByRole('button', { name: 'How it adds up' }).click()
    const how = page.getByRole('dialog', { name: 'How it adds up' })
    await expect(how).toContainText('Fixed assets is money into things you own')
    await expect(how).toContainText('Net is income minus spending, fixed assets and debt repayment.')
    await how.getByRole('button', { name: 'Close', exact: true }).click()
    await report.getByRole('button', { name: 'Trend', exact: true }).click()
    await expect(report.getByRole('button', { name: /^Fixed assets .* \$45,750\.00$/ })).toBeVisible()
    await expect(report.getByRole('button', { name: /^Home / })).toHaveCount(0)
    await expect(report.getByRole('button', { name: /^Car / })).toHaveCount(0)
    await shot('7-trend-fixed-assets')
    const summary = (await get(cookie, `/reports/summary?from=${from}&to=${to}&interval=month&group_by=category`)).data as {
      income: string; spending: string; net: string; other_outflows: Array<{ key: string; amount: string; shares?: Array<{ name: string; amount: string }> }>
    }
    expect(summary.income).toBe('60000')
    expect(summary.spending).toBe('7600')
    expect(summary.net).toBe('6650')
    const fixed = summary.other_outflows.find((item) => item.key === 'fixed_assets')!
    expect(fixed.amount).toBe('45750')
    expect(fixed.shares?.map((share) => [share.name, share.amount])).toEqual([['Home', '30750'], ['Car', '15000']])
    await page.goto('/insights')
    const card = page.getByRole('region', { name: 'Cash flow' })
    await expect(card.locator('dl')).toContainText('Fixed assets$45,750.00')
    await expect(card.locator('dl')).toContainText('+$6,650.00')
    await shot('8-insights')

    // Edge case: deleting Car moves its 15,000 to Other fixed assets without
    // changing the total or Net; deleting Home leaves only Other, not expandable.
    await call(cookie, 'DELETE', `/accounts/${car}`)
    await page.goto('/reports?tab=cash-flow')
    await expect(totals).toContainText('Fixed assets$45,750.00')
    await expect(totals).toContainText('+$6,650.00')
    const afterDeleteCar = report.getByRole('button', { name: 'Fixed assets $45,750.00, principal' })
    await afterDeleteCar.click()
    await expect(report.getByRole('button', { name: 'Home $30,750.00, principal' })).toBeVisible()
    await expect(report.getByRole('button', { name: 'Other fixed assets $15,000.00, principal' })).toBeVisible()
    await shot('9-delete-car-other')
    await call(cookie, 'DELETE', `/accounts/${home}`)
    await page.goto('/reports?tab=cash-flow')
    await expect(totals).toContainText('Fixed assets$45,750.00')
    await expect(totals).toContainText('+$6,650.00')
    const onlyOther = report.getByRole('button', { name: 'Fixed assets $45,750.00, principal' })
    await expect(onlyOther).not.toHaveAttribute('aria-expanded')
    await onlyOther.click()
    await expect(report.getByRole('button', { name: /^(Home|Car|Other fixed assets) / })).toHaveCount(0)
    await expect(report.getByLabel('Selection details')).toContainText('Fixed assets · $45,750.00')
    await shot('10-only-other-not-expandable')

    // Criterion 6: a positive payment filed under Fixed assets is a refund. It
    // runs the other way on the income side, without becoming Income or moving
    // the savings rate.
    const boat = (await post(cookie, '/accounts', {
      name: 'Boat', account_type: 'fixed_asset', currency: 'USD', balance: '10000', balance_as_of: today,
    })).data.id as number
    await post(cookie, '/transactions', {
      account_id: checking, amount: '1000', description: 'Boat refund', transaction_date: today, source: 'csv',
      category_id: fixedAssetCategory, fixed_asset_account_id: boat,
    })
    await page.goto('/reports?tab=cash-flow')
    await expect(totals).toContainText('$60,000.00')
    await expect(totals).toContainText('$7,600.00')
    await expect(totals).toContainText('Fixed assets$44,750.00')
    await expect(totals).toContainText('+$7,650.00')
    await expect(totals).toContainText('87.3%')
    const refundParent = report.getByRole('button', { name: 'Fixed assets $44,750.00, principal' })
    await refundParent.click()
    const other = report.getByRole('button', { name: 'Other fixed assets $45,750.00, principal' })
    await expect(other).toBeVisible()
    const boatRefund = report.getByRole('button', { name: 'Boat refunds $1,000.00, principal' })
    await expect(boatRefund).toBeVisible()
    const [otherBox, boatBox] = await Promise.all([other.boundingBox(), boatRefund.boundingBox()])
    expect(otherBox).not.toBeNull()
    expect(boatBox).not.toBeNull()
    expect(boatBox!.x).toBeLessThan(otherBox!.x)
    const incomeList = page.getByRole('region', { name: 'Income by category' })
    await expect(incomeList).not.toContainText('Boat')
    await expect(incomeList).not.toContainText('refund')
    await shot('11-refund-left-not-income')
  } finally {
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
})
