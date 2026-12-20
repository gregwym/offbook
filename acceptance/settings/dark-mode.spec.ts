import { expect, test, type Page } from '@playwright/test'
import { mkdir, stat } from 'node:fs/promises'
import { join } from 'node:path'
import { acceptanceAPIURL } from '../fixtures/env.mjs'
import { contrastViolations } from '../fixtures/layout.mjs'
import { createThrowawayUser, signin, withQAClient } from '../fixtures/state.mjs'

// #1030: Appearance (System / Light / Dark) on every page. A real QA persona
// with a synthetic book opens each page in Light and Dark on the built app.
// Dark must not leave a large bright surface, and WCAG color-contrast
// violations (self-computed in contrastViolations) must not increase compared
// with the same page in Light. Light keeps the pre-change body/card/muted-text
// colors. Dark screenshots land in acceptance/reports/dark-mode/ (ignored);
// the test asserts each file is generated, and the PR embeds four of them.

const PAGES = [
  { slug: 'insights', path: '/insights', heading: 'Insights' },
  { slug: 'accounts', path: '/accounts', heading: 'Accounts' },
  { slug: 'transactions', path: '/transactions', heading: 'Transactions' },
  { slug: 'rules', path: '/rules', heading: 'Rules' },
  { slug: 'budgets', path: '/budgets', heading: 'Budgets' },
  { slug: 'savings-goals', path: '/savings-goals', heading: 'Savings goals' },
  { slug: 'settings', path: '/settings', heading: 'Settings' },
  { slug: 'h-settings', path: '/h/settings', heading: 'Household settings' },
] as const

const TAILWIND_GRAY_500 = 'oklch(55.1% 0.027 264.364)'

test.describe('dark mode appearance', () => {
  test('saved dark preference is applied before the app script runs', async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop covers the first-paint check')
    await page.route(/\/assets\/.+\.js(?:\?.*)?$/, (route) => route.abort())
    await page.route('**/src/main.tsx', (route) => route.abort())
    await page.addInitScript(() => {
      try {
        window.localStorage.setItem('offbook.theme', 'dark')
      } catch {
        // storage unavailable
      }
    })
    await page.goto('/signin', { waitUntil: 'domcontentloaded' })
    const state = await page.evaluate(() => ({
      dark: document.documentElement.classList.contains('dark'),
      scheme: document.documentElement.style.colorScheme,
    }))
    expect(state).toEqual({ dark: true, scheme: 'dark' })
  })

  test('every page stays readable in Dark and light colors stay unchanged in Light', async ({ page, context }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop covers every page; 390px state is checked in the same flow')
    test.setTimeout(240_000)
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const reportDir = join(process.cwd(), 'reports', 'dark-mode')
    await mkdir(reportDir, { recursive: true })
    const screenshots: string[] = []
    const snap = async (name: string) => {
      const file = join(reportDir, name)
      await page.screenshot({ path: file, fullPage: true })
      const written = await stat(file)
      expect(written.size, `${name} screenshot generated`).toBeGreaterThan(0)
      screenshots.push(name)
    }

    const householdID = await withQAClient(async (client) => {
      const res = await client.query(
        "INSERT INTO households (name, grace_period_days, created_at, updated_at) VALUES ('Dark Mode Household', 30, NOW(), NOW()) RETURNING id",
      )
      return Number(res.rows[0].id)
    })
    const user = await createThrowawayUser({ suite: 'dark-mode-desktop', householdID, role: 'owner' })
    const cookie = await signin(user.email, user.password)
    const categories = (await api(cookie, 'GET', '/categories')).data as Array<{ id: number; slug: string }>
    const category = (slug: string) => {
      const found = categories.find((row) => row.slug === slug)
      if (!found) throw new Error(`category ${slug} missing`)
      return found.id
    }
    const accountID = (await api(cookie, 'POST', '/accounts', {
      name: 'Dark Mode Checking', institution_slug: 'manual', account_type: 'checking', currency: 'USD',
    })).data.id as number
    const now = new Date()
    const ymd = (monthOffset: number, d: number) =>
      new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + monthOffset, d)).toISOString().slice(0, 10)
    const thisMonth = (d: number) => ymd(0, Math.min(d, now.getUTCDate()))
    const tx = (amount: string, description: string, date: string, categoryID: number) =>
      api(cookie, 'POST', '/transactions', {
        account_id: accountID, amount, description, transaction_date: date, source: 'csv', category_id: categoryID,
      })
    // Last month's rows give the Insights net-worth line and trend chart two
    // month-ends (including a partial current-month dot) to draw.
    await tx('2200.00', 'Dark Mode Payroll', ymd(-1, 1), category('income'))
    await tx('-60.00', 'Dark Mode Grocer', ymd(-1, 10), category('groceries'))
    await tx('-30.00', 'Dark Mode Fuel', ymd(-1, 15), category('gas'))
    await tx('2400.00', 'Dark Mode Payroll', thisMonth(1), category('income'))
    await tx('-54.25', 'Dark Mode Grocer', thisMonth(2), category('groceries'))
    await tx('-18.40', 'Dark Mode Cafe', thisMonth(3), category('groceries'))
    await tx('-36.00', 'Dark Mode Fuel', thisMonth(4), category('gas'))
    await tx('-120.00', 'Dark Mode Weekend', thisMonth(5), category('travel'))
    await api(cookie, 'POST', '/budgets', { category_id: category('groceries'), period: 'monthly', amount: '250.00' })
    await api(cookie, 'POST', '/budgets', { category_id: category('gas'), period: 'weekly', amount: '40.00' })
    await api(cookie, 'POST', '/savings-goals', { name: 'Emergency fund', target_amount: '1000.00' })

    // Public sign-in page starts with this browser's clean profile.
    await page.goto('/signin')
    await page.evaluate(() => window.localStorage.setItem('offbook.theme', 'dark'))
    await page.reload()
    await expectDarkPage(page)
    await expectNoBrightBackgrounds(page, '/signin')
    const signinDarkViolations = await colorContrastViolations(page, '/signin')
    await snap('signin.png')
    // Registration shares the same device preference and AuthShell surface.
    await page.goto('/signup')
    await expectDarkPage(page)
    await expectNoBrightBackgrounds(page, '/signup')
    await page.goto('/signin')
    await page.evaluate(() => window.localStorage.setItem('offbook.theme', 'light'))
    await page.reload()
    await expect(page.locator('html')).not.toHaveClass(/\bdark\b/)
    const signinLightViolations = await colorContrastViolations(page, '/signin')
    expect(signinDarkViolations, '/signin color-contrast violations in Dark <= Light')
      .toBeLessThanOrEqual(signinLightViolations)

    // Fresh profile for the authenticated journey: System is the default.
    await context.clearCookies()
    await page.evaluate(() => window.localStorage.clear())
    await signInUI(page, user.email, user.password)
    await page.goto('/settings')
    const appearance = page.locator('section#appearance')
    await expect(appearance.getByRole('heading', { name: 'Appearance' })).toBeVisible()
    await expect(appearance.getByRole('radio', { name: 'System' })).toBeChecked()

    // Light baseline: self-computed WCAG contrast count on every page, plus the unchanged tokens.
    const lightViolations: Record<string, number> = {}
    for (const entry of PAGES) {
      await gotoPage(page, entry.path, entry.heading)
      await expect(page.locator('html')).not.toHaveClass(/\bdark\b/)
      lightViolations[entry.slug] = await colorContrastViolations(page, `${entry.path} (Light)`)
      if (entry.slug === 'transactions' || entry.slug === 'settings') {
        await expectLightTokens(page, entry.path)
      }
    }
    const accountPath = `/accounts/${accountID}`
    await gotoPage(page, accountPath, 'Dark Mode Checking')
    lightViolations['account-detail'] = await colorContrastViolations(page, `${accountPath} (Light)`)

    // Appearance -> Dark applies immediately, survives reload, and stays saved.
    await page.goto('/settings')
    await appearance.getByRole('radio', { name: 'Dark' }).check()
    await expectDarkPage(page)
    await expect.poll(() => page.evaluate(() => window.localStorage.getItem('offbook.theme'))).toBe('dark')
    await page.reload()
    await expect(page.locator('#appearance').getByRole('radio', { name: 'Dark' })).toBeChecked()
    await expectDarkPage(page)

    // Dark pass: same pages, one screenshot each, no bright slabs, no new
    // color-contrast violations compared with Light.
    const darkTargets = [
      ...PAGES,
      { slug: 'account-detail', path: accountPath, heading: 'Dark Mode Checking' },
    ]
    for (const entry of darkTargets) {
      await gotoPage(page, entry.path, entry.heading)
      await expectDarkPage(page)
      await expectNoBrightBackgrounds(page, entry.path)
      const darkViolations = await colorContrastViolations(page, `${entry.path} (Dark)`)
      expect(darkViolations, `${entry.path} color-contrast violations in Dark <= Light`)
        .toBeLessThanOrEqual(lightViolations[entry.slug])
      await snap(`${entry.slug}.png`)
    }

    // Appearance -> Light applies immediately, is written, and survives reload.
    await page.goto('/settings')
    await page.locator('#appearance').getByRole('radio', { name: 'Light' }).check()
    await expect(page.locator('html')).not.toHaveClass(/\bdark\b/)
    await expect.poll(() => page.evaluate(() => window.localStorage.getItem('offbook.theme'))).toBe('light')
    await page.reload()
    await expect(page.locator('#appearance').getByRole('radio', { name: 'Light' })).toBeChecked()
    await expectLightTokens(page, '/settings')
    await page.locator('#appearance').getByRole('radio', { name: 'Dark' }).check()
    await expectDarkPage(page)

    // Narrow 390px Transactions with the mobile drawer open.
    await page.setViewportSize({ width: 390, height: 844 })
    await gotoPage(page, '/transactions', 'Transactions')
    await page.getByRole('button', { name: 'Open menu' }).click()
    await expect(page.getByRole('dialog', { name: 'Navigation' })).toBeVisible()
    await expectDarkPage(page)
    await expectNoBrightBackgrounds(page, '/transactions 390px menu')
    await snap('transactions-390-menu.png')
    await page.getByRole('button', { name: 'Close menu' }).click()
    await page.setViewportSize({ width: 1280, height: 900 })

    // Signing out keeps the device preference, so /signin stays dark too.
    await context.clearCookies()
    await page.goto('/signin')
    await expect(page.getByRole('button', { name: /sign in/i })).toBeVisible()
    await expectDarkPage(page)

    // Every required dark page screenshot was written to reports/dark-mode/.
    expect(screenshots.sort()).toEqual([
      'account-detail.png',
      'accounts.png',
      'budgets.png',
      'h-settings.png',
      'insights.png',
      'rules.png',
      'savings-goals.png',
      'settings.png',
      'signin.png',
      'transactions-390-menu.png',
      'transactions.png',
    ])
  })
})

async function api(cookie: string, method: string, path: string, body?: unknown) {
  const res = await fetch(`${acceptanceAPIURL()}${path}`, {
    method,
    headers: { cookie, 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`${method} ${path} ${res.status} ${await res.text()}`)
  return res.json()
}

async function signInUI(page: Page, email: string, password: string) {
  await page.goto('/signin')
  await page.getByLabel(/email/i).fill(email)
  await page.getByLabel(/password/i).fill(password)
  await page.getByRole('button', { name: /sign in/i }).click()
  await page.waitForURL(/\/insights|\/h\/insights|\/accounts/)
}

async function gotoPage(page: Page, path: string, heading: string) {
  await page.goto(path)
  await expect(page.getByRole('heading', { name: heading, exact: true }).first()).toBeVisible()
  await page.waitForLoadState('networkidle')
}

async function expectDarkPage(page: Page) {
  await expect(page.locator('html')).toHaveClass(/\bdark\b/)
  const scheme = await page.evaluate(() => window.getComputedStyle(document.documentElement).colorScheme)
  expect(scheme).toContain('dark')
}

async function colorContrastViolations(page: Page, label: string) {
  const violations: string[] = await contrastViolations(page)
  if (violations.length > 0) {
    const sample = violations.slice(0, 8)
    test.info().annotations.push({ type: 'color-contrast', description: `${label} (${violations.length}): ${sample.join(' | ')}` })
  }
  return violations.length
}

async function expectNoBrightBackgrounds(page: Page, label: string) {
  const bright = await page.evaluate(() => {
    type RGBA = [number, number, number, number]
    const canvas = document.createElement('canvas')
    canvas.width = 1
    canvas.height = 1
    const ctx = canvas.getContext('2d', { willReadFrequently: true })
    if (!ctx) return []
    const toRGBA = (color: string): RGBA => {
      ctx.clearRect(0, 0, 1, 1)
      ctx.fillStyle = 'rgba(0, 0, 0, 0)'
      ctx.fillStyle = color
      ctx.fillRect(0, 0, 1, 1)
      const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data
      return [r, g, b, a / 255]
    }
    const blend = (top: RGBA, under: RGBA): RGBA => {
      const alpha = top[3] + under[3] * (1 - top[3])
      if (alpha === 0) return [0, 0, 0, 0]
      return [
        (top[0] * top[3] + under[0] * under[3] * (1 - top[3])) / alpha,
        (top[1] * top[3] + under[1] * under[3] * (1 - top[3])) / alpha,
        (top[2] * top[3] + under[2] * under[3] * (1 - top[3])) / alpha,
        alpha,
      ]
    }
    const effectiveBg = (element: Element): RGBA => {
      const chain: Element[] = []
      for (let node: Element | null = element; node; node = node.parentElement) chain.push(node)
      let result: RGBA = [255, 255, 255, 1]
      for (const node of chain.reverse()) {
        const bg = toRGBA(window.getComputedStyle(node).backgroundColor)
        if (bg[3] > 0) result = blend(bg, result)
      }
      return result
    }
    const luminance = ([r, g, b]: RGBA): number => {
      const channel = (value: number) => {
        const v = value / 255
        return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4)
      }
      return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b)
    }
    const viewportArea = window.innerWidth * window.innerHeight
    const offenders: string[] = []
    for (const element of Array.from(document.querySelectorAll('body *'))) {
      const tag = element.tagName.toLowerCase()
      if (['script', 'style', 'link', 'meta', 'noscript'].includes(tag)) continue
      const style = window.getComputedStyle(element)
      if (style.display === 'none' || style.visibility === 'hidden' || Number.parseFloat(style.opacity) === 0) continue
      const rect = element.getBoundingClientRect()
      if (rect.width <= 0 || rect.height <= 0) continue
      if (rect.width * rect.height <= viewportArea * 0.1) continue
      const own = toRGBA(style.backgroundColor)
      if (own[3] === 0) continue
      const background = effectiveBg(element)
      const lum = luminance(background)
      if (lum >= 0.2) {
        const classes = typeof element.className === 'string' ? element.className.slice(0, 80) : ''
        offenders.push(`${tag}.${classes} lum=${lum.toFixed(3)} bg=${background.map((v) => Math.round(v)).join(',')}`)
      }
    }
    return offenders
  })
  expect(bright, `${label} has no element larger than 10% of the viewport with a bright background`).toEqual([])
}

async function expectLightTokens(page: Page, label: string) {
  const tokens = await page.evaluate((gray500) => {
    const canvas = document.createElement('canvas')
    canvas.width = 1
    canvas.height = 1
    const ctx = canvas.getContext('2d', { willReadFrequently: true })
    const normalize = (color: string) => {
      if (!ctx) return color
      ctx.clearRect(0, 0, 1, 1)
      ctx.fillStyle = 'rgba(0, 0, 0, 0)'
      ctx.fillStyle = color
      ctx.fillRect(0, 0, 1, 1)
      const [r, g, b] = ctx.getImageData(0, 0, 1, 1).data
      return `rgb(${r}, ${g}, ${b})`
    }
    const visible = (el: Element) => {
      const style = window.getComputedStyle(el)
      const rect = el.getBoundingClientRect()
      return style.display !== 'none' && style.visibility !== 'hidden' && rect.width > 0 && rect.height > 0
    }
    const card = Array.from(document.querySelectorAll('.bg-surface, .bg-white')).find(visible)
    const muted = Array.from(document.querySelectorAll('.text-gray-500')).find(visible)
    const body = window.getComputedStyle(document.body)
    return {
      bodyBg: normalize(body.backgroundColor),
      cardBg: card ? normalize(window.getComputedStyle(card).backgroundColor) : null,
      mutedColor: muted ? normalize(window.getComputedStyle(muted).color) : null,
      expectedMuted: normalize(gray500),
    }
  }, TAILWIND_GRAY_500)
  expect(tokens.bodyBg, `${label} body background stays #f9fafb in Light`).toBe('rgb(249, 250, 251)')
  expect(tokens.cardBg, `${label} card background stays #ffffff in Light`).toBe('rgb(255, 255, 255)')
  expect(tokens.mutedColor, `${label} muted text stays Tailwind gray-500 in Light`).toBe(tokens.expectedMuted)
}
