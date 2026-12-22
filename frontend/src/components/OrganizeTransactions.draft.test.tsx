import { cleanup, fireEvent, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '../store/authStore'
import { server } from '../test/server'
import { renderPage, resetStores } from '../test/testUtils'
import { OrganizeTransactions } from './OrganizeTransactions'

const API = '/api/v1'
const options = [
  { id: 1, name: 'Groceries', budget: 'No active budget', can_parent: true },
  { id: 2, name: 'Dining', budget: 'No active budget', can_parent: true },
]
const group = (key: string, merchant: string, id: number) => ({
  key, merchant, direction: 'debit', source: 'manual', account_id: 1, sample: '2026-05-02 · -5 USD', count: 1, unreviewed: 1,
  from: 'Uncategorized', from_id: 0, to: 'Uncategorized', reason: 'No reliable match', review: true, no_suggestion: true,
  changes_category: false, changes_tags: false, marks_reviewed: true, amount: '-5', symbol: 'USD',
  budget_from: 'No active budget', budget_to: 'No active budget',
  transactions: [{ id, date: '2026-05-02', name: merchant, bank_description: merchant, amount: '-5', currency: 'USD', account_id: 1 }],
})
const market = group('a', 'Corner Market', 1)
const stall = group('b', 'Book Stall', 2)
const preview = (groups: unknown[], overrides: Record<string, unknown> = {}) => HttpResponse.json({ data: {
  dry_run: true, scanned: 2, updated: 0, skipped_manual: 0, pending_patterns: 0, inbox: { total: groups.length }, options, groups, ...overrides,
} })

// #1042: hours of choices were lost to one failed request. They now last until
// they are applied or discarded.
describe('OrganizeTransactions saved choices', () => {
  beforeEach(resetStores)

  const mount = () => renderPage(<OrganizeTransactions onChange={() => {}} accountName={() => 'Checking'} />)
  async function open() {
    fireEvent.click(await screen.findByRole('button', { name: 'Organize transactions' }))
    expect(await screen.findByText('Review transactions')).toBeVisible()
  }
  async function choose(merchant: string, category: string) {
    fireEvent.click(await screen.findByRole('button', { name: 'Category for ' + merchant }))
    fireEvent.click(await screen.findByRole('option', { name: category }))
  }
  const picker = (merchant: string) => screen.getByRole('button', { name: 'Category for ' + merchant })
  const box = (merchant: string) => screen.getByRole('checkbox', { name: 'Select ' + merchant })
  const press = (name: string) => fireEvent.click(screen.getByRole('button', { name }))

  it('restores choices after closing and reopening', async () => {
    server.use(http.post(`${API}/categorization-rules/apply`, () => preview([market, stall])))
    mount()
    await open()
    await choose('Corner Market', 'Dining')
    press('Close')
    await open()
    expect(picker('Corner Market')).toHaveTextContent('Dining')
    expect(box('Corner Market')).toBeChecked()
    expect(picker('Book Stall')).toHaveTextContent('Choose a category…')
  })

  it('restores choices after a page reload, even when the group key changed', async () => {
    let groups = [market, stall]
    server.use(http.post(`${API}/categorization-rules/apply`, () => preview(groups)))
    mount()
    await open()
    await choose('Corner Market', 'Dining')
    const stored = Object.values({ ...window.localStorage }).join()
    expect(stored).not.toContain('Corner Market')
    cleanup()
    groups = [{ ...market, key: 'a-renamed' }, stall]
    mount()
    await open()
    expect(picker('Corner Market')).toHaveTextContent('Dining')
    expect(box('Corner Market')).toBeChecked()
  })

  it('restores choices after new merchants finish analyzing', async () => {
    let analyzed = false
    server.use(
      http.post(`${API}/categorization-rules/apply`, () => analyzed
        ? preview([market, { ...stall, to: 'Groceries', to_id: 1, review: false, no_suggestion: false, changes_category: true, reason: 'AI 97% · groceries' }])
        : preview([market, stall], { model: 'openai / demo', analysis_key: 'k', pending_patterns: 1 })),
      http.post(`${API}/categorization-rules/analysis`, () => {
        analyzed = true
        return HttpResponse.json({ data: { id: 9, state: 'completed', reanalyze: false, total_groups: 1, completed_groups: 1,
          remaining_groups: 0, failed_groups: 0, created_at: '2026-12-22T00:00:00Z', updated_at: '2026-12-22T00:00:00Z' } })
      }),
    )
    mount()
    await open()
    await choose('Corner Market', 'Dining')
    press('Analyze new merchants')
    await waitFor(() => expect(picker('Book Stall')).toHaveTextContent('Groceries'))
    expect(picker('Corner Market')).toHaveTextContent('Dining')
    expect(box('Corner Market')).toBeChecked()
    // The owner had not decided this one, so it follows the new suggestion.
    expect(box('Book Stall')).toBeChecked()
  })

  it('asks before discarding choices', async () => {
    const round = { id: 77, state: 'completed', reanalyze: true, since: '2026-12-19T21:30:00Z', total_groups: 1, completed_groups: 1,
      remaining_groups: 0, failed_groups: 0, created_at: '2026-12-19T21:30:00Z', updated_at: '2026-12-19T21:46:00Z' }
    let discards = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, () => preview([market], { analysis_round: discards ? undefined : round })),
      http.post(`${API}/categorization-rules/analysis`, () => {
        discards++
        return HttpResponse.json({ data: { ...round, state: 'discarded', discarded_at: '2026-12-22T00:00:00Z' } })
      }),
    )
    const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
    mount()
    await open()
    await choose('Corner Market', 'Dining')
    press('Discard')
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(discards).toBe(0)
    expect(picker('Corner Market')).toHaveTextContent('Dining')
    press('Discard')
    expect(await screen.findByText('Analysis discarded.')).toBeVisible()
    await waitFor(() => expect(picker('Corner Market')).toHaveTextContent('Choose a category…'))
    expect(window.localStorage).toHaveLength(0)
    confirm.mockRestore()
  })

  it('clears the saved draft for applied groups only', async () => {
    let groups = [market, stall]
    server.use(http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
      const body = await request.json() as { dry_run?: boolean }
      if (body.dry_run) return preview(groups)
      groups = [market, stall]
      return HttpResponse.json({ data: { dry_run: false, scanned: 1, updated: 1, recategorized: 1, skipped_manual: 0, run_id: 3 } })
    }))
    mount()
    await open()
    await choose('Corner Market', 'Dining')
    await choose('Book Stall', 'Groceries')
    fireEvent.click(box('Book Stall'))
    press('Continue')
    press('Apply to 1 transaction')
    await screen.findByText(/1 changed category/)
    press('Close')
    await open()
    expect(picker('Corner Market')).toHaveTextContent('Choose a category…')
    expect(picker('Book Stall')).toHaveTextContent('Groceries')
    expect(box('Book Stall')).not.toBeChecked()
  })

  it("does not restore another user's draft", async () => {
    server.use(http.post(`${API}/categorization-rules/apply`, () => preview([market])))
    mount()
    await open()
    await choose('Corner Market', 'Dining')
    cleanup()
    useAuthStore.setState({ user: { id: 2, is_admin: true } })
    mount()
    await open()
    expect(picker('Corner Market')).toHaveTextContent('Choose a category…')
  })

  it('ignores a damaged draft and works when the browser blocks storage', async () => {
    server.use(http.post(`${API}/categorization-rules/apply`, () => preview([market])))
    window.localStorage.setItem('offbook.organize.1', '{broken')
    const setItem = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('blocked') })
    mount()
    await open()
    await choose('Corner Market', 'Dining')
    press('Close')
    await open()
    expect(picker('Corner Market')).toHaveTextContent('Dining')
    setItem.mockRestore()
  })
})
