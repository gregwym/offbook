import { expect, test, type Locator } from '@playwright/test'
import { signIn } from '../fixtures/session.mjs'
import { expectNoOverflow } from '../fixtures/layout.mjs'
import { createThrowawayUser, post, signin } from '../fixtures/state.mjs'

// #682: a goal's contribution history. Log a contribution and a withdrawal
// through the UI and see each one with its date, signed
// amount and the total after it, newest first. The list refreshes after a
// new contribution and survives reload. Throwaway user; desktop + mobile.

test.describe('goal contribution history', () => {
  test('log, withdraw, read history with running totals, persists', async ({ page }, testInfo) => {
    process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
    const user = await createThrowawayUser({ suite: `goal-history-${testInfo.project.name}` })
    const cookie = await signin(user.email, user.password)
    await post(cookie, '/savings-goals', { name: 'Emergency fund', target_amount: '1000.00' })

    await signIn(page, user.email, user.password)
    await page.goto('/savings-goals')
    const card = page.getByRole('region', { name: 'Emergency fund', exact: true })
    await expect(card).toBeVisible()

    // #686: the actions name their goal and are thumb-sized on phones.
    const minTarget = testInfo.project.name.includes('mobile') ? 40 : 32
    const expectThumbSized = async (btn: Locator, what: string) => {
      const box = await btn.boundingBox()
      expect(box, `${what} is rendered`).not.toBeNull()
      expect(box!.width, `${what} hit area width`).toBeGreaterThanOrEqual(minTarget)
      expect(box!.height, `${what} hit area height`).toBeGreaterThanOrEqual(minTarget)
    }
    await expectThumbSized(card.getByRole('button', { name: 'Contribute to Emergency fund', exact: true }), 'Contribute')
    const open = card.getByRole('button', { name: 'Open Emergency fund goal', exact: true })
    await open.click()
    const drawer = page.getByRole('dialog', { name: 'Emergency fund goal', exact: true })
    for (const action of ['Edit', 'Delete']) {
      await expectThumbSized(drawer.getByRole('button', { name: `${action} Emergency fund goal`, exact: true }), action)
    }

    // Empty state before anything is logged.
    await expect(drawer.getByText(/No contributions yet/)).toBeVisible()
    await testInfo.attach('goal-history-empty', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    const log = async (amount: string) => {
      await drawer.getByRole('button', { name: 'Contribute to Emergency fund' }).click()
      const dialog = page.getByRole('dialog', { name: 'Contribute to Emergency fund' })
      await dialog.getByLabel(/Amount/).fill(amount)
      await dialog.getByRole('button', { name: 'Save contribution', exact: true }).click()
      await expect(dialog).toBeHidden()
    }
    await log('250.25')
    // The history reloads after a contribution.
    const list = drawer.getByRole('list', { name: 'Contribution history for Emergency fund' })
    await expect(list.getByRole('listitem')).toHaveCount(1)
    await log('-100.50')
    await expect(list.getByRole('listitem')).toHaveCount(2)

    const items = list.getByRole('listitem')
    await expect(items.nth(0)).toContainText('Withdrawal')
    await expect(items.nth(0)).toContainText('−$100.50')
    await expect(items.nth(0)).toContainText('Total $149.75')
    await expect(items.nth(1)).toContainText('Contribution')
    await expect(items.nth(1)).toContainText('+$250.25')
    await expect(items.nth(1)).toContainText('Total $250.25')
    // The goal's total matches the newest running total, in both places.
    await expect(drawer).toContainText('$149.75')
    await expect(card).toContainText('149.75')
    await expectNoOverflow(page)
    await testInfo.attach('goal-history-open', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })

    // Persisted: reload and reopen.
    await page.reload()
    await open.click()
    await expect(list.getByRole('listitem')).toHaveCount(2)
    await expect(list.getByRole('listitem').nth(0)).toContainText('Total $149.75')
    await expectNoOverflow(page)
    await testInfo.attach('goal-history-reloaded-open', { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' })
  })
})
