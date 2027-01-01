import { expect, test } from '@playwright/test'
import { contrastViolations, expectInViewport, expectNoClipping } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { createThrowawayUser } from '../fixtures/state.mjs'

// A restart used to show the sign-in form to someone who was signed in.
for (const colorScheme of ['light', 'dark'] as const) {
  test(`an outage keeps the page and the session, ${colorScheme}`, async ({ page }, testInfo) => {
    const user = await createThrowawayUser({ suite: `unreachable-${colorScheme}-${testInfo.project.name}` })
    await page.emulateMedia({ colorScheme })
    await signIn(page, user.email, user.password)
    // Nothing kept from an earlier visit; what is kept shows instead
    // (acceptance/transactions/reopen.spec.ts).
    await page.addInitScript(() => { indexedDB.deleteDatabase('offbook') })
    await page.route('**/api/v1/**', (route) => route.fulfill({ status: 502, body: 'bad gateway' }))
    await page.goto('/settings/about')

    await expect(page.getByRole('heading', { name: 'Can’t reach Offbook' })).toBeVisible()
    await expect(page.getByLabel('Password')).toHaveCount(0)
    const retry = page.getByRole('button', { name: 'Try again' })
    await expectInViewport(page, retry)
    await expectNoClipping(page, 'unreachable')
    expect(await contrastViolations(page)).toEqual([])
    await page.screenshot({ path: testInfo.outputPath('unreachable.png') })

    await retry.click()
    await expect(retry).toBeEnabled()
    await page.unroute('**/api/v1/**')
    await retry.click()
    await expect(page.getByRole('heading', { name: 'About' })).toBeVisible()
    expect(new URL(page.url()).pathname).toBe('/settings/about')
  })
}
