import { expect, test, type Page, type Route } from '@playwright/test'

// #970: Settings -> AI lets an administrator browse and pick the models a
// connection returned with an explicit picker, even when a model is already
// saved. The API is intercepted with synthetic data, so no provider is called
// and nothing outside the browser is written.

const models = [
  'model-alpha', 'model-beta', 'model-gamma', 'model-delta', 'model-epsilon',
  'model-zeta', 'model-eta', 'model-theta', 'model-iota', 'model-kappa',
  'model-lambda', 'model-mu', 'model-nu', 'model-xi', 'model-omicron',
  'model-pi', 'model-rho', 'model-sigma', 'model-tau', 'model-upsilon',
  'model-phi', 'model-chi', 'model-psi', 'model-omega-last',
]
const savedModel = 'team/private-model'
const pickedModel = models[models.length - 1]

const json = (route: Route, data: unknown, status = 200) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

function initialSettings() {
  return {
    can_manage: true,
    version: 'v-browser',
    connections: [
      { id: 1, name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', key_set: true, revision: 1, used_by: ['statement_extraction'] },
      { id: 2, name: 'Flaky relay', protocol: 'openai', host: 'relay.example.test', key_set: true, revision: 1, used_by: [] },
    ],
    use_cases: [
      { key: 'categorization', enabled: false, model: '', effort: null, revision: 0 },
      { key: 'statement_extraction', enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', model: savedModel, effort: null, revision: 1 },
      { key: 'personal_qa', enabled: false, model: '', effort: null, revision: 0 },
      { key: 'household_qa', enabled: false, model: '', effort: null, revision: 0 },
    ],
  }
}

async function mockAPI(page: Page) {
  const settings = initialSettings()
  const writes: Array<Record<string, unknown>> = []
  let relayModelsAttempts = 0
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
    if (path === '/ai/connections/1/models' && method === 'GET') return json(route, { data: { models } })
    if (path === '/ai/connections/2/models' && method === 'GET') {
      relayModelsAttempts += 1
      if (relayModelsAttempts === 1) {
        return json(route, { error: 'models unavailable', code: 'MODELS_UNAVAILABLE' }, 502)
      }
      return json(route, { data: { models: ['relay-one', 'relay-two'] } })
    }
    if (path.startsWith('/ai/use-cases/') && method === 'PUT') {
      writes.push(JSON.parse(req.postData() || '{}') as Record<string, unknown>)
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
    if (message.type() === 'error' && !message.text().includes('status of 502')) errors.push(message.text())
  })
  page.on('pageerror', (error) => errors.push(String(error)))
  const { writes } = await mockAPI(page)
  await page.goto('/settings')
  await expect(page.getByRole('heading', { name: 'AI settings' })).toBeVisible()
  const section = page.locator('section[aria-labelledby="ai-settings-heading"]')

  // A saved use case shows its stored ID as-is and opens the full list in one click.
  await section.getByRole('button', { name: /Statement extraction.*Edit/ }).click()
  const modelInput = section.getByRole('textbox', { name: 'Model', exact: true })
  await expect(modelInput).toHaveValue(savedModel)
  await expect(section.getByText(`${models.length} models available. Pick one or type an ID.`)).toBeVisible()
  const browse = section.getByRole('button', { name: 'Browse models' })
  await expect(browse).toBeVisible()
  await browse.click()
  const listbox = section.getByRole('listbox', { name: 'Models' })
  await expect(listbox).toBeVisible()
  await expect(modelInput).toHaveValue(savedModel)
  await expect(section.getByRole('combobox', { name: 'Search models' })).toHaveValue('')
  const option = listbox.getByRole('option')
  await expect(option).toHaveCount(models.length)
  await expect(option.last()).toHaveText(pickedModel)
  await expectNoOverflow(page)
  await option.last().click()
  await expect(modelInput).toHaveValue(pickedModel)
  await expect(listbox).toBeHidden()
  expect(writes).toHaveLength(0)

  // Canceling the edit discards the draft. Reopening shows the saved ID again
  // and the whole list, not a list filtered by the saved value.
  await section.getByRole('button', { name: 'Cancel' }).click()
  await expect(section.getByRole('button', { name: new RegExp(`Statement extraction.*${savedModel}`) })).toBeVisible()
  await section.getByRole('button', { name: /Statement extraction.*Edit/ }).click()
  await expect(modelInput).toHaveValue(savedModel)
  await browse.click()
  await expect(listbox).toBeVisible()
  await expect(option).toHaveCount(models.length)
  await expectNoOverflow(page)
  const search = section.getByRole('combobox', { name: 'Search models' })
  await search.fill('omega')
  await expect(listbox.getByRole('option')).toHaveCount(1)
  await expect(listbox.getByRole('option')).toHaveText(pickedModel)
  await search.press('Escape')
  await expect(listbox).toBeHidden()
  await expect(modelInput).toHaveValue(savedModel)
  await section.getByRole('button', { name: 'Cancel' }).click()

  // A failed lookup explains itself and retries; selecting a model still needs
  // the original categorization confirmation before anything is saved.
  await section.getByRole('button', { name: /Categorization.*Edit/ }).click()
  const connection = section.getByRole('combobox', { name: 'Connection', exact: true })
  await connection.selectOption('2')
  await expect(section.getByText(/Could not load the model list/)).toBeVisible()
  await expect(section.getByRole('button', { name: 'Retry loading models' })).toBeVisible()
  await section.getByRole('button', { name: 'Retry loading models' }).click()
  await expect(section.getByText('2 models available. Pick one or type an ID.')).toBeVisible()
  await connection.selectOption('1')
  await expect(section.getByText(`${models.length} models available. Pick one or type an ID.`)).toBeVisible()
  const catInput = section.getByRole('textbox', { name: 'Model', exact: true })
  await expect(catInput).toHaveValue('')
  await section.getByRole('button', { name: 'Browse models' }).click()
  const catList = section.getByRole('listbox', { name: 'Models' })
  await expect(catList).toBeVisible()
  await expect(catList.getByRole('option')).toHaveCount(models.length)
  await expectNoOverflow(page)
  await catList.getByRole('option').last().click()
  await expect(catInput).toHaveValue(pickedModel)
  const save = section.getByRole('button', { name: 'Save for everyone' })
  await expect(save).toBeDisabled()
  const ack = section.getByRole('checkbox', { name: /applies only from now to new transactions/i })
  await expect(ack).not.toBeChecked()
  expect(writes).toHaveLength(0)
  await ack.check()
  await expect(save).toBeEnabled()
  await save.click()
  await expect(section.getByText(/Categorization saved for everyone/)).toBeVisible()
  await expect.poll(() => writes.length).toBe(1)
  expect(writes[0]).toEqual({
    connection_id: 1, model: pickedModel, effort: null, revision: 0, config_version: 'v-browser', confirm: true,
  })
  await expectNoOverflow(page)
  expect(errors).toEqual([])
}

test.describe('settings model picker (#970)', () => {
  test('browses, picks, cancels, reopens and confirms at desktop and 390px', async ({ page }, testInfo) => {
    if (testInfo.project.name === 'mobile-chromium') {
      await page.setViewportSize({ width: 390, height: 852 })
    }
    await runFlow(page)
  })
})
