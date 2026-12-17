import { expect, test, type Page, type Route } from '@playwright/test'

// #970 + #978: the combined Settings flow uses synthetic API data only. The
// server returns model IDs plus per-model effort capabilities; the browser
// picks/types models, shows matching levels, saves, reopens and leaves saved
// values unchanged when a draft switch is canceled.

const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

const models = ['model-alpha', 'model-future', 'model-unknown', 'sol-6-2', 'model-off']
const capabilities = {
  'model-alpha': { effort: { status: 'supported', options: ['none', 'low', 'high', 'xhigh', 'max'] } },
  'model-future': { effort: { status: 'supported', options: ['minimal', 'xhigh', 'max', 'future-level'] } },
  'sol-6-2': { effort: { status: 'supported', options: ['low', 'medium', 'high', 'xhigh', 'max'] } },
  'model-off': { effort: { status: 'unsupported', options: [] } },
}

function initialSettings() {
  return {
    can_manage: true,
    version: 'v-browser-effort',
    connections: [
      { id: 1, name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', key_set: true, revision: 1, used_by: ['statement_extraction'] },
    ],
    use_cases: [
      { key: 'categorization', enabled: false, model: '', effort: null, revision: 0 },
      {
        key: 'statement_extraction', enabled: true, connection_id: 1, connection_name: 'OpenAI primary',
        protocol: 'openai', host: 'api.openai.com', model: 'model-alpha', effort: 'low', revision: 1,
      },
      { key: 'personal_qa', enabled: false, model: '', effort: null, revision: 0 },
      { key: 'household_qa', enabled: false, model: '', effort: null, revision: 0 },
    ],
  }
}

async function mockAPI(page: Page) {
  let settings: Record<string, unknown> = initialSettings()
  const writes: Array<Record<string, unknown>> = []
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request()
    const method = req.method()
    const path = new URL(req.url()).pathname.replace('/api/v1', '')
    if (path === '/setup/status') return json(route, { data: { bootstrapped: true, signup_mode: 'invite_only' } })
    if (path === '/me') return json(route, { data: { id: 1, user_id: 1, email: 'synthetic@example.test' } })
    if (path === '/me/scope') return json(route, { data: { active: 'personal', available: ['personal'], household_id: null } })
    if (path === '/me/settings') return json(route, { data: { user_id: 1, auto_price_refresh: false } })
    if (path === '/me/mcp-key') return json(route, { data: { scope: '' } })
    if (path === '/me/mcp-debug-key') return json(route, { data: { active: false } })
    if (path === '/me/mcp-unified-key') return json(route, { data: { active: false } })
    if (path === '/ai/settings' && method === 'GET') return json(route, { data: settings })
    if (path === '/ai/connections/1/models' && method === 'GET') {
      return json(route, { data: { models, capabilities } })
    }
    if (path.startsWith('/ai/use-cases/') && method === 'PUT') {
      const body = JSON.parse(req.postData() || '{}') as Record<string, unknown>
      writes.push(body)
      const key = path.split('/').pop()
      settings = {
        ...settings,
        version: `v-browser-effort-${writes.length}`,
        use_cases: (settings.use_cases as Array<Record<string, unknown>>).map((uc) => uc.key === key ? {
          ...uc,
          model: String(body.model ?? ''),
          effort: body.effort ?? null,
          revision: Number(uc.revision) + 1,
        } : uc),
      }
      return json(route, { data: settings })
    }
    if (path === '/health') return json(route, { data: { status: 'ok', version: 'test-sha' } })
    if (method === 'GET') return json(route, { data: [], total: 0 })
    return json(route, { data: {} })
  })
  return { writes }
}

async function expectNoOverflow(page: Page) {
  const result = await page.evaluate(() => {
    const root = document.documentElement
    const section = document.querySelector('section[aria-labelledby="ai-settings-heading"]')
    const list = document.querySelector('[role="listbox"][aria-label="Models"]')
    const vw = window.innerWidth
    const rect = list?.getBoundingClientRect()
    return {
      page: root.scrollWidth > root.clientWidth + 1,
      section: section ? section.scrollWidth > section.clientWidth + 1 : true,
      listOutside: rect ? rect.left < -1 || rect.right > vw + 1 : false,
    }
  })
  expect(result).toEqual({ page: false, section: false, listOutside: false })
}

async function runFlow(page: Page) {
  const errors: string[] = []
  page.on('console', (message) => {
    if (message.type() === 'error') errors.push(message.text())
  })
  page.on('pageerror', (error) => errors.push(String(error)))
  const { writes } = await mockAPI(page)
  await page.goto('/settings')
  await expect(page.getByRole('heading', { name: 'AI settings' })).toBeVisible()
  const section = page.locator('section[aria-labelledby="ai-settings-heading"]')

  const openStatement = async () => {
    await section.getByRole('button', { name: /Statement extraction.*Edit/ }).click()
    await expect(section.getByRole('textbox', { name: 'Model', exact: true })).toBeVisible()
  }
  const effort = () => section.getByRole('combobox', { name: 'Reasoning effort', exact: true })
  const optionValues = async () => effort().locator('option').evaluateAll((options) => options.map((o) => (o as HTMLOptionElement).value))

  // Open a populated saved row: the saved level is visible with the server's
  // options before any change.
  await openStatement()
  const modelInput = section.getByRole('textbox', { name: 'Model', exact: true })
  await expect(modelInput).toHaveValue('model-alpha')
  await expect(effort()).toBeEnabled()
  await expect(effort()).toHaveValue('low')
  await expect.poll(optionValues).toEqual(['', 'none', 'low', 'high', 'xhigh', 'max'])
  await expectNoOverflow(page)

  // Pick a listed model from the visible picker, see its matching server
  // levels immediately, choose one, save and reopen it.
  await section.getByRole('button', { name: 'Browse models' }).click()
  const list = section.getByRole('listbox', { name: 'Models' })
  await expect(list).toBeVisible()
  await expectNoOverflow(page)
  await list.getByRole('option', { name: 'model-future', exact: true }).click()
  await expect(modelInput).toHaveValue('model-future')
  await expect.poll(optionValues).toEqual(['', 'minimal', 'xhigh', 'max', 'future-level'])
  await effort().selectOption('future-level')
  await section.getByRole('button', { name: 'Save for everyone' }).click()
  await expect.poll(() => writes.length).toBe(1)
  expect(writes[0]).toEqual({
    connection_id: 1, model: 'model-future', effort: 'future-level', revision: 1, config_version: 'v-browser-effort', confirm: false,
  })
  await expect(section.getByText(/Statement extraction saved for everyone/)).toBeVisible()
  await expect(section.getByRole('button', { name: /Statement extraction.*model-future.*future-level/ })).toBeVisible()

  // Reopen persisted model/effort after saving.
  await openStatement()
  await expect(section.getByRole('textbox', { name: 'Model', exact: true })).toHaveValue('model-future')
  await expect(effort()).toHaveValue('future-level')

  // Typing a different listed model shows that model's options immediately,
  // clears an incompatible draft level with a notice, and cancels cleanly.
  await modelInput.fill('sol-6-2')
  await expect.poll(optionValues).toEqual(['', 'low', 'medium', 'high', 'xhigh', 'max'])
  await expect(effort()).toHaveValue('')
  await expect(section.getByText(/not available for this model and was cleared in this draft/i)).toBeVisible()
  await section.getByRole('button', { name: 'Cancel' }).click()
  await expect(section.getByRole('button', { name: /Statement extraction.*model-future.*future-level/ })).toBeVisible()

  // Unknown and explicitly unsupported models stay selectable with Model
  // default and explain why no explicit level is offered. A listed model
  // chosen after them restores its levels.
  await openStatement()
  await section.getByRole('button', { name: 'Browse models' }).click()
  await list.getByRole('option', { name: 'model-unknown', exact: true }).click()
  await expect(effort()).toBeDisabled()
  await expect.poll(optionValues).toEqual([''])
  await expect(section.getByText(/No effort metadata was returned for this model ID/)).toBeVisible()
  await section.getByRole('button', { name: 'Browse models' }).click()
  await list.getByRole('option', { name: 'model-off', exact: true }).click()
  await expect(effort()).toBeDisabled()
  await expect(section.getByText(/does not support reasoning effort/)).toBeVisible()
  await section.getByRole('button', { name: 'Browse models' }).click()
  await list.getByRole('option', { name: 'model-future', exact: true }).click()
  await expect(effort()).toBeEnabled()
  await effort().selectOption('minimal')
  await section.getByRole('button', { name: 'Save for everyone' }).click()
  await expect.poll(() => writes.length).toBe(2)
  expect(writes[1]).toMatchObject({ model: 'model-future', effort: 'minimal' })
  await expect(section.getByText(/Statement extraction saved for everyone/)).toBeVisible()
  await expectNoOverflow(page)
  expect(errors).toEqual([])
}

test.describe('settings reasoning effort (#970 + #978)', () => {
  test('picks, types, saves, reopens, cancels and explains unknown models at desktop and 390px', async ({ page }, testInfo) => {
    if (testInfo.project.name === 'mobile-chromium') {
      await page.setViewportSize({ width: 390, height: 852 })
    }
    await runFlow(page)
  })
})
