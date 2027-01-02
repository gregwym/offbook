import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { useLocation } from 'react-router-dom'
import { server } from '../test/server'
import * as fx from '../test/fixtures'
import { expectHealthySmoke, renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import { keepSharedTime, sharedChoice } from '../lib/keptViews'
import { useScopeStore } from '../store/scopeStore'
import { BudgetsPage } from './BudgetsPage'

function Location() {
  const { pathname, search } = useLocation()
  return <output data-testid="location">{pathname + search}</output>
}
async function openBudget(name = 'Groceries') {
  fireEvent.click(await screen.findByRole('button', { name: `Open ${name} budget` }))
  return within(screen.getByRole('dialog', { name: `${name} budget` }))
}
const line = async (name = 'Groceries') => within((await screen.findByRole('button', { name: `Open ${name} budget` })).closest('li')!)

describe('BudgetsPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('renders the personal-scope budget list without a stuck loading state or error banner', async () => {
    renderPage(<BudgetsPage />)
    await expectHealthySmoke()
  })

  it('labels partial monthly totals and the budget card in the reporting currency', async () => {
    server.use(
      http.get('*/budgets/summary', () => HttpResponse.json({
        data: { ...fx.budgetSummary1, currency: 'JPY', budgeted: '10000', available: '10000', spent_in_budgets: '2800', remaining: '7200', spending_complete: false },
      })),
      http.get('*/budgets/spend', () => HttpResponse.json({
        data: [{ ...fx.budgetSpend1, currency: 'JPY', limit: '10000', available: '10000', spent: '2800', remaining: '7200', pct: 0.28, spending_complete: false }],
      })),
    )
    renderPage(<BudgetsPage />)
    await waitFor(() => expect(screen.getAllByText('¥2,800')).toHaveLength(2))
    expect(screen.getAllByText('¥7,200')).toHaveLength(2)
    expect(screen.getAllByText('¥10,000')).toHaveLength(2)
    // The month and the only budget in it agree.
    expect(screen.getAllByText('28% used')).toHaveLength(2)
    expect(screen.getAllByText(/transactions without an exchange rate/i)).toHaveLength(2)
  })

  it('offers a create button in the empty state that opens the budget form (#625)', async () => {
    server.use(http.get('*/budgets', () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<BudgetsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Create your first budget' }))
    expect(await screen.findByRole('dialog')).toBeTruthy()
  })

  it('shows the rolled-over balance on a rollover budget', async () => {
    server.use(
      http.get('*/budgets', () =>
        HttpResponse.json({ data: [{ ...fx.budget1, rollover: true }], total: 1 }),
      ),
      http.get('*/budgets/spend', () =>
        HttpResponse.json({
          data: [{ ...fx.budgetSpend1, carryover: '140', available: '640', remaining: '520' }],
        }),
      ),
    )
    renderPage(<BudgetsPage />)
    expect(await screen.findByText(/rolled over/i)).toBeTruthy()
  })

  it('names the subcategories a group budget counts and drills into all of them (#596)', async () => {
    const produce = { ...fx.categoryGroceries, id: 7, parent_id: 1, name: 'Produce', slug: 'produce', is_system: false }
    server.use(
      http.get('*/categories', () => HttpResponse.json({ data: [...fx.categories, produce], total: 3 })),
      http.get('*/budgets/spend', () =>
        HttpResponse.json({ data: [{ ...fx.budgetSpend1, category_ids: [1, 7] }] }),
      ),
    )
    renderPage(<><BudgetsPage /><Location /></>)
    expect(await screen.findByText('Includes Produce')).toBeTruthy()
    fireEvent.click((await openBudget()).getByRole('button', { name: 'Groceries budget transactions' }))
    expect(screen.getByTestId('location').textContent).toContain('category_id=1&subcategory_ids=7')
  })

  it('words an overspent budget as "over budget" instead of a negative remainder', async () => {
    server.use(
      http.get('*/budgets/spend', () =>
        HttpResponse.json({ data: [{ ...fx.budgetSpend1, remaining: '-10.00', pct: 1.2 }] }),
      ),
    )
    renderPage(<BudgetsPage />)
    expect((await line()).getByText(/over budget/i)).toBeTruthy()
    expect(screen.queryByText(/-10\.00/)).toBeNull()
  })

  it('reads the percentage as the share used, so it agrees with the overspend (#706)', async () => {
    server.use(
      http.get('*/budgets/spend', () =>
        HttpResponse.json({ data: [{ ...fx.budgetSpend1, spent: '60.00', available: '50.00', remaining: '-10.00', pct: 1.2 }] }),
      ),
    )
    renderPage(<BudgetsPage />)
    expect(await screen.findByText('120% used')).toBeTruthy()
    expect(screen.queryByText(/120% over/)).toBeNull()
    expect((await line()).getByText(/over budget/i)).toBeTruthy()
  })

  it('says "100% used", not "100% over", at exactly the limit (#706)', async () => {
    server.use(
      http.get('*/budgets/spend', () =>
        HttpResponse.json({ data: [{ ...fx.budgetSpend1, spent: '500.00', remaining: '0.00', pct: 1 }] }),
      ),
    )
    renderPage(<BudgetsPage />)
    expect(await screen.findByText('100% used')).toBeTruthy()
    expect(screen.queryByText(/% over/)).toBeNull()
  })

  it('shows the rolled-over balance on a shared (household) budget', async () => {
    setHouseholdScope(10)
    server.use(
      http.get('*/budgets', () =>
        HttpResponse.json({ data: [{ ...fx.budget1, user_id: null, household_id: 10, rollover: true }], total: 1 }),
      ),
      http.get('*/budgets/spend', () =>
        HttpResponse.json({ data: [{ ...fx.budgetSpend1, spent: '100', carryover: '140', available: '640', remaining: '540', pct: 0.15625 }], total: 1 }),
      ),
    )
    renderPage(<BudgetsPage />)
    expect(await screen.findByText(/rolled over/i)).toBeTruthy()
  })

  it('sends a rollover starting balance and rejects a negative one', async () => {
    let body: Record<string, unknown> | null = null
    server.use(
      http.get('*/budgets', () => HttpResponse.json({ data: [], total: 0 })),
      http.post('*/budgets', async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>
        return HttpResponse.json({ data: { ...fx.budget1, rollover: true, rollover_start: '40' } }, { status: 201 })
      }),
    )
    renderPage(<BudgetsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new budget/i }))
    expect(screen.queryByLabelText('Starting balance (USD)')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Category' }))
    fireEvent.click(screen.getByRole('option', { name: 'Groceries' }))
    fireEvent.change(screen.getByLabelText('Amount (USD)'), { target: { value: '200' } })
    fireEvent.click(screen.getByRole('checkbox', { name: /roll unspent balance/i }))
    const start = screen.getByLabelText('Starting balance (USD)')
    fireEvent.change(start, { target: { value: '-5' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    expect(await screen.findByText(/starting balance of 0 or more/i)).toBeTruthy()
    expect(body).toBeNull()
    fireEvent.change(start, { target: { value: '40.00' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(body).not.toBeNull())
    expect(body).toMatchObject({ rollover: true, rollover_start: '40.00', amount: '200' })
  })

  it('words the rollover hint so it reads before the starting-balance field appears (#590)', async () => {
    server.use(http.get('*/budgets', () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<BudgetsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new budget/i }))
    expect(screen.queryByLabelText('Starting balance (USD)')).toBeNull()
    expect(screen.getByText('You can set a starting balance. An overspent period resets the balance to zero.')).toBeTruthy()
    expect(screen.queryByText(/balance below/i)).toBeNull()
  })

  it('explains a carryover that includes a starting balance', async () => {
    server.use(
      http.get('*/budgets', () =>
        HttpResponse.json({ data: [{ ...fx.budget1, rollover: true, rollover_start: '40.000000000000000000' }], total: 1 }),
      ),
      http.get('*/budgets/spend', () =>
        HttpResponse.json({ data: [{ ...fx.budgetSpend1, carryover: '40', available: '540', remaining: '440' }] }),
      ),
    )
    renderPage(<BudgetsPage />)
    expect((await openBudget()).getByText(/starting balance plus unspent/i)).toBeTruthy()
  })

  it('steps back to an earlier month, fetching spend for that month, and stops at the current month (#577)', async () => {
    const ons: (string | null)[] = []
    server.use(
      http.get('*/budgets', () =>
        HttpResponse.json({ data: [fx.budget1, { ...fx.budget1, id: 2, category_id: 2, period: 'weekly' }], total: 2 }),
      ),
      http.get('*/budgets/spend', ({ request }) => {
        const on = new URL(request.url).searchParams.get('on')
        ons.push(on)
        return HttpResponse.json({
          data: [
            on ? { ...fx.budgetSpend1, period_start: `${on.slice(0, 7)}-01`, spent: '77.000000000000000000' } : fx.budgetSpend1,
          ],
        })
      }),
    )
    renderPage(<BudgetsPage />)
    const next = await screen.findByRole('button', { name: 'Next month' })
    expect((next as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByRole('button', { name: 'Budget month: This month' })).toBeVisible()

    const now = new Date()
    const prev = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1))
    const prevMonth = prev.toISOString().slice(0, 7)
    const lastDay = new Date(Date.UTC(prev.getUTCFullYear(), prev.getUTCMonth() + 1, 0)).toISOString().slice(0, 10)

    fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
    expect(await screen.findByRole('button', { name: 'Budget month: Last month' })).toBeVisible()
    await waitFor(() => expect(ons).toContain(lastDay))
    expect(lastDay.startsWith(prevMonth)).toBe(true)
    expect(await screen.findByText(/\$77\.00/)).toBeTruthy()
    // The weekly budget is left out of a past month, and the note says so.
    expect(screen.getByText(/1 weekly, annual or paused budget is only shown for the current period/)).toBeTruthy()
    expect((screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement).disabled).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: 'Next month' }))
    await waitFor(() => expect((screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement).disabled).toBe(true))
    expect(await screen.findByRole('button', { name: 'Budget month: This month' })).toBeVisible()
    await expectHealthySmoke()
  })

  it('shows the month totals and where spending outside budgets went (#589)', async () => {
    renderPage(<BudgetsPage />)
    const strip = await screen.findByRole('region', { name: 'July 2026 totals' })
    const figures = within(strip).getByLabelText('July 2026 figures').textContent
    expect(figures).toMatch(/Budgeted.*\$500\.00.*Spent in budgets.*\$120\.00.*Remaining.*\$380\.00.*Not in a budget.*\$83\.50/)
    expect(within(strip).getByText(/All spending in July 2026/).textContent).toContain('$203.50')

    fireEvent.click(within(strip).getByText('Where the spending outside budgets went'))
    const items = within(strip).getAllByRole('listitem')
    expect(items.map((li) => li.textContent)).toEqual([expect.stringContaining('Income'), expect.stringContaining('Uncategorized')])
    expect(within(strip).getByRole('link', { name: 'See Uncategorized transactions' }).getAttribute('href'))
      .toBe('/transactions?spending=1&category_id=null&from=2026-07-01&to=2026-07-31&currency=USD')
    await expectHealthySmoke()
  })

  it('words an overspent month as "Over budget" and asks for the month it shows', async () => {
    const months: (string | null)[] = []
    server.use(
      http.get('*/budgets/summary', ({ request }) => {
        months.push(new URL(request.url).searchParams.get('month'))
        return HttpResponse.json({ data: { ...fx.budgetSummary1, spent_in_budgets: '620', remaining: '-120' } })
      }),
    )
    renderPage(<BudgetsPage />)
    const strip = await screen.findByRole('region', { name: 'July 2026 totals' })
    expect(within(strip).getByLabelText('July 2026 figures').textContent).toMatch(/Over budget.*\$120\.00/)
    expect(months).toEqual([null])
    fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
    const now = new Date()
    const prev = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1)).toISOString().slice(0, 7)
    await waitFor(() => expect(months).toContain(prev))
  })

  it('keeps weekly and annual budgets apart from the month under "Other periods"', async () => {
    server.use(
      http.get('*/budgets', () =>
        HttpResponse.json({ data: [fx.budget1, { ...fx.budget1, id: 2, category_id: 2, period: 'weekly' }], total: 2 }),
      ),
    )
    renderPage(<BudgetsPage />)
    const other = await screen.findByRole('region', { name: 'Other periods' })
    expect(within(other).getByText('Income')).toBeTruthy()
    expect(within(other).queryByText('Groceries')).toBeNull()
    expect(within(other).getByText(/aren’t part of this month’s totals/)).toBeTruthy()
  })

  it('a failed summary hides only the strip and offers a retry', async () => {
    server.use(http.get('*/budgets/summary', () => HttpResponse.json({ error: 'boom', code: 'X' }, { status: 500 })))
    renderPage(<BudgetsPage />)
    expect(await screen.findByText('Couldn’t load the month’s totals.')).toBeTruthy()
    expect(screen.getByText('Groceries')).toBeTruthy()
    expect(screen.queryByRole('region', { name: /totals$/ })).toBeNull()
    server.use(http.get('*/budgets/summary', () => HttpResponse.json({ data: fx.budgetSummary1 })))
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('region', { name: 'July 2026 totals' })).toBeTruthy()
  })

  it('says when the spending in each budget could not be read, and reads it again', async () => {
    let down = true
    server.use(http.get('*/budgets/spend', () => down ? HttpResponse.json({ error: 'boom' }, { status: 500 }) : undefined))
    renderPage(<BudgetsPage />)
    expect(await screen.findByText('Couldn’t load the spending in each budget.')).toBeTruthy()
    expect(screen.getByText('Groceries')).toBeTruthy()
    expect(screen.queryByText(/% used/, { selector: 'li *' })).toBeNull()
    down = false
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText(/% used/, { selector: 'li *' })).toBeTruthy()
    expect(screen.queryByText(/Couldn’t load/)).toBeNull()
  })
})

// #630: card actions name their budget, and the period reads in words.
describe('BudgetsPage budget card', () => {
  beforeEach(() => {
    resetStores()
  })

  it('names edit and delete after the budget and opens the editor', async () => {
    renderPage(<BudgetsPage />)
    const drawer = await openBudget()
    expect(drawer.getByRole('button', { name: 'Delete Groceries budget' })).toBeTruthy()
    fireEvent.click(drawer.getByRole('button', { name: 'Edit Groceries budget' }))
    expect(await screen.findByRole('dialog', { name: 'Edit budget' })).toBeTruthy()
  })

  it('shows a weekly period as an inclusive human range', async () => {
    server.use(
      http.get('*/budgets', () =>
        HttpResponse.json({ data: [{ ...fx.budget1, period: 'weekly' }], total: 1 }),
      ),
      http.get('*/budgets/spend', () =>
        HttpResponse.json({
          data: [{ ...fx.budgetSpend1, period: 'weekly', period_start: '2026-10-26T00:00:00Z', period_end: '2026-11-02T00:00:00Z' }],
        }),
      ),
    )
    renderPage(<BudgetsPage />)
    expect((await openBudget()).getByText('Oct 26 – Nov 1, 2026')).toBeTruthy()
    expect(screen.queryByText(/2026-10-26/)).toBeNull()
  })
})


describe('BudgetsPage shared time', () => {
  beforeEach(() => {
    resetStores()
    vi.useFakeTimers({ toFake: ['Date'], now: new Date(2027, 0, 15, 12) })
  })
  afterEach(() => { vi.useRealTimers() })

  it('shows the month of the shared time’s last day, writes picks to the shared time and keeps arrows', async () => {
    const ons: (string | null)[] = []
    server.use(http.get('*/budgets/spend', ({ request }) => {
      ons.push(new URL(request.url).searchParams.get('on'))
      return HttpResponse.json({ data: [fx.budgetSpend1], total: 1 })
    }))
    keepSharedTime(1, { key: 'custom', from: '2026-10-05', to: '2026-11-20' })
    renderPage(<BudgetsPage />)
    expect(await screen.findByRole('button', { name: 'Budget month: November 2026' })).toBeVisible()
    expect(screen.getByText('Showing November 2026')).toBeVisible()
    await waitFor(() => expect(ons).toContain('2026-11-30'))
    // Opening Budgets does not change the shared choice.
    expect(sharedChoice(1)).toEqual({ key: 'custom', from: '2026-10-05', to: '2026-11-20' })

    // Arrows are always there and step one month at a time.
    expect(screen.getByRole('button', { name: 'Previous month' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Next month' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
    expect(await screen.findByRole('button', { name: 'Budget month: October 2026' })).toBeVisible()
    expect(sharedChoice(1)).toEqual({ key: 'custom', from: '2026-10-01', to: '2026-10-31' })
    await waitFor(() => expect(ons).toContain('2026-10-31'))

    // Picking from the shared list also changes the shared time. 1Y ends in
    // this month, so Budgets shows this month and says which one it shows.
    fireEvent.click(screen.getByRole('button', { name: 'Budget month: October 2026' }))
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Budget month' })).getByRole('button', { name: '1Y' }))
    expect(await screen.findByRole('button', { name: 'Budget month: This month' })).toBeVisible()
    expect(screen.getByText('Showing January 2027')).toBeVisible()
    expect(sharedChoice(1)).toEqual({ key: '1y' })
    expect((screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByRole('button', { name: 'Previous month' })).toBeVisible()

    // Last month is written as Last month, and going back to this month as This month.
    fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
    expect(await screen.findByRole('button', { name: 'Budget month: Last month' })).toBeVisible()
    expect(sharedChoice(1)).toEqual({ key: 'last-month' })
    expect(screen.queryByText(/^Showing /)).toBeNull()
    expect((screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement).disabled).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: 'Next month' }))
    expect(await screen.findByRole('button', { name: 'Budget month: This month' })).toBeVisible()
    expect(sharedChoice(1)).toEqual({ key: 'month' })
    expect((screen.getByRole('button', { name: 'Next month' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('applies a one-visit month link without changing the shared time, and a pick writes it', async () => {
    keepSharedTime(1, { key: '1y' })
    renderPage(<BudgetsPage />, '/budgets?month=2026-10')
    expect(await screen.findByRole('button', { name: 'Budget month: October 2026' })).toBeVisible()
    expect(screen.getByText('Showing October 2026')).toBeVisible()
    expect(sharedChoice(1)).toEqual({ key: '1y' })

    fireEvent.click(screen.getByRole('button', { name: 'Budget month: October 2026' }))
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Budget month' })).getByRole('button', { name: 'Last month' }))
    await waitFor(() => expect(sharedChoice(1)).toEqual({ key: 'last-month' }))
    expect(await screen.findByRole('button', { name: 'Budget month: Last month' })).toBeVisible()
    expect(screen.queryByText(/^Showing /)).toBeNull()
  })
})

describe('BudgetsPage scope switch', () => {
  beforeEach(() => {
    resetStores()
    vi.useFakeTimers({ toFake: ['Date'], now: new Date(2027, 0, 15, 12) })
    useScopeStore.setState({
      active: 'personal', preferred: 'personal', available: ['personal', 'household'], householdId: 10,
      hydrated: true, loading: false, error: null,
    })
    server.use(
      http.patch('*/me/scope', async ({ request }) => {
        const body = (await request.json()) as { scope: string }
        return HttpResponse.json({ data: { active: body.scope, available: ['personal', 'household'], household_id: 10 } })
      }),
    )
  })
  afterEach(() => { vi.useRealTimers() })

  it('closes an open budget drawer and its edit form on switch and does not reopen them on return', async () => {
    const sharedBudget = { ...fx.budget1, id: 2, user_id: null, household_id: 10, amount: '900' }
    const sharedSpend = { ...fx.budgetSpend1, budget_id: 2 }
    server.use(
      http.get('*/budgets', ({ request }) => HttpResponse.json({
        data: [new URL(request.url).searchParams.get('scope') === 'household' ? sharedBudget : fx.budget1], total: 1,
      })),
      http.get('*/budgets/spend', ({ request }) => HttpResponse.json({
        data: [new URL(request.url).searchParams.get('scope') === 'household' ? sharedSpend : fx.budgetSpend1], total: 1,
      })),
    )
    const clickBook = (label: 'Personal' | 'Household') => {
      const group = document.querySelector('[role="group"][aria-label="Book"]')!
      fireEvent.click(within(group as HTMLElement).getByText(label))
    }
    renderPage(<><BudgetsPage /><Location /></>, '/budgets')
    await openBudget()
    expect(screen.getByTestId('location').textContent).toBe('/budgets?budget=1')
    clickBook('Household')
    await waitFor(() => expect(screen.getByTestId('location').textContent).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
    clickBook('Personal')
    await waitFor(() => expect(screen.getByTestId('location').textContent).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets', level: 1 })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()

    const drawer = await openBudget()
    fireEvent.click(drawer.getByRole('button', { name: 'Edit Groceries budget' }))
    expect(await screen.findByRole('dialog', { name: 'Edit budget' })).toBeInTheDocument()
    clickBook('Household')
    await waitFor(() => expect(screen.getByTestId('location').textContent).toBe('/h/budgets'))
    expect(await screen.findByRole('heading', { name: 'Shared budgets' })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
    clickBook('Personal')
    await waitFor(() => expect(screen.getByTestId('location').textContent).toBe('/budgets'))
    expect(await screen.findByRole('heading', { name: 'Budgets', level: 1 })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})
