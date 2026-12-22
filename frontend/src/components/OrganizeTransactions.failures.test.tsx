import { fireEvent, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { OrganizeTransactions } from './OrganizeTransactions'

const API = '/api/v1'
const options = [
  { id: 1, name: 'Groceries', budget: 'No active budget', can_parent: true },
  { id: 2, name: 'Dining', budget: 'No active budget', can_parent: true },
]

const baseGroup = {
  key: 'a', merchant: 'Corner Market', direction: 'debit', source: 'manual', account_id: 1,
  sample: '2026-05-02 · -5 USD', count: 1, unreviewed: 1, from: 'Uncategorized', from_id: 0,
  to: 'Groceries', reason: 'AI 91% · cafe', review: false, changes_category: true, changes_tags: false,
  marks_reviewed: true, amount: '-5', symbol: 'USD', budget_from: 'No active budget', budget_to: 'No active budget',
}

const preview = (overrides: Record<string, unknown> = {}) => ({
  data: {
    dry_run: true, scanned: 1, updated: 0, skipped_manual: 0, pending_patterns: 0,
    inbox: { total: 1 }, groups: [baseGroup], options, ...overrides,
  },
})

function reviewGroup(overrides: Record<string, unknown> = {}) {
  return {
    ...baseGroup, review: true, no_suggestion: true, reason: 'No reliable match', to: 'Uncategorized', ...overrides,
  }
}

describe('OrganizeTransactions apply failures and counts', () => {
  beforeEach(() => {
    resetStores()
  })

  function renderOrganizer() {
    renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
  }

  async function openReview() {
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
  }

  it('never shows a negative remaining review count when inbox total is zero', async () => {
    server.use(http.post(`${API}/categorization-rules/apply`, () =>
      HttpResponse.json(preview({ inbox: { total: 0 }, groups: [{ ...baseGroup, unreviewed: 2 }] }))))
    renderOrganizer()
    await openReview()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('Nothing left to review')).toBeVisible()
    expect(screen.queryByText(/still need review/)).toBeNull()
  })

  it('refreshes automatically on PATTERN_CHANGED and keeps existing checks and category choices', async () => {
    const bodies: Record<string, unknown>[] = []
    let previews = 0
    let applies = 0
    const groups = [
      reviewGroup({ key: 'a', merchant: 'Corner Market', unreviewed: 1, to: 'Groceries' }),
      { ...baseGroup, key: 'b', merchant: 'Ready Shop', unreviewed: 1, to: 'Dining', reason: 'Bank mapping' },
    ]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      if (body.dry_run) {
        previews++
        return HttpResponse.json(preview({ inbox: { total: 2 }, groups }))
      }
      applies++
      if (applies === 1) {
        return HttpResponse.json({ code: 'PATTERN_CHANGED', error: 'patterns changed; preview again' }, { status: 409 })
      }
      return HttpResponse.json({ data: { dry_run: false, scanned: 2, updated: 1, recategorized: 1, skipped_manual: 0, run_id: 44 } })
    }))

    renderOrganizer()
    await openReview()
    const corner = screen.getByRole('checkbox', { name: 'Select Corner Market' })
    expect(corner).not.toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Category for Corner Market' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Dining' }))
    expect(corner).toBeChecked()
    const ready = await screen.findByRole('checkbox', { name: 'Select Ready Shop' })
    expect(ready).toBeChecked()
    fireEvent.click(ready)
    expect(ready).not.toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply to 1 transaction' }))

    expect(await screen.findByText('Transactions changed since the preview. Refreshing…')).toBeVisible()
    await waitFor(() => expect(previews).toBe(2))
    expect(bodies[1]).toEqual({ scope: 'organize', selected: ['a'], choices: { a: 2 } })
    expect(bodies[2]).toEqual({ scope: 'organize', dry_run: true })
    expect(await screen.findByText('Review transactions')).toBeVisible()
    expect(screen.getByRole('checkbox', { name: 'Select Corner Market' })).toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('Uncategorized → Dining')).toBeVisible()
    fireEvent.click(await screen.findByRole('button', { name: 'Apply to 1 transaction' }))
    await waitFor(() => expect(bodies).toHaveLength(4))
    expect(bodies[3]).toEqual({ scope: 'organize', selected: ['a'], choices: { a: 2 } })
  })

  it('shows an invalid-selection reason and keeps the owner picks without re-previewing', async () => {
    const bodies: Record<string, unknown>[] = []
    let previews = 0
    const groups = [reviewGroup({ key: 'a', merchant: 'Corner Market', unreviewed: 1 })]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      bodies.push(body)
      if (body.dry_run) {
        previews++
        return HttpResponse.json(preview({ groups }))
      }
      return HttpResponse.json({
        code: 'ORGANIZE_SELECTION_INVALID',
        error: 'group "Corner Market": chosen category is not available',
      }, { status: 422 })
    }))
    renderOrganizer()
    await openReview()
    fireEvent.click(screen.getByRole('button', { name: 'Category for Corner Market' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Dining' }))
    expect(screen.getByRole('checkbox', { name: 'Select Corner Market' })).toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText('Uncategorized → Dining')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Apply to 1 transaction' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('group "Corner Market": chosen category is not available')
    expect(previews).toBe(1)
    expect(await screen.findByText('Uncategorized → Dining')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    expect(await screen.findByRole('button', { name: 'Category for Corner Market' })).toHaveTextContent('Dining')
    expect(screen.getByRole('checkbox', { name: 'Select Corner Market' })).toBeChecked()
    const refreshed = bodies.filter(body => body.dry_run === true)
    expect(refreshed).toHaveLength(1)
    expect(bodies).toHaveLength(2)
  })

  it('shows the backend error text on a 500 apply failure, cut to 200 characters', async () => {
    const detail = 'x'.repeat(200) + 'BEYOND'
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      if (body.dry_run) return HttpResponse.json(preview())
      return HttpResponse.json({ code: 'INTERNAL', error: detail }, { status: 500 })
    }))
    renderOrganizer()
    await openReview()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply to 1 transaction' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The server could not finish organizing. ' + 'x'.repeat(200))
    expect(alert).not.toHaveTextContent('BEYOND')
  })

  it('says the server is unreachable on a network apply failure', async () => {
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      if (body.dry_run) return HttpResponse.json(preview())
      return HttpResponse.error()
    }))
    renderOrganizer()
    await openReview()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply to 1 transaction' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Could not reach the server to finish organizing. Check your connection and try again.')
  })

  it('shows the reason when analyze-new fails', async () => {
    server.use(
      http.post(`${API}/categorization-rules/apply`, () => HttpResponse.json(preview({
        inbox: { total: 1 }, groups: [], pending_patterns: 1, model: 'openai / demo',
      }))),
      http.post(`${API}/categorization-rules/analysis`, () =>
        HttpResponse.json({ code: 'INTERNAL', error: 'worker offline' }, { status: 500 })),
    )
    renderOrganizer()
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Analyze new merchants' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The server could not finish organizing. worker offline')
  })

  it('shows the backend reason when undo fails', async () => {
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = await request.json() as Record<string, unknown>
        if (body.dry_run) return HttpResponse.json(preview())
        return HttpResponse.json({ data: { dry_run: false, scanned: 1, updated: 1, recategorized: 1, skipped_manual: 0, run_id: 44 } })
      }),
      http.post(`${API}/categorization-rules/apply-runs/:id/undo`, () =>
        HttpResponse.json({ code: 'INTERNAL', error: 'run is locked' }, { status: 500 })),
    )
    renderOrganizer()
    await openReview()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply to 1 transaction' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Undo' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The server could not undo the last run. run is locked')
  })

  async function choose(merchant: string, category: string) {
    fireEvent.click(await screen.findByRole('button', { name: 'Category for ' + merchant }))
    fireEvent.click(await screen.findByRole('option', { name: category }))
  }

  const twoShops = [
    reviewGroup({ key: 'a', merchant: 'Corner Market', transactions: [{ id: 1, account_id: 1, amount: '-5' }] }),
    reviewGroup({ key: 'b', merchant: 'Book Stall', transactions: [{ id: 2, account_id: 1, amount: '-9' }] }),
  ]

  it('keeps every choice after an apply error and retries the same submission', async () => {
    const applies: Record<string, unknown>[] = []
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      if (body.dry_run) return HttpResponse.json(preview({ inbox: { total: 2 }, groups: twoShops }))
      applies.push(body)
      if (applies.length === 1) return HttpResponse.json({ error: 'database restarting' }, { status: 503 })
      return HttpResponse.json({ data: { dry_run: false, scanned: 2, updated: 2, recategorized: 2, skipped_manual: 0, run_id: 5 } })
    }))
    renderOrganizer()
    await openReview()
    await choose('Corner Market', 'Dining')
    await choose('Book Stall', 'Groceries')
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(screen.getByRole('button', { name: 'Apply to 2 transactions' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('The server could not finish organizing. database restarting')
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    expect(screen.getByRole('button', { name: 'Category for Corner Market' })).toHaveTextContent('Dining')
    expect(screen.getByRole('button', { name: 'Category for Book Stall' })).toHaveTextContent('Groceries')
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('2 changed category. Nothing left to review.')).toBeVisible()
    expect(applies[0]).toEqual({ scope: 'organize', selected: ['a', 'b'], choices: { a: 2, b: 1 } })
    expect(applies[1]).toEqual(applies[0])
  })

  it('keeps choices when every group is refused', async () => {
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      if (body.dry_run) return HttpResponse.json(preview({ groups: [twoShops[0]] }))
      return HttpResponse.json({ code: 'ORGANIZE_SELECTION_INVALID', error: 'Corner Market: chosen category is not available',
        refused: [{ key: 'a', merchant: 'Corner Market', reason: 'chosen category is not available' }] }, { status: 422 })
    }))
    renderOrganizer()
    await openReview()
    await choose('Corner Market', 'Dining')
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(screen.getByRole('button', { name: 'Apply to 1 transaction' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Nothing was saved. Your choices are still here.')
    expect(alert).toHaveTextContent('Corner Market: chosen category is not available')
    fireEvent.click(await screen.findByRole('button', { name: 'Review these' }))
    expect(screen.getByRole('button', { name: 'Category for Corner Market' })).toHaveTextContent('Dining')
    expect(screen.getByRole('checkbox', { name: 'Select Corner Market' })).toBeChecked()
  })

  it('shows saved and refused groups after a partial apply', async () => {
    let applied = false
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      if (body.dry_run) return HttpResponse.json(preview({ inbox: { total: applied ? 1 : 2 }, groups: applied ? [twoShops[1]] : twoShops }))
      applied = true
      return HttpResponse.json({ data: { dry_run: false, scanned: 2, updated: 1, recategorized: 1, skipped_manual: 0, run_id: 5,
        refused: [{ key: 'b', merchant: 'Book Stall', reason: 'chosen category is not available' }] } })
    }))
    renderOrganizer()
    await openReview()
    await choose('Corner Market', 'Dining')
    await choose('Book Stall', 'Groceries')
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(screen.getByRole('button', { name: 'Apply to 2 transactions' }))
    expect(await screen.findByText('1 changed category. 1 transaction still needs review.')).toBeVisible()
    expect(screen.getByRole('alert')).toHaveTextContent('1 group could not be saved. Everything else was.')
    expect(screen.getByRole('alert')).toHaveTextContent('Book Stall: chosen category is not available')
    expect(screen.getByRole('button', { name: 'Undo' })).toBeVisible()
    fireEvent.click(await screen.findByRole('button', { name: 'Review these' }))
    expect(await screen.findByRole('button', { name: 'Category for Book Stall' })).toHaveTextContent('Groceries')
    expect(screen.getByRole('checkbox', { name: 'Select Book Stall' })).toBeChecked()
    expect(screen.queryByRole('button', { name: 'Category for Corner Market' })).toBeNull()
  })

  it('offers a category choice on reliable, pending and investment groups', async () => {
    const applies: Record<string, unknown>[] = []
    const groups = [
      { ...baseGroup, key: 'ready', merchant: 'Ready Shop' },
      reviewGroup({ key: 'hold', merchant: 'Held Shop', review_only: true, status: 'Hidden · Pending' }),
      reviewGroup({ key: 'split', merchant: 'Split Shop', review_only: true, mark_only: true, status: 'Split' }),
      reviewGroup({ key: 'rebate', merchant: 'Subscription Rebate', to: 'Dining', no_suggestion: false, confidence: .9,
        reason: 'AI 90% · rebate' }),
    ]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      if (body.dry_run) return HttpResponse.json(preview({ inbox: { total: 4 }, groups }))
      applies.push(body)
      return HttpResponse.json({ data: { dry_run: false, scanned: 3, updated: 3, recategorized: 3, skipped_manual: 0 } })
    }))
    renderOrganizer()
    await openReview()
    const order = () => screen.getAllByRole('checkbox', { name: /^Select .* (Shop|Rebate)$/ }).map(el => el.getAttribute('aria-label'))
    const before = order()
    expect(screen.queryByRole('button', { name: 'Category for Split Shop' })).toBeNull()
    await choose('Ready Shop', 'Dining')
    await choose('Held Shop', 'Dining')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Subscription Rebate' }))
    expect(order()).toEqual(before)
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    fireEvent.click(screen.getByRole('button', { name: 'Apply to 3 transactions' }))
    await waitFor(() => expect(applies).toHaveLength(1))
    expect(applies[0]).toEqual({ scope: 'organize', selected: ['ready', 'hold', 'rebate'], choices: { ready: 2, hold: 2 } })
  })
})
