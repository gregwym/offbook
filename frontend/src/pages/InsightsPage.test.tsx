import { beforeEach, describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores, setHouseholdScope } from '../test/testUtils'
import * as fx from '../test/fixtures'
import { InsightsPage } from './InsightsPage'
import { currentMonth, monthLabel, monthWindow, shiftMonth } from '../lib/month'
import { dayBefore } from '../lib/spendingLink'

describe('InsightsPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('keeps a month visible when all shared spending lacks a historical rate', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/h/dashboard', () => HttpResponse.json({
        data: { ...fx.householdDashboard, net_worth_currency: 'JPY' },
      })),
      http.get('*/h/insights/cash-flow', () => HttpResponse.json({
        data: [{ month: currentMonth() + '-01', inflow: '0', outflow: '0', net: '0', complete: false }],
      })),
      http.get('*/h/insights/spend-by-category', () => HttpResponse.json({
        data: [{ category_id: 1, name: 'Travel food', amount: '0', complete: false }],
      })),
    )
    renderPage(<InsightsPage />)
    const notice = await screen.findByText(/transactions without an exchange rate/i)
    const band = notice.closest('section')
    expect(band).toHaveTextContent('Travel food')
    expect(band).toHaveTextContent('0 JPY')
    expect(band).toHaveTextContent('partial')
    expect(band).not.toHaveTextContent('No spending in this period')
  })

  it('labels household trend and merchant amounts in yen and marks unpriced reports', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/h/dashboard', () => HttpResponse.json({
        data: { ...fx.householdDashboard, net_worth_currency: 'JPY' },
      })),
      http.get('*/h/insights/category-trend', () => HttpResponse.json({
        data: [{ category_id: 1, name: 'Travel food', months: [], this_month: '2800',
          trailing_average: '1000', trailing_months: 1, complete: false }],
      })),
      http.get('*/h/insights/top-merchants', () => HttpResponse.json({
        data: [{ merchant: 'Travel market', amount: '2800', count: 3, complete: false }],
      })),
    )
    renderPage(<InsightsPage />)
    const trend = (await screen.findByText('Travel food')).closest('li')
    const merchant = (await screen.findByText('Travel market')).closest('li')
    for (const row of [trend, merchant]) {
      expect(row).toHaveTextContent('2,800 JPY')
      expect(row?.closest('ul')?.parentElement).toHaveTextContent(/without an exchange rate/i)
    }
    expect(trend).not.toHaveTextContent('%')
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
    const heading = await screen.findByRole('heading', { name: 'Recurring charges' })
    const recurring = heading.closest('div')!.parentElement!
    expect(within(recurring).getByRole('status')).toHaveTextContent('Loading…')
    expect(recurring).not.toHaveTextContent('No recurring charges detected yet.')
    release()
    expect(await within(recurring).findByText('Netflix')).toBeInTheDocument()
    expect(within(recurring).queryByRole('status')).not.toBeInTheDocument()
  })
})

// #617: the net-worth card is about balance — cash flow lives only in the
// Spending card's month tiles — and the footer reads as an inclusive range.
describe('InsightsPage net-worth card and period footer', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows no income/spending line on the personal net-worth card', async () => {
    renderPage(<InsightsPage />)
    const band = (await screen.findByText('Net worth', { selector: 'div' })).closest('section') as HTMLElement
    expect(within(band).queryByText(/income/i)).toBeNull()
    expect(within(band).queryByText(/spending/i)).toBeNull()
  })

  it('shows no income/spending line on the household net-worth card', async () => {
    setHouseholdScope(1)
    renderPage(<InsightsPage />)
    const band = (await screen.findByText('Net worth', { selector: 'div' })).closest('section') as HTMLElement
    expect(within(band).queryByText(/income/i)).toBeNull()
    expect(within(band).queryByText(/spending/i)).toBeNull()
  })

  it('formats the exclusive period window as an inclusive range', async () => {
    server.use(
      http.get('*/dashboard/summary', () =>
        HttpResponse.json({
          data: { ...fx.dashboardSummary, period: { key: 'current_month', from: '2026-10-01T00:00:00Z', to: '2026-11-01T00:00:00Z' } },
        }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByText('This period: Oct 1 – Oct 31, 2026')).toBeInTheDocument()
    expect(screen.queryByText(/2026-11-01/)).toBeNull()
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
    expect(screen.queryByRole('button', { name: /set price/i })).toBeNull()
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

  // #629: one month-end can't be re-ranged, so the selector waits for two.
  it('hides the range selector while there is only one month-end', async () => {
    server.use(
      http.get('*/dashboard/net-worth', () =>
        HttpResponse.json({ data: [{ date: '2026-10-31', total: '2600.10', complete: true }], total: 1 }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByText(/History starts October 2026/)).toBeInTheDocument()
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
    fireEvent.click(await screen.findByText('By asset class'))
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
    expect(band).toHaveTextContent('60.0%')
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
    server.use(http.get('*/h/insights/accounts', () => HttpResponse.json({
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
    const band = (await screen.findByRole('heading', { name: /accounts feeding this/i })).closest('section') as HTMLElement
    await waitFor(() => expect(within(band).getByText('Everyday')).toBeTruthy())
    expect(within(band).getByText('Checking')).toBeTruthy()
    expect(within(band).getByText('Manual')).toBeTruthy()
    expect(within(band).getAllByText('Credit card')).toHaveLength(2)
    expect(within(band).getByText('Chase')).toBeTruthy()
    expect(within(band).getByText('Linked bank')).toBeTruthy()
    expect(band.textContent).not.toMatch(/checking|credit_card|ins_\d|plaid/)
    expect(within(band).getByText('Rewards Card').closest('li')).toHaveTextContent('-12,341.70 USD')
  })
})

describe('InsightsPage household asset-class drill-in', () => {
  beforeEach(() => {
    resetStores()
  })

  it('shows household net worth and allocation in the household reporting currency', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/h/dashboard', () => HttpResponse.json({
        data: { ...fx.householdDashboard, net_worth: '11000', net_worth_currency: 'JPY' },
      })),
      http.get('*/h/insights/allocation', () => HttpResponse.json({
        data: [{ kind: 'fiat', value: '11000', complete: true }],
      })),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findAllByText('11,000 JPY')).toHaveLength(2)
  })

  it('shows the by-asset-class breakdown in household scope from the aggregator', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/h/insights/net-worth', () =>
        HttpResponse.json({
          data: [
            { date: '2026-03-31T00:00:00Z', value: '1000', complete: true, by_kind: [{ kind: 'fiat', value: '1000', complete: true }] },
            {
              date: '2026-05-31T00:00:00Z',
              value: '1650',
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
    fireEvent.click(await screen.findByText('By asset class'))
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
    const bar = row.querySelector('.bg-indigo-400') as HTMLElement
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
    const band = (await screen.findByText(/spending by category/i)).closest('section') as HTMLElement
    const row = within(band).getAllByText('Groceries')[0].closest('li') as HTMLElement
    expect(row).toHaveTextContent('130.00')
    expect(row).not.toHaveTextContent('net refund')
    expect((row.querySelector('.bg-indigo-400') as HTMLElement).style.width).toBe('100%')
    // The Income category is not a spending row (the chart legend's "Income" is not a row).
    expect(within(band).queryByRole('link', { name: 'Income' })).toBeNull()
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
    const band = (await screen.findByText(/spending by category/i)).closest('section') as HTMLElement
    expect(within(band).getByRole('link', { name: 'Groceries' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&category_id=1&from=2026-07-01&to=2026-07-31',
    )
    expect(within(band).getByRole('link', { name: 'Whole Foods' })).toHaveAttribute(
      'href',
      '/transactions?spending=1&merchant=Whole+Foods&from=2026-07-01&to=2026-07-31',
    )
    const budgets = (await screen.findByText(/budgets · this period/i)).closest('div.rounded-lg') as HTMLElement
    await waitFor(() => expect(within(budgets).getAllByRole('link').some((a) => a.getAttribute('href')?.startsWith('/transactions?spending=1&category_id=1'))).toBe(true))
  })

  it('renders household spending without drill-down links', async () => {
    setHouseholdScope(1)
    renderPage(<InsightsPage />)
    const band = (await screen.findByText(/spending by category/i)).closest('section') as HTMLElement
    await waitFor(() => expect(within(band).queryAllByRole('link')).toHaveLength(0))
  })
})

describe('InsightsPage net-worth missing exchange rate', () => {
  beforeEach(() => {
    resetStores()
  })

  // #599: a partial headline names the currency with no rate and lets the
  // user enter it, instead of a Set price that can't pick a currency.
  it('names each unpriced asset and sets an exchange rate for a currency', async () => {
    const eur = { ...fx.assetUSD, id: 7, symbol: 'EUR', display_name: 'Euro' }
    let posted: { assetID: string; body: unknown } | null = null
    server.use(
      http.get('/api/v1/dashboard/summary', () =>
        HttpResponse.json({
          data: {
            ...fx.dashboardSummary,
            net_worth_complete: false,
            net_worth_currency: 'USD',
            net_worth_unpriced: [
              { asset_id: 7, symbol: 'EUR', kind: 'fiat' },
              { asset_id: 9, symbol: 'MYFUND', kind: 'fund' },
            ],
          },
        }),
      ),
      http.get('/api/v1/assets', () => HttpResponse.json({ data: [fx.assetUSD, eur], total: 2 })),
      http.post('/api/v1/assets/:id/prices', async ({ params, request }) => {
        posted = { assetID: String(params.id), body: await request.json() }
        return HttpResponse.json({ data: { id: 1 } }, { status: 201 })
      }),
    )
    renderPage(<InsightsPage />)

    expect(await screen.findByText('EUR → USD')).toBeTruthy()
    expect(screen.getByText(/Needs an exchange rate:/)).toBeTruthy()
    expect(screen.getByText('MYFUND')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Set price for MYFUND' })).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Set exchange rate for EUR' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('Set exchange rate for EUR')).toBeTruthy()
    expect(within(dialog).queryByText('Symbol')).toBeNull()
    fireEvent.change(within(dialog).getByLabelText('1 EUR in USD'), { target: { value: '1.08' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Set rate' }))

    await waitFor(() => expect(posted).not.toBeNull())
    expect(posted!.assetID).toBe('7')
    expect(posted!.body).toMatchObject({ price: '1.08' })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it.each([false, true])('respects household completeness without naming hidden holdings (complete=%s)', async (complete) => {
    setHouseholdScope(1)
    server.use(
      http.get('/api/v1/h/dashboard', () => HttpResponse.json({
        data: {
          ...fx.householdDashboard,
          net_worth: complete ? '144' : '100',
          net_worth_currency: 'USD',
          net_worth_complete: complete,
          net_worth_unpriced: [],
        },
      })),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByText('Net worth')).closest('section')!
    expect(band).toHaveTextContent(complete ? '144.00 USD' : '100.00 USD')
    expect(within(band).queryByText('partial') !== null).toBe(!complete)
    expect(band).not.toHaveTextContent(/balances unconfirmed|Needs a price|Needs an exchange rate/i)
    expect(within(band).queryByRole('button', { name: /^Set (price|exchange rate) for/ })).toBeNull()
  })

  // An old price still counts, so its date is plain information.
  it.each(['personal', 'household'] as const)('shows the price date for an older price (%s)', async (scope) => {
    const [url, body] = scope === 'personal'
      ? ['/api/v1/dashboard/summary', fx.dashboardSummary]
      : ['/api/v1/h/dashboard', fx.householdDashboard]
    if (scope === 'household') setHouseholdScope(1)
    server.use(http.get(url, () => HttpResponse.json({
      data: { ...body, net_worth: '550', net_worth_currency: 'USD', net_worth_complete: true, net_worth_prices_from: '2026-01-05T21:00:00Z' },
    })))
    renderPage(<InsightsPage />)
    const band = (await screen.findByText('Net worth')).closest('section')!
    expect(band).toHaveTextContent(/550\.00 USD\s*Oldest price Jan 5/)
    expect(within(band).queryByText('partial')).toBeNull()
  })

  // #601: the household headline names the missing rate in the household
  // reporting currency, and Set rate writes exactly that pair.
  it('names a household unpriced currency and sets the rate into its quote', async () => {
    setHouseholdScope(1)
    const eur = { ...fx.assetUSD, id: 7, symbol: 'EUR', display_name: 'Euro' }
    let posted: { assetID: string; body: unknown } | null = null
    server.use(
      http.get('/api/v1/h/dashboard', () =>
        HttpResponse.json({
          data: {
            ...fx.householdDashboard,
            net_worth_complete: false,
            net_worth_unpriced: [{ asset_id: 7, symbol: 'EUR', kind: 'fiat', quote: 'CAD', quote_asset_id: 4 }],
          },
        }),
      ),
      http.get('/api/v1/assets', () => HttpResponse.json({ data: [fx.assetUSD, eur], total: 2 })),
      http.post('/api/v1/assets/:id/prices', async ({ params, request }) => {
        posted = { assetID: String(params.id), body: await request.json() }
        return HttpResponse.json({ data: { id: 1 } }, { status: 201 })
      }),
    )
    renderPage(<InsightsPage />)

    expect(await screen.findByText('EUR → CAD')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Set exchange rate for EUR' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('1 EUR in CAD'), { target: { value: '1.5' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Set rate' }))

    await waitFor(() => expect(posted).not.toBeNull())
    expect(posted!.assetID).toBe('7')
    expect(posted!.body).toMatchObject({ price: '1.5', quote_asset_id: 4 })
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
    await within(band).findByRole('link', { name: 'Groceries' })
    const trendOf = (month: string) => screen.getByText(`${monthLabel(month)} vs. average`).parentElement as HTMLElement
    expect(trendOf(currentMonth())).toHaveTextContent('Groceries120.00 USD▼ 20%')

    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    const travel = await screen.findByRole('link', { name: 'Travel' })
    expect(screen.getByRole('heading', { name: `Spending by category · ${monthLabel(prev)}` })).toBeInTheDocument()
    expect(screen.getByText(`Top merchants · ${monthLabel(prev)}`)).toBeInTheDocument()
    // The trend list follows the stepper too (#611): that month vs. the months before it.
    expect(trendOf(prev)).toHaveTextContent('Travel410.25 USD▲ 100%')
    expect(screen.queryByText(`${monthLabel(currentMonth())} vs. average`)).toBeNull()
    expect(trendMonths).toEqual([null, prev])
    expect(requested).toContainEqual({ path: '/api/v1/dashboard/spend-by-category', ...prevWindow })
    expect(requested).toContainEqual({ path: '/api/v1/dashboard/top-merchants', ...prevWindow })

    const to = dayBefore(prevWindow.to)
    expect(travel.getAttribute('href')).toBe(`/transactions?spending=1&category_id=7&from=${prevWindow.from}&to=${to}`)
    expect(screen.getByRole('link', { name: 'Air Canada' }).getAttribute('href')).toBe(
      `/transactions?spending=1&merchant=Air+Canada&from=${prevWindow.from}&to=${to}`,
    )

    fireEvent.click(within(nav).getByRole('button', { name: 'This month' }))
    expect(await within(band).findByRole('link', { name: 'Groceries' })).toBeInTheDocument()
    expect(within(nav).getByRole('button', { name: 'Next month' })).toBeDisabled()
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
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(`Couldn’t load spending for ${monthLabel(prev)}`)
    expect(screen.getByText(/asset allocation/i)).toBeInTheDocument()

    fail = false
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Dining')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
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
    expect(current).toHaveTextContent('Income5,000.00 USD')
    expect(current).toHaveTextContent('Spending120.00 USD')
    expect(current).toHaveTextContent('Net4,880.00 USD')
    expect(current).toHaveTextContent('Kept after spending')

    const nav = screen.getByRole('navigation', { name: 'Spending month' })
    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    const past = await screen.findByLabelText(`${monthLabel(prev)} totals`)
    expect(past).toHaveTextContent('Income2,400.10 USD')
    expect(past).toHaveTextContent('Net-210.45 USD')
    expect(past).toHaveTextContent('Spent more than came in')
    expect(asked).toContain(prev)
    const link = within(past).getByRole('link', { name: '2,610.55 USD' })
    expect(link.getAttribute('href')).toBe(`/transactions?spending=1&from=${prevWindow.from}&to=${dayBefore(prevWindow.to)}`)
  })

  // #619: household Insights steps months like personal, from the
  // aggregator's month-anchored endpoints, with no drill-through links.
  it('steps the household spending band back a month with the same tiles and titles', async () => {
    setHouseholdScope(1)
    const asked: Record<string, (string | null)[]> = { spend: [], cash: [], trend: [], merchants: [] }
    const cur = currentMonth()
    server.use(
      http.get('*/h/insights/spend-by-category', ({ request }) => {
        const from = new URL(request.url).searchParams.get('from')
        asked.spend.push(from)
        return HttpResponse.json({
          data: [{ category_id: 2, name: 'Dining', amount: from ? '310.40' : '55.00' }],
          total: 1,
        })
      }),
      http.get('*/h/insights/cash-flow', ({ request }) => {
        const month = new URL(request.url).searchParams.get('month')
        asked.cash.push(month)
        const row = month
          ? { month: `${month}-01`, inflow: '4100.000000000000000000', outflow: '310.400000000000000000', net: '3789.600000000000000000' }
          : { month: `${cur}-01`, inflow: '0', outflow: '55.000000000000000000', net: '-55.000000000000000000' }
        return HttpResponse.json({ data: [row], total: 1 })
      }),
      http.get('*/h/insights/category-trend', ({ request }) => {
        asked.trend.push(new URL(request.url).searchParams.get('month'))
        return HttpResponse.json({ data: [], total: 0 })
      }),
      http.get('*/h/insights/top-merchants', ({ request }) => {
        asked.merchants.push(new URL(request.url).searchParams.get('from'))
        return HttpResponse.json({ data: [], total: 0 })
      }),
    )
    renderPage(<InsightsPage />)
    await screen.findByText(`Spending by category · ${monthLabel(cur)}`, { exact: false })
    const current = await screen.findByLabelText(`${monthLabel(cur)} totals`)
    expect(current).toHaveTextContent('Spending55.00 USD')
    expect(screen.getByText(`${monthLabel(cur)} vs. average`)).toBeInTheDocument()

    const nav = screen.getByRole('navigation', { name: 'Spending month' })
    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    const past = await screen.findByLabelText(`${monthLabel(prev)} totals`)
    expect(past).toHaveTextContent('Income4,100.00 USD')
    expect(past).toHaveTextContent('Spending310.40 USD')
    expect(past).toHaveTextContent('Net3,789.60 USD')
    expect(screen.getByText(`${monthLabel(prev)} vs. average`)).toBeInTheDocument()
    expect(asked.spend).toContain(prevWindow.from)
    expect(asked.cash).toContain(prev)
    expect(asked.trend).toContain(prev)
    expect(asked.merchants).toContain(prevWindow.from)
    // Aggregates only: no drill-through links in household scope.
    expect(within(past).queryByRole('link')).toBeNull()
    expect(screen.queryByRole('link', { name: 'Dining' })).toBeNull()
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
      http.get('*/budgets', () =>
        HttpResponse.json({
          data: [fx.budget1, { ...fx.budget1, id: 2, category_id: 2, period: 'weekly' }],
          total: 2,
        }),
      ),
      http.get('*/budgets/:id/spend', ({ params }) =>
        HttpResponse.json({
          data:
            params.id === '1'
              ? { ...fx.budgetSpend1, limit: '200', carryover: '40', available: '240', spent: '230', remaining: '10', pct: 230 / 240 }
              : { ...fx.budgetSpend1, budget_id: 2, category_id: 2, period: 'weekly', limit: '50', available: '50', spent: '60', remaining: '-10', pct: 1.2 },
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByText(/budgets · this period/i)).closest('div.rounded-lg') as HTMLElement
    const rows = await within(band).findAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(rows[0].textContent).toMatch(/230\.00.*\/.*240\.00/)
    expect(rows[0].textContent).not.toMatch(/\/\s*200\.00/)
    expect(rows[0].textContent).toMatch(/includes 40\.00.*rolled over/)
    expect(rows[0].textContent).not.toMatch(/weekly/)
    expect(rows[0].querySelector('.text-red-700')).toBeNull()
    expect(rows[1].textContent).toMatch(/weekly/)
    expect(rows[1].textContent).not.toMatch(/rolled over/)
    expect(rows[1].querySelector('.text-red-700')?.textContent).toMatch(/60\.00.*\/.*50\.00/)
  })

  it('names household budget rows from the aggregator, never "Category #N" (#615)', async () => {
    setHouseholdScope(1)
    const pace = { period: 'monthly', budget: '100', carryover: '0', available: '100', remaining: '60', pace: '0.4', spent: '40' }
    server.use(
      http.get('*/h/budgets/pace', () =>
        HttpResponse.json({
          data: [
            { ...pace, budget_id: 7, category_id: 42, category_name: 'Pet food' },
            { ...pace, budget_id: 8, category_id: 43, category_name: '' },
          ],
          total: 2,
        }),
      ),
    )
    renderPage(<InsightsPage />)
    const band = (await screen.findByText(/budgets · this period/i)).closest('div.rounded-lg') as HTMLElement
    const rows = await within(band).findAllByRole('listitem')
    expect(rows[0]).toHaveTextContent('Pet food')
    expect(rows[0]).not.toHaveTextContent('Category #42')
    expect(rows[1]).toHaveTextContent('Category #43')
  })
})

// #629: a cash-only book in its own currency has nothing to price, so the
// header price tools and the 100% donut give way to the spending band.
describe('InsightsPage cash-only hierarchy', () => {
  beforeEach(() => {
    resetStores()
  })

  const priceButtons = () => [
    screen.queryByRole('button', { name: 'Refresh prices' }),
    screen.queryByRole('button', { name: 'Set price' }),
  ]

  it('hides the header price tools for a cash-only book', async () => {
    renderPage(<InsightsPage />)
    await screen.findByRole('heading', { name: /asset allocation/i })
    expect(priceButtons()).toEqual([null, null])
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
    expect(screen.queryByRole('button', { name: 'Set price' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Refresh prices' }))
    await waitFor(() => expect(screen.queryByText(/those totals are partial/)).toBeNull())
    expect(ranges).toEqual(['12', '36', '36'])
    if (gap) {
      expect(screen.getByText(/Refresh again to retry/)).toBeVisible()
      expect(screen.queryByRole('button', { name: 'Set price' })).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Refresh prices' }))
      await waitFor(() => expect(ranges).toEqual(['12', '36', '36', '36']))
    }
    expect(screen.queryByText(/Refresh again to retry/)).toBeNull()
    expect(priceButtons()).toEqual([null, null])
  })

  it('shows the price tools when the book holds a brokerage asset', async () => {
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
    expect(screen.getByRole('button', { name: 'Set price' })).toBeInTheDocument()
  })

  it('shows the price tools for an account in a currency other than the headline', async () => {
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

  it('shows the price tools when the headline is partial', async () => {
    server.use(
      http.get('*/dashboard/summary', () =>
        HttpResponse.json({ data: { ...fx.dashboardSummary, net_worth_complete: false } }),
      ),
    )
    renderPage(<InsightsPage />)
    expect(await screen.findByRole('button', { name: 'Refresh prices' })).toBeInTheDocument()
    expect(screen.getByText('balances unconfirmed')).toBeVisible()
  })

  it('hides the price tools for a cash-only household', async () => {
    setHouseholdScope(1)
    server.use(
      http.get('*/h/insights/allocation', () =>
        HttpResponse.json({ data: [{ kind: 'fiat', value: '765.60', complete: true }], total: 1 }),
      ),
    )
    renderPage(<InsightsPage />)
    await screen.findByRole('heading', { name: /asset allocation/i })
    expect(priceButtons()).toEqual([null, null])
  })

  it('collapses a single asset class to one line instead of a donut', async () => {
    const { container } = renderPage(<InsightsPage />)
    const band = (await screen.findByRole('heading', { name: /asset allocation/i })).closest('section') as HTMLElement
    expect(band).toHaveTextContent('Cash · 10,000.00 USD · 100%')
    expect(container.querySelector('.recharts-pie')).toBeNull()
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

    const stopped = screen.getByRole('list', { name: 'Recurring charges that stopped' })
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

// #658: the income-vs-spending trend is readable without hover, follows the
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

  it('labels months, names the colours and shows each net as text, following the stepper', async () => {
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
    const chart = await screen.findByRole('group', { name: 'Income vs. spending by month' })
    const legend = within(chart).getByRole('list', { name: 'Legend' })
    expect(legend).toHaveTextContent('Income')
    expect(legend).toHaveTextContent('Spending')
    expect(chart.textContent).not.toMatch(/\d{4}-\d{2}/)
    const nets = within(chart).getByRole('list', { name: 'Net by month' })
    const shortName = (m: string) => new Date(`${m}-01T00:00:00Z`).toLocaleString('en-US', { month: 'short', timeZone: 'UTC' })
    const selected = within(nets).getAllByRole('listitem').find((li) => li.getAttribute('aria-current') === 'date')!
    // The last month's net is 100 - 5 × 9 = 55.75, shown as text.
    expect(selected).toHaveTextContent(`${shortName(cur)}55.75 USD`)
    // A text alternative lists every month by name.
    expect(within(chart).getByRole('table')).toHaveTextContent(monthLabel(cur))

    const nav = screen.getByRole('navigation', { name: 'Spending month' })
    fireEvent.click(within(nav).getByRole('button', { name: 'Previous month' }))
    await waitFor(() => expect(asked).toContain(`6:${prev}`))
    await waitFor(() => {
      const on = within(screen.getByRole('list', { name: 'Net by month' }))
        .getAllByRole('listitem')
        .find((li) => li.getAttribute('aria-current') === 'date')
      expect(on).toHaveTextContent(shortName(prev))
    })
    // The window now ends at the stepped-to month.
    const items = within(screen.getByRole('list', { name: 'Net by month' })).getAllByRole('listitem')
    expect(items.at(-1)).toHaveAttribute('aria-current', 'date')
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
    const chart = await screen.findByRole('group', { name: 'Income vs. spending by month' })
    expect(within(chart).getByText('Not enough history yet.')).toBeInTheDocument()
    expect(within(chart).queryByRole('list', { name: 'Legend' })).toBeNull()
    expect(within(chart).queryByRole('list', { name: 'Net by month' })).toBeNull()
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
    const chart = await screen.findByRole('group', { name: 'Income vs. spending by month' })
    const items = within(within(chart).getByRole('list', { name: 'Net by month' })).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(within(chart).getByText(`History starts ${monthLabel(start)}.`)).toBeInTheDocument()
    expect(within(chart).getAllByRole('row')).toHaveLength(3) // header + 2 months in the text alternative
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
    (await screen.findByText(`${monthLabel(currentMonth())} vs. average`)).parentElement as HTMLElement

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
    await waitFor(() => expect(list).toHaveTextContent('Groceries140.00 USD▲ 100%'))
    expect(list).toHaveTextContent('Pets12.34 USDnew')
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
    (await screen.findByText(`${monthLabel(currentMonth())} vs. average`)).parentElement as HTMLElement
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
    await waitFor(() => expect(list).toHaveTextContent('Groceries30.00 USDon pace'))
    expect(list).not.toHaveTextContent('90%')
    expect(list).toHaveTextContent('Dining45.00 USD▲ 50%')
    expect(list).toHaveTextContent('Fuel15.00 USD▼ 50%')
    // Nothing spent yet this month: neutral, never a green ▼ 100%.
    expect(list).toHaveTextContent('Uncategorized0.00 USDnothing yet')
    expect(list).not.toHaveTextContent('100%')
    expect(list).toHaveTextContent('So far vs. typical by this date: the average of the previous 3 months, scaled to 3 of 30 days.')
  })
})
