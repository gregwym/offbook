import { expect, test } from '@playwright/test'
import { randomBytes } from 'node:crypto'
import { expectNoClipping } from '../fixtures/layout.mjs'
import { signIn } from '../fixtures/session.mjs'
import { createThrowawayUser, withQAClient } from '../fixtures/state.mjs'

// #731: a bank disconnected before Offbook told Plaid about it is listed until
// Plaid lets go of it. The seeded row has no real Plaid token, so ending it
// fails here and must leave the row in place. The provider call itself is
// covered by backend/internal/router/plaid_disconnect_test.go.

const BANK = 'QA Left Bank'

test('a bank Plaid still has is listed, and stays when disconnecting fails', async ({ page }, testInfo) => {
  process.env.OFFBOOK_ROLE = process.env.OFFBOOK_ROLE ?? 'qa'
  const user = await createThrowawayUser({ suite: `disconnect-${testInfo.project.name}` })
  await withQAClient((client) => client.query(
    `INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc, institution_name, status, last_sync_status, deleted_at)
     VALUES ($1, $2, '\\x00'::bytea, $3, 'active', 'reauth_required', NOW() - INTERVAL '2 days')`,
    [user.id, `qa-left-${randomBytes(6).toString('hex')}`, BANK],
  ))

  await signIn(page, user.email, user.password)
  await page.goto('/insights')
  await expect(page.getByRole('heading', { name: 'Insights', level: 1 })).toBeVisible()
  await expect(page.getByRole('status').filter({ hasText: BANK })).toHaveCount(0)

  await page.goto('/settings/institutions')
  await expect(page.getByText(/Disconnected in Offbook, but Plaid still has access/)).toBeVisible()
  await expect(page.getByRole('button', { name: `Reauthorize ${BANK}` })).toHaveCount(0)
  await expectNoClipping(page, 'a bank Plaid still has')
  await page.screenshot({ path: testInfo.outputPath('disconnect-left.png') })

  const disconnect = page.getByRole('button', { name: `Disconnect ${BANK}` })
  await disconnect.click()
  const dialog = page.getByRole('dialog', { name: `Disconnect ${BANK}?` })
  await dialog.getByRole('button', { name: 'Disconnect' }).click()
  await expect(dialog.getByRole('alert')).toBeVisible()
  await expectNoClipping(page, 'a failed disconnect')
  await page.screenshot({ path: testInfo.outputPath('disconnect-failed.png') })
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(disconnect).toBeVisible()
})
