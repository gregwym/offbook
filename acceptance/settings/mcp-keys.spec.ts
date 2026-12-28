import { expect, test, type Page, type Route } from '@playwright/test'

// #957: Settings -> AI assistant access holds several named keys, each revocable
// on its own. The API is intercepted with synthetic data, so no key is created
// or revoked anywhere.

const longName = `Assistant-with-a-very-long-name-${'x'.repeat(120)}`

const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

async function mockAPI(page: Page) {
  const keys = [{ id: 1, name: 'Existing key', created_at: null as string | null, last_used_at: null as string | null }]
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request()
    const method = req.method()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    if (path === '/setup/status') return json(route, { data: { bootstrapped: true, signup_mode: 'invite_only' } })
    if (path === '/me') return json(route, { data: { id: 1, user_id: 1, email: 'synthetic@example.test' } })
    if (path === '/me/scope') return json(route, { data: { active: 'personal', available: ['personal'], household_id: null } })
    if (path === '/me/mcp-keys' && method === 'GET') return json(route, { data: keys, total: keys.length })
    if (path === '/me/mcp-keys' && method === 'POST') {
      const { name } = JSON.parse(req.postData() || '{}') as { name: string }
      const key = { id: 2, name, created_at: '2026-12-27T10:00:00Z', last_used_at: null }
      keys.push(key)
      return json(route, { data: { ...key, key: 'offbook_synthetic-sample' } }, 201)
    }
    if (path.startsWith('/me/mcp-keys/') && method === 'DELETE') {
      keys.splice(keys.findIndex((k) => path.endsWith(`/${k.id}`)), 1)
      return route.fulfill({ status: 204 })
    }
    if (path === '/health') return json(route, { data: { status: 'ok', version: 'test-sha' } })
    if (method === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
}

test.describe('named MCP keys (#957)', () => {
  test('creates, lists and revokes a key at desktop and 390px', async ({ page }, testInfo) => {
    if (testInfo.project.name === 'mobile-chromium') {
      await page.setViewportSize({ width: 390, height: 852 })
    }
    await mockAPI(page)
    await page.goto('/settings/mcp')
    const section = page.getByRole('region', { name: 'AI assistant access (MCP)' })
    await expect(section.getByText('Created: unknown · Last used: unknown')).toBeVisible()

    await section.getByRole('textbox', { name: 'Name' }).fill(longName)
    await section.getByRole('button', { name: 'Create key' }).click()
    const secret = section.getByLabel('New key')
    await expect(secret).toHaveAttribute('type', 'password') // hidden until asked
    await expect(secret).toHaveValue('offbook_synthetic-sample')
    await section.getByRole('button', { name: 'Show key' }).click()
    await expect(secret).toHaveAttribute('type', 'text')
    await section.getByRole('button', { name: 'Done' }).click()
    await expect(section.getByText(/Never used/)).toBeVisible()

    // The long name wraps, and both buttons stay on screen.
    const width = page.viewportSize()!.width
    for (const name of [`Revoke ${longName}`, 'Revoke Existing key']) {
      const box = await section.getByRole('button', { name }).boundingBox()
      expect(box && box.x >= 0 && box.x + box.width <= width).toBe(true)
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1)).toBe(true)
    await testInfo.attach('mcp-keys', { body: await section.screenshot(), contentType: 'image/png' })

    await section.getByRole('button', { name: `Revoke ${longName}` }).click()
    await expect(section.getByRole('listitem')).toHaveCount(1)
    await expect(section.getByText('Existing key')).toBeVisible()
  })
})
