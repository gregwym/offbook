import { expect, test } from '@playwright/test'
import { createThrowawayUser, deleteThrowawayUsers, signin } from '../fixtures/state.mjs'
import {
  exchangePublicToken,
  listAccounts,
  listTransactions,
  plaidSandboxPublicToken,
  syncPlaidItem,
} from './helper.mjs'

const plaidConfigured = Boolean(process.env.PLAID_CLIENT_ID && process.env.PLAID_SECRET)

test.describe('Plaid sandbox acceptance', () => {
  test('public-token helper mints a sandbox token without Plaid Link', async () => {
    test.skip(!plaidConfigured, 'Plaid sandbox credentials are not configured')
    await expect(plaidSandboxPublicToken()).resolves.toMatch(/^public-/)
  })

  test('exchange, sync, and re-sync produce accounts and no duplicate transactions', async () => {
    test.skip(!plaidConfigured, 'Plaid sandbox credentials are not configured')

    await deleteThrowawayUsers('plaid')
    const user = await createThrowawayUser({ suite: 'plaid' })
    const cookie = await signin(user.email, user.password)

    try {
      const publicToken = await plaidSandboxPublicToken()
      const exchange = await exchangePublicToken(cookie, publicToken)
      const plaidItemID = exchange.data.item_id
      expect(plaidItemID).toBeTruthy()

      // The bank may still be preparing its first transactions.
      await expect.poll(async () => {
        expect((await syncPlaidItem(cookie, plaidItemID)).status).toBe(204)
        return (await listTransactions(cookie)).total
      }, { timeout: 60_000, intervals: [3_000] }).toBeGreaterThan(0)

      const accounts = await listAccounts(cookie)
      expect(accounts.data.some((account: { plaid_item_id?: string }) => account.plaid_item_id === plaidItemID)).toBe(true)

      expect((await syncPlaidItem(cookie, plaidItemID)).status).toBe(204)
      const transactions = (await listTransactions(cookie)).data as { plaid_transaction_id?: string }[]
      const ids = transactions.flatMap((row) => row.plaid_transaction_id ?? [])
      expect(new Set(ids).size).toBe(ids.length)
    } finally {
      await deleteThrowawayUsers('plaid')
    }
  })
})
