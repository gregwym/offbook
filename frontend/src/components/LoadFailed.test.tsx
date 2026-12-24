import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { AccountsPage } from '../pages/AccountsPage'
import { BudgetsPage } from '../pages/BudgetsPage'
import { RulesPage } from '../pages/RulesPage'
import { SavingsGoalsPage } from '../pages/SavingsGoalsPage'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { LinkedInstitutions } from './LinkedInstitutions'

// A list that could not be read must never claim there is nothing in it.
describe('a list that could not be read', () => {
  beforeEach(() => resetStores())

  it.each([
    ['accounts', '*/api/v1/accounts', <AccountsPage />, 'No accounts yet.'],
    ['rules', '*/api/v1/categorization-rules', <RulesPage />, 'No rules yet.'],
    ['budgets', '*/api/v1/budgets', <BudgetsPage />, /No budgets yet/],
    ['goals', '*/api/v1/savings-goals', <SavingsGoalsPage />, /No goals yet/],
    ['linked institutions', '*/api/v1/plaid/items', <LinkedInstitutions />, /No linked institutions yet/],
  ])('says so for %s, and reads it again', async (what, url, page, none) => {
    let down = true
    server.use(http.get(url, () => down
      ? HttpResponse.json({ error: 'offline' }, { status: 502 })
      : HttpResponse.json({ data: [], total: 0 })))
    renderPage(page)
    expect(await screen.findByText(`Couldn’t load your ${what}.`)).toBeVisible()
    expect(screen.queryByText(none)).toBeNull()
    down = false
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText(none)).toBeVisible()
    expect(screen.queryByText(/Couldn’t load/)).toBeNull()
  })
})
