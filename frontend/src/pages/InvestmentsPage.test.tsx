import { beforeEach, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { useLocation } from 'react-router-dom'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { useScopeStore } from '../store/scopeStore'
import { InvestmentsPage } from './InvestmentsPage'
import type { Portfolio, PortfolioActivity } from '../types/portfolio'

const gain = { total: '20', market: '18', dividends: '2', interest: '0', rewards: '0', fees: '0' }
const account = { account_id: 1, name: 'Broker', account_type: 'investment', owner_user_id: 1, visibility: 'full_read' as const,
  selected: true, value: '170', complete: true, records_from: '2025-04-01', starts_with_balance: true, start: '100', end: '170' }
const sample: Portfolio = {
  from: '2026-01-01', to: '2026-01-31', current: true, currency: 'USD', interval: 'month', joined: [],
  gain, accounts: [account], complete: true, start: '100', end: '170', return: '0.20',
  net_deposits: { total: '50', deposits: '50', withdrawals: '0', other: '0' },
  points: [
    { date: '2025-12-31', value: '100', net_deposits: '0', gain: '0', return: '0', complete: true },
    { date: '2026-01-31', value: '170', net_deposits: '50', gain: '20', return: '0.20', complete: true },
  ],
  holdings: [{ symbol: 'ACME', asset_id: 10, kind: 'fund', name: 'Example fund', quantity: '2', price: '85', value: '170', cost: '120', price_as_of: null,
    unconfirmed: false, start: '100', net_invested: '50', gain, trend: [], accounts: [{ account_id: 1, quantity: '2', value: '170', cost: '120' }] }],
  income: [{ from: '2026-01-01', to: '2026-02-01', dividends: '2', interest: '0', rewards: '0' }],
  unpriced: [], oldest_price: null, activity: [], activity_count: 0,
}

beforeEach(() => {
  resetStores()
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: sample })),
    http.get('*/dashboard/portfolio/activity', () => HttpResponse.json({ data: [], total: 0 })))
})

it('keeps deposits apart from gain and distinguishes period gain from cost basis', async () => {
  renderPage(<InvestmentsPage />, '/investments')
  fireEvent.click(await screen.findByRole('button', { name: 'Performance details' }))
  const sheet = await screen.findByRole('dialog')
  expect(sheet).toHaveTextContent('Net deposits')
  expect(sheet).toHaveTextContent('$50.00')
  expect(sheet).toHaveTextContent('$20.00')
  fireEvent.click(within(sheet).getByRole('button', { name: /Investment gain/ }))
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: /ACME/ }))
  expect(screen.getByRole('dialog')).toHaveTextContent('Period gain+$20.00')
  expect(screen.getByText('Since bought').closest('li')).toHaveTextContent('+$50.00')
  expect(await screen.findByText('No activity for this selection.')).toBeVisible()
})

it('lists RSUs apart from the stocks that the portfolio counts', async () => {
  const plan = { ...sample.holdings[0], asset_id: 12, symbol: 'VEST', name: 'Employer', kind: 'equity', quantity: '100', price: '10', value: '400', cost: null,
    vested_quantity: '40', unvested_quantity: '60', unknown_vesting_quantity: '0', vesting_state: 'complete' as const,
    accounts: [{ account_id: 1, quantity: '100', vested_quantity: '40', value: '400', cost: null }] }
  const awardOnly = { ...plan, asset_id: 11, symbol: 'NEWJOB', value: '0', vested_quantity: '0', unvested_quantity: '100', accounts: [{ account_id: 1, quantity: '100', vested_quantity: '0', value: '0', cost: null }] }
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: { ...sample, holdings: [sample.holdings[0], plan, awardOnly] } })))
  renderPage(<InvestmentsPage />, '/investments')
  const holdings = within(await screen.findByRole('region', { name: 'Holdings' }))
  const rsus = within(holdings.getByRole('region', { name: 'RSUs' }))
  const stocks = within(holdings.getByRole('region', { name: 'Stocks' })).getAllByRole('button')
  expect(stocks).toHaveLength(1)
  expect(stocks[0]).toHaveTextContent(/VEST.*40 shares.*\$400\.00/)
  const funds = within(holdings.getByRole('region', { name: 'Funds' })).getAllByRole('button')
  expect(funds.map((row) => row.textContent)).toEqual([expect.stringMatching(/ACME.*2 shares.*\$170\.00/)])
  expect(rsus.getAllByRole('button').map((row) => row.textContent)).toEqual([
    expect.stringMatching(/VEST.*60 shares.*\$600\.00.*Unvested/),
    expect.stringMatching(/NEWJOB.*100 shares.*\$1,000\.00.*Unvested/),
  ])
  fireEvent.click(stocks[0])
  const dialog = await screen.findByRole('dialog')
  expect(dialog).toHaveTextContent('Employer · 40 shares')
  expect(within(dialog).getByText('Unvested').closest('li')).toHaveTextContent('60 shares$600.00')
  expect(within(dialog).getByText('Broker').closest('li')).toHaveTextContent('40 shares')
})

it('shows the holdings of an account shared for reports only and says its activity is not listed', async () => {
  const quiet = { ...account, account_id: 2, name: 'Quiet broker', visibility: 'reports_only' as const, end: '50' }
  server.use(http.get('*/dashboard/portfolio', ({ request }) => {
    expect(new URL(request.url).searchParams.get('scope')).toBe('household')
    return HttpResponse.json({ data: { ...sample, accounts: [account, quiet],
      holdings: [...sample.holdings, { ...sample.holdings[0], asset_id: 77, symbol: 'QUIET', account_id: 2 }] } })
  }))
  renderPage(<InvestmentsPage />, '/h/investments')
  const holdings = within(await screen.findByRole('region', { name: 'Holdings' }))
  expect(holdings.getByText('QUIET')).toBeVisible()
  const activity = within(screen.getByRole('region', { name: 'Activity' }))
  expect(activity.getByText('Activity of accounts that other members share for reports only isn’t listed.')).toBeVisible()
  const picker = screen.getByRole('combobox', { name: 'Investment account' })
  expect(within(picker).getByRole('option', { name: 'Quiet broker' })).toBeInTheDocument()
})

it('shows coverage and missing prices, and accepts a holding search', async () => {
  const missing = { ...sample.holdings[0], value: null, price: null, cost: null }
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: { ...sample, holdings: [missing],
    complete: false, return: null, unpriced: [{ asset_id: 10, symbol: 'ACME', kind: 'fund', priced_from: null }] } })))
  renderPage(<InvestmentsPage />, '/investments')
  expect(await screen.findByText(/Partial\. Some holdings/)).toBeVisible()
  expect(screen.getByText('No price')).toBeVisible()
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'other' } })
  expect(screen.getByText('No matching holdings.')).toBeVisible()
  fireEvent.click(screen.getByText('See coverage'))
  expect(await screen.findByText('No price available')).toBeVisible()
})

it('leaves the figures out when there are no investment accounts', async () => {
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: { ...sample, accounts: [] } })))
  renderPage(<InvestmentsPage />, '/investments')
  expect(await screen.findByText('No investment or crypto accounts yet.')).toBeVisible()
  expect(screen.queryByRole('region', { name: 'Portfolio value' })).toBeNull()
})

it('shows a change in price coverage separately from money paid in', async () => {
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: {
    ...sample, net_deposits: { ...sample.net_deposits, deposits: '5', other: '45' },
  } })))
  renderPage(<InvestmentsPage />, '/investments')
  fireEvent.click(await screen.findByRole('button', { name: /Net additions/ }))
  const details = within(await screen.findByRole('dialog'))
  expect(details.getByText('Deposits').closest('li')).toHaveTextContent('$5.00')
  expect(details.getByText('Coverage and adjustments').closest('li')).toHaveTextContent('$45.00')
})

it('shows current holdings when switching from Show sold to an account without sales', async () => {
  const sold = { ...sample.holdings[0], asset_id: 11, symbol: 'PAST', name: 'Former fund', quantity: '0', value: '0' }
  server.use(http.get('*/dashboard/portfolio', ({ request }) => {
    const brokerOnly = new URL(request.url).searchParams.get('account_id') === '1'
    return HttpResponse.json({ data: { ...sample,
      accounts: [account, { ...account, account_id: 2, name: 'Retirement', selected: !brokerOnly }],
      holdings: brokerOnly ? sample.holdings : [...sample.holdings, sold],
    } })
  }))
  renderPage(<InvestmentsPage />, '/investments')
  const holdings = within(await screen.findByRole('region', { name: 'Holdings' }))
  fireEvent.click(holdings.getByRole('button', { name: 'Show sold' }))
  expect(holdings.getByText('PAST')).toBeVisible()
  expect(holdings.queryByText('ACME')).toBeNull()
  fireEvent.change(screen.getByLabelText('Investment account'), { target: { value: '1' } })
  expect(await holdings.findByText('ACME')).toBeVisible()
  expect(holdings.queryByText('PAST')).toBeNull()
  expect(holdings.queryByText('No holdings on this date.')).toBeNull()
})

it('explains coverage before the first record without presenting a reversed date range or zero return', async () => {
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: {
    ...sample, from: '2025-04-01', to: '2025-03-31', current: false,
    points: [], holdings: [], income: [], return: null,
  } })))
  renderPage(<InvestmentsPage />, '/investments?period=custom&from=2025-03-01&to=2025-03-31')
  expect(await screen.findByText(/2025-04-01/)).toBeVisible()
  expect(screen.queryByRole('region', { name: 'Portfolio value' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'See coverage' }))
  const dialog = await screen.findByRole('dialog')
  expect(dialog).toHaveTextContent('Broker')
  expect(dialog).toHaveTextContent('Records from 2025-04-01')
  expect(dialog).not.toHaveTextContent(/Mar(ch)? 31/)
})

it('names a linked day that comes before the records instead of passing off the latest value', async () => {
  renderPage(<InvestmentsPage />, '/investments?period=custom&from=2025-06-01&to=2026-01-31&pin=2025-09-30&interval=month')
  const card = within(await screen.findByRole('region', { name: 'Portfolio value' }))
  expect(card.getByRole('status')).toHaveTextContent(/No comparable value for September 2025\. Records start Jan 1/)
  fireEvent.keyDown(card.getByRole('slider'), { key: 'ArrowLeft' })
  expect(card.queryByRole('status')).toBeNull()
})

it('keeps a linked day that has a value selected', async () => {
  renderPage(<InvestmentsPage />, '/investments?period=custom&from=2025-06-01&to=2026-01-31&pin=2025-12-31&interval=month')
  const card = within(await screen.findByRole('region', { name: 'Portfolio value' }))
  expect(card.getByRole('slider')).toHaveAttribute('aria-valuetext', expect.stringContaining('December 2025'))
  expect(card.queryByRole('status')).toBeNull()
})

it.each([
  ['with a deposit', { records_from: '2026-01-01', starts_with_balance: false, start: '0' }],
  ['with a balance', { records_from: '2026-01-01', starts_with_balance: true, start: '0' }],
])('does not take the day before records start %s for a value', async (_, first) => {
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: { ...sample, start: '0', accounts: [{ ...account, ...first }],
    points: [{ ...sample.points[0], value: '0' }, { ...sample.points[1], date: '2026-01-30', value: '160' }, sample.points[1]] } })))
  renderPage(<InvestmentsPage />, '/investments?period=custom&from=2025-06-01&to=2026-01-31&pin=2025-12-31&interval=month')
  const card = within(await screen.findByRole('region', { name: 'Portfolio value' }))
  expect(card.getByRole('status')).toHaveTextContent(/No comparable value for December 2025\. Records start Jan 1/)
  expect(card.getByRole('slider')).toHaveAttribute('aria-valuetext', expect.stringContaining('January 2026'))
  // Reading the chart to its left end stays within the records, in both metrics.
  for (const [metric, name, first] of [['Value', 'Portfolio value', /Jan 30, 2026: \$160/], ['Return', 'Time-weighted return', /Jan 30, 2026: \+20/]] as const) {
    fireEvent.click(screen.getByRole('button', { name: metric }))
    const slider = await screen.findByRole('slider', { name })
    fireEvent.keyDown(slider, { key: 'Home' })
    expect(slider).toHaveAttribute('aria-valuetext', expect.stringMatching(first))
    fireEvent.keyDown(slider, { key: 'ArrowLeft' })
    expect(slider).not.toHaveAttribute('aria-valuetext', expect.stringContaining('December 2025'))
  }
})

it('shows no trend from the day before the records to the only value there is', async () => {
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: { ...sample, start: '0',
    accounts: [{ ...account, records_from: '2026-01-01', starts_with_balance: false, start: '0' }],
    points: [{ ...sample.points[0], value: '0' }, sample.points[1]] } })))
  renderPage(<InvestmentsPage />, '/investments')
  const card = within(await screen.findByRole('region', { name: 'Portfolio value' }))
  expect(card.getByText('The trend appears once there is a second value.')).toBeVisible()
  expect(card.queryByRole('slider')).toBeNull()
})

it('keeps the day before the period when another account already had records', async () => {
  const later = { ...account, account_id: 2, name: 'New broker', records_from: '2026-01-01', starts_with_balance: false, start: '0' }
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: { ...sample, accounts: [account, later] } })))
  renderPage(<InvestmentsPage />, '/investments?period=custom&from=2025-06-01&to=2026-01-31&pin=2025-12-31&interval=month')
  const card = within(await screen.findByRole('region', { name: 'Portfolio value' }))
  expect(card.getByRole('slider')).toHaveAttribute('aria-valuetext', expect.stringContaining('December 2025'))
  expect(card.queryByRole('status')).toBeNull()
})

it('says from which day a later account counts, without calling the report partial', async () => {
  const later = { ...account, account_id: 2, name: 'New broker', records_from: '2026-01-20' }
  server.use(http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: { ...sample, accounts: [account, later], joined: [{ account_id: 2, from: '2026-01-20' }] } })))
  renderPage(<InvestmentsPage />, '/investments')
  const note = await screen.findByRole('button', { name: /New broker counts from Jan 20/ })
  expect(note).not.toHaveTextContent('Partial')
  fireEvent.click(note)
  expect(await screen.findByText('Records from 2026-01-20')).toBeVisible()
})

it('lets a nested detail return to a directly linked panel or close to the portfolio', async () => {
  renderPage(<InvestmentsPage />, '/investments?panel=performance')
  const open = async () => fireEvent.click(await within(await screen.findByRole('dialog')).findByRole('button', { name: /Investment gain/ }))
  await open()
  fireEvent.click(await screen.findByRole('button', { name: /Back/ }))
  await open()
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.getByRole('button', { name: 'Performance details' })).toBeVisible()
})

// An account that was hidden is no longer one of the report's (ADR 0059).
it('shows an unpaired buy as an estimated value, not a payment, and opens its original row', async () => {
  const buy: PortfolioActivity = {
    transaction_id: 42, date: '2026-01-15', kind: 'buy', account_id: 1, asset_id: 10, symbol: 'ACME',
    quantity: '20', value: '-1000', label: 'Employer shares', net_deposit: '1000', value_estimated: true,
  }
  const asked: string[] = []
  server.use(
    http.get('*/dashboard/portfolio', () => HttpResponse.json({ data: { ...sample, activity: [buy], activity_count: 1 } })),
    http.get('*/dashboard/portfolio/activity', ({ request }) => {
      asked.push(new URL(request.url).search)
      return HttpResponse.json({ data: [buy], total: 1 })
    }),
  )
  renderPage(<InvestmentsPage />, '/investments')
  const latest = within(await screen.findByRole('region', { name: 'Activity' }))
  const latestRow = latest.getByRole('button', { name: /Buy · ACME/ })
  expect(latestRow).toHaveTextContent('−$1,000.00')
  expect(latestRow).toHaveTextContent('Estimated value (not a payment)')

  fireEvent.click(screen.getByRole('button', { name: 'All activity' }))
  const list = await screen.findByRole('dialog')
  fireEvent.change(within(list).getByLabelText('Activity type'), { target: { value: 'buy' } })
  await waitFor(() => expect(asked.some((query) => new URLSearchParams(query).get('kind') === 'buy')).toBe(true))
  fireEvent.click(await within(list).findByRole('button', { name: /Buy · ACME/ }))
  const detail = within(await screen.findByRole('dialog'))
  expect(await detail.findByText('No payment is recorded. This is the estimated value of the units on that date.')).toBeVisible()
  expect(detail.getByText('−$1,000.00')).toBeVisible()
  expect(detail.getByText('20')).toBeVisible()
  expect(detail.getByRole('link', { name: 'Original transaction' })).toHaveAttribute('href', '/transactions?transaction=42')
})

it('drops the choice of an account that is no longer listed', async () => {
  const asked: string[] = []
  server.use(http.get('*/dashboard/portfolio', ({ request }) => {
    asked.push(new URL(request.url).search)
    return HttpResponse.json({ data: sample })
  }))
  renderPage(<InvestmentsPage />, '/investments?account=2')
  await waitFor(() => expect(asked).toHaveLength(2))
  expect(asked[0]).toContain('account_id=2')
  expect(asked[1]).not.toContain('account_id')
})

function Location() {
  const { pathname, search } = useLocation()
  return <output data-testid="location">{pathname + search}</output>
}

it('clears an account filter belonging to the other book and closes an open panel on switch', async () => {
  const queries: URLSearchParams[] = []
  const sharedAccount = { ...account, account_id: 2, name: 'Shared broker', owner_user_id: 2 }
  server.use(
    http.patch('*/me/scope', async ({ request }) => {
      const body = (await request.json()) as { scope: string }
      return HttpResponse.json({ data: { active: body.scope, available: ['personal', 'household'], household_id: 10 } })
    }),
    http.get('*/dashboard/portfolio', ({ request }) => {
      const query = new URL(request.url).searchParams
      queries.push(query)
      const household = query.get('scope') === 'household'
      return HttpResponse.json({ data: { ...sample, accounts: household ? [{ ...sharedAccount, selected: true }] : [account] } })
    }),
  )
  useScopeStore.setState({
    active: 'personal', preferred: 'personal', available: ['personal', 'household'], householdId: 10,
    hydrated: true, loading: false, error: null,
  })
  renderPage(<><InvestmentsPage /><Location /></>, '/investments?account=1&by=account&metric=return')
  await waitFor(() => expect(queries.some((query) => query.get('account_id') === '1')).toBe(true))
  fireEvent.click(await screen.findByRole('button', { name: 'Performance details' }))
  expect(await screen.findByRole('dialog')).toBeInTheDocument()

  const group = document.querySelector('[role="group"][aria-label="Book"]')!
  fireEvent.click(within(group as HTMLElement).getByText('Household'))
  await waitFor(() => expect(screen.getByTestId('location').textContent).toMatch(/^\/h\/investments/))
  await waitFor(() => expect(queries.some((query) => query.get('scope') === 'household')).toBe(true))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(queries.filter((query) => query.get('scope') === 'household').every((query) => !query.has('account_id'))).toBe(true)
  const householdAddress = screen.getByTestId('location').textContent!
  expect(householdAddress).not.toContain('account=1')
  expect(householdAddress).not.toContain('panel=')
  expect(householdAddress).toContain('by=account')
  expect(householdAddress).toContain('metric=return')

  const before = queries.length
  fireEvent.click(within(screen.getByRole('group', { name: 'Book' })).getByRole('button', { name: 'Personal' }))
  await waitFor(() => expect(screen.getByTestId('location').textContent).toMatch(/^\/investments/))
  await waitFor(() => expect(queries.slice(before).some((query) => query.get('scope') !== 'household')).toBe(true))
  expect(queries.slice(before).filter((query) => query.get('scope') !== 'household').every((query) => !query.has('account_id'))).toBe(true)
  expect(screen.getByTestId('location').textContent).not.toContain('account=1')
})
