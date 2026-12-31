import { expect, test, type Page, type Route } from '@playwright/test'

// #1272: Settings -> AI assistant access creates a limited key with Mine and
// Household scopes, edits its scopes in place, and revokes it. The API is
// intercepted with synthetic data, so no key is created or revoked anywhere.

const longName = `Assistant-with-a-very-long-name-${'x'.repeat(120)}`

const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

type Key = { id: number; name: string; scopes: string[] | null; created_at: string | null; last_used_at: string | null }

async function mockAPI(page: Page, household = true) {
  const keys: Key[] = [{ id: 1, name: 'Existing key', scopes: null, created_at: null, last_used_at: null }]
  const writes: Array<{ method: string; body: unknown }> = []
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request()
    const method = req.method()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    if (path === '/setup/status') return json(route, { data: { bootstrapped: true, signup_mode: 'invite_only' } })
    if (path === '/me') return json(route, { data: { id: 1, user_id: 1, email: 'synthetic@example.test' } })
    if (path === '/me/scope') {
      return json(route, { data: { active: 'personal', available: household ? ['personal', 'household'] : ['personal'], household_id: household ? 10 : null } })
    }
    if (path === '/me/mcp-keys' && method === 'GET') return json(route, { data: keys, total: keys.length })
    if (path === '/me/mcp-keys' && method === 'POST') {
      const body = JSON.parse(req.postData() || '{}') as { name: string; full_access?: boolean; scopes?: string[] }
      writes.push({ method, body })
      const key: Key = {
        id: 2, name: body.name, scopes: body.full_access ? null : (body.scopes ?? []),
        created_at: '2026-12-27T10:00:00Z', last_used_at: null,
      }
      keys.push(key)
      return json(route, { data: { ...key, key: 'offbook_synthetic-sample' } }, 201)
    }
    if (path.startsWith('/me/mcp-keys/') && method === 'PATCH') {
      const body = JSON.parse(req.postData() || '{}') as { full_access?: boolean; scopes?: string[] }
      writes.push({ method, body })
      const key = keys.find((k) => path.endsWith(`/${k.id}`))
      if (!key) return json(route, { error: 'This key no longer exists.', code: 'MCP_KEY_NOT_FOUND' }, 404)
      key.scopes = body.full_access ? null : (body.scopes ?? [])
      return json(route, { data: key })
    }
    if (path.startsWith('/me/mcp-keys/') && method === 'DELETE') {
      keys.splice(keys.findIndex((k) => path.endsWith(`/${k.id}`)), 1)
      return route.fulfill({ status: 204 })
    }
    if (path === '/health') return json(route, { data: { status: 'ok', version: 'test-sha' } })
    if (method === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
  return { keys, writes }
}

test.describe('scoped MCP keys (#1272)', () => {
  test('creates a limited key, edits its scopes and revokes it at desktop and 390px', async ({ page }, testInfo) => {
    if (testInfo.project.name === 'mobile-chromium') {
      await page.setViewportSize({ width: 390, height: 852 })
    }
    const api = await mockAPI(page)
    await page.goto('/settings/mcp')
    const section = page.getByRole('region', { name: 'AI assistant access (MCP)' })
    await expect(section.getByText('Created: unknown · Last used: unknown')).toBeVisible()
    await expect(section.getByText('Full access', { exact: true }).first()).toBeVisible()

    // The form starts Limited with only Mine Totals checked.
    await expect(section.getByRole('radio', { name: 'Limited' })).toBeChecked()
    await expect(section.getByRole('checkbox', { name: 'Totals Mine' })).toBeChecked()
    await expect(section.getByRole('checkbox', { name: 'Totals Household' })).not.toBeChecked()
    await expect(section.getByRole('columnheader', { name: 'Mine' })).toBeVisible()
    await expect(section.getByRole('columnheader', { name: 'Household' })).toBeVisible()
    await expect(section.getByRole('checkbox', { name: 'Transactions Household' })).toHaveCount(0)
    await expect(section.getByRole('checkbox', { name: 'Source records Household' })).toHaveCount(0)
    // The label around a checkbox gives a large click target.
    const target = section.locator('label:has(input[aria-label="Totals Mine"])')
    const box = await target.boundingBox()
    expect(box && box.height >= 40 && box.width >= 40).toBe(true)

    await section.getByRole('textbox', { name: 'Name' }).fill(longName)
    await section.getByRole('checkbox', { name: 'Budgets Household' }).check()
    await section.getByRole('button', { name: 'Create key' }).click()
    const secret = section.getByLabel('New key')
    await expect(secret).toHaveAttribute('type', 'password') // hidden until asked
    await expect(secret).toHaveValue('offbook_synthetic-sample')
    await section.getByRole('button', { name: 'Show key' }).click()
    await expect(secret).toHaveAttribute('type', 'text')
    await section.getByRole('button', { name: 'Done' }).click()
    expect(api.writes[0]).toEqual({
      method: 'POST', body: { name: longName, full_access: false, scopes: ['personal:totals', 'household:budgets'] },
    })
    await expect(section.getByText('Mine: Totals · Household: Budgets')).toBeVisible()
    await expect(section.getByText(/Never used/)).toBeVisible()

    // The long name wraps, and both buttons stay on screen.
    const width = page.viewportSize()!.width
    for (const name of [`Revoke ${longName}`, `Edit ${longName}`, 'Revoke Existing key', 'Edit Existing key']) {
      const button = await section.getByRole('button', { name }).boundingBox()
      expect(button && button.x >= 0 && button.x + button.width <= width).toBe(true)
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1)).toBe(true)
    await testInfo.attach('mcp-keys', { body: await section.screenshot(), contentType: 'image/png' })

    // Edit opens the same grid; Save updates the scopes of the same key.
    await section.getByRole('button', { name: `Edit ${longName}` }).click()
    await expect(section.getByRole('checkbox', { name: 'Totals Mine' })).toBeChecked()
    await expect(section.getByRole('checkbox', { name: 'Budgets Household' })).toBeChecked()
    await section.getByRole('checkbox', { name: 'Budgets Household' }).uncheck()
    await section.getByRole('checkbox', { name: 'Budgets Mine' }).check()
    await section.getByRole('button', { name: 'Save' }).click()
    expect(api.writes[1]).toEqual({
      method: 'PATCH', body: { full_access: false, scopes: ['personal:totals', 'personal:budgets'] },
    })
    await expect(section.getByText('Mine: Totals, Budgets')).toBeVisible()
    // Cancel leaves the scopes alone.
    await section.getByRole('button', { name: `Edit ${longName}` }).click()
    await section.getByRole('checkbox', { name: 'Spending Mine' }).check()
    await section.getByRole('button', { name: 'Cancel' }).click()
    expect(api.writes).toHaveLength(2)
    await expect(section.getByText('Mine: Totals, Budgets')).toBeVisible()

    await section.getByRole('button', { name: `Revoke ${longName}` }).click()
    await expect(section.getByRole('listitem')).toHaveCount(1)
    await expect(section.getByText('Existing key')).toBeVisible()
  })

  test('only shows the Mine column outside a household', async ({ page }) => {
    await mockAPI(page, false)
    await page.goto('/settings/mcp')
    const section = page.getByRole('region', { name: 'AI assistant access (MCP)' })
    await expect(section.getByRole('columnheader', { name: 'Mine' })).toBeVisible()
    await expect(section.getByRole('columnheader', { name: 'Household' })).toHaveCount(0)
    await expect(section.getByRole('checkbox', { name: 'Totals Mine' })).toBeChecked()
    await expect(section.getByRole('checkbox', { name: 'Totals Household' })).toHaveCount(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1)).toBe(true)
  })
})
