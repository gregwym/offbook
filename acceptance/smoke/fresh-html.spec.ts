// #1307: every release serves fresh HTML, and an open page offers a reload
// when the entry script it loaded is no longer the one the server serves.
import { expect, test, type Page } from '@playwright/test'
import { personaPassword } from '../fixtures/env.mjs'
import { signIn } from '../fixtures/session.mjs'

const MESSAGE = 'A new version of Offbook is available.'
const ADMIN = 'qa-admin@offbook.local'
const BUILT_ENTRY = '/assets/index-build-b.js'

function entryScript(html: string): string {
  const match = html.match(/<script[^>]*\bsrc="(\/assets\/[^"]+\.js)"[^>]*>/)
  if (!match) throw new Error('index.html has no built entry script')
  return match[1]
}

// returnToForeground stands in for switching back to the tab or PWA window:
// the page is visible and receives the visibilitychange a browser sends then.
async function returnToForeground(page: Page) {
  await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
}

async function pickBuildB(page: Page, htmlA: string, bundleA: string): Promise<string> {
  const entryA = entryScript(htmlA)
  expect(BUILT_ENTRY).not.toBe(entryA)
  await page.route(`**${BUILT_ENTRY}`, (route) => route.fulfill({
    status: 200,
    contentType: 'text/javascript; charset=utf-8',
    body: bundleA,
  }))
  return htmlA.replace(entryA, BUILT_ENTRY)
}

// routeHTML answers like nginx's SPA fallback: the in-page check (GET /) and
// every page navigation get the current build's index.html.
async function routeHTML(page: Page, html: () => string, onRequest?: (path: string) => void) {
  await page.route(
    (url) => !url.pathname.startsWith('/api/') && !url.pathname.startsWith('/assets/'),
    (route) => {
      onRequest?.(new URL(route.request().url()).pathname)
      return route.fulfill({
        status: 200,
        contentType: 'text/html; charset=utf-8',
        headers: { 'cache-control': 'no-cache' },
        body: html(),
      })
    },
  )
}

test('HTML responses are not cached, hashed assets stay immutable, and the API is untouched', async ({ request }) => {
  for (const path of ['/', '/index.html', '/accounts/12', '/h/settings']) {
    const response = await request.get(path)
    expect(response.status(), path).toBe(200)
    const cacheControl = response.headersArray()
      .filter((header) => header.name.toLowerCase() === 'cache-control')
      .map((header) => header.value)
    expect(cacheControl, path).toEqual(['no-cache'])
    expect(response.headers()['etag'], path).toBeTruthy()
  }

  const home = await request.get('/')
  const entry = entryScript(await home.text())
  const asset = await request.get(entry)
  expect(asset.status(), entry).toBe(200)
  const assetCache = asset.headersArray()
    .filter((header) => header.name.toLowerCase() === 'cache-control')
    .map((header) => header.value)
  expect(assetCache.join(', ')).toContain('public, immutable')
  expect(assetCache.join(', ')).not.toContain('no-cache')
  const expires = Date.parse(asset.headers()['expires'] ?? '')
  const year = 365 * 24 * 60 * 60 * 1000
  expect(expires - Date.now()).toBeGreaterThan(year - 2 * 24 * 60 * 60 * 1000)
  expect(expires - Date.now()).toBeLessThan(year + 2 * 24 * 60 * 60 * 1000)

  const api = await request.get('/api/v1/health')
  expect(api.status()).toBe(200)
  const apiCache = api.headersArray()
    .filter((header) => header.name.toLowerCase() === 'cache-control')
    .map((header) => header.value)
  expect(apiCache.join(', ')).not.toContain('no-cache')
})

test('coming back on the same release shows no prompt and keeps the page as it is', async ({ page, request }) => {
  const htmlA = await (await request.get('/')).text()
  await signIn(page, ADMIN, personaPassword(ADMIN))

  let checks = 0
  await routeHTML(page, () => htmlA, (path) => { if (path === '/') checks += 1 })
  await page.evaluate(() => { (window as unknown as { __kept: boolean }).__kept = true })
  await returnToForeground(page)
  await expect.poll(() => checks).toBe(1)
  await page.waitForTimeout(300)

  await expect(page.getByText(MESSAGE)).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Reload' })).toHaveCount(0)
  expect(await page.evaluate(() => (window as unknown as { __kept: boolean }).__kept)).toBe(true)
})

test('coming back after a release prompts and Reload loads the new entry script', async ({ page, request }) => {
  const htmlA = await (await request.get('/')).text()
  const entryA = entryScript(htmlA)
  const bundleA = await (await request.get(entryA)).text()

  await signIn(page, ADMIN, personaPassword(ADMIN))
  await expect(page.locator('script[type="module"][src]')).toHaveAttribute('src', entryA)

  // A release is deployed while the page stays open.
  const htmlB = await pickBuildB(page, htmlA, bundleA)
  await routeHTML(page, () => htmlB)
  const buildBRequested = page.waitForResponse((response) => new URL(response.url()).pathname === BUILT_ENTRY)
  await returnToForeground(page)
  await expect(page.getByText(MESSAGE)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Reload' })).toBeVisible()

  await page.getByRole('button', { name: 'Reload' }).click()
  await buildBRequested
  await expect(page.locator('script[type="module"][src]')).toHaveAttribute('src', BUILT_ENTRY)
  await expect(page.getByRole('navigation', { name: 'Main' }).first()).toBeVisible()
  await expect(page.getByText(MESSAGE)).toHaveCount(0)
})

test('rapid foreground switches send one check request', async ({ page, request }) => {
  const htmlA = await (await request.get('/')).text()
  await signIn(page, ADMIN, personaPassword(ADMIN))

  let checks = 0
  await routeHTML(page, () => htmlA, (path) => { if (path === '/') checks += 1 })
  for (let i = 0; i < 3; i++) {
    await returnToForeground(page)
    await page.waitForTimeout(100)
  }
  await expect.poll(() => checks).toBe(1)
  await page.waitForTimeout(300)
  expect(checks).toBe(1)
  await expect(page.getByText(MESSAGE)).toHaveCount(0)
})

for (const failure of ['network error', 'non-200'] as const) {
  test(`a failed check (${failure}) stays silent without an unhandled error`, async ({ page }) => {
    await signIn(page, ADMIN, personaPassword(ADMIN))

    const pageErrors: string[] = []
    page.on('pageerror', (error) => pageErrors.push(error.message))
    await page.evaluate(() => {
      const state = window as unknown as { __rejections: string[] }
      state.__rejections = []
      window.addEventListener('unhandledrejection', (event) => state.__rejections.push(String(event.reason)))
    })

    let checks = 0
    await page.route((url) => url.pathname === '/', (route) => {
      checks += 1
      return failure === 'network error' ? route.abort('failed') : route.fulfill({ status: 503, body: 'unavailable' })
    })
    await returnToForeground(page)
    await expect.poll(() => checks).toBe(1)
    await page.waitForTimeout(300)

    await expect(page.getByText(MESSAGE)).toHaveCount(0)
    expect(pageErrors).toEqual([])
    expect(await page.evaluate(() => (window as unknown as { __rejections: string[] }).__rejections)).toEqual([])
  })
}
