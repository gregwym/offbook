import { beforeEach, describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import * as fx from '../test/fixtures'
import { InsightsPage } from './InsightsPage'
import { currentMonth, monthLabel, monthWindow, shiftMonth, shortMonth } from '../lib/month'
import { dayBefore } from '../lib/spendingLink'

// A card is the section under its heading.
const card = async (name: string) => (await screen.findByRole('heading', { name })).closest('section') as HTMLElement
const openTrend = async () => fireEvent.click(within(await card('Spending')).getByRole('button', { name: 'Trend' }))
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
        data: [{ month: currentMonth() + '-01', inflow: '0', outflow: '0', net: '0', complete: false }],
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
    expect(band).not.toHaveTextContent('No spending in this period')
  })

  it('labels household trend and merchant amounts in yen and marks unpriced reports', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/dashboard/summary', () => HttpResponse.json({
        data: { ...fx.dashboardSummary, net_worth_currency: 'JPY' },
      })),
      http.get('*/dashboard/category-trend', () => HttpResponse.json({
        data: [{ category_id: 1, name: 'Travel food', months: [], this_month: '2800',
          trailing_average: '1000', trailing_months: 1, complete: false }],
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

  it('shows the page while recurring charges are still loading, then fills them in (#814)', async () => {
    let release!: () => void
    const gate = new Promise<void>((resolve) => (release = resolve))
    server.use(
      http.get('*/dashboard/recurring', async () => {
        await gate
        return HttpResponse.json({ data: fx.recurring, total: fx.recurring.length })
      }),
    )
    renderPage(<InsightsPage />)
    const recurring = await card('Recurring charges')
    expect(within(recurring).getByRole('status')).toHaveTextContent('Loading…')
    expect(recurring).not.toHaveTextContent('No recurring charges detected yet.')
    release()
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
    server.use(
      http.get('*/dashboard/summary', () =>
        HttpResponse.json({
          data: { ...fx.dashboardSummary, period: { key: 'current_month', from: '2026-10-01T00:00:00Z', to: '2026-11-01T00:00:00Z' } },
        }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await open('Spending details')).toHaveTextContent('Oct 1 – Oct 31, 2026')
  })
})

// #618: a single known month-end reads as where history starts, not a line.
describe('InsightsPage net-worth history start', () => {
  beforeEach(() => {
    resetStores()
  })

  it('names the start month instead of drawing a one-point line', async () => {
    server.use(
      http.get('*/dashboard/net-worth', () =>
        HttpResponse.json({ data: [{ date: '2026-10-31', total: '2600.10', complete: true }], total: 1 }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByText(/History starts October 2026/)).toBeInTheDocument()
    expect(screen.queryByText(/No trend data yet/)).toBeNull()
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

const twoPoints = [
  { date: '2026-09-30', total: '2500.00', complete: true },
  { date: '2026-10-31', total: '2600.10', complete: true },
]

describe('InsightsPage net-worth range selector', () => {
  beforeEach(() => {
    resetStores()
  })

  // A book that starts this month has one month-end but several days.
  it('reads the days of a first month from its one month-end', async () => {
    const days = [{ date: '2026-10-29', total: '2500.00', complete: true }, { date: '2026-10-30', total: '2600.10', complete: true }]
    server.use(
      http.get('*/dashboard/net-worth', ({ request }) => {
        const data = new URL(request.url).searchParams.get('interval') === 'day' ? days : [{ ...days[1], date: '2026-10-31' }]
        return HttpResponse.json({ data, total: data.length })
      }),
    )
    renderPage(<InsightsPage />)
    const net = await card('Net worth')
    expect(await within(net).findByText('History starts October 2026. Choose 3M to read it day by day.')).toBeInTheDocument()
    fireEvent.click(within(net).getByRole('button', { name: '3M' }))
    expect(await within(net).findByRole('slider', { name: 'Net worth' })).toHaveAttribute('aria-valuemax', '1')
  })

  it('leaves the range selector out while there is no reading at all', async () => {
    server.use(http.get('*/dashboard/net-worth', () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<InsightsPage />)
    expect(await screen.findByText(/No trend data yet/)).toBeInTheDocument()
    expect(screen.queryByRole('group', { name: 'Net worth date range' })).toBeNull()
  })

  it('keeps the selector after picking a range that returns one point, so the user can switch back', async () => {
    let calls = 0
    server.use(
      http.get('*/dashboard/net-worth', () => {
        calls += 1
        return HttpResponse.json(
          calls === 1 ? { data: twoPoints, total: 2 } : { data: [twoPoints[1]], total: 1 },
        )
      }),
    )
    renderPage(<InsightsPage />)
    await screen.findByRole('group', { name: 'Net worth date range' })
    fireEvent.click(screen.getByRole('button', { name: '3M' }))
    expect(await screen.findByText(/History starts October 2026/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '3M' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByRole('button', { name: '1Y' })).toBeInTheDocument()
  })

  // A short range is read finely and a long one coarsely, always from real
  // points: a day, a week, a month, and a quarter picked from the months.
  it.each([
    ['3M', '3:day', 'Daily'],
    ['6M', '6:week', 'Weekly'],
    ['3Y', '36:month', 'Quarterly'],
  ])('asks for the points that suit %s', async (range, request, label) => {
    const requested: string[] = []
    const points = Array.from({ length: 36 }, (_, i) => ({ date: `${shiftMonth('2026-10', i - 35)}-28`, total: String(1000 + i), complete: true }))
    server.use(
      http.get('*/dashboard/net-worth', ({ request: r }) => {
        const p = new URL(r.url).searchParams
        requested.push(`${p.get('months')}:${p.get('interval')}`)
        return HttpResponse.json({ data: points, total: points.length })
      }),
    )
    renderPage(<InsightsPage />)
    const net = await card('Net worth')
    fireEvent.click(within(net).getByRole('button', { name: range }))
    expect(await within(net).findByText(label)).toBeInTheDocument()
    expect(requested).toEqual(['12:month', request])
    // 36 months draw 13 points in quarters: each quarter's end and the latest.
    expect(within(net).getByRole('slider')).toHaveAttribute('aria-valuemax', range === '3Y' ? '13' : '35')
  })

  it('reads a point without leaving the page and opens the details on it', async () => {
    const kinds = (cash: string) => [{ kind: 'fiat', value: cash, complete: true }]
    server.use(
      http.get('*/dashboard/net-worth', () => HttpResponse.json({
        data: [
          { date: '2026-08-31', total: '1000', complete: true, by_kind: kinds('1000') },
          { date: '2026-09-30', total: '1200', complete: true, by_kind: kinds('1200') },
          { date: '2026-10-31', total: '1500', complete: true, by_kind: kinds('1500') },
        ],
        total: 3,
      })),
    )
    renderPage(<InsightsPage />)
    const net = await card('Net worth')
    const chart = await within(net).findByRole('slider', { name: 'Net worth' })
    fireEvent.keyDown(chart, { key: 'ArrowLeft' })
    expect(chart).toHaveAttribute('aria-valuetext', 'September 2026: $1,200.00')
    expect(net).toHaveTextContent('$1,200.00')
    expect(screen.queryByRole('dialog')).toBeNull()

    const details = await open('Net worth details')
    expect(within(details).getByRole('table', { name: 'By asset class' })).toHaveTextContent('+$200.00')
    // Escape lets the point go first, and closes the drawer after that.
    fireEvent.keyDown(within(details).getByRole('slider'), { key: 'Escape' })
    expect(within(details).getByRole('table', { name: 'By asset class' })).toHaveTextContent('+$500.00')
  })

  it('refetches only the trend with the chosen months and marks it pressed', async () => {
    const requested: string[] = []
    server.use(
      http.get('*/dashboard/net-worth', ({ request }) => {
        requested.push(new URL(request.url).searchParams.get('months') ?? '')
        return HttpResponse.json({ data: twoPoints, total: 2 })
      }),
    )
    renderPage(<InsightsPage />)
    const group = await screen.findByRole('group', { name: 'Net worth date range' })
    expect(screen.getByRole('button', { name: '1Y' })).toHaveAttribute('aria-pressed', 'true')

    fireEvent.click(screen.getByRole('button', { name: '3M' }))
    await waitFor(() => expect(requested).toContain('3'))
    expect(screen.getByRole('button', { name: '3M' })).toHaveAttribute('aria-pressed', 'true')
    expect(group).toBeInTheDocument()
  })

  it('keeps the previous series and shows an error when the range fetch fails', async () => {
    server.use(http.get('*/dashboard/net-worth', () => HttpResponse.json({ data: twoPoints, total: 2 })))
    renderPage(<InsightsPage />)
    await screen.findByRole('group', { name: 'Net worth date range' })
    server.use(
      http.get('*/dashboard/net-worth', () =>
        HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 }),
      ),
    )
    fireEvent.click(screen.getByRole('button', { name: '6M' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/Couldn.t load that range/)
    expect(screen.getByRole('button', { name: '1Y' })).toHaveAttribute('aria-pressed', 'true')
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
    renderPage(<InsightsPage />)
    await open('Net worth details')
    const row = screen.getByRole('rowheader', { name: 'Stocks' }).closest('tr') as HTMLElement
    expect(row).toHaveTextContent('150.00')
    expect(screen.getByRole('rowheader', { name: /^Cash/ }).closest('tr')).toHaveTextContent('500.00')
    // #524: storage codes never reach the user.
    expect(screen.queryByRole('rowheader', { name: /fiat|equity/i })).toBeNull()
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
      balance: '200', complete: true, owner_user_id: 2, visibility: 'balance_only' }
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
            { date: '2026-03-31T00:00:00Z', total: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
            {
              date: '2026-05-31T00:00:00Z',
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
    renderPage(<InsightsPage />)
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
    const details = await open('Spending details')
    const bar = within(details).getByText('Shopping').closest('li')!.querySelector('.meter > span') as HTMLElement
    expect(bar.style.width).toBe('0%')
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
    const band = await open('Spending details')
    const row = (await within(band).findByText('Groceries')).closest('li') as HTMLElement
    expect(row).toHaveTextContent('130.00')
    expect(row).not.toHaveTextContent('net refund')
    expect((row.querySelector('.meter > span') as HTMLElement).style.width).toBe('100%')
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
    server.use(
      http.get('*/dashboard/summary', () =>
        HttpResponse.json({
          data: {
            ...fx.dashboardSummary,
            period: { key: 'current_month', from: '2026-07-01T00:00:00Z', to: '2026-08-01T00:00:00Z' },
          },
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    expect(await within(band).findByRole('link', { name: 'Groceries transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&from=2026-07-01&to=2026-07-31',
    )
    fireEvent.click(within(band).getByRole('button', { name: 'Merchants' }))
    expect(within(band).getByRole('link', { name: 'Whole Foods transactions' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&merchant=Whole+Foods&from=2026-07-01&to=2026-07-31',
    )
    const budgets = within(await card('Budgets')).getAllByRole('link', { name: /budget transactions$/ })
    expect(budgets[0].getAttribute('href')).toMatch(/^\/transactions\?spending=1&category_id=1/)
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

  it('renders household spending without drill-down links', async () => {
    setHouseholdScope(1)
    renderPage(<InsightsPage />)
    const band = await card('Spending')
    await within(band).findByText('Groceries')
    expect(within(band).queryAllByRole('link')).toHaveLength(0)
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

// #607: personal spending steps back a month for the month-end review.
describe('InsightsPage spending month stepper', () => {
  beforeEach(() => {
    resetStores()
  })

  const prev = shiftMonth(currentMonth(), -1)
  const prevWindow = monthWindow(prev)

  it('loads the earlier month for categories and merchants and drills into that month', async () => {
    const requested: { path: string; from: string | null; to: string | null }[] = []
    const trendMonths: (string | null)[] = []
    const record = (request: Request) => {
      const u = new URL(request.url)
      requested.push({ path: u.pathname, from: u.searchParams.get('from'), to: u.searchParams.get('to') })
    }
    server.use(
      http.get('*/dashboard/spend-by-category', ({ request }) => {
        record(request)
        const past = new URL(request.url).searchParams.get('from') != null
        return HttpResponse.json({
          data: [{ category_id: 7, name: past ? 'Travel' : 'Groceries', amount: past ? '410.250000000000000000' : '120.000000000000000000' }],
          total: 1,
        })
      }),
      http.get('*/dashboard/top-merchants', ({ request }) => {
        record(request)
        const past = new URL(request.url).searchParams.get('from') != null
        return HttpResponse.json({
          data: [{ merchant: past ? 'Air Canada' : 'Whole Foods', amount: '410.250000000000000000', count: 1 }],
          total: 1,
        })
      }),
      http.get('*/dashboard/category-trend', ({ request }) => {
        const month = new URL(request.url).searchParams.get('month')
        trendMonths.push(month)
        const item = month
          ? { category_id: 7, name: 'Travel', this_month: '410.250000000000000000', trailing_average: '205.125000000000000000', trailing_months: 5 }
          : { category_id: 3, name: 'Groceries', this_month: '120.000000000000000000', trailing_average: '150.000000000000000000', trailing_months: 5 }
        return HttpResponse.json({ data: [{ ...item, months: [] }], total: 1 })
      }),
    )
    renderPage(<InsightsPage />)
    const nav = await screen.findByRole('navigation', { name: 'Spending month' })
    expect(within(nav).getByRole('button', { name: 'Next month' })).toBeDisabled()
    const band = nav.closest('section') as HTMLElement
    const show = (view: string) => fireEvent.click(within(band).getByRole('button', { name: view }))
    const trendOf = (month: string) => within(band).getByRole('list', { name: `${monthLabel(month)} vs. average` })
    await within(band).findByRole('link', { name: 'Groceries transactions' })
    show('Trend')
    expect(trendOf(currentMonth())).toHaveTextContent('Groceries$120.00▼ 20%')
    show('Categories')

    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    const travel = await screen.findByRole('link', { name: 'Travel transactions' })
    // Cash flow and spending are about the same month.
    expect(screen.getByRole('navigation', { name: 'Cash flow month' })).toHaveTextContent(shortMonth(prev))
    // The trend list follows the stepper too (#611): that month vs. the months before it.
    show('Trend')
    expect(trendOf(prev)).toHaveTextContent('Travel$410.25▲ 100%')
    expect(trendMonths).toEqual([null, prev])
    expect(requested).toContainEqual({ path: '/api/v1/dashboard/spend-by-category', ...prevWindow })
    expect(requested).toContainEqual({ path: '/api/v1/dashboard/top-merchants', ...prevWindow })

    const to = dayBefore(prevWindow.to)
    expect(travel.getAttribute('href')).toBe(`/transactions?spending=1&category_id=7&from=${prevWindow.from}&to=${to}`)
    show('Merchants')
    expect(screen.getByRole('link', { name: 'Air Canada transactions' }).getAttribute('href')).toBe(
      `/transactions?spending=1&merchant=Air+Canada&from=${prevWindow.from}&to=${to}`,
    )

    fireEvent.click(within(nav).getByRole('button', { name: 'This month' }))
    expect(await within(band).findByRole('link', { name: 'Whole Foods transactions' })).toBeInTheDocument()
    expect(within(nav).getByRole('button', { name: 'Next month' })).toBeDisabled()
  })

  it('says which cards could not be read instead of calling them empty, and reads them again', async () => {
    const boom = () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
    server.use(
      http.get('*/dashboard/recurring', boom, { once: true }),
      http.get('*/dashboard/cash-flow', boom, { once: true }),
      http.get('*/dashboard/spend-by-category', boom, { once: true }),
      http.get('*/budgets/spend', boom, { once: true }),
    )
    renderPage(<InsightsPage />)
    await waitFor(() => expect(screen.getAllByRole('alert')).toHaveLength(4))
    expect(screen.queryByText(/No recurring charges|No active budgets|No spending in this period|Not enough history/)).toBeNull()
    const recurring = within(await card('Recurring charges')).getByRole('alert')
    expect(recurring).toHaveTextContent('Couldn’t load recurring charges.')

    fireEvent.click(within(recurring).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  })

  it('shows an inline error with Retry when the earlier month fails, keeping the page healthy', async () => {
    let fail = true
    server.use(
      http.get('*/dashboard/spend-by-category', ({ request }) => {
        if (new URL(request.url).searchParams.get('from') == null) {
          return HttpResponse.json({ data: fx.spendByCategory, total: 1 })
        }
        if (fail) return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
        return HttpResponse.json({ data: [{ category_id: 9, name: 'Dining', amount: '55.000000000000000000' }], total: 1 })
      }),
    )
    renderPage(<InsightsPage />)
    const nav = await screen.findByRole('navigation', { name: 'Spending month' })
    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    const alert = await within(await card('Spending')).findByRole('alert')
    expect(alert).toHaveTextContent(`Couldn’t load spending for ${monthLabel(prev)}`)
    expect(screen.getByText(/asset allocation/i)).toBeInTheDocument()

    fail = false
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Dining')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('leads Cash flow back to this month while a bar stays picked and without any history', async () => {
    const cur = currentMonth()
    const money = { inflow: '100.000000000000000000', outflow: '40.000000000000000000', net: '60.000000000000000000' }
    let empty = false
    server.use(http.get('*/dashboard/cash-flow', ({ request }) => {
      const month = new URL(request.url).searchParams.get('month') ?? cur
      const data = month !== cur && empty ? [] : [shiftMonth(month, -1), month].map((m) => ({ month: `${m}-01`, ...money }))
      return HttpResponse.json({ data, total: data.length })
    }))
    renderPage(<InsightsPage />)
    const flow = await card('Cash flow')
    const nav = within(flow).getByRole('navigation', { name: 'Cash flow month' })
    const backToThisMonth = async () => {
      fireEvent.click(within(flow).getByRole('button', { name: 'This month' }))
      await waitFor(() => expect(nav).toHaveTextContent(shortMonth(cur)))
      expect(within(flow).queryByRole('button', { name: 'This month' })).toBeNull()
    }

    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    await within(flow).findByLabelText(`${monthLabel(prev)} totals`)
    fireEvent.keyDown(within(flow).getByRole('slider'), { key: 'Home' })
    expect(within(flow).getByLabelText(`${monthLabel(shiftMonth(prev, -1))} totals`)).toBeInTheDocument()
    await backToThisMonth()

    empty = true
    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    expect(await within(flow).findByText('Not enough history yet.')).toBeInTheDocument()
    await backToThisMonth()
  })

  // #609: the month's income, spending and net, as figures that follow the stepper.
  it('shows the month totals for the current and an earlier month, with spending drilling in', async () => {
    const asked: (string | null)[] = []
    const cur = currentMonth()
    server.use(
      http.get('*/dashboard/cash-flow', ({ request }) => {
        const month = new URL(request.url).searchParams.get('month')
        asked.push(month)
        const row = month
          ? { month: `${month}-01`, inflow: '2400.100000000000000000', outflow: '2610.550000000000000000', net: '-210.450000000000000000' }
          : { month: `${cur}-01`, inflow: '5000.000000000000000000', outflow: '120.000000000000000000', net: '4880.000000000000000000' }
        return HttpResponse.json({ data: [row], total: 1 })
      }),
    )
    renderPage(<InsightsPage />)
    const current = await screen.findByLabelText(`${monthLabel(cur)} totals`)
    expect(current).toHaveTextContent('net+$4,880.00')
    expect(current).toHaveTextContent('Income$5,000.00')
    expect(current).toHaveTextContent('Spending$120.00')

    const nav = screen.getByRole('navigation', { name: 'Spending month' })
    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    const past = await screen.findByLabelText(`${monthLabel(prev)} totals`)
    expect(past).toHaveTextContent('Income$2,400.10')
    expect(past).toHaveTextContent('net−$210.45')
    expect(asked).toContain(prev)
    const details = await open('Spending details')
    expect(details).toHaveTextContent('Total spent$2,610.55')
    expect(within(details).getByRole('link', { name: `${monthLabel(prev)} spending transactions` })).toHaveAttribute(
      'href', `/transactions?spending=1&from=${prevWindow.from}&to=${dayBefore(prevWindow.to)}`,
    )
  })

  // #619: household Insights steps months like personal, with no
  // drill-through links.
  it('steps the household spending band back a month with the same tiles and titles', async () => {
    setHouseholdScope(1)
    const asked: Record<string, (string | null)[]> = { spend: [], cash: [], trend: [], merchants: [] }
    const cur = currentMonth()
    server.use(
      http.get('*/dashboard/spend-by-category', ({ request }) => {
        const from = new URL(request.url).searchParams.get('from')
        asked.spend.push(from)
        return HttpResponse.json({
          data: [{ category_id: 2, name: 'Dining', amount: from ? '310.40' : '55.00' }],
          total: 1,
        })
      }),
      http.get('*/dashboard/cash-flow', ({ request }) => {
        const month = new URL(request.url).searchParams.get('month')
        asked.cash.push(month)
        const row = month
          ? { month: `${month}-01`, inflow: '4100.000000000000000000', outflow: '310.400000000000000000', net: '3789.600000000000000000' }
          : { month: `${cur}-01`, inflow: '0', outflow: '55.000000000000000000', net: '-55.000000000000000000' }
        return HttpResponse.json({ data: [row], total: 1 })
      }),
      http.get('*/dashboard/category-trend', ({ request }) => {
        asked.trend.push(new URL(request.url).searchParams.get('month'))
        return HttpResponse.json({ data: [], total: 0 })
      }),
      http.get('*/dashboard/top-merchants', ({ request }) => {
        asked.merchants.push(new URL(request.url).searchParams.get('from'))
        return HttpResponse.json({ data: [], total: 0 })
      }),
    )
    renderPage(<InsightsPage />)
    const current = await screen.findByLabelText(`${monthLabel(cur)} totals`)
    expect(current).toHaveTextContent('Spending$55.00')

    const nav = screen.getByRole('navigation', { name: 'Spending month' })
    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    const past = await screen.findByLabelText(`${monthLabel(prev)} totals`)
    expect(past).toHaveTextContent('Income$4,100.00')
    expect(past).toHaveTextContent('Spending$310.40')
    expect(past).toHaveTextContent('net+$3,789.60')
    expect(asked.spend).toContain(prevWindow.from)
    expect(asked.cash).toContain(prev)
    expect(asked.trend).toContain(prev)
    expect(asked.merchants).toContain(prevWindow.from)
    // Aggregates only: no drill-through links in household scope.
    expect(await screen.findByText('Dining')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /transactions$/ })).toBeNull()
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
            { ...fx.budgetSpend1, budget_id: 2, category_id: 2, period: 'weekly', limit: '50', available: '50', spent: '60', remaining: '-10', pct: 1.2 },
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
    const ranges: string[] = []
    server.use(
      http.get('*/dashboard/net-worth', ({ request }) => {
        const months = new URL(request.url).searchParams.get('months') ?? ''
        ranges.push(months)
        const complete = months !== '36' || refreshes > 0
        return HttpResponse.json({ data: [{ ...twoPoints[0], complete }, twoPoints[1]], total: 2 })
      }),
      http.post('*/prices/refresh', () => {
        refreshes++
        return HttpResponse.json({
          data: { refreshed: 0, historical: 1, history_incomplete: gap && refreshes === 1, skipped: [] },
        })
      }),
    )
    renderPage(<InsightsPage />)
    fireEvent.click(await screen.findByRole('button', { name: '3Y' }))
    await screen.findByText(/those totals are partial/)
    fireEvent.click(screen.getByRole('button', { name: 'Refresh prices' }))
    await waitFor(() => expect(screen.queryByText(/those totals are partial/)).toBeNull())
    expect(ranges).toEqual(['12', '36', '36'])
    if (gap) {
      expect(screen.getByText(/Refresh again to retry/)).toBeVisible()
      fireEvent.click(screen.getByRole('button', { name: 'Refresh prices' }))
      await waitFor(() => expect(ranges).toEqual(['12', '36', '36', '36']))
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
            { ...fx.recurring[0], merchant: 'Netflix', monthly_equivalent: '15.49', last_amount: '15.49' },
            { ...fx.recurring[0], merchant: 'Spotify', monthly_equivalent: '10.99', last_amount: '10.99' },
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

// #658: the income-vs-spending chart is readable without a mouse, follows the
// month stepper, and a book with no history shows no empty chart.
describe('InsightsPage income vs. spending trend', () => {
  beforeEach(() => {
    resetStores()
  })

  const series = (through: string) =>
    [5, 4, 3, 2, 1, 0].map((back, i) => {
      const m = shiftMonth(through, -back)
      return {
        month: `${m}-01`,
        inflow: `${1000 + i}.000000000000000000`,
        outflow: `${900 + i * 10}.250000000000000000`,
        net: `${100 - i * 9}.750000000000000000`,
      }
    })

  it('reads each month in place and follows the stepper', async () => {
    const cur = currentMonth()
    const prev = shiftMonth(cur, -1)
    const asked: (string | null)[] = []
    server.use(
      http.get('*/dashboard/cash-flow', ({ request }) => {
        const p = new URL(request.url).searchParams
        asked.push(`${p.get('months')}:${p.get('month')}`)
        const rows = series(p.get('month') ?? cur)
        return HttpResponse.json({ data: rows, total: rows.length })
      }),
    )
    renderPage(<InsightsPage />)
    const flow = await card('Cash flow')
    const chart = await within(flow).findByRole('slider', { name: 'Income and spending' })
    expect(chart).toHaveAttribute('aria-valuetext', `${monthLabel(cur)}: income $1,005.00, spending $950.25, net $55.75`)

    // Reading an earlier month shows its figures in place; the page stays on this month.
    fireEvent.keyDown(chart, { key: 'Home' })
    const first = shiftMonth(cur, -5)
    expect(within(flow).getByLabelText(`${monthLabel(first)} totals`)).toHaveTextContent('net · ' + monthLabel(first) + '+$100.75')
    expect(screen.getByRole('navigation', { name: 'Spending month' })).toHaveTextContent(shortMonth(cur))
    fireEvent.pointerDown(document.body)
    expect(within(flow).getByLabelText(`${monthLabel(cur)} totals`)).toHaveTextContent('Income$1,005.00')

    // The window then ends at the stepped-to month.
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Spending month' })).getByRole('button', { name: 'Previous month' }))
    await waitFor(() => expect(asked).toContain(`6:${prev}`))
    await waitFor(() => expect(within(flow).getByRole('slider')).toHaveAttribute('aria-valuetext', expect.stringContaining(monthLabel(prev))))
  })

  it('lists every month in the details, each with the transactions behind its spending', async () => {
    const cur = currentMonth()
    server.use(http.get('*/dashboard/cash-flow', () => HttpResponse.json({ data: series(cur), total: 6 })))
    renderPage(<InsightsPage />)
    const table = await within(await open('Cash flow details')).findByRole('table', { name: 'Month by month' })
    expect(within(table).getAllByRole('rowheader').map((h) => h.textContent)).toEqual([0, 1, 2, 3, 4, 5].map((back) => monthLabel(shiftMonth(cur, -back))))
    const { from, to } = monthWindow(cur)
    expect(within(table).getByRole('link', { name: `${monthLabel(cur)} spending transactions` })).toHaveAttribute(
      'href', `/transactions?spending=1&from=${from}&to=${dayBefore(to)}`,
    )
  })

  it('shows "Not enough history yet." instead of an empty chart for a new book', async () => {
    const cur = currentMonth()
    server.use(
      http.get('*/dashboard/cash-flow', () => {
        const rows = [5, 4, 3, 2, 1, 0].map((b) => ({ month: `${shiftMonth(cur, -b)}-01`, inflow: '0', outflow: '0', net: '0' }))
        return HttpResponse.json({ data: rows, total: rows.length })
      }),
    )
    renderPage(<InsightsPage />)
    const flow = await card('Cash flow')
    expect(await within(flow).findByText('Not enough history yet.')).toBeInTheDocument()
    expect(within(flow).queryByRole('slider')).toBeNull()
  })

  it('starts at the first month with activity instead of listing earlier months as 0.00 (#692)', async () => {
    const cur = currentMonth()
    const start = shiftMonth(cur, -1)
    server.use(
      http.get('*/dashboard/cash-flow', () => {
        const rows = [5, 4, 3, 2, 1, 0].map((b) =>
          b > 1
            ? { month: `${shiftMonth(cur, -b)}-01`, inflow: '0', outflow: '0', net: '0' }
            : { month: `${shiftMonth(cur, -b)}-01`, inflow: '2500.000000000000000000', outflow: '198.800000000000000000', net: '2301.200000000000000000' },
        )
        return HttpResponse.json({ data: rows, total: rows.length })
      }),
    )
    renderPage(<InsightsPage />)
    const flow = await card('Cash flow')
    expect(await within(flow).findByText(`History starts ${monthLabel(start)}.`)).toBeInTheDocument()
    expect(within(flow).getByRole('slider')).toHaveAttribute('aria-valuemax', '1')
  })
})

describe('InsightsPage month vs. average (#692)', () => {
  beforeEach(resetStores)
  const trend = (rows: Array<Record<string, unknown>>) =>
    server.use(
      http.get('*/dashboard/category-trend', () =>
        HttpResponse.json({ data: rows.map((r) => ({ months: [], ...r })), total: rows.length }),
      ),
    )
  const listOf = async () =>
    openTrend().then(() => card('Spending'))

  it('says there is nothing to compare when the book has no earlier month', async () => {
    trend([{ category_id: 3, name: 'Groceries', this_month: '113.550000000000000000', trailing_average: '0', trailing_months: 0 }])
    renderPage(<InsightsPage />)
    const list = await listOf()
    await waitFor(() => expect(list).toHaveTextContent('No earlier month to compare with yet'))
    expect(within(list).queryByText('Groceries')).toBeNull()
  })

  it('marks a category with no earlier spend "new" and names the months averaged', async () => {
    trend([
      { category_id: 3, name: 'Groceries', this_month: '140.000000000000000000', trailing_average: '70.000000000000000000', trailing_months: 3 },
      { category_id: 8, name: 'Pets', this_month: '12.340000000000000000', trailing_average: '0', trailing_months: 3 },
    ])
    renderPage(<InsightsPage />)
    const list = await listOf()
    await waitFor(() => expect(list).toHaveTextContent('Groceries$140.00▲ 100%'))
    expect(list).toHaveTextContent('Pets$12.34new')
    expect(list).toHaveTextContent('Compared with the average of the previous 3 months.')
  })
})


describe('InsightsPage month in progress vs. typical (#695)', () => {
  const trend = (rows: Array<Record<string, unknown>>) =>
    server.use(
      http.get('*/dashboard/category-trend', () =>
        HttpResponse.json({ data: rows.map((r) => ({ months: [], ...r })), total: rows.length }),
      ),
    )
  const listOf = async () =>
    openTrend().then(() => card('Spending'))
  const partial = { trailing_months: 3, partial_month: true, elapsed_days: 3, days_in_month: 30 }

  it('compares month-to-date with the pro-rated average, not the full month', async () => {
    trend([
      { category_id: 3, name: 'Groceries', this_month: '30', trailing_average: '300', expected_by_now: '30', ...partial },
      { category_id: 4, name: 'Dining', this_month: '45', trailing_average: '300', expected_by_now: '30', ...partial },
      { category_id: 5, name: 'Fuel', this_month: '15', trailing_average: '300', expected_by_now: '30', ...partial },
      { category_id: 6, name: 'Uncategorized', this_month: '0', trailing_average: '50', expected_by_now: '5', ...partial },
    ])
    renderPage(<InsightsPage />)
    const list = await listOf()
    await waitFor(() => expect(list).toHaveTextContent('Groceries$30.00on pace'))
    expect(list).not.toHaveTextContent('90%')
    expect(list).toHaveTextContent('Dining$45.00▲ 50%')
    expect(list).toHaveTextContent('Fuel$15.00▼ 50%')
    // Nothing spent yet this month: neutral, never a green ▼ 100%.
    expect(list).toHaveTextContent('Uncategorized$0.00nothing yet')
    expect(list).not.toHaveTextContent('100%')
    expect(list).toHaveTextContent('So far vs. typical by this date: the average of the previous 3 months, scaled to 3 of 30 days.')
  })
})
