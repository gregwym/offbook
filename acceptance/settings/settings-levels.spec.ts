import { expect, test, type Page, type Route } from '@playwright/test'

// Settings is one page, grouped by who a change reaches. It has no book
// switch of its own, and which book is open changes the menu around it and
// nothing on it. The API is intercepted with synthetic data, so nothing
// outside the browser is written.

const at = '2026-12-01T00:00:00Z'
const json = (route: Route, data: unknown) =>
  route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data }) })

async function mockAPI(page: Page, { admin = true } = {}) {
  let active = 'personal'
  const server = { can_manage: admin, auto_price_refresh: true, signup_mode: 'invite_only' }
  const scope = () => ({ active, available: ['personal', 'household'], household_id: 10 })
  const answers: Record<string, () => unknown> = {
    '/setup/status': () => ({ bootstrapped: true, signup_mode: 'invite_only' }),
    '/me': () => ({ id: 1, user_id: 1, email: 'alex@example.test', is_admin: admin }),
    '/me/scope': scope,
    '/me/settings': () => ({ user_id: 1, classification_preferences: 'Costco is always Groceries.', long_term_tax_rate: '20', short_term_tax_rate: '35' }),
    '/server/settings': () => server,
    '/prices/refresh': () => ({ refreshed: 2, historical: 15, history_incomplete: false, skipped: ['ONE'], as_of: at }),
    '/household': () => ({
      household: { id: 10, name: 'Maple House', created_at: at, updated_at: at }, role: 'owner',
      members: [{ id: 1, household_id: 10, user_id: 1, role: 'owner', joined_at: at }, { id: 2, household_id: 10, user_id: 2, role: 'contributor', joined_at: at }],
    }),
    '/household/account-shares': () => [
      { account_id: 11, name: 'Everyday Checking', account_type: 'checking', currency: 'USD', visibility: 'full_read' },
      { account_id: 12, name: 'Travel Card', account_type: 'credit_card', currency: 'USD', visibility: 'reports_only' },
      { account_id: 13, name: 'Brokerage', account_type: 'investment', currency: 'USD', visibility: 'private' },
    ],
    '/health': () => ({ status: 'ok', version: 'test-sha' }),
  }
  await page.route('**/api/v1/**', (route) => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    const body = req.postData() ? JSON.parse(req.postData()!) as Record<string, unknown> : {}
    if (path === '/me/scope' && req.method() === 'PATCH') active = String(body.active ?? body.scope)
    if (path === '/server/settings' && req.method() === 'PATCH') Object.assign(server, body)
    return json(route, answers[path]?.() ?? [])
  })
}

const noOverflow = async (page: Page) =>
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)

test('Settings has no book switch and the chosen book leaves it as it is', async ({ page }, info) => {
  const phone = info.project.name.startsWith('mobile')
  const snap = (name: string) => page.screenshot({ path: `reports/settings-levels/${phone ? 'phone' : 'desktop'}-${name}.png`, fullPage: true })
  await mockAPI(page)
  await page.goto('/settings')
  const sections = page.getByRole('navigation', { name: 'Settings sections' })
  const groups = sections.getByRole('region')
  await expect(groups).toHaveCount(4)
  await expect(page.getByRole('group', { name: 'Book' })).toHaveCount(0)
  const before = await sections.innerText()
  await snap('list-personal')

  await page.goto('/savings-goals')
  await page.getByRole('group', { name: 'Book' }).getByRole('button', { name: 'Household', exact: true }).click()
  await expect(page).toHaveURL(/\/h\/goals$/)
  await page.goto('/settings')
  await expect(page).toHaveURL(/\/settings$/)
  await expect(page.getByRole('group', { name: 'Book' })).toHaveCount(0)
  expect(await sections.innerText()).toBe(before)
  await snap('list-household')

  for (const key of ['members', 'household', 'prices', 'preferences', 'signup', 'tabs']) {
    await page.goto(`/settings/${key}`)
    await expect(page.getByText('Loading')).toHaveCount(0)
    await expect(page.getByRole('region').last()).toBeVisible()
    await noOverflow(page)
    await snap(key)
  }
})

test('people who are not administrators see server settings without controls, but can refresh prices', async ({ page }) => {
  await mockAPI(page, { admin: false })
  await page.goto('/settings/prices')
  await expect(page.getByText('Daily price updates are on.')).toBeVisible()
  await expect(page.getByText('Only an administrator can change this.')).toBeVisible()
  await expect(page.getByRole('checkbox')).toHaveCount(0)
  await page.getByRole('button', { name: 'Refresh prices now' }).click()
  const result = page.getByRole('status').filter({ hasText: '2 prices refreshed' })
  await expect(result).toBeVisible()
  await expect(result).toContainText('not updated: ONE')
  await expect(result).toContainText('15 historical prices added')
  await result.getByRole('button', { name: 'Dismiss' }).click()
  await expect(result).toHaveCount(0)
})
