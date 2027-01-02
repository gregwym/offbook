import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores, signInAs, setHouseholdScope } from '../test/testUtils'
import * as fx from '../test/fixtures'
import { BudgetsPage } from './BudgetsPage'
import { InsightsPage } from './InsightsPage'

// Every test runs on Oct 30, 2026.
beforeEach(() => { vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 9, 30, 12) }) })
afterEach(() => { vi.useRealTimers() })

// A card is the section under its heading.
const card = async (name: string) => (await screen.findByRole('heading', { name })).closest('section') as HTMLElement
const twoPoints = [
  { date: '2026-09-30', total: '2500.00', complete: true },
  { date: '2026-10-29', total: '2600.10', complete: true },
]
const pick = (period: string) => {
  fireEvent.click(screen.getByRole('button', { name: /^Analysis period: / }))
  fireEvent.click(within(screen.getByRole('dialog', { name: 'Analysis period' })).getByRole('button', { name: period }))
}
const json = (data: unknown) => HttpResponse.json({ data })
// read answers a report with what it is asked for.
const read = (path: string, answer: (q: URLSearchParams) => unknown) =>
  http.get(`*/dashboard/${path}`, ({ request }) => json(answer(new URL(request.url).searchParams)))
const flow = (from: string, to: string, inflow: string, outflow: string, net: string) => ({ from, to, inflow, outflow, net, complete: true })
const open = async (details: string) => {
  fireEvent.click(await screen.findByRole('button', { name: details }))
  return screen.findByRole('dialog')
}

describe('InsightsPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('rounds how much of a goal is saved', async () => {
    server.use(http.get('*/savings-goals', () => HttpResponse.json({ data: [{ ...fx.goal1, progress_pct: 0.58 }], total: 1 })))
    renderPage(<InsightsPage />)
    expect(within(await card('Goals')).getByText('58%')).toBeInTheDocument()
  })

  it('keeps a month visible when all shared spending lacks a historical rate', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/dashboard/summary', () => HttpResponse.json({
        data: { ...fx.dashboardSummary, net_worth_currency: 'JPY' },
      })),
      http.get('*/dashboard/cash-flow', () => HttpResponse.json({
        data: [{ from: '2026-10-30', to: '2026-10-31', inflow: '0', outflow: '0', net: '0', complete: false }],
      })),
      http.get('*/dashboard/spend-by-category', () => HttpResponse.json({
        data: [{ category_id: 1, name: 'Travel food', amount: '0', complete: false }],
      })),
    )
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    expect(await within(band).findByText(/transactions without an exchange rate/i)).toBeVisible()
    expect(band).toHaveTextContent('Travel food')
    expect(band).toHaveTextContent('¥0')
    expect(band).not.toHaveTextContent('No spending in these days')
  })

  it('labels household changes and merchant amounts in yen and marks unpriced reports', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/dashboard/summary', () => HttpResponse.json({
        data: { ...fx.dashboardSummary, net_worth_currency: 'JPY' },
      })),
      http.get('*/dashboard/spend-by-category', () => HttpResponse.json({
        data: [{ category_id: 1, name: 'Travel food', amount: '2800', complete: false }],
      })),
      http.get('*/dashboard/top-merchants', () => HttpResponse.json({
        data: [{ merchant: 'Travel market', amount: '2800', count: 3, complete: false }],
      })),
    )
    renderPage(<InsightsPage />)
    const spending = await card('Spending')
    for (const [view, name] of [['Trend', 'Travel food'], ['Merchants', 'Travel market']]) {
      fireEvent.click(within(spending).getByRole('button', { name: view }))
      const row = (await within(spending).findByText(name)).closest('li')
      expect(row).toHaveTextContent('¥2,800')
      expect(row).not.toHaveTextContent('%')
      expect(spending).toHaveTextContent(/without an exchange rate/i)
    }
  })

  it('renders the 5 personal-scope bands without a stuck loading state or error banner', async () => {
    renderPage(<InsightsPage />)
    await expectHealthySmoke()
  })

  it('waits for recurring charges before the first cards, then fills them in (#814, #1294)', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(
      http.get('*/dashboard/recurring', async () => {
        await gate
        return HttpResponse.json({ data: fx.recurring, total: fx.recurring.length })
      }),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByText('Loading…')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Recurring charges' })).toBeNull()
    release()
    const recurring = await card('Recurring charges')
    expect(await within(recurring).findByText('Netflix')).toBeInTheDocument()
    expect(within(recurring).queryByRole('status')).not.toBeInTheDocument()
  })
})

// #617: the net-worth card is about balance; income and spending have their own card.
describe('InsightsPage net-worth card', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows no income/spending line on the personal net-worth card', async () => {
    renderPage(<InsightsPage />)
    const band = await card('Net worth')
    expect(within(band).queryByText(/income/i)).toBeNull()
    expect(within(band).queryByText(/spending/i)).toBeNull()
  })

  it('shows no income/spending line on the household net-worth card', async () => {
    setHouseholdScope(1)
    renderPage(<InsightsPage />)
    const band = await card('Net worth')
    expect(within(band).queryByText(/income/i)).toBeNull()
    expect(within(band).queryByText(/spending/i)).toBeNull()
  })

  it('shows the spending period as an inclusive range', async () => {
    renderPage(<InsightsPage />)
    expect(await card('Spending')).toHaveTextContent('Oct 1 – Oct 30, 2026')
  })
})

// #618: a single known day reads as where history starts, not a line. The last
// point is always the headline, so one point means a period that is over.
describe('InsightsPage net-worth history start', () => {
  beforeEach(() => {
    resetStores()
  })

  it('names the first day instead of drawing a one-point line', async () => {
    server.use(http.get('*/dashboard/net-worth', () => json([{ date: '2026-09-30', total: '2600.10', complete: true }])))
    renderPage(<InsightsPage />, '/?period=last-month')
    const net = await card('Net worth')
    await waitFor(() => expect(net).toHaveTextContent('History starts Sep 30.'))
  })

  it('says where history starts when the period has none', async () => {
    server.use(http.get('*/dashboard/net-worth', () => json([])))
    renderPage(<InsightsPage />, '/?period=last-month')
    const net = await card('Net worth')
    await waitFor(() => expect(net).toHaveTextContent('No net worth in these days. History starts Jan 15, 2024.'))
    expect(net).not.toHaveTextContent('$')
  })
})

describe('InsightsPage net-worth change', () => {
  beforeEach(() => {
    resetStores()
  })

  it('subtracts the displayed endpoints when two accounts bring in 300 across several items', async () => {
    server.use(
      read('net-worth', () => [
        { date: '2026-08-31', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
        {
          date: '2026-09-30', total: '1100', complete: true,
          by_kind: [{ kind: 'fiat', value: '850', complete: true }, { kind: 'fund', value: '250', complete: true }],
          joined: [
            { account_id: 5, name: 'Brokerage', date: '2026-09-16', kind: 'fund', value: '200' },
            { account_id: 5, name: 'Brokerage', date: '2026-09-16', kind: 'fiat', value: '40' },
            { account_id: 6, name: 'Savings', date: '2026-09-20', kind: 'fiat', value: '60' },
          ],
        },
      ]),
    )
    renderPage(<InsightsPage />, '/?period=last-month')
    const net = await card('Net worth')
    expect(await within(net).findByText(/History is incomplete/)).toHaveTextContent("This change may include balances added when an account's history began.")
    expect(net).toHaveTextContent('+$100.00')
    expect(net).toHaveTextContent('+10.0%')
    expect(net).not.toHaveTextContent('−$200.00')
    expect(net).not.toHaveTextContent(/Not counting|not counted/i)

    const details = await open('Net worth details')
    expect(within(details).getByText(/History is incomplete/)).toBeInTheDocument()
    const byClass = within(details).getByRole('table', { name: 'By asset class' })
    expect(within(byClass).getByRole('row', { name: /^Cash/ })).toHaveTextContent('−$150.00')
    expect(within(byClass).getByRole('row', { name: /^Funds/ })).toHaveTextContent('+$250.00')
    const periods = within(details).getByRole('table', { name: 'Day by day' })
    expect(within(periods).getByRole('row', { name: /Sep 30/ })).toHaveTextContent('+$100.00')
    const joined = within(details).getByRole('table', { name: /history starts in these days/i })
    expect(within(joined).getByRole('row', { name: /^Brokerage/ })).toHaveTextContent('BrokerageSep 16$240.00')
    expect(within(joined).getByRole('row', { name: /^Savings/ })).toHaveTextContent('SavingsSep 20$60.00')
    expect(details).not.toHaveTextContent(/Not counting|not counted/i)
  })

  it.each([
    ['zero opening gain', '0', '500', '+$500.00', null],
    ['zero opening loss', '0', '-500', '−$500.00', null],
    ['gain', '1000', '1100', '+$100.00', '+10.0%'],
    ['loss', '1000', '900', '−$100.00', '−10.0%'],
    ['negative opening gain', '-1000', '-500', '+$500.00', '+50.0%'],
    ['negative opening loss', '-1000', '-1500', '−$500.00', '−50.0%'],
    ['negative opening larger loss', '-100', '-220', '−$120.00', '−120.0%'],
    ['negative opening smaller loss', '-100', '-40', '+$60.00', '+60.0%'],
    ['negative opening turns positive', '-100', '50', '+$150.00', '+150.0%'],
    ['positive opening turns negative', '100', '-20', '−$120.00', '−120.0%'],
  ])('%s keeps each true sign and hides the percentage only from a zero opening', async (_, from, to, change, pct) => {
    const kinds = (value: string) => [{ kind: 'fiat', value, complete: true }]
    server.use(
      read('net-worth', () => [
        { date: '2026-08-31', total: from, complete: true, by_kind: kinds(from) },
        { date: '2026-09-30', total: to, complete: true, by_kind: kinds(to) },
      ]),
    )
    renderPage(<InsightsPage />, '/?period=last-month')
    const net = await card('Net worth')
    expect(await within(net).findByText(/since/)).toBeInTheDocument()
    expect(net).toHaveTextContent(change)
    if (pct) expect(net).toHaveTextContent(pct)
    else expect(net).not.toHaveTextContent('%')
    expect(net).not.toHaveTextContent(/History is incomplete/)
  })

  it('points the percentage arrow and colour the same way as the amount when the opening is negative', async () => {
    const kinds = (value: string) => [{ kind: 'fiat', value, complete: true }]
    const show = async (from: string, to: string) => {
      server.use(
        read('net-worth', () => [
          { date: '2026-08-31', total: from, complete: true, by_kind: kinds(from) },
          { date: '2026-09-30', total: to, complete: true, by_kind: kinds(to) },
        ]),
      )
      renderPage(<InsightsPage />, '/?period=last-month')
      return card('Net worth')
    }
    const loss = await show('-100', '-220')
    expect(await within(loss).findByText('−120.0%')).toBeInTheDocument()
    expect(loss.querySelector('.badge-loss')).toHaveTextContent('−120.0%')
    expect(loss.querySelector('.badge-loss svg')).toHaveClass('lucide-trending-down')
    expect(loss.querySelector('.badge-gain')).not.toBeInTheDocument()
    cleanup()

    const gain = await show('-100', '-40')
    expect(await within(gain).findByText('+60.0%')).toBeInTheDocument()
    expect(gain.querySelector('.badge-gain')).toHaveTextContent('+60.0%')
    expect(gain.querySelector('.badge-gain svg')).toHaveClass('lucide-trending-up')
    expect(gain.querySelector('.badge-loss')).not.toBeInTheDocument()
    fireEvent.click(await screen.findByRole('button', { name: 'Net worth details' }))
    const details = await screen.findByRole('dialog')
    expect(details.querySelector('.badge-gain')).toHaveTextContent('+60.0%')
  })

  it('keeps hiding the change when an endpoint is partial, but still flags incomplete history', async () => {
    server.use(
      read('net-worth', () => [
        { date: '2026-08-31', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
        {
          date: '2026-09-30', total: '1100', complete: false, by_kind: [{ kind: 'fiat', value: '1100', complete: false }],
          joined: [{ account_id: 5, name: 'Brokerage', date: '2026-09-16', kind: 'fiat', value: '100' }],
        },
      ]),
    )
    renderPage(<InsightsPage />, '/?period=last-month')
    const net = await card('Net worth')
    await waitFor(() => expect(net).toHaveTextContent('$1,100.00'))
    expect(await within(net).findByText(/History is incomplete/)).toHaveTextContent("This change may include balances added when an account's history began.")
    expect(net).not.toHaveTextContent('since')
    expect(net).not.toHaveTextContent('+$100.00')
    expect(net).not.toHaveTextContent('%')

    const details = await open('Net worth details')
    const headerNotice = within(details).getByText(/History is incomplete/)
    expect(headerNotice).toHaveTextContent("This change may include balances added when an account's history began.")
    const headerChange = headerNotice.closest('p') as HTMLElement
    expect(headerChange).not.toHaveTextContent('since')
    expect(headerChange).not.toHaveTextContent('+$100.00')
    expect(headerChange).not.toHaveTextContent('%')
    const joined = within(details).getByRole('table', { name: /history starts in these days/i })
    expect(within(joined).getByRole('row', { name: /^Brokerage/ })).toHaveTextContent('BrokerageSep 16$100.00')
  })

  it('computes the visible household change without naming accounts', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/dashboard/net-worth', () => json([
        { date: '2026-08-31', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
        {
          date: '2026-09-30', total: '1300', complete: true,
          by_kind: [{ kind: 'fiat', value: '1000', complete: true }, { kind: 'equity', value: '300', complete: true }],
          joined: [{ value: '300' }],
        },
      ])),
      http.get('*/dashboard/summary', () => json({ ...fx.dashboardSummary, net_worth: '1300' })),
      http.get('*/dashboard/allocation', () => json([{ kind: 'fiat', value: '1000', complete: true }, { kind: 'equity', value: '300', complete: true }])),
    )
    renderPage(<InsightsPage />, '/?period=last-month')
    const net = await card('Net worth')
    expect(await within(net).findByText(/History is incomplete/)).toBeInTheDocument()
    expect(net).toHaveTextContent('+$300.00')
    expect(net).toHaveTextContent('+30.0%')
    expect(net).not.toHaveTextContent(/Brokerage|Savings/)

    const details = await open('Net worth details')
    expect(within(details).getByText(/History is incomplete/)).toBeInTheDocument()
    const byClass = within(details).getByRole('table', { name: 'By asset class' })
    expect(within(byClass).getByRole('row', { name: /^Cash/ })).toHaveTextContent('$0.00')
    expect(within(byClass).getByRole('row', { name: /^Stocks/ })).toHaveTextContent('+$300.00')
    const joined = within(details).getByRole('table', { name: /history starts in these days/i })
    expect(within(joined).getByRole('row', { name: /^Shared accounts/ })).toHaveTextContent('Shared accounts$300.00')
    expect(joined).not.toHaveTextContent(/Brokerage|Savings|Sep 16|Aug/)
  })

  it('drops the warning when another range does not cross the start', async () => {
    const sept = [
      { date: '2026-08-31', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
      {
        date: '2026-09-30', total: '1100', complete: true, by_kind: [{ kind: 'fiat', value: '1100', complete: true }],
        joined: [{ account_id: 6, name: 'Savings', date: '2026-09-20', kind: 'fiat', value: '100' }],
      },
    ]
    const oct = [
      { date: '2026-09-30', total: '1100', complete: true, by_kind: [{ kind: 'fiat', value: '1100', complete: true }] },
      { date: '2026-10-29', total: '1200', complete: true, by_kind: [{ kind: 'fiat', value: '1200', complete: true }] },
    ]
    server.use(
      read('net-worth', (q) => (q.get('from') === '2026-09-01' ? sept : oct)),
      http.get('*/dashboard/summary', () => json({ ...fx.dashboardSummary, net_worth: '1300' })),
      http.get('*/dashboard/allocation', () => json([{ kind: 'fiat', value: '1300', complete: true }])),
    )
    renderPage(<InsightsPage />, '/?period=last-month')
    const net = await card('Net worth')
    expect(await within(net).findByText(/History is incomplete/)).toBeInTheDocument()
    expect(net).toHaveTextContent('+$100.00')
    pick('This month')
    await waitFor(() => expect(within(net).queryByText(/History is incomplete/)).toBeNull())
    expect(net).toHaveTextContent('+$200.00')
    expect(net).toHaveTextContent('+18.2%')
    expect(net).not.toHaveTextContent(/Not counting|not counted/i)
    const details = await open('Net worth details')
    expect(within(details).queryByRole('table', { name: /history starts in these days/i })).toBeNull()
  })

  it('recomputes after history is backfilled and flags a different range crossing a start', async () => {
    let refreshed = false
    const before = [
      { date: '2026-08-31', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
      {
        date: '2026-09-30', total: '1100', complete: true,
        by_kind: [{ kind: 'fiat', value: '800', complete: true }, { kind: 'equity', value: '300', complete: true }],
        joined: [{ account_id: 5, name: 'Brokerage', date: '2026-09-16', kind: 'equity', value: '300' }],
      },
    ]
    const backfilled = [
      {
        date: '2026-08-31', total: '1300', complete: true,
        by_kind: [{ kind: 'fiat', value: '1000', complete: true }, { kind: 'equity', value: '300', complete: true }],
      },
      {
        date: '2026-09-30', total: '1100', complete: true,
        by_kind: [{ kind: 'fiat', value: '800', complete: true }, { kind: 'equity', value: '300', complete: true }],
      },
    ]
    const earlier = [
      {
        date: '2026-07-30', total: '1200', complete: true,
        by_kind: [{ kind: 'fiat', value: '1000', complete: true }, { kind: 'equity', value: '200', complete: true }],
      },
      {
        date: '2026-09-30', total: '1100', complete: true,
        by_kind: [{ kind: 'fiat', value: '850', complete: true }, { kind: 'equity', value: '250', complete: true }],
        joined: [{ account_id: 7, name: 'Savings', date: '2026-08-10', kind: 'fiat', value: '50' }],
      },
    ]
    server.use(
      read('net-worth', (q) => (q.get('from') === '2026-07-30' ? earlier : refreshed ? backfilled : before)),
      http.get('*/dashboard/summary', () => json({ ...fx.dashboardSummary, net_worth: '1100' })),
      http.get('*/dashboard/allocation', () => json([{ kind: 'fiat', value: '850', complete: true }, { kind: 'equity', value: '250', complete: true }])),
      http.post('*/prices/refresh', () => {
        refreshed = true
        return HttpResponse.json({ data: { refreshed: 0, historical: 1, history_incomplete: false, skipped: [] } })
      }),
    )
    renderPage(<InsightsPage />, '/?period=last-month')
    const net = await card('Net worth')
    expect(await within(net).findByText(/History is incomplete/)).toBeInTheDocument()
    expect(net).toHaveTextContent('+$100.00')
    expect(net).toHaveTextContent('+10.0%')

    fireEvent.click(await screen.findByRole('button', { name: 'Refresh prices' }))
    await waitFor(() => expect(net).toHaveTextContent('−$200.00'))
    expect(within(net).queryByText(/History is incomplete/)).toBeNull()
    expect(net).toHaveTextContent('$1,100.00')
    expect(net).toHaveTextContent('−15.4%')
    const after = await open('Net worth details')
    const byClassAfter = within(after).getByRole('table', { name: 'By asset class' })
    expect(within(byClassAfter).getByRole('row', { name: /^Cash/ })).toHaveTextContent('−$200.00')
    expect(within(byClassAfter).getByRole('row', { name: /^Stocks/ })).toHaveTextContent('$0.00')
    expect(within(after).queryByRole('table', { name: /history starts in these days/i })).toBeNull()
    fireEvent.click(within(after).getByRole('button', { name: 'Close' }))

    pick('3M')
    expect(await within(net).findByText(/History is incomplete/)).toBeInTheDocument()
    expect(net).toHaveTextContent('−$100.00')
    expect(net).toHaveTextContent('−8.3%')
    const details = await open('Net worth details')
    const joined = within(details).getByRole('table', { name: /history starts in these days/i })
    expect(within(joined).getByRole('row', { name: /^Savings/ })).toHaveTextContent('SavingsAug 10$50.00')
  })
})

describe('InsightsPage first run', () => {
  beforeEach(() => {
    resetStores()
  })

  // #520: a brand-new user sees one call to action, not price controls for
  // assets they don't have yet.
  it('shows only the add-account call to action when there are no accounts', async () => {
    server.use(http.get('/api/v1/accounts', () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<InsightsPage />)
    expect(await screen.findByRole('heading', { name: 'Add your first account' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /refresh prices/i })).toBeNull()
  })
})

// One choice of days for net worth, cash flow and spending.
describe('InsightsPage time period', () => {
  beforeEach(() => {
    resetStores()
  })

  // A short period is read finely and a long one coarsely, always from real
  // points.
  it.each([
    ['This month', '2026-10-01 2026-10-31 day', 'Daily'],
    ['Last month', '2026-09-01 2026-10-01 day', 'Daily'],
    ['3M', '2026-07-30 2026-10-31 day', 'Daily'],
    ['6M', '2026-04-26 2026-10-31 week', 'Weekly'],
    ['1Y', '2025-11-01 2026-10-31 month', 'Monthly'],
    ['3Y', '2024-01-01 2026-10-31 quarter', 'Quarterly'],
    ['All time', '2024-01-15 2026-10-31 quarter', 'Quarterly'],
  ])('%s asks every card for the same days in fitting steps', async (choice, asked, step) => {
    const requests: Record<string, string[]> = {}
    const note = (path: string, rows: unknown) => read(path, (q) => {
      (requests[path] ??= []).push([q.get('from'), q.get('to'), q.get('interval')].filter(Boolean).join(' '))
      return rows
    })
    const [from, to] = asked.split(' ')
    server.use(
      note('net-worth', [...twoPoints]),
      note('cash-flow', [flow(from, to, '10', '4', '6')]),
      note('spend-by-category', fx.spendByCategory),
      note('top-merchants', fx.topMerchants),
    )
    renderPage(<InsightsPage />)
    await screen.findByRole('button', { name: /^Analysis period: / })
    if (choice !== 'This month') pick(choice)
    const net = await card('Net worth')
    expect(await within(net).findByText(step)).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('region', { name: 'Spending' })).toHaveAttribute('aria-busy', 'false'))
    expect(requests['net-worth']).toContain(asked)
    expect(requests['cash-flow']).toContain(asked)
    expect(requests['spend-by-category']).toContain(`${from} ${to}`)
    expect(requests['top-merchants']).toContain(`${from} ${to}`)
    expect(screen.getByRole('button', { name: `Analysis period: ${choice}` })).toBeInTheDocument()
  })

  it('shows every card for a past month: its closing net worth, its totals and what changed', async () => {
    const past = (q: URLSearchParams) => q.get('from') === '2026-09-01'
    server.use(
      read('net-worth', (q) => (past(q) ? [{ date: '2026-08-31', total: '2000', complete: true }, { date: '2026-09-30', total: '2500', complete: true }] : twoPoints)),
      read('cash-flow', (q) => [past(q) ? flow('2026-09-08', '2026-09-09', '2400.10', '2610.55', '-210.45') : flow('2026-10-05', '2026-10-06', '5000', '2000', '3000')]),
      read('spend-by-category', (q) => (past(q)
        ? [{ category_id: 7, name: 'Travel', amount: '2210.55', complete: true }, { category_id: 1, name: 'Groceries', amount: '400', complete: true }]
        : [{ category_id: 1, name: 'Groceries', amount: '500', complete: true }])),
      read('top-merchants', (q) => (past(q) ? [{ merchant: 'Air Canada', amount: '2210.55', count: 1, complete: true }] : fx.topMerchants)),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByLabelText('Oct 1 – Oct 30, 2026 totals')).toHaveTextContent('net+$3,000.00')
    pick('Last month')
    const totals = await screen.findByLabelText('Sep 1 – Sep 30, 2026 totals')
    expect(totals).toHaveTextContent('Income$2,400.10−$2,599.90')
    expect(totals).toHaveTextContent('Spending$2,610.55+$610.55')
    expect(totals).toHaveTextContent('net−$210.45')
    expect(totals).toHaveTextContent('Change from Aug 1 – Aug 31, 2026')

    const net = await card('Net worth')
    expect(net).toHaveTextContent('on Sep 30')
    expect(net).toHaveTextContent('$2,500.00')
    expect(net).toHaveTextContent('+$500.00since Aug 31')

    const spending = within(await card('Spending'))
    const days = 'from=2026-09-01&to=2026-09-30'
    expect(spending.getByRole('link', { name: 'Travel transactions' })).toHaveAttribute('href', `/transactions?spending=1&category_id=7&${days}&currency=USD`)
    fireEvent.click(spending.getByRole('button', { name: 'Merchants' }))
    expect(spending.getByRole('link', { name: 'Air Canada transactions' })).toHaveAttribute('href', `/transactions?spending=1&merchant=Air+Canada&${days}&currency=USD`)
    fireEvent.click(spending.getByRole('button', { name: 'Trend' }))
    const changes = within(spending.getByRole('list', { name: 'Change from Aug 1 – Aug 31, 2026' })).getAllByRole('listitem')
    expect(changes.map((li) => li.textContent)).toEqual(['Travel$2,210.55+$2,210.55 new', 'Groceries$400.00−$100.00 ▼ 20%'])
    fireEvent.click(spending.getByRole('button', { name: 'Categories' }))

    expect(await card('Spending')).toHaveTextContent('Total spent$2,610.55')
    expect(spending.getByRole('link', { name: 'Spending report' })).toHaveAttribute('href', '/reports?period=last-month&tab=spending&group_by=category')
  })

  it('names the days on screen until the figures of the next ones arrive', async () => {
    let arrive = () => {}
    const waiting = new Promise<void>((resolve) => { arrive = resolve })
    server.use(http.get('*/dashboard/cash-flow', async ({ request }) => {
      const q = new URL(request.url).searchParams
      // September is also what October is compared with, in one step.
      if (q.get('from') === '2026-09-01' && q.get('interval') === 'day') await waiting
      return json([flow('2026-10-05', '2026-10-06', '5', '2', '3')])
    }))
    renderPage(<InsightsPage />)
    await screen.findByLabelText('Oct 1 – Oct 30, 2026 totals')
    const header = screen.getByRole('heading', { name: 'Insights' }).closest('header')
    pick('Last month')
    expect(header).toHaveTextContent('Oct 1 – Oct 30, 2026')
    arrive()
    await waitFor(() => expect(header).toHaveTextContent('Sep 1 – Sep 30, 2026'))
  })

  it('compares nothing when the history starts inside the days before', async () => {
    server.use(
      http.get('*/dashboard/summary', () => json({ ...fx.dashboardSummary, history_from: '2026-09-10', flows_from: '2026-09-10' })),
      http.get('*/dashboard/cash-flow', () => json([flow('2026-10-05', '2026-10-06', '0', '120', '-120')])),
    )
    renderPage(<InsightsPage />)
    const totals = await screen.findByLabelText('Oct 1 – Oct 30, 2026 totals')
    expect(totals).not.toHaveTextContent('Change from')
    const spending = await card('Spending')
    fireEvent.click(within(spending).getByRole('button', { name: 'Trend' }))
    expect(spending).toHaveTextContent('No history to compare with for Sep 1 – Sep 30, 2026.')
    pick('All time')
    expect(await within(spending).findByText(/All time has no earlier days/)).toBeInTheDocument()
  })

  it('takes custom days, keeps them in the address, and refuses days to come', async () => {
    renderPage(<InsightsPage />, '/?period=6m')
    await screen.findByRole('button', { name: /^Analysis period: / })
    pick('Custom')
    const dialog = within(await screen.findByRole('dialog', { name: 'Custom period' }))
    expect(dialog.getByLabelText('From')).toHaveValue('2026-04-26')
    fireEvent.change(dialog.getByLabelText('To'), { target: { value: '2026-11-02' } })
    expect(dialog.getByRole('alert')).toHaveTextContent('still to come')
    expect(dialog.getByRole('button', { name: 'Apply' })).toBeDisabled()
    fireEvent.change(dialog.getByLabelText('From'), { target: { value: '2026-10-05' } })
    fireEvent.change(dialog.getByLabelText('To'), { target: { value: '2026-10-14' } })
    fireEvent.click(dialog.getByRole('button', { name: 'Apply' }))
    expect(await within(await card('Spending')).findByText('Oct 5 – Oct 14, 2026')).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('reads a point without leaving the page and opens the details on it', async () => {
    const kinds = (cash: string) => [{ kind: 'fiat', value: cash, complete: true }]
    server.use(
      http.get('*/dashboard/net-worth', () => json([
        { date: '2026-08-31', total: '1000', complete: true, by_kind: kinds('1000') },
        { date: '2026-09-30', total: '1200', complete: true, by_kind: kinds('1200') },
        { date: '2026-10-30', total: '1490', complete: true, by_kind: kinds('1490') },
      ])),
      http.get('*/dashboard/summary', () => json({ ...fx.dashboardSummary, net_worth: '1500' })),
      http.get('*/dashboard/allocation', () => json(kinds('1500'))),
    )
    renderPage(<InsightsPage />, '/?period=1y')
    const net = await card('Net worth')
    const chart = await within(net).findByRole('slider', { name: 'Net worth' })
    // The line ends on the headline.
    expect(chart).toHaveAttribute('aria-valuetext', 'Oct 30, 2026: $1,500.00')
    fireEvent.keyDown(chart, { key: 'ArrowLeft' })
    expect(chart).toHaveAttribute('aria-valuetext', 'September 2026: $1,200.00')
    expect(net).toHaveTextContent('$1,200.00')
    expect(screen.queryByRole('dialog')).toBeNull()

    const details = await open('Net worth details')
    expect(within(details).getByRole('table', { name: 'By asset class' })).toHaveTextContent('+$200.00')
    const link = within(details).getByRole('link', { name: 'View Investments' })
    expect(link).toHaveAttribute('href', '/investments?period=custom&from=2025-11-01&to=2026-10-30&pin=2026-09-30&interval=month')
    // Escape lets the point go first, and closes the drawer after that.
    fireEvent.keyDown(within(details).getByRole('slider'), { key: 'Escape' })
    expect(within(details).getByRole('table', { name: 'By asset class' })).toHaveTextContent('+$500.00')
  })

  it('shows the change between the displayed values and flags accounts that joined mid-period', async () => {
    const kinds = (cash: string, fund: string) => [{ kind: 'fiat', value: cash, complete: true }, { kind: 'fund', value: fund, complete: true }]
    server.use(
      http.get('*/dashboard/net-worth', () => json([
        { date: '2026-08-31', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
        {
          date: '2026-09-30', total: '6100', complete: true, by_kind: kinds('1050', '5050'),
          joined: [
            { account_id: 5, name: 'Brokerage', date: '2026-09-16', kind: 'fund', value: '5000' },
            { account_id: 5, name: 'Brokerage', date: '2026-09-16', kind: 'fiat', value: '30' },
          ],
        },
        { date: '2026-10-30', total: '6150', complete: true, by_kind: kinds('1050', '5100'), joined: [{ value: '20' }] },
      ])),
      http.get('*/dashboard/summary', () => json({ ...fx.dashboardSummary, net_worth: '6150' })),
      http.get('*/dashboard/allocation', () => json(kinds('1050', '5100'))),
    )
    renderPage(<InsightsPage />, '/?period=1y')
    const net = await card('Net worth')
    expect(await within(net).findByText(/History is incomplete/)).toHaveTextContent("This change may include balances added when an account's history began.")
    expect(net).toHaveTextContent('+$5,150.00')
    expect(net).toHaveTextContent('+515.0%')
    expect(net).not.toHaveTextContent(/Not counting|not counted/i)

    const details = await open('Net worth details')
    expect(within(details).getByText(/History is incomplete/)).toBeInTheDocument()
    const byClass = within(details).getByRole('table', { name: 'By asset class' })
    expect(within(byClass).getByRole('row', { name: /^Cash/ })).toHaveTextContent('+$50.00')
    expect(within(byClass).getByRole('row', { name: /^Funds/ })).toHaveTextContent('+$5,100.00')
    const periods = within(details).getByRole('table', { name: 'Month by month' })
    expect(within(periods).getByRole('row', { name: /^September 2026/ })).toHaveTextContent('+$5,100.00')
    expect(within(periods).getByRole('row', { name: /Oct 30/ })).toHaveTextContent('+$50.00')
    const joined = within(details).getByRole('table', { name: /history starts in these days/i })
    expect(within(joined).getByRole('row', { name: /^Brokerage/ })).toHaveTextContent('BrokerageSep 16$5,030.00')
    expect(within(joined).getByRole('row', { name: /^Shared accounts/ })).toHaveTextContent('Shared accounts$20.00')
    expect(details).not.toHaveTextContent(/Not counting|not counted/i)
  })

  it('subtracts complete endpoints when a joined holding never had a price, keeping the no-price note', async () => {
    const kinds = (cash: string) => [{ kind: 'fiat', value: cash, percentage: 100, complete: true }]
    server.use(
      http.get('*/dashboard/net-worth', () => json([
        { date: '2026-08-31', total: '1000', complete: true, by_kind: kinds('1000') },
        { date: '2026-09-30', total: '1900', complete: true, by_kind: kinds('1900'), joined: [{ account_id: 5, name: 'Brokerage', date: '2026-09-16', kind: 'equity' }] },
      ])),
      http.get('*/dashboard/summary', () => json({ ...fx.dashboardSummary, net_worth: '1900' })),
      http.get('*/dashboard/allocation', () => json(kinds('1900'))),
    )
    renderPage(<InsightsPage />, '/?period=1y')
    const net = await card('Net worth')
    expect(await within(net).findByText(/History is incomplete/)).toBeInTheDocument()
    expect(net).toHaveTextContent('+$900.00')
    expect(net).toHaveTextContent('+90.0%')
    expect(net).not.toHaveTextContent(/Change unknown|Not counting|not counted/i)
    const joined = within(await open('Net worth details')).getByRole('table', { name: /history starts in these days/i })
    expect(within(joined).getByRole('row', { name: /^Brokerage/ })).toHaveTextContent('BrokerageSep 16No price')
  })

  it('opens on the day in the address once the points arrive', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    const kind = (value: string) => [{ kind: 'fiat', value, percentage: 100, complete: true }]
    server.use(http.get('*/dashboard/net-worth', async () => {
      await gate
      return json([
        { date: '2026-08-31', total: '1000.00', complete: true, by_kind: kind('1000.00') },
        { date: '2026-09-15', total: '1200.00', complete: true, by_kind: kind('1200.00') },
        { date: '2026-09-30', total: '1500.00', complete: true, by_kind: kind('1500.00') },
      ])
    }))
    renderPage(<InsightsPage />, '/insights?period=last-month&detail=net-worth&day=2026-09-15')
    const details = await screen.findByRole('dialog')
    expect(within(details).queryByRole('slider')).toBeNull()
    release()
    expect(await within(details).findByRole('slider')).toHaveAttribute('aria-valuetext', 'Sep 15, 2026: $1,200.00')
    expect(within(details).getByRole('table', { name: 'By asset class' })).toHaveTextContent('+$200.00')
  })

  it('says which cards could not be read instead of calling them empty, and reads them again', async () => {
    const boom = () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
    let fail = true
    const failing = (path: string) => http.get(`*/${path}`, () => (fail ? boom() : undefined))
    server.use(...['dashboard/recurring', 'dashboard/net-worth', 'dashboard/cash-flow', 'dashboard/spend-by-category', 'budgets/spend'].map(failing))
    renderPage(<InsightsPage />)
    await waitFor(() => expect(screen.getAllByRole('alert')).toHaveLength(5))
    expect(screen.queryByText(/No recurring charges|No active budgets|No spending in these days|No income or spending|No trend data/)).toBeNull()
    expect(within(await card('Spending')).getByRole('alert')).toHaveTextContent('Couldn’t load spending for Oct 1 – Oct 30, 2026.')
    const recurring = within(await card('Recurring charges')).getByRole('alert')
    expect(recurring).toHaveTextContent('Couldn’t load recurring charges.')

    fail = false
    fireEvent.click(within(recurring).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  })

  it('keeps the last days on screen until the new ones are here', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(http.get('*/dashboard/spend-by-category', async ({ request }) => {
      if (new URL(request.url).searchParams.get('from') !== '2026-09-01') return json(fx.spendByCategory)
      await gate
      return json([{ category_id: 7, name: 'Travel', amount: '410.25', complete: true }])
    }))
    renderPage(<InsightsPage />, '/?period=1y')
    const spending = await card('Spending')
    await within(spending).findByText('Groceries')
    pick('Last month')
    expect(spending).toHaveAttribute('aria-busy', 'true')
    expect(spending).toHaveTextContent('Nov 1, 2025 – Oct 30, 2026')
    release()
    expect(await within(spending).findByText('Travel')).toBeInTheDocument()
    expect(spending).toHaveAttribute('aria-busy', 'false')
    expect(spending).toHaveTextContent('Sep 1 – Sep 30, 2026')
  })

  it('moves the household book the same way, with no links into a member’s rows', async () => {
    setHouseholdScope(1)
    server.use(read('spend-by-category', (q) => [{ category_id: 2, name: 'Dining', amount: q.get('from') === '2026-09-01' ? '310.40' : '55.00', complete: true }]))
    renderPage(<InsightsPage />)
    await screen.findByLabelText('Oct 1 – Oct 30, 2026 totals')
    pick('Last month')
    await screen.findByLabelText('Sep 1 – Sep 30, 2026 totals')
    expect(await card('Spending')).toHaveTextContent('Dining$310.40')
    expect(within(await card('Spending')).queryByRole('link', { name: /transactions$/ })).toBeNull()
    // Household still has no links into member rows; only the Reports entry.
    const cash = within(await card('Cash flow'))
    expect(cash.getAllByRole('link')).toHaveLength(1)
    expect(cash.getByRole('link', { name: 'Cash flow report' })).toHaveAttribute(
      'href', '/h/reports?period=last-month&tab=cash-flow&group_by=category',
    )
  })
})

describe('InsightsPage net-worth asset-class drill-in', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows start vs latest value per asset class when by_kind is present', async () => {
    server.use(
      http.get('*/dashboard/net-worth', () =>
        HttpResponse.json({
          data: [
            { date: '2026-03-31', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
            {
              date: '2026-05-31',
              total: '1650',
              complete: true,
              by_kind: [
                { kind: 'equity', value: '150', complete: true },
                { kind: 'fiat', value: '1500', complete: false },
              ],
            },
          ],
          total: 2,
        }),
      ),
    )
    renderPage(<InsightsPage />, '/?period=last-month')
    await open('Net worth details')
    const row = screen.getByRole('rowheader', { name: 'Stocks' }).closest('tr') as HTMLElement
    expect(row).toHaveTextContent('150.00')
    expect(screen.getByRole('rowheader', { name: /^Cash/ }).closest('tr')).toHaveTextContent('500.00')
    // #524: storage codes never reach the user.
    expect(screen.queryByRole('rowheader', { name: /fiat|equity/i })).toBeNull()

    // The allocation is today's, so its details name the days of the change.
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    const allocation = await open('Asset allocation details')
    expect(within(allocation).getByRole('heading', { name: 'Today' })).toBeVisible()
    expect(within(allocation).getByRole('table', { name: 'Change by asset class, Sep 1 – Sep 30, 2026' })).toHaveTextContent('+$500.00')
  })
})

describe('InsightsPage allocation labels', () => {
  beforeEach(() => {
    resetStores()
  })

  // #524: the allocation band names asset classes in plain language.
  it('labels asset classes Cash / Stocks / Crypto instead of backend codes', async () => {
    server.use(
      http.get('*/dashboard/allocation', () =>
        HttpResponse.json({
          data: [
            { kind: 'fiat', value: '600', complete: true },
            { kind: 'equity', value: '300', complete: true },
            { kind: 'crypto', value: '100', complete: true },
          ],
          total: 3,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByRole('heading', { name: /asset allocation/i })).closest('section') as HTMLElement
    await waitFor(() => expect(within(band).getByText('Cash')).toBeTruthy())
    expect(within(band).getByText('Stocks')).toBeTruthy()
    expect(within(band).getByText('Crypto')).toBeTruthy()
    expect(band).toHaveTextContent('60%')
    expect(band).not.toHaveTextContent(/fiat|equity/i)
  })

  it('shows Fixed assets as its own class and names each row by name, amount and share', async () => {
    server.use(
      http.get('*/dashboard/allocation', () =>
        HttpResponse.json({
          data: [
            { kind: 'fixed_assets', value: '200000', complete: true },
            { kind: 'fiat', value: '10000', complete: true },
          ],
          total: 2,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByRole('heading', { name: /asset allocation/i })).closest('section') as HTMLElement
    const fixed = await within(band).findByRole('button', { name: 'Fixed assets $200,000.00 95%' })
    const cash = within(band).getByRole('button', { name: 'Cash $10,000.00 5%' })
    expect(within(band).getByText('Fixed assets')).toBeTruthy()
    expect(fixed).toHaveAttribute('aria-pressed', 'false')
    fireEvent.click(fixed)
    expect(fixed).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(cash)
    expect(cash).toHaveAttribute('aria-pressed', 'true')
  })

  // #1357: Debt is its own negative class at the end, with no share or bar
  // segment, while the classes still add up to the headline total.
  it('separates Debt from Cash and leaves it out of shares and the bar', async () => {
    server.use(
      http.get('*/dashboard/allocation', () =>
        HttpResponse.json({
          data: [
            { kind: 'debt', value: '-302000', complete: true },
            { kind: 'fiat', value: '10000', complete: true },
            { kind: 'equity', value: '40000', complete: true },
          ],
          total: 3,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByRole('heading', { name: /asset allocation/i })).closest('section') as HTMLElement
    const debt = await within(band).findByRole('button', { name: 'Debt −$302,000.00' })
    const cash = within(band).getByRole('button', { name: 'Cash $10,000.00 20%' })
    const stocks = within(band).getByRole('button', { name: 'Stocks $40,000.00 80%' })
    const rows = within(band).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual([
      expect.stringContaining('Stocks'),
      expect.stringContaining('Cash'),
      expect.stringContaining('Debt'),
    ])
    expect(debt).not.toHaveTextContent('%')
    expect(band).toHaveTextContent('Total')
    expect(band).toHaveTextContent('−$252,000.00')
    const bar = band.querySelector('div[aria-hidden="true"]') as HTMLElement
    expect(bar.children).toHaveLength(2)
    fireEvent.click(debt)
    expect(debt).toHaveAttribute('aria-pressed', 'true')
    expect(band).not.toHaveTextContent('Debt ·')
    expect(band).toHaveTextContent('−$302,000.00')
    fireEvent.click(cash)
    expect(cash).toHaveAttribute('aria-pressed', 'true')
    expect(band).toHaveTextContent('Cash · 20%')
    expect(stocks).toHaveAttribute('aria-pressed', 'false')
  })

  it('shows Cash 100% when only Cash and Debt exist, with Debt as amount only', async () => {
    server.use(
      http.get('*/dashboard/allocation', () =>
        HttpResponse.json({
          data: [
            { kind: 'debt', value: '-2000', complete: true },
            { kind: 'fiat', value: '10000', complete: true },
          ],
          total: 2,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByRole('heading', { name: /asset allocation/i })).closest('section') as HTMLElement
    const cash = await within(band).findByRole('button', { name: 'Cash $10,000.00 100%' })
    const debt = within(band).getByRole('button', { name: 'Debt −$2,000.00' })
    expect(cash).toBeVisible()
    expect(debt).not.toHaveTextContent('%')
    const bar = band.querySelector('div[aria-hidden="true"]') as HTMLElement
    expect(bar.children).toHaveLength(1)
  })

  it('shows a lone Debt class as its amount without a share', async () => {
    server.use(
      http.get('*/dashboard/allocation', () =>
        HttpResponse.json({ data: [{ kind: 'debt', value: '-2000', complete: true }], total: 1 }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByRole('heading', { name: /asset allocation/i })).closest('section') as HTMLElement
    await waitFor(() => expect(band).toHaveTextContent('Debt'))
    expect(band).toHaveTextContent('−$2,000.00')
    expect(band).not.toHaveTextContent('%')
  })

  // #1357: a result kept from before the upgrade has no Debt item and shows
  // as before; the new result replaces it in place with Debt.
  it('keeps showing a kept allocation without Debt until the new one arrives', async () => {
    server.use(
      http.get('*/dashboard/allocation', () =>
        HttpResponse.json({
          data: [
            { kind: 'fiat', value: '10000', complete: true },
            { kind: 'equity', value: '40000', complete: true },
          ],
          total: 2,
        }),
      ),
    )
    const first = renderPage(<InsightsPage />)
    const firstBand = (await screen.findByRole('heading', { name: /asset allocation/i })).closest('section') as HTMLElement
    expect(await within(firstBand).findByRole('button', { name: 'Cash $10,000.00 20%' })).toBeVisible()
    expect(within(firstBand).queryByText('Debt')).toBeNull()
    first.unmount()

    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(
      http.get('*/dashboard/allocation', async () => {
        await gate
        return HttpResponse.json({
          data: [
            { kind: 'fiat', value: '10000', complete: true },
            { kind: 'equity', value: '40000', complete: true },
            { kind: 'debt', value: '-302000', complete: true },
          ],
          total: 3,
        })
      }),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByRole('heading', { name: /asset allocation/i })).closest('section') as HTMLElement
    expect(within(band).getByRole('button', { name: 'Cash $10,000.00 20%' })).toBeVisible()
    expect(within(band).queryByText('Debt')).toBeNull()
    release()
    expect(await within(band).findByRole('button', { name: 'Debt −$302,000.00' })).toBeVisible()
    expect(within(band).getByRole('button', { name: 'Cash $10,000.00 20%' })).toBeVisible()
  })

  it('shows Debt in the by-class table with its change', async () => {
    const points = [
      {
        date: '2026-09-30', total: '10000', complete: true,
        by_kind: [{ kind: 'fiat', value: '10000', complete: true }, { kind: 'debt', value: '-300000', complete: true }],
      },
      {
        date: '2026-10-29', total: '8000', complete: true,
        by_kind: [{ kind: 'fiat', value: '10000', complete: true }, { kind: 'debt', value: '-302000', complete: true }],
      },
    ]
    server.use(
      http.get('*/dashboard/net-worth', () => json(points)),
      http.get('*/dashboard/allocation', () => json([
        { kind: 'fiat', value: '10000', complete: true }, { kind: 'debt', value: '-302000', complete: true },
      ])),
    )
    renderPage(<InsightsPage />)
    const details = await open('Net worth details')
    const table = within(details).getByRole('table', { name: 'By asset class' })
    const row = within(table).getByRole('row', { name: /^Debt/ })
    expect(row).toHaveTextContent('Debt')
    expect(row).toHaveTextContent('−$302,000.00')
    expect(row).toHaveTextContent('−$2,000.00')
  })
})

// #659: "Accounts feeding this" describes an account in the same words as
// Accounts — "Checking", the linked bank's name — never a raw enum or slug.
describe('InsightsPage accounts band labels', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows the balance check date only on the household row that supplies one', async () => {
    setHouseholdScope(1)
    const shared = { name: 'Shared savings', account_id: 10, account_type: 'savings', currency: 'USD',
      balance: '200', complete: true, owner_user_id: 2, visibility: 'reports_only' }
    server.use(http.get('*/dashboard/accounts', () => HttpResponse.json({
      data: [{ ...shared, balance_checked_on: '2026-11-03' }, { ...shared, account_id: 11, name: 'Undated' }],
      total: 2,
    })))
    renderPage(<InsightsPage />)
    const dated = (await screen.findByText('Shared savings')).closest('li')
    expect(dated).toHaveTextContent('200.00')
    expect(dated?.querySelector('time')).toHaveAttribute('datetime', '2026-11-03')
    expect(screen.getByText('Undated').closest('li')).not.toHaveTextContent('Balance checked')
  })

  it('labels account type and institution the way Accounts does', async () => {
    server.use(
      http.get('*/accounts', () =>
        HttpResponse.json({
          data: [
            { ...fx.account1, id: 1, name: 'Everyday', account_type: 'checking' },
            {
              ...fx.account1,
              id: 2,
              name: 'Rewards Card',
              account_type: 'credit_card',
              balance: '-12341.70',
              institution_slug: 'ins_3',
              plaid_item_id: 'item-1',
              plaid_account_id: 'acc-1',
            },
            { ...fx.account1, id: 3, name: 'Old Card', account_type: 'credit_card', institution_slug: 'ins_9', plaid_item_id: 'item-gone' },
          ],
          total: 3,
        }),
      ),
      http.get('*/plaid/items', () =>
        HttpResponse.json({
          data: [{ id: 1, user_id: 1, plaid_item_id: 'item-1', institution_name: 'Chase', status: 'active', last_sync_status: 'ok', created_at: '', updated_at: '' }],
          total: 1,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByRole('heading', { name: 'Accounts' })).closest('section') as HTMLElement
    await waitFor(() => expect(within(band).getByText('Everyday')).toBeTruthy())
    expect(within(band).getByText('Manual · Checking')).toBeTruthy()
    expect(within(band).getByText('Chase · Credit card')).toBeTruthy()
    expect(within(band).getByText('Linked bank · Credit card')).toBeTruthy()
    expect(band.textContent).not.toMatch(/checking|credit_card|ins_\d|plaid/)
    expect(within(band).getByText('Rewards Card').closest('li')).toHaveTextContent('−$12,341.70')
  })
})

describe('InsightsPage household asset-class drill-in', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows household net worth and allocation in the household reporting currency', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/dashboard/summary', () => HttpResponse.json({
        data: { ...fx.dashboardSummary, net_worth: '11000', net_worth_currency: 'JPY' },
      })),
      http.get('*/dashboard/allocation', () => HttpResponse.json({
        data: [{ kind: 'fiat', value: '11000', complete: true }],
      })),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findAllByText('¥11,000')).toHaveLength(2)
  })

  it('shows the by-asset-class breakdown in household scope', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/dashboard/net-worth', () =>
        HttpResponse.json({
          data: [
            { date: '2026-03-31', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
            {
              date: '2026-05-31',
              total: '1650',
              complete: true,
              by_kind: [
                { kind: 'equity', value: '150', complete: true },
                { kind: 'fiat', value: '1500', complete: true },
              ],
            },
          ],
          total: 2,
        }),
      ),
    )
    renderPage(<InsightsPage />, '/?period=last-month')
    await open('Net worth details')
    expect(screen.getByRole('rowheader', { name: 'Stocks' }).closest('tr')).toHaveTextContent('150.00')
  })
})

describe('InsightsPage spending band refunds', () => {
  beforeEach(() => {
    resetStores()
  })

  it('labels a net-negative category as a net refund without drawing a bar', async () => {
    server.use(
      http.get('*/dashboard/spend-by-category', () =>
        HttpResponse.json({
          data: [
            { category_id: 1, name: 'Groceries', amount: '120.000000000000000000' },
            { category_id: 2, name: 'Shopping', amount: '-30.000000000000000000' },
          ],
          total: 2,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const row = (await screen.findByText('Shopping')).closest('li') as HTMLElement
    expect(row).toHaveTextContent('net refund')
    // The ring draws only what was spent, so all of it is Groceries.
    expect(row).toHaveTextContent('0%')
  })

  it('shows ordinary spending as positive with a bar, ignoring the signed summary (#456)', async () => {
    server.use(
      http.get('*/dashboard/summary', () =>
        HttpResponse.json({
          data: {
            ...fx.dashboardSummary,
            by_category: [
              { category_id: 1, name: 'Groceries', amount: '-130.000000000000000000' },
              { category_id: 3, name: 'Income', amount: '3200.000000000000000000' },
            ],
          },
        }),
      ),
      http.get('*/dashboard/spend-by-category', () =>
        HttpResponse.json({
          data: [{ category_id: 1, name: 'Groceries', amount: '130.000000000000000000' }],
          total: 1,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    const row = (await within(band).findByText('Groceries')).closest('li') as HTMLElement
    expect(row).toHaveTextContent('130.00')
    expect(row).not.toHaveTextContent('net refund')
    expect(row).toHaveTextContent('100%')
    expect(within(band).queryByText('Income')).toBeNull()
  })
})

// #571: personal spending figures open the transactions behind them;
// household aggregates have no member transaction list, so no links.
describe('InsightsPage spending drill-down links', () => {
  beforeEach(() => {
    resetStores()
  })

  it('links categories, merchants and budgets to the spending lens for the period', async () => {
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    expect(await within(band).findByRole('link', { name: 'Groceries transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    fireEvent.click(within(band).getByRole('button', { name: 'Merchants' }))
    expect(within(band).getByRole('link', { name: 'Whole Foods transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&merchant=Whole+Foods&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    const budgets = within(await card('Budgets')).getAllByRole('link', { name: /budget transactions$/ })
    expect(budgets[0].getAttribute('href')).toMatch(/^\/transactions\?spending=1&category_id=1/)
  })

  it('keeps a non-USD report currency on spending links', async () => {
    server.use(http.get('*/dashboard/summary', () => HttpResponse.json({
      data: { ...fx.dashboardSummary, net_worth_currency: 'CAD' },
    })))
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    expect(await within(band).findByRole('link', { name: 'Groceries transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&from=2026-10-01&to=2026-10-30&currency=CAD',
    )
  })

  it('opens the budgets past the first five in place', async () => {
    const budgets = Array.from({ length: 7 }, (_, i) => ({ ...fx.budgetSpend1, budget_id: i + 1 }))
    server.use(http.get('*/budgets/spend', () => HttpResponse.json({ data: budgets, total: 7 })))
    renderPage(<InsightsPage />)
    const band = within(await card('Budgets'))
    const rows = () => band.getAllByRole('link', { name: 'Groceries budget transactions' })
    expect(rows()).toHaveLength(5)
    fireEvent.click(band.getByRole('button', { name: 'Show 2 more' }))
    expect(rows()).toHaveLength(7)
    fireEvent.click(band.getByRole('button', { name: 'Show fewer' }))
    expect(rows()).toHaveLength(5)
  })

  it('opens a household category’s shared transactions in the drawer, another member’s read-only', async () => {
    setHouseholdScope(1)
    const queries: URLSearchParams[] = []
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return HttpResponse.json({
        from: query.get('from'), to: query.get('to'), direction: 'spending', group_by: 'category', currency: 'USD',
        data: [{ transaction_id: 501, date: '2026-10-08', merchant: 'Green Market', account_id: 77, account_name: 'Shared Checking', amount: '120', categories: ['Groceries'], refund: false, split: false }],
        total: 1, limit: 25, offset: 0, amount_total: '120', reports_only_amount: '30',
      })
    }))
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    expect(within(band).getAllByRole('link').map((link) => link.getAttribute('aria-label'))).toEqual(['Spending report'])
    const open = await within(band).findByRole('button', { name: 'Groceries transactions' })
    fireEvent.click(open)
    const drawer = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(drawer).toHaveTextContent('Household ·')
    expect(within(drawer).getByText('Green Market')).toBeVisible()
    expect(within(drawer).getByText('From accounts shared for reports only')).toBeVisible()
    expect(within(drawer).getByText('$30.00')).toBeVisible()
    expect(within(drawer).getAllByText('$120.00').length).toBeGreaterThanOrEqual(2)
    expect(within(drawer).queryByRole('button', { name: /Green Market|Edit|Split|Delete/ })).toBeNull()
    expect(queries).toHaveLength(1)
    expect(queries[0].get('scope')).toBe('household')
    expect(queries[0].get('direction')).toBe('spending')
    expect(queries[0].get('group_by')).toBe('category')
    expect(queries[0].get('category_id')).toBe('1')
    expect(queries[0].get('from')).toBe('2026-10-01')
    expect(queries[0].get('to')).toBe('2026-10-31')
    fireEvent.click(within(drawer).getByRole('button', { name: 'Back to report' }))
    expect(screen.queryByRole('dialog', { name: 'Groceries' })).toBeNull()
  })

  it('opens a household merchant’s shared transactions', async () => {
    setHouseholdScope(1)
    const queries: URLSearchParams[] = []
    server.use(
      http.get('*/dashboard/top-merchants', () => HttpResponse.json({
        data: [
          { merchant: 'Travel market', amount: '120', count: 2, complete: true },
        ],
        total: 1,
      })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        queries.push(query)
        return HttpResponse.json({
          from: query.get('from'), to: query.get('to'), direction: 'spending', group_by: 'merchant', currency: 'USD',
          data: [{ transaction_id: 502, date: '2026-10-09', merchant: 'Travel market', account_id: 77, account_name: 'Shared Checking', amount: '90', categories: ['Groceries'], refund: false, split: false }],
          total: 1, limit: 25, offset: 0, amount_total: '120', reports_only_amount: '30',
        })
      }),
    )
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    fireEvent.click(within(band).getByRole('button', { name: 'Merchants' }))
    fireEvent.click(await within(band).findByRole('button', { name: 'Travel market transactions' }))
    const drawer = await screen.findByRole('dialog', { name: 'Travel market' })
    expect(within(within(drawer).getByRole('list', { name: 'Travel market transactions' })).getByText('Travel market')).toBeVisible()
    expect(within(drawer).getByText('From accounts shared for reports only')).toBeVisible()
    expect(queries[0].get('scope')).toBe('household')
    expect(queries[0].get('direction')).toBe('spending')
    expect(queries[0].get('group_by')).toBe('merchant')
    expect(queries[0].get('group_key')).toBe('merchant:Travel market')
    expect(queries[0].get('from')).toBe('2026-10-01')
    expect(queries[0].get('to')).toBe('2026-10-31')
  })

  it('opens the same drawer from the household category and trend rows', async () => {
    setHouseholdScope(1)
    const queries: URLSearchParams[] = []
    server.use(http.get('*/reports/transactions', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      return HttpResponse.json({
        from: query.get('from'), to: query.get('to'), direction: 'spending', group_by: 'category', currency: 'USD',
        data: [], total: 0, limit: 25, offset: 0, amount_total: '70', reports_only_amount: '70',
      })
    }))
    const first = renderPage(<InsightsPage />)
    const band = await card('Spending')
    fireEvent.click(await within(band).findByRole('button', { name: 'Groceries transactions' }))
    const fromSheet = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(within(fromSheet).getByText('From accounts shared for reports only')).toBeVisible()
    expect(fromSheet).not.toHaveTextContent('No matching transactions')
    expect(queries.at(-1)?.get('scope')).toBe('household')
    fireEvent.click(within(fromSheet).getByRole('button', { name: 'Back to report' }))

    // The Changes (trend) rows use the same drawer and the same detail query.
    server.use(
      http.get('*/dashboard/spend-by-category', ({ request }) => {
        const from = new URL(request.url).searchParams.get('from') ?? ''
        return HttpResponse.json({ data: [{ category_id: 1, name: 'Groceries', amount: from.startsWith('2026-10') ? '70' : '40', complete: true }], total: 1 })
      }),
      http.get('*/dashboard/cash-flow', ({ request }) => {
        const from = new URL(request.url).searchParams.get('from') ?? ''
        return HttpResponse.json({ data: [{ from, to: '2026-10-31', inflow: '0', outflow: from.startsWith('2026-10') ? '70' : '40', net: from.startsWith('2026-10') ? '-70' : '-40', complete: true }], total: 1 })
      }),
    )
    first.unmount()
    renderPage(<InsightsPage />)
    const trendBand = await card('Spending')
    fireEvent.click(within(trendBand).getByRole('button', { name: 'Trend' }))
    const change = (await within(trendBand).findByText(/Groceries/)).closest('li') as HTMLElement
    fireEvent.click(within(change).getByRole('button', { name: 'Groceries transactions' }))
    const trendDrawer = await screen.findByRole('dialog', { name: 'Groceries' })
    expect(within(trendDrawer).getByText('From accounts shared for reports only')).toBeVisible()
    expect(queries.at(-1)?.get('scope')).toBe('household')
    expect(queries.at(-1)?.get('direction')).toBe('spending')
    expect(queries.at(-1)?.get('group_by')).toBe('category')
  })

  it('opens Reports from Cash flow and Spending with the same days and the view being read', async () => {
    renderPage(<InsightsPage />, '/?period=custom&from=2026-09-05&to=2026-09-20&spending=trend')
    const at = '/reports?period=custom&from=2026-09-05&to=2026-09-20'
    const spending = within(await card('Spending'))
    const report = () => spending.getByRole('link', { name: 'Spending report' })
    expect(report()).toHaveAttribute('href', `${at}&tab=spending&group_by=category&spending_chart=trend`)
    fireEvent.click(spending.getByRole('button', { name: 'Merchants' }))
    expect(report()).toHaveAttribute('href', `${at}&tab=spending&group_by=merchant&spending_chart=rank`)
    fireEvent.click(spending.getByRole('button', { name: 'Categories' }))
    expect(report()).toHaveAttribute('href', `${at}&tab=spending&group_by=category`)
    expect(within(await card('Cash flow')).getByRole('link', { name: 'Cash flow report' })).toHaveAttribute(
      'href', `${at}&tab=cash-flow&group_by=category`,
    )
  })

  it('shows every change in place from the Trend card', async () => {
    const names = ['Travel', 'Dining', 'Groceries', 'Shopping', 'Health', 'Insurance', 'Gifts', 'Pets', 'Fuel']
    server.use(read('spend-by-category', (q) => names.map((name, i) => ({ category_id: 20 + i, name, amount: q.get('from') === '2026-10-01' ? String(900 - i * 50) : '10', complete: true }))))
    renderPage(<InsightsPage />, '/?spending=trend')
    const spending = within(await card('Spending'))
    const rows = () => within(spending.getByRole('list', { name: /^Change from / })).getAllByRole('listitem')
    fireEvent.click(await spending.findByRole('button', { name: /^Show all/ }))
    expect(rows()).toHaveLength(names.length)
    fireEvent.click(spending.getByRole('button', { name: 'Show fewer' }))
    expect(rows().length).toBeLessThan(names.length)
  })
})

describe('InsightsPage net-worth missing exchange rate', () => {
  beforeEach(() => {
    resetStores()
  })

  it('names each asset without a price or exchange rate', async () => {
    server.use(http.get('/api/v1/dashboard/summary', () => HttpResponse.json({
      data: {
        ...fx.dashboardSummary,
        net_worth_complete: false,
        net_worth_currency: 'USD',
        net_worth_unpriced: [
          { asset_id: 7, symbol: 'EUR', kind: 'fiat' },
          { asset_id: 9, symbol: 'MYFUND', kind: 'fund' },
        ],
      },
    })))
    renderPage(<InsightsPage />)
    const band = await card('Net worth')
    expect(band).toHaveTextContent('No exchange rate yet: EUR → USD')
    expect(band).toHaveTextContent('No price yet: MYFUND')
  })

  it.each([false, true])('respects household completeness without naming hidden holdings (complete=%s)', async (complete) => {
    setHouseholdScope(1)
    server.use(
      http.get('/api/v1/dashboard/summary', () => HttpResponse.json({
        data: {
          ...fx.dashboardSummary,
          net_worth: complete ? '144' : '100',
          net_worth_currency: 'USD',
          net_worth_complete: complete,
          net_worth_unpriced: [],
        },
      })),
    )
    renderPage(<InsightsPage />)
    const band = await card('Net worth')
    expect(band).toHaveTextContent(complete ? '$144.00' : '$100.00')
    expect(within(band).queryByText('partial') !== null).toBe(!complete)
    expect(band).not.toHaveTextContent(/balances unconfirmed|No price|No exchange rate/i)
  })

  // An old price still counts, so its date is plain information.
  it.each(['personal', 'household'] as const)('shows the price date for an older price (%s)', async (scope) => {
    if (scope === 'household') setHouseholdScope(1)
    server.use(http.get('/api/v1/dashboard/summary', () => HttpResponse.json({
      data: { ...fx.dashboardSummary, net_worth: '550', net_worth_currency: 'USD', net_worth_complete: true, net_worth_prices_from: '2026-01-05T21:00:00Z' },
    })))
    renderPage(<InsightsPage />)
    const band = await card('Net worth')
    expect(band).toHaveTextContent('$550.00')
    expect(band).toHaveTextContent('Oldest price Jan 5')
    expect(within(band).queryByText('partial')).toBeNull()
  })

  // #601: the household headline names the missing rate in the household
  // reporting currency.
  it('names a household currency without a rate into its quote', async () => {
    setHouseholdScope(1)
    server.use(http.get('/api/v1/dashboard/summary', () => HttpResponse.json({
      data: {
        ...fx.dashboardSummary,
        net_worth_complete: false,
        net_worth_unpriced: [{ asset_id: 7, symbol: 'EUR', kind: 'fiat', quote: 'CAD' }],
      },
    })))
    renderPage(<InsightsPage />)
    expect(await card('Net worth')).toHaveTextContent('No exchange rate yet: EUR → CAD')
  })
})

// #613: an Insights budget row reads like its Budgets card — spent of
// available (limit + rollover), the figure pct and the bar measure against,
// and a non-monthly budget names its period.
describe('InsightsPage budget rows', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows spent of available with the rollover, and labels a weekly budget', async () => {
    server.use(
      http.get('*/budgets/spend', () =>
        HttpResponse.json({
          data: [
            { ...fx.budgetSpend1, limit: '200', carryover: '40', available: '240', spent: '230', remaining: '10', pct: 230 / 240 },
            { ...fx.budgetSpend1, budget_id: 2, category_id: 2, period: 'weekly', period_start: '2026-10-26', period_end: '2026-11-02', limit: '50', available: '50', spent: '60', remaining: '-10', pct: 1.2 },
            { ...fx.budgetSpend1, budget_id: 3, is_active: false },
          ],
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = await card('Budgets')
    const rows = await within(band).findAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(rows[0].textContent).toMatch(/230\.00.*\/.*240\.00/)
    expect(rows[0].textContent).not.toMatch(/\/\s*200\.00/)
    expect(rows[0].textContent).toMatch(/includes \$40\.00.*rolled over/)
    expect(rows[0].textContent).not.toMatch(/weekly/)
    expect(rows[0].querySelector('.text-loss')).toBeNull()
    expect(rows[1].textContent).toMatch(/weekly/)
    expect(rows[1].textContent).not.toMatch(/rolled over/)
    expect(rows[1].textContent).toMatch(/\$60\.00 \/ \$50\.00/)
    expect(rows[1].querySelector('.text-loss')?.textContent).toBe('$60.00')
  })
})

// #629: a cash-only book in its own currency has nothing to price, so the
// Refresh button and the 100% donut give way to the spending band.
describe('InsightsPage cash-only hierarchy', () => {
  beforeEach(() => {
    resetStores()
  })

  const refreshButton = () => screen.queryByRole('button', { name: 'Refresh prices' })

  it('hides Refresh prices for a cash-only book', async () => {
    renderPage(<InsightsPage />)
    await screen.findByRole('heading', { name: /asset allocation/i })
    expect(refreshButton()).toBeNull()
  })

  it.each([false, true])('refreshes sold holdings in 3Y history (missing daily price after first refresh: %s)', async (gap) => {
    let refreshes = 0
    let reads = 0
    server.use(
      read('net-worth', () => {
        reads++
        return [{ ...twoPoints[0], complete: refreshes > 0 }, twoPoints[1]]
      }),
      http.post('*/prices/refresh', () => {
        refreshes++
        return HttpResponse.json({
          data: { refreshed: 0, historical: 1, history_incomplete: gap && refreshes === 1, skipped: [] },
        })
      }),
    )
    renderPage(<InsightsPage />, '/?period=3y')
    await screen.findByText(/those totals are partial/)
    fireEvent.click(screen.getByRole('button', { name: 'Refresh prices' }))
    await waitFor(() => expect(screen.queryByText(/those totals are partial/)).toBeNull())
    expect(reads).toBe(2)
    if (gap) {
      expect(screen.getByText(/Refresh again to retry/)).toBeVisible()
      fireEvent.click(screen.getByRole('button', { name: 'Refresh prices' }))
      await waitFor(() => expect(reads).toBe(3))
    }
    expect(screen.queryByText(/Refresh again to retry/)).toBeNull()
    expect(refreshButton()).toBeNull()
  })

  it('shows Refresh prices when the book holds a brokerage asset', async () => {
    server.use(
      http.get('*/dashboard/allocation', () =>
        HttpResponse.json({
          data: [
            { kind: 'fiat', value: '600', complete: true },
            { kind: 'equity', value: '400', complete: true },
          ],
          total: 2,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByRole('button', { name: 'Refresh prices' })).toBeInTheDocument()
  })

  it('shows Refresh prices for an account in a currency other than the headline', async () => {
    server.use(
      http.get('*/dashboard/summary', () =>
        HttpResponse.json({ data: { ...fx.dashboardSummary, net_worth_currency: 'USD' } }),
      ),
      http.get('/api/v1/accounts', () =>
        HttpResponse.json({ data: [{ ...fx.account1, currency: 'EUR' }], total: 1 }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByRole('button', { name: 'Refresh prices' })).toBeInTheDocument()
  })

  it('reports current and historical prices separately after a partial refresh', async () => {
    server.use(
      http.get('*/dashboard/summary', () =>
        HttpResponse.json({ data: { ...fx.dashboardSummary, net_worth_complete: false } }),
      ),
      http.post('*/prices/refresh', () =>
        HttpResponse.json({ data: { refreshed: 2, historical: 15, history_incomplete: true, skipped: ['GRT'] } }),
      ),
    )
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Refresh prices' }))
    const note = await screen.findByText(/15 historical prices added/)
    expect(note).toHaveTextContent('2 prices refreshed')
    expect(note).toHaveTextContent('not updated: GRT')
    expect(note).toHaveTextContent('Refresh again to retry')
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByText(/historical prices added/)).toBeNull()
  })

  it('keeps the refresh result dismissible while the reloaded summary is still on its way', async () => {
    let calls = 0
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(
      http.get('*/dashboard/summary', async () => {
        calls++
        if (calls > 1) await gate
        return HttpResponse.json({ data: { ...fx.dashboardSummary, net_worth_complete: false } })
      }),
      http.post('*/prices/refresh', () =>
        HttpResponse.json({ data: { refreshed: 2, historical: 15, history_incomplete: true, skipped: ['GRT'] } }),
      ),
    )
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Refresh prices' }))
    const note = await screen.findByText(/15 historical prices added/)
    // The first reload starts while its new summary is still gated.
    await waitFor(() => expect(calls).toBeGreaterThan(1))
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(note).not.toBeInTheDocument()
    release()
    expect(await screen.findByRole('button', { name: 'Refresh prices' })).toBeInTheDocument()
  })

  it('shows Refresh prices when the headline is partial', async () => {
    server.use(
      http.get('*/dashboard/summary', () =>
        HttpResponse.json({ data: { ...fx.dashboardSummary, net_worth_complete: false } }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByRole('button', { name: 'Refresh prices' })).toBeInTheDocument()
    expect(screen.getByText('balances unconfirmed')).toBeVisible()
  })

  it('hides Refresh prices for a cash-only household', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/dashboard/allocation', () =>
        HttpResponse.json({ data: [{ kind: 'fiat', value: '765.60', complete: true }], total: 1 }),
      ),
    )
    renderPage(<InsightsPage />)
    await screen.findByRole('heading', { name: /asset allocation/i })
    expect(refreshButton()).toBeNull()
  })

  it('collapses a single asset class to one line instead of a chart', async () => {
    renderPage(<InsightsPage />)
    const band = await card('Asset allocation')
    expect(band).toHaveTextContent('Cash · $10,000.00 · 100%')
    expect(within(band).queryByRole('button', { name: /Cash/ })).toBeNull()
  })
})

// #653: active charges carry the monthly total; a charge that stopped is
// listed apart with its last date and no cost.
describe('InsightsPage recurring charges', () => {
  beforeEach(() => {
    resetStores()
  })

  it('totals active charges and lists lapsed ones separately without a cost', async () => {
    server.use(
      http.get('*/dashboard/recurring', () =>
        HttpResponse.json({
          data: [
            { ...fx.recurring[0], merchant: 'Netflix', monthly_equivalent: '15.49', reported_monthly: '15.49', last_amount: '15.49' },
            { ...fx.recurring[0], merchant: 'Spotify', monthly_equivalent: '10.99', reported_monthly: '10.99', last_amount: '10.99' },
            {
              ...fx.recurring[0],
              merchant: 'Gym Co',
              last_amount: '40',
              last_date: '2026-03-05',
              monthly_equivalent: '40',
              status: 'lapsed',
            },
          ],
          total: 3,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const total = await screen.findByTestId('recurring-total')
    expect(total).toHaveTextContent(/26\.48.*\/mo across 2 charges/)

    const active = screen.getByRole('list', { name: 'Active recurring charges' })
    expect(within(active).getByText('Netflix')).toBeInTheDocument()
    expect(within(active).queryByText('Gym Co')).toBeNull()
    expect(screen.queryByText('Gym Co')).toBeNull()

    const details = await open('Recurring charge details')
    const stopped = within(details).getByRole('list', { name: 'Recurring charges that stopped' })
    expect(within(stopped).getByText('Gym Co')).toBeInTheDocument()
    expect(within(stopped).getByText(/last on/)).toHaveTextContent(/Mar 5/)
    expect(within(stopped).queryByText('/mo')).toBeNull()
    expect(screen.queryByText(/2026-03-05/)).toBeNull()
  })

  it('says nothing is active when every detected charge has stopped', async () => {
    server.use(
      http.get('*/dashboard/recurring', () =>
        HttpResponse.json({ data: [{ ...fx.recurring[0], status: 'lapsed' }], total: 1 }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByText('No recurring charges are active right now.')).toBeInTheDocument()
    expect(screen.queryByTestId('recurring-total')).toBeNull()
  })
})

// #658: the income-vs-spending chart is readable without a mouse, and a book
// with no history shows no empty chart.
describe('InsightsPage income and spending over time', () => {
  beforeEach(() => {
    resetStores()
  })

  const months = [
    flow('2026-08-01', '2026-09-01', '1000', '900.25', '99.75'),
    flow('2026-09-01', '2026-10-01', '1001', '910.25', '90.75'),
    flow('2026-10-01', '2026-10-31', '1002', '920.25', '81.75'),
  ]

  it('reads each step in place', async () => {
    server.use(http.get('*/dashboard/cash-flow', () => json(months)))
    renderPage(<InsightsPage />, '/?period=1y')
    const band = await card('Cash flow')
    const chart = await within(band).findByRole('slider', { name: 'Income and spending' })
    fireEvent.keyDown(chart, { key: 'Home' })
    expect(within(band).getByLabelText('August 2026 totals')).toHaveTextContent('net · August 2026+$99.75')
    fireEvent.pointerDown(document.body)
    expect(within(band).getByLabelText('Nov 1, 2025 – Oct 30, 2026 totals')).toHaveTextContent('Income$3,003.00')
  })

  it('shows no chart for a new book, and starts the first one where its history does (#692)', async () => {
    let start: string | null = null
    server.use(
      http.get('*/dashboard/summary', () => json({ ...fx.dashboardSummary, flows_from: start })),
      http.get('*/dashboard/cash-flow', () => json(months)),
    )
    const first = renderPage(<InsightsPage />, '/?period=1y')
    expect(await within(await card('Cash flow')).findByText('No income or spending yet.')).toBeInTheDocument()
    expect(within(await card('Cash flow')).queryByRole('slider')).toBeNull()
    first.unmount()
    start = '2026-09-12'
    renderPage(<InsightsPage />, '/?period=1y')
    const band = await card('Cash flow')
    await waitFor(() => expect(band).toHaveTextContent('History starts Sep 12'))
    expect(within(band).getByRole('slider')).toHaveAttribute('aria-valuemax', '1')
  })
})

// #1098: what stands out in the period, each line with its own detail.
describe('InsightsPage summary', () => {
  beforeEach(() => {
    resetStores()
  })

  const strip = () => screen.queryByRole('region', { name: 'What stands out' })
  // Spending went from 900 to 700, most of it Dining. Groceries is over its limit.
  const serve = () => server.use(
    read('spend-by-category', (q) => q.get('from') === '2026-10-01'
      ? [{ category_id: 1, name: 'Groceries', amount: '550', complete: true }, { category_id: 9, name: 'Dining', amount: '150', complete: true }]
      : [{ category_id: 1, name: 'Groceries', amount: '500', complete: true }, { category_id: 9, name: 'Dining', amount: '400', complete: true }]),
    read('cash-flow', (q) => [flow(q.get('from')!, q.get('to')!, '0', q.get('from') === '2026-10-01' ? '700' : '900', '0')]),
    read('recurring', () => [{ ...fx.recurring[0], last_amount: '15.99', next_expected_date: '2026-11-02' }]),
    http.get('*/budgets/spend', () => json([{ ...fx.budgetSpend1, period_start: '2026-10-01', period_end: '2026-11-01', spent: '550', remaining: '-50', pct: 1.1 }])),
    http.get('*/plaid/items', () => HttpResponse.json({ data: [], total: 0 })),
  )

  it('opens the comparison, the budget and the coming charges behind its lines', async () => {
    serve()
    renderPage(<InsightsPage />)
    const lines = within(await screen.findByRole('region', { name: 'What stands out' }))
    expect(lines.getAllByRole('listitem')).toHaveLength(3)
    expect(lines.getByRole('link', { name: /^Groceries is \$50\.00 over/ })).toHaveAttribute('href', '/budgets?budget=1')

    fireEvent.click(lines.getByRole('button', { name: /^\$200\.00 less spent.*Dining −\$250\.00 vs Sep 1 – Sep 30, 2026/ }))
    const compare = await screen.findByRole('dialog', { name: 'Dining' })
    expect(compare).toHaveTextContent(/Change in Dining−\$250\.00.*Other categories\+\$50\.00.*Total spending change−\$200\.00.*Total spending\$700\.00/)
    expect(within(compare).getByRole('link', { name: 'View transactions' })).toHaveAttribute('href', '/transactions?spending=1&category_id=9&from=2026-10-01&to=2026-10-30&currency=USD')
    fireEvent.click(within(compare).getByRole('button', { name: 'Close' }))

    fireEvent.click(lines.getByRole('button', { name: /^\$15\.99 expected.*1 charge estimated/ }))
    expect(await screen.findByRole('dialog')).toHaveTextContent('Netflix')
  })

  it('leads to the days before when the category had no spending since', async () => {
    serve()
    server.use(read('spend-by-category', (q) => q.get('from') === '2026-10-01'
      ? [{ category_id: 1, name: 'Groceries', amount: '700', complete: true }]
      : [{ category_id: 1, name: 'Groceries', amount: '500', complete: true }, { category_id: 9, name: 'Dining', amount: '400', complete: true }]))
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /less spent.*Dining −\$400\.00/ }))
    const compare = within(await screen.findByRole('dialog', { name: 'Dining' }))
    expect(compare.getAllByRole('link').map((a) => a.getAttribute('href'))).toEqual(['/transactions?spending=1&category_id=9&from=2026-09-01&to=2026-09-30&currency=USD'])
  })

  it('names a weekly budget only while its own week is going on, as the Budgets page shows it', async () => {
    serve()
    server.use(http.get('*/budgets/spend', () => json([{ ...fx.budgetSpend1, period: 'weekly', period_start: '2026-10-26', period_end: '2026-11-02', spent: '550', pct: 1.1 }])))
    const first = renderPage(<InsightsPage />, '/?period=custom&from=2026-10-01&to=2026-10-07')
    expect(await within(await card('Budgets')).findByText('No budgets in Oct 2026.')).toBeVisible()
    expect(screen.queryByRole('link', { name: / over/ })).toBeNull()
    first.unmount()
    renderPage(<InsightsPage />, '/?period=month')
    expect(await screen.findByRole('link', { name: /is \$50\.00 over.*This week’s budget/ })).toHaveAttribute('href', '/budgets?budget=1')
  })

  // A limit in another currency is converted on the day it is read for.
  it('reads the budgets of a month that is over on the day the Budgets page does', async () => {
    serve()
    const month = { ...fx.budgetSpend1, currency: 'EUR', period_start: '2026-09-01', period_end: '2026-10-01', spent: '550' }
    server.use(http.get('*/budgets/spend', ({ request }) => json([new URL(request.url).searchParams.get('on') === '2026-09-30'
      ? { ...month, limit: '500', available: '500', remaining: '-50', pct: 1.1 }
      : { ...month, limit: '460', available: '460', remaining: '-90', pct: 550 / 460 }])))
    const first = renderPage(<InsightsPage />, '/?period=custom&from=2026-09-01&to=2026-09-07')
    const line = await screen.findByRole('link', { name: /^Groceries is €50\.00 over/ })
    expect(line).toHaveTextContent('September budget · €500.00')
    const href = line.getAttribute('href')!
    expect(href).toBe('/budgets?month=2026-09&budget=1')
    first.unmount()
    renderPage(<BudgetsPage />, href)
    const drawer = await screen.findByRole('dialog', { name: /budget$/ })
    await waitFor(() => expect(drawer).toHaveTextContent(/€550\.00.*€500\.00/))
  })

  it('keeps each charge in its own currency and adds them up in the book’s', async () => {
    serve()
    const next_expected_date = '2026-11-02'
    const dollars = { ...fx.recurring[0], merchant: 'Gym', last_amount: '30', monthly_equivalent: '30', reported_amount: '30', reported_monthly: '30', next_expected_date }
    const euros = { ...dollars, merchant: 'Zug', currency: 'EUR', last_amount: '20', monthly_equivalent: '20', reported_amount: '23.4', reported_monthly: '23.4' }
    server.use(read('recurring', () => [dollars, euros]))
    const first = renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /^\$53\.40 expected.*2 charges estimated/ }))
    expect(await screen.findByRole('dialog', { name: 'Expected charges' })).toHaveTextContent(/Gym.*\$30\.00.*Zug.*€20\.00.*Total\$53\.40/)
    expect(screen.getByTestId('recurring-total')).toHaveTextContent('≈ $53.40 /mo across 2 charges')
    first.unmount()

    server.use(read('recurring', () => [dollars, { ...euros, reported_amount: null, reported_monthly: null }]))
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /^2 charges expected/ }))
    expect(await screen.findByRole('dialog', { name: 'Expected charges' })).toHaveTextContent(/€20\.00.*There is no total/)
    expect(await card('Recurring charges')).toHaveTextContent(/≈ \$30\.00.*Partial total/)
  })

  it('is not there on an ordinary day', async () => {
    renderPage(<InsightsPage />)
    await card('Spending')
    await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
    expect(strip()).toBeNull()
  })

  it.each([['is out of reach', () => HttpResponse.json({ data: [{ id: 1, plaid_item_id: 'x', last_sync_status: 'reauth_required' }], total: 1 })],
    ['may be', () => new HttpResponse(null, { status: 500 })],
  ])('expects no charges while a bank %s', async (_, items) => {
    serve()
    server.use(http.get('*/plaid/items', items), http.get('*/accounts', () => HttpResponse.json({ data: [{ ...fx.account1, plaid_item_id: 'x' }], total: 1 })))
    renderPage(<InsightsPage />)
    expect(await screen.findByRole('button', { name: /less spent/ })).toBeVisible()
    expect(screen.queryByText(/estimated/)).toBeNull()
  })
})

// #1172 batch 1: Insights shows parent totals first and expands one group in
// place. Shared catalog parents come from /categories; amounts are synthetic.
describe('InsightsPage category groups', () => {
  beforeEach(() => {
    resetStores()
  })

  const groupCat = (id: number, name: string, parent_id: number | null = null, color: string | null = null) => ({
    id, name, parent_id, slug: `cat-${id}`, icon: null, color, is_system: true,
    created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
  })
  const catalog = [
    groupCat(1, 'Food & Dining', null, '#3B82F6'),
    groupCat(2, 'Groceries', 1, '#10B981'),
    groupCat(3, 'Restaurants', 1, '#F59E0B'),
    groupCat(4, 'Shopping', null, '#EC4899'),
    groupCat(5, 'Utilities', null, '#8B5CF6'),
  ]
  const mixed = [
    { category_id: 1, name: 'Food & Dining', amount: '30', complete: true },
    { category_id: 2, name: 'Groceries', amount: '380', complete: true },
    { category_id: 3, name: 'Restaurants', amount: '210', complete: true },
    { category_id: 4, name: 'Shopping', amount: '250', complete: true },
    { category_id: 5, name: 'Utilities', amount: '130', complete: true },
  ]
  const serve = (options: {
    cats?: unknown[]
    current?: (q: URLSearchParams) => unknown[]
    previous?: (q: URLSearchParams) => unknown[]
  } = {}) => server.use(
    http.get('*/categories', () => HttpResponse.json({ data: options.cats ?? catalog, total: (options.cats ?? catalog).length })),
    http.get('*/dashboard/spend-by-category', ({ request }) => {
      const q = new URL(request.url).searchParams
      const current = q.get('from') === '2026-10-01'
      return HttpResponse.json({
        data: current
          ? (options.current ?? (() => mixed))(q)
          : (options.previous ?? (() => mixed))(q),
      })
    }),
    read('cash-flow', (q) => [flow(q.get('from')!, q.get('to')!, '0', q.get('from') === '2026-10-01' ? '1000' : '1000', '0')]),
  )

  const row = (scope: HTMLElement, name: string) => within(scope).getByText(name).closest('li') as HTMLElement

  it('shows one row per parent, expands its children and direct postings in place, and collapses without changing the total', async () => {
    serve()
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    const list = await within(band).findByRole('list')
    expect(within(list).getByText('Food & Dining')).toBeVisible()
    expect(row(list, 'Food & Dining')).toHaveTextContent('$620.00')
    expect(within(list).getByText('Shopping')).toBeVisible()
    expect(within(list).getByText('Utilities')).toBeVisible()
    expect(within(list).queryByText('Groceries')).toBeNull()
    expect(within(list).queryByText('Restaurants')).toBeNull()
    expect(within(list).queryByText(/Directly in/)).toBeNull()
    // Only groups with visible children get a disclosure button.
    const expand = within(list).getByRole('button', { name: 'Expand Food & Dining' })
    expect(expand).toHaveAttribute('aria-expanded', 'false')
    expect(within(list).queryByRole('button', { name: /Expand Shopping/ })).toBeNull()
    expect(within(list).queryByRole('button', { name: /Expand Utilities/ })).toBeNull()

    fireEvent.click(expand)
    const collapse = within(list).getByRole('button', { name: 'Collapse Food & Dining' })
    expect(collapse).toHaveAttribute('aria-expanded', 'true')
    expect(row(list, 'Food & Dining')).toHaveTextContent('$620.00')
    expect(row(list, 'Groceries')).toHaveTextContent('$380.00')
    expect(row(list, 'Restaurants')).toHaveTextContent('$210.00')
    expect(row(list, 'Directly in Food & Dining')).toHaveTextContent('$30.00')
    // Children follow their parent, before the next top-level group.
    const names = within(list).getAllByRole('listitem').map((li) => li.textContent ?? '')
    expect(names.findIndex((t) => t.startsWith('Food & Dining'))).toBeLessThan(names.findIndex((t) => t.startsWith('Groceries')))
    expect(names.findIndex((t) => t.startsWith('Directly in Food & Dining'))).toBeLessThan(names.findIndex((t) => t.startsWith('Shopping')))

    fireEvent.click(collapse)
    expect(within(list).queryByText('Groceries')).toBeNull()
    expect(within(list).queryByText('Directly in Food & Dining')).toBeNull()
    expect(row(list, 'Food & Dining')).toHaveTextContent('$620.00')
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(list).getByText('Groceries')).toBeVisible()
  })

  it('finds a parent in the catalog when only its children have data and hides the direct row when there is none', async () => {
    serve({ current: () => [
      { category_id: 2, name: 'Groceries', amount: '380', complete: true },
      { category_id: 3, name: 'Restaurants', amount: '210', complete: true },
      { category_id: 4, name: 'Shopping', amount: '250', complete: true },
    ] })
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    const list = await within(band).findByRole('list')
    expect(row(list, 'Food & Dining')).toHaveTextContent('$590.00')
    expect(within(list).getByRole('link', { name: 'Food & Dining transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(row(list, 'Groceries')).toHaveTextContent('$380.00')
    expect(row(list, 'Restaurants')).toHaveTextContent('$210.00')
    expect(within(list).queryByText(/Directly in/)).toBeNull()
  })

  it('links a parent to the whole group, a child to itself and a direct posting to the parent alone; household has no links', async () => {
    serve()
    const first = renderPage(<InsightsPage />)
    const band = await card('Spending')
    const list = await within(band).findByRole('list')
    expect(within(list).getByRole('link', { name: 'Food & Dining transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    expect(within(list).getByRole('link', { name: 'Shopping transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=4&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(list).getByRole('link', { name: 'Groceries transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=2&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    expect(within(list).getByRole('link', { name: 'Restaurants transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=3&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    expect(within(list).getByRole('link', { name: 'Directly in Food & Dining transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    first.unmount()

    resetStores()
    setHouseholdScope(1)
    serve()
    renderPage(<InsightsPage />)
    const shared = await card('Spending')
    const sharedList = await within(shared).findByRole('list')
    fireEvent.click(within(sharedList).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(sharedList).getByText('Groceries')).toBeVisible()
    expect(within(shared).getAllByRole('link').map((link) => link.getAttribute('aria-label'))).toEqual(['Spending report'])
  })

  it('ranks and groups Others by parent, keeps expanded children in place', async () => {
    const extras = [
      ...mixed,
      { category_id: 6, name: 'Insurance', amount: '100', complete: true },
      { category_id: 7, name: 'Health', amount: '90', complete: true },
      { category_id: 8, name: 'Travel', amount: '80', complete: true },
      { category_id: 9, name: 'Personal Care', amount: '70', complete: true },
    ]
    const moreCatalog = [...catalog, groupCat(6, 'Insurance', null, '#06B6D4'), groupCat(7, 'Health', null, '#84CC16'), groupCat(8, 'Travel', null, '#F97316'), groupCat(9, 'Personal Care', null, '#EF4444')]
    serve({ cats: moreCatalog, current: () => extras })
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    const list = await within(band).findByRole('list')
    // Seven top-level groups: five largest slices and two others.
    expect(row(list, 'Food & Dining')).toHaveTextContent('$620.00')
    expect(within(list).getByText('2 others')).toBeVisible()
    expect(within(list).getByText('Utilities')).toBeVisible()
    expect(within(list).queryByText('Personal Care')).toBeNull()
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(row(list, 'Groceries')).toHaveTextContent('$380.00')
    // Expanded rows do not change the ranking or the Others bucket.
    expect(within(list).getByText('2 others')).toBeVisible()
    expect(within(list).getByText('Utilities')).toBeVisible()
    expect(within(list).queryByText('Personal Care')).toBeNull()
    expect(within(list).getAllByText('$620.00')).toHaveLength(1)
  })

  it('groups the Trend comparison by parent after aggregating each period, including previous-only groups', async () => {
    serve({
      current: () => [
        { category_id: 1, name: 'Food & Dining', amount: '30', complete: true },
        { category_id: 2, name: 'Groceries', amount: '380', complete: true },
        { category_id: 4, name: 'Shopping', amount: '100', complete: true },
      ],
      previous: () => [
        { category_id: 1, name: 'Food & Dining', amount: '10', complete: true },
        { category_id: 2, name: 'Groceries', amount: '100', complete: true },
        { category_id: 3, name: 'Restaurants', amount: '200', complete: true },
        { category_id: 8, name: 'Travel', amount: '150', complete: true },
      ],
    })
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    fireEvent.click(await within(band).findByRole('button', { name: 'Trend' }))
    const list = await within(band).findByRole('list', { name: /Change from/ })
    // Travel is only in the previous period and is explained as a parent group.
    expect(row(list, 'Travel')).toHaveTextContent('$0.00')
    expect(row(list, 'Travel')).toHaveTextContent('−$150.00')
    expect(row(list, 'Travel')).toHaveTextContent('▼ 100%')
    expect(within(list).getByRole('link', { name: 'Travel transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=8&from=2026-09-01&to=2026-09-30&currency=USD',
    )
    expect(row(list, 'Food & Dining')).toHaveTextContent('$410.00')
    expect(row(list, 'Food & Dining')).toHaveTextContent('+$100.00')
    expect(within(list).queryByText('Groceries')).toBeNull()
    expect(within(list).getByRole('link', { name: 'Food & Dining transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(row(list, 'Groceries')).toHaveTextContent('$380.00')
    expect(row(list, 'Groceries')).toHaveTextContent('+$280.00')
    expect(row(list, 'Restaurants')).toHaveTextContent('$0.00')
    expect(row(list, 'Restaurants')).toHaveTextContent('−$200.00')
    expect(row(list, 'Directly in Food & Dining')).toHaveTextContent('$30.00')
    expect(row(list, 'Directly in Food & Dining')).toHaveTextContent('+$20.00')
    expect(within(list).getByRole('link', { name: 'Restaurants transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=3&from=2026-09-01&to=2026-09-30&currency=USD',
    )
    expect(within(list).getByRole('link', { name: 'Directly in Food & Dining transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&from=2026-10-01&to=2026-10-30&currency=USD',
    )
  })

  const offsettingRows = [
    { category_id: 2, name: 'Groceries', amount: '100', complete: true },
    { category_id: 3, name: 'Restaurants', amount: '-100', complete: true },
  ]
  const currentGroupHref = '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-10-01&to=2026-10-30&currency=USD'
  const previousGroupHref = '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-09-01&to=2026-09-30&currency=USD'

  it.each([
    { situation: 'no previous rows', current: offsettingRows, previous: [], href: currentGroupHref },
    { situation: 'previous spending', current: offsettingRows, previous: offsettingRows.slice(0, 1), href: currentGroupHref },
    { situation: 'only previous activity', current: [], previous: offsettingRows, href: previousGroupHref },
  ])('links a zero-net Trend group to its transactions with $situation', async ({ current, previous, href }) => {
    serve({ current: () => current, previous: () => previous })
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    fireEvent.click(await within(band).findByRole('button', { name: 'Trend' }))
    const list = await within(band).findByRole('list', { name: /Change from/ })
    expect(row(list, 'Food & Dining')).toHaveTextContent('$0.00')
    expect(within(list).getByRole('link', { name: 'Food & Dining transactions' })).toHaveAttribute('href', href)
  })

  it('keeps both periods in the comparison when current spending nets to zero', async () => {
    serve({ current: () => offsettingRows, previous: () => offsettingRows.slice(0, 1) })
    server.use(read('cash-flow', (q) => [flow(q.get('from')!, q.get('to')!, '0', q.get('from') === '2026-10-01' ? '0' : '100', '0')]))
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /less spent.*Food & Dining −\$100\.00/ }))
    const compare = within(await screen.findByRole('dialog', { name: 'Food & Dining' }))
    expect(compare.getByRole('link', { name: 'View transactions' })).toHaveAttribute('href', currentGroupHref)
    expect(compare.getByRole('link', { name: 'Transactions of Sep 1 – Sep 30, 2026' })).toHaveAttribute('href', previousGroupHref)
  })

  it('explains a previous-only parent and its children with links to the previous period and their own scope', async () => {
    serve({
      current: () => [{ category_id: 4, name: 'Shopping', amount: '500', complete: true }],
      previous: () => [
        { category_id: 2, name: 'Groceries', amount: '300', complete: true },
        { category_id: 3, name: 'Restaurants', amount: '100', complete: true },
        { category_id: 4, name: 'Shopping', amount: '500', complete: true },
      ],
    })
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    fireEvent.click(await within(band).findByRole('button', { name: 'Trend' }))
    const list = await within(band).findByRole('list', { name: /Change from/ })
    expect(row(list, 'Food & Dining')).toHaveTextContent('$0.00')
    expect(row(list, 'Food & Dining')).toHaveTextContent('−$400.00')
    expect(within(list).getByRole('link', { name: 'Food & Dining transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-09-01&to=2026-09-30&currency=USD',
    )
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(row(list, 'Groceries')).toHaveTextContent('$0.00')
    expect(within(list).getByRole('link', { name: 'Groceries transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=2&from=2026-09-01&to=2026-09-30&currency=USD',
    )
    expect(row(list, 'Restaurants')).toHaveTextContent('$0.00')
    expect(within(list).getByRole('link', { name: 'Restaurants transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=3&from=2026-09-01&to=2026-09-30&currency=USD',
    )
    expect(within(list).queryByText(/Directly in/)).toBeNull()
    // The parent's own link follows the same previous-only rule, and a row
    // with current spending still uses the current period.
    expect(within(list).getByRole('link', { name: 'Shopping transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=4&from=2026-10-01&to=2026-10-30&currency=USD',
    )
  })

  it('names the largest parent move in What stands out and links both compare periods to the whole group', async () => {
    serve({
      current: () => [
        { category_id: 1, name: 'Food & Dining', amount: '30', complete: true },
        { category_id: 2, name: 'Groceries', amount: '330', complete: true },
        { category_id: 3, name: 'Restaurants', amount: '200', complete: true },
        { category_id: 4, name: 'Shopping', amount: '250', complete: true },
      ],
      previous: () => [
        { category_id: 1, name: 'Food & Dining', amount: '50', complete: true },
        { category_id: 2, name: 'Groceries', amount: '250', complete: true },
        { category_id: 3, name: 'Restaurants', amount: '100', complete: true },
        { category_id: 4, name: 'Shopping', amount: '250', complete: true },
      ],
    })
    server.use(read('cash-flow', (q) => [flow(q.get('from')!, q.get('to')!, '0', q.get('from') === '2026-10-01' ? '810' : '650', '0')]))
    renderPage(<InsightsPage />)
    const lines = within(await screen.findByRole('region', { name: 'What stands out' }))
    const line = lines.getByRole('button', { name: /^\$160\.00 more spent.*Food & Dining \+\$160\.00 vs/ })
    expect(line).toBeVisible()
    fireEvent.click(line)
    const compare = within(await screen.findByRole('dialog', { name: 'Food & Dining' }))
    expect(compare.getByText('$560.00')).toBeVisible()
    expect(compare.getByText('$400.00')).toBeVisible()
    expect(compare.getByRole('link', { name: 'View transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-10-01&to=2026-10-30&currency=USD',
    )
    expect(compare.getByRole('link', { name: 'Transactions of Sep 1 – Sep 30, 2026' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-09-01&to=2026-09-30&currency=USD',
    )
  })

  it('explains a previous-only parent or child from the compare detail with its previous-period transactions', async () => {
    serve({
      current: () => [{ category_id: 4, name: 'Shopping', amount: '700', complete: true }],
      previous: () => [
        { category_id: 2, name: 'Groceries', amount: '300', complete: true },
        { category_id: 3, name: 'Restaurants', amount: '100', complete: true },
        { category_id: 4, name: 'Shopping', amount: '500', complete: true },
      ],
    })
    server.use(read('cash-flow', (q) => [flow(q.get('from')!, q.get('to')!, '0', q.get('from') === '2026-10-01' ? '700' : '900', '0')]))
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /less spent.*Food & Dining −\$400\.00/ }))
    const compare = within(await screen.findByRole('dialog', { name: 'Food & Dining' }))
    expect(compare.getByText('$0.00')).toBeVisible()
    expect(compare.getByText('$400.00')).toBeVisible()
    const links = compare.getAllByRole('link').map((a) => [a.getAttribute('aria-label') ?? a.textContent, a.getAttribute('href')])
    expect(links).toEqual([
      ['Transactions of Sep 1 – Sep 30, 2026', '/transactions?spending=1&category_id=1&subcategory_ids=2%2C3&from=2026-09-01&to=2026-09-30&currency=USD'],
    ])
  })

  it('keeps a parent subtotal with refunds and partial rows intact when expanded', async () => {
    serve({
      current: () => [
        { category_id: 2, name: 'Groceries', amount: '100', complete: true },
        { category_id: 3, name: 'Restaurants', amount: '-20', complete: false },
        { category_id: 1, name: 'Food & Dining', amount: '10', complete: true },
      ],
    })
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    const list = await within(band).findByRole('list')
    expect(band).toHaveTextContent(/without an exchange rate/i)
    expect(row(list, 'Food & Dining')).toHaveTextContent('$90.00')
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(row(list, 'Groceries')).toHaveTextContent('$100.00')
    expect(row(list, 'Restaurants')).toHaveTextContent('−$20.00')
    expect(row(list, 'Restaurants')).toHaveTextContent('net refund')
    expect(row(list, 'Directly in Food & Dining')).toHaveTextContent('$10.00')
  })

  it('keeps each expanded group across views and remounts for the same user and book, isolated per scope', async () => {
    const serveBoth = () => serve({
      current: () => mixed,
      previous: () => [
        { category_id: 1, name: 'Food & Dining', amount: '20', complete: true },
        { category_id: 2, name: 'Groceries', amount: '300', complete: true },
        { category_id: 3, name: 'Restaurants', amount: '180', complete: true },
        { category_id: 4, name: 'Shopping', amount: '200', complete: true },
      ],
    })
    serveBoth()
    const first = renderPage(<InsightsPage />)
    let band = await card('Spending')
    let list = await within(band).findByRole('list')
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))

    fireEvent.click(within(band).getByRole('button', { name: 'Merchants' }))
    fireEvent.click(within(band).getByRole('button', { name: 'Categories' }))
    expect(await within(band).findByText('Groceries')).toBeVisible()
    fireEvent.click(within(band).getByRole('button', { name: 'Trend' }))
    expect(await within(band).findByText('Groceries')).toBeVisible()
    fireEvent.click(within(band).getByRole('button', { name: 'Categories' }))
    first.unmount()

    // Same user and book after a trip to Reports: still expanded.
    const second = renderPage(<InsightsPage />)
    band = await card('Spending')
    list = await within(band).findByRole('list')
    expect(within(list).getByText('Groceries')).toBeVisible()
    expect(within(list).getByRole('button', { name: 'Collapse Food & Dining' })).toHaveAttribute('aria-expanded', 'true')
    second.unmount()

    // Another user starts collapsed.
    signInAs(2)
    serveBoth()
    const third = renderPage(<InsightsPage />)
    band = await card('Spending')
    list = await within(band).getByRole('list')
    expect(within(list).queryByText('Groceries')).toBeNull()
    expect(within(list).getByRole('button', { name: 'Expand Food & Dining' })).toHaveAttribute('aria-expanded', 'false')
    third.unmount()

    // The shared book is isolated from the personal expansion too.
    signInAs(1)
    setHouseholdScope(1)
    serveBoth()
    renderPage(<InsightsPage />)
    band = await card('Spending')
    list = await within(band).getByRole('list')
    expect(within(list).queryByText('Groceries')).toBeNull()
    expect(within(list).getByRole('button', { name: 'Expand Food & Dining' })).toHaveAttribute('aria-expanded', 'false')
  })

  it('drops stale expanded groups when a period no longer has them and keeps valid ones', async () => {
    serve({
      current: () => mixed,
      previous: () => [{ category_id: 4, name: 'Shopping', amount: '500', complete: true }],
    })
    server.use(read('cash-flow', (q) => [flow(q.get('from')!, q.get('to')!, '0', q.get('from') === '2026-10-01' ? '1000' : '500', '0')]))
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    let list = await within(band).findByRole('list')
    fireEvent.click(within(list).getByRole('button', { name: 'Expand Food & Dining' }))
    expect(within(list).getByText('Groceries')).toBeVisible()

    pick('Last month')
    await waitFor(() => expect(within(band).getByText('Shopping')).toBeVisible())
    list = within(band).getByRole('list')
    expect(within(list).queryByText('Food & Dining')).toBeNull()
    expect(within(list).queryByText('Groceries')).toBeNull()
    expect(row(list, 'Shopping')).toHaveTextContent('$500.00')

    pick('This month')
    await waitFor(() => expect(within(band).getByText('Food & Dining')).toBeVisible())
    list = within(band).getByRole('list')
    expect(await within(list).findByText('Groceries')).toBeVisible()
  })
})

describe('InsightsPage household sharing levels', () => {
  beforeEach(() => { resetStores() })

  it('names merchants and recurring charges of accounts shared for reports only, with the transactions behind them', async () => {
    setHouseholdScope(1)
    const queries: URLSearchParams[] = []
    server.use(
      http.get('*/dashboard/top-merchants', () => HttpResponse.json({
        data: [
          { merchant: 'Cafe Read', amount: '80', count: 2, complete: true },
          { merchant: 'Quiet Bistro', amount: '40', count: 1, complete: true },
        ],
      })),
      http.get('*/dashboard/recurring', () => HttpResponse.json({ data: [{
        merchant: 'Quiet Gym', cadence: 'monthly', last_amount: '25', monthly_equivalent: '25', reported_monthly: '25', currency: 'USD',
        last_date: '2026-10-05', next_expected_date: '2026-11-05', status: 'active',
      }], total: 1 })),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        queries.push(query)
        return HttpResponse.json({
          from: query.get('from'), to: query.get('to'), direction: 'spending', group_by: 'merchant', currency: 'USD',
          data: [], total: 0, limit: 25, offset: 0, amount_total: '300', reports_only_amount: '300',
        })
      }),
    )
    renderPage(<InsightsPage />)
    const spending = await card('Spending')
    fireEvent.click(within(spending).getByRole('button', { name: 'Merchants' }))
    const list = await within(spending).findByRole('list', { name: 'Top merchants' })
    expect(within(list).getByText('Quiet Bistro').closest('li')).toHaveTextContent('40.00')

    const recurring = await card('Recurring charges')
    fireEvent.click(await within(recurring).findByRole('button', { name: 'Quiet Gym transactions' }))
    const drawer = await screen.findByRole('dialog', { name: 'Quiet Gym' })
    expect(await within(drawer).findByText('From accounts shared for reports only')).toBeVisible()
    expect(queries[0].get('scope')).toBe('household')
    expect(queries[0].get('group_key')).toBe('merchant:Quiet Gym')
  })

  it.each([
    ['Recurring charges', 'Quiet Gym'],
    ['Spending', 'Groceries'],
  ])('brings the recurring charges up to date after an edit behind %s, without closing anything', async (heading, name) => {
    setHouseholdScope(1)
    let moved = false
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    const own = { ...fx.transactions[0], id: 601, account_id: fx.accounts[0].id, merchant_name: 'Quiet Gym', description: 'Quiet Gym', description_clean: 'Quiet Gym', amount: '-25', category_id: 1 }
    server.use(
      http.get('*/dashboard/recurring', async () => {
        if (moved) await gate
        return HttpResponse.json({ data: moved ? [] : [{
          merchant: 'Quiet Gym', cadence: 'monthly', last_amount: '25', monthly_equivalent: '25', reported_monthly: '25', currency: 'USD',
          last_date: '2026-10-05', next_expected_date: '2026-11-05', status: 'active',
        }] })
      }),
      http.get('*/reports/transactions', ({ request }) => {
        const query = new URL(request.url).searchParams
        return HttpResponse.json({
          from: query.get('from'), to: query.get('to'), direction: 'spending', group_by: query.get('group_by'), currency: 'USD',
          data: [{ transaction_id: 601, date: '2026-10-05', merchant: 'Quiet Gym', account_id: own.account_id, account_name: 'Checking', amount: '25', categories: ['Groceries'], refund: false, split: false }],
          total: 1, limit: 25, offset: 0, amount_total: '25', reports_only_amount: '0',
        })
      }),
      http.get('*/transactions', () => HttpResponse.json({ data: [own], total: 1 })),
      http.patch('*/transactions/601', () => {
        moved = true
        return json({ ...own, category_id: 2 })
      }),
    )
    renderPage(<InsightsPage />)
    const recurring = await card('Recurring charges')
    fireEvent.click(await within(await card(heading)).findByRole('button', { name: `${name} transactions` }))
    const list = await screen.findByRole('dialog', { name })
    fireEvent.click(await within(list).findByRole('button', { name: /Quiet Gym/ }))
    const drawer = await screen.findByRole('dialog', { name: 'Transaction Quiet Gym' })
    fireEvent.click(within(drawer).getByRole('button', { name: 'Category for Quiet Gym' }))
    fireEvent.click(within(drawer).getAllByRole('option').find((option) => option.getAttribute('aria-selected') !== 'true')!)
    await waitFor(() => expect(moved).toBe(true))
    expect(list).toBeInTheDocument()
    fireEvent.click(within(drawer).getByRole('button', { name: 'Close' }))
    fireEvent.click(within(list).getByRole('button', { name: 'Back to report' }))
    expect(recurring).toHaveTextContent('Quiet Gym')
    release()
    await waitFor(() => expect(recurring).toHaveTextContent('No recurring charges detected yet.'))
    expect(recurring).toBeInTheDocument()
  })
})

// #1287: the slow summary and net-worth chart each wait in their own card
// instead of holding the rest of Insights, and changing the days only touches
// the cards that follow the dates.
describe('InsightsPage progressive cards', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows the other cards while the summary is still loading, then fills in net worth', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(http.get('*/dashboard/summary', async () => {
      await gate
      return HttpResponse.json({ data: fx.dashboardSummary })
    }))
    renderPage(<InsightsPage />)

    expect(await within(await card('Asset allocation')).findByText(/\$10,000\.00/)).toBeVisible()
    expect(await within(await card('Recurring charges')).findByText('Netflix')).toBeVisible()
    expect(within(await card('Accounts')).getByText('Checking')).toBeVisible()
    const cash = await card('Cash flow')
    expect(within(cash).queryByRole('status')).toBeNull()
    expect(cash).toHaveTextContent('$5,000.00')
    const spending = await card('Spending')
    expect(within(spending).queryByRole('status')).toBeNull()
    expect(spending).toHaveTextContent('Groceries')
    expect(await card('Budgets')).toHaveTextContent('Groceries')
    const net = await card('Net worth')
    expect(within(net).getByRole('status')).toHaveTextContent('Loading…')
    expect(net).toHaveAttribute('aria-busy', 'true')

    release()
    await waitFor(() => expect(net).toHaveTextContent('$10,000.00'))
    expect(within(net).queryByRole('status')).toBeNull()
    expect(net).toHaveAttribute('aria-busy', 'false')
  })

  it('shows the other cards while net worth is late, then draws the line in its own card', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(http.get('*/dashboard/net-worth', async () => {
      await gate
      return json(fx.netWorthTrend)
    }))
    renderPage(<InsightsPage />)

    expect(await within(await card('Spending')).findByText('Groceries')).toBeVisible()
    expect(within(await card('Cash flow')).queryByRole('status')).toBeNull()
    expect(within(await card('Asset allocation')).getByText(/\$10,000\.00/)).toBeVisible()
    expect(within(await card('Budgets')).queryByRole('status')).toBeNull()
    const net = await card('Net worth')
    expect(within(net).getByRole('status')).toHaveTextContent('Loading…')
    expect(net).toHaveAttribute('aria-busy', 'true')

    release()
    await waitFor(() => expect(net).toHaveTextContent('$10,000.00'))
    await waitFor(() => expect(net).toHaveAttribute('aria-busy', 'false'))
    expect(within(net).queryByRole('status')).toBeNull()
  })

  it('keeps the other cards when net worth fails, and says so only in the net worth card', async () => {
    server.use(http.get('*/dashboard/net-worth', () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })))
    renderPage(<InsightsPage />)

    const net = await card('Net worth')
    expect(await within(net).findByRole('alert')).toHaveTextContent(/Couldn’t load net worth/)
    expect(within(await card('Cash flow')).queryByRole('alert')).toBeNull()
    expect(await within(await card('Spending')).findByText('Groceries')).toBeVisible()
    expect(within(await card('Budgets')).queryByRole('alert')).toBeNull()
    expect(within(await card('Asset allocation')).getByText(/\$10,000\.00/)).toBeVisible()
    expect(screen.getAllByRole('alert')).toHaveLength(1)
    expect(screen.queryByText(/No net worth|No spending in these days|No income or spending/)).toBeNull()
  })

  it('updates only the date-driven cards when the period changes', async () => {
    const asked: string[] = []
    const record = ({ request }: { request: Request }) => {
      const url = new URL(request.url)
      if (!url.pathname.includes('/dashboard/') && !url.pathname.includes('/savings-goals')) return
      asked.push(url.pathname.replace('/api/v1', ''))
    }
    server.events.on('request:start', record)
    renderPage(<InsightsPage />)
    await within(await card('Spending')).findByText('Groceries')
    await within(await card('Asset allocation')).findByText(/\$10,000\.00/)
    asked.length = 0

    pick('Last month')
    await waitFor(() => expect(asked.length).toBeGreaterThan(0))
    await waitFor(() => expect(within(screen.getByRole('heading', { name: 'Cash flow' }).closest('section') as HTMLElement).queryByRole('status')).toBeNull())
    server.events.removeListener('request:start', record)

    for (const notDate of ['/dashboard/allocation', '/dashboard/accounts', '/dashboard/recurring', '/dashboard/summary', '/savings-goals']) {
      expect(asked).not.toContain(notDate)
    }
    expect(asked.some((p) => p === '/dashboard/net-worth' || p === '/dashboard/cash-flow' || p === '/dashboard/spend-by-category')).toBe(true)
    expect(await within(await card('Asset allocation')).findByText(/\$10,000\.00/)).toBeVisible()
    expect(within(await card('Accounts')).getByText('Checking')).toBeVisible()
    expect(within(await card('Goals')).getByText('Emergency fund')).toBeVisible()
  })

  it('fits the loaded, loading and failed cards in a 390px column', async () => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false, media: query, onchange: null,
      addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent() { return false },
    }) as unknown as MediaQueryList)
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(
      http.get('*/dashboard/summary', async () => { await gate; return HttpResponse.json({ data: fx.dashboardSummary }) }),
      http.get('*/dashboard/net-worth', () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })),
    )
    renderPage(<InsightsPage />)
    await within(await card('Asset allocation')).findByText(/\$10,000\.00/)
    for (const section of document.querySelectorAll<HTMLElement>('section[aria-label]')) {
      expect(section.className).toContain('min-w-0')
      for (const el of section.querySelectorAll<HTMLElement>('*')) {
        expect(el.style.minWidth === '' || parseInt(el.style.minWidth, 10) <= 390).toBe(true)
        expect(el.style.width === '' || el.style.width.endsWith('%') || parseInt(el.style.width, 10) <= 390).toBe(true)
      }
    }
    // The loading placeholder keeps the net worth card in the same column
    // until the summary arrives.
    const net = await card('Net worth')
    expect(within(net).getByRole('status')).toHaveTextContent('Loading…')
    release()
    await waitFor(() => expect(net).toHaveTextContent('$10,000.00'))
    expect(within(await card('Asset allocation')).getByText(/\$10,000\.00/)).toBeVisible()
  })
})

describe('InsightsPage household account ledger', () => {
  beforeEach(() => {
    resetStores()
  })
  const base = { user_id: 1, account_id: 1, asset_id: 1, kind: 'flow', source: 'manual', description_clean: null,
    merchant_name: null, transaction_date: '2026-10-10', created_at: '2026-10-10T00:00:00Z', updated_at: '2026-10-10T00:00:00Z' }
  const sharedAccounts = [
    { name: 'Shared Checking', account_id: 71, account_type: 'checking', currency: 'USD', balance: '900', complete: true, owner_user_id: 2, visibility: 'full_read' },
    { name: 'Reports Savings', account_id: 72, account_type: 'savings', currency: 'USD', balance: '400', complete: true, owner_user_id: 2, visibility: 'reports_only' },
  ]

  it('opens a fully visible shared account’s whole ledger read-only and pages through it', async () => {
    setHouseholdScope(1)
    const calls: URLSearchParams[] = []
    server.use(
      http.get('*/dashboard/accounts', () => HttpResponse.json({ data: sharedAccounts, total: 2 })),
      http.get('*/household/accounts/:id/transactions', ({ request, params }) => {
        const query = new URL(request.url).searchParams
        calls.push(query)
        expect(params.id).toBe('71')
        const offset = Number(query.get('offset') ?? 0)
        const data = offset === 0 ? [
          { ...base, id: 71, category_id: 1, amount: '-42.50', merchant_name: 'Corner Cafe', tags: ['trip'], transaction_date: '2026-10-12' },
          { ...base, id: 72, kind: 'opening_balance', source: 'system', amount: '1000', merchant_name: 'Opening', splits: [{ id: 1, transaction_id: 72, category_id: 1, amount: '-20' }, { id: 2, transaction_id: 72, category_id: 1, amount: '1020' }] },
        ] : [
          { ...base, id: 73, category_id: null, amount: '-250', merchant_name: 'Card payment', transaction_date: '2026-10-01' },
        ]
        return HttpResponse.json({ data, total: 3, limit: 50, offset })
      }),
    )
    renderPage(<InsightsPage />)
    const accounts = (await screen.findByRole('heading', { name: 'Accounts' })).closest('section') as HTMLElement
    const checking = (await within(accounts).findByText('Shared Checking')).closest('li') as HTMLElement
    const savings = within(accounts).getByText('Reports Savings').closest('li') as HTMLElement
    expect(within(savings).queryByRole('button')).toBeNull()
    fireEvent.click(await within(checking).findByRole('button', { name: 'Shared Checking transactions' }))

    const drawer = await screen.findByRole('dialog', { name: 'Shared Checking' })
    expect(drawer).toHaveTextContent('Shared fully visible · Read-only')
    expect(drawer).toHaveTextContent('Every entry in this account, including transfers, repayments, trades and opening balances.')
    const table = await within(drawer).findByRole('table', { name: 'Transactions' })
    expect(within(table).getByText('Corner Cafe')).toBeVisible()
    expect(table).toHaveTextContent('Groceries')
    expect(table).toHaveTextContent('trip')
    expect(table).toHaveTextContent('Opening balance')
    expect(table).toHaveTextContent('Split · 2 categories')
    // Read-only: no category pickers, edit buttons or row links.
    expect(within(table).queryAllByRole('button')).toHaveLength(0)
    expect(within(table).queryByRole('combobox')).toBeNull()
    expect(within(table).queryByRole('link')).toBeNull()
    expect(within(table).queryByRole('columnheader', { name: 'Details' })).toBeNull()
    expect(calls[0].get('limit')).toBe('50')
    expect(calls[0].get('offset')).toBe('0')

    fireEvent.click(within(drawer).getByRole('button', { name: 'Load more' }))
    expect(await within(table).findByText('Card payment')).toBeVisible()
    expect(calls[1].get('offset')).toBe('2')
    expect(within(drawer).queryByRole('button', { name: 'Load more' })).toBeNull()
    // Other kinds of entries can be read, and the Close button ends the view.
    expect(table).toHaveTextContent('Uncategorized')
    fireEvent.click(within(drawer).getByRole('button', { name: 'Done' }))
    expect(screen.queryByRole('dialog', { name: 'Shared Checking' })).toBeNull()
  })

  it('shows a retry when the ledger fails and an empty state when the account has no entries', async () => {
    setHouseholdScope(1)
    let fail = true
    server.use(
      http.get('*/dashboard/accounts', () => HttpResponse.json({ data: [sharedAccounts[0]], total: 1 })),
      http.get('*/household/accounts/:id/transactions', () => fail
        ? HttpResponse.json({ error: 'offline' }, { status: 502 })
        : HttpResponse.json({ data: [], total: 0, limit: 50, offset: 0 })),
    )
    renderPage(<InsightsPage />)
    const accounts = (await screen.findByRole('heading', { name: 'Accounts' })).closest('section') as HTMLElement
    fireEvent.click(await within(accounts).findByRole('button', { name: 'Shared Checking transactions' }))
    const drawer = await screen.findByRole('dialog', { name: 'Shared Checking' })
    expect(await within(drawer).findByText(/Couldn’t load this account’s transactions/)).toBeVisible()
    fail = false
    fireEvent.click(within(drawer).getByRole('button', { name: 'Retry' }))
    expect(await within(drawer).findByText('No transactions in this account.')).toBeVisible()
  })

  it('prompts a household with no shared accounts to choose them in Household settings', async () => {
    setHouseholdScope(1)
    server.use(http.get('*/dashboard/accounts', () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<InsightsPage />)
    const accounts = (await screen.findByRole('heading', { name: 'Accounts' })).closest('section') as HTMLElement
    expect(await within(accounts).findByRole('link', { name: 'Choose which accounts to share in Household settings' })).toHaveAttribute('href', '/settings/household')
  })

  it('prompts a member who joined a household that already shares accounts, until one of their own is shared', async () => {
    setHouseholdScope(1)
    let shared = [sharedAccounts[0]]
    server.use(http.get('*/dashboard/accounts', () => HttpResponse.json({ data: shared, total: shared.length })))
    const prompt = { name: 'Choose which accounts to share in Household settings' }
    const { unmount } = renderPage(<InsightsPage />)
    let accounts = (await screen.findByRole('heading', { name: 'Accounts' })).closest('section') as HTMLElement
    expect(await within(accounts).findByText('Shared Checking')).toBeVisible()
    expect(within(accounts).getByText(/None of your accounts are shared yet/)).toBeVisible()
    expect(within(accounts).getByRole('link', prompt)).toHaveAttribute('href', '/settings/household')
    unmount()

    shared = [sharedAccounts[0], { ...sharedAccounts[1], account_id: fx.account1.id, owner_user_id: 1, visibility: 'full_read' }]
    renderPage(<InsightsPage />)
    // What was shown before the sharing changed is gone with it.
    accounts = (await screen.findByText('Reports Savings')).closest('section') as HTMLElement
    expect(within(accounts).getByRole('heading', { name: 'Accounts' })).toBeVisible()
    expect(within(accounts).queryByRole('link', prompt)).toBeNull()
  })

  it('opens the reader’s own accounts as in their own book and lists those not shared for them alone', async () => {
    setHouseholdScope(1)
    const mine = { ...fx.account1, name: 'My Checking' }
    server.use(
      http.get('*/accounts', () => HttpResponse.json({ data: [mine, { ...mine, id: 9, name: 'Private Cash' }], total: 2 })),
      http.get('*/dashboard/accounts', () => HttpResponse.json({
        data: [...sharedAccounts, { ...sharedAccounts[0], account_id: mine.id, name: mine.name, owner_user_id: 1 }], total: 3,
      })),
    )
    renderPage(<InsightsPage />)
    const accounts = (await screen.findByRole('heading', { name: 'Accounts' })).closest('section') as HTMLElement
    expect(await within(accounts).findByRole('link', { name: 'My Checking transactions' })).toHaveAttribute('href', '/accounts/1')
    expect(within(accounts).getByRole('heading', { name: 'Not shared' })).toBeVisible()
    expect(within(accounts).getByText('Only you see these. They are not in household figures.')).toBeVisible()
    expect(within(accounts).getByRole('link', { name: 'Private Cash transactions' })).toHaveAttribute('href', '/accounts/9')
  })
})
