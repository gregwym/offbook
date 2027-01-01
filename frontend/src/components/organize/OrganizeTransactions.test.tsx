import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, expect, it, vi } from 'vitest'
import * as fx from '../../test/fixtures'
import { entry, group, improvement, view } from '../../test/organize'
import { server } from '../../test/server'
import { renderPage, resetStores } from '../../test/testUtils'
import { useAuthStore } from '../../store/authStore'
import { useCategoriesStore } from '../../store/categoriesStore'
import type { OrganizeApplied, OrganizeRun, OrganizeView } from '../../types/organize'
import { OrganizeTransactions } from './OrganizeTransactions'

const API = '/api/v1'
const run = (more: Partial<OrganizeRun> = {}): OrganizeRun => ({
  id: 1, state: 'running', total: 2, remaining: 1, failed: 0, created_at: '2026-06-01T12:00:00Z', updated_at: '2026-06-01T12:00:00Z', ...more,
})

// A stand-in server: `state.view` is what it suggests, `sent` what it was asked.
// Applying leaves `rest` to organize.
function serve(first: OrganizeView, applied: Partial<OrganizeApplied> = {}, rest = view([])) {
  const state = { view: first }
  const drop = (key: string) => { state.view = { ...state.view, suggestions: state.view.suggestions?.filter(v => v.key !== key) } }
  const sent: [string, unknown?][] = []
  const ok = (data: unknown) => HttpResponse.json({ data })
  server.use(
    http.get(`${API}/organize`, () => ok(state.view)),
    http.get(`${API}/organize/run`, () => ok(state.view.run)),
    http.patch(`${API}/me/settings`, async ({ request }) => {
      const change = await request.json() as { classification_preferences: string }
      sent.push(['preferences', change.classification_preferences])
      state.view = { ...state.view, preferences: change.classification_preferences }
      return ok({ user_id: 1, auto_price_refresh: false, ...change })
    }),
    http.post(`${API}/organize/estimate`, () => {
      sent.push(['estimate'])
      return ok({ questions: 12, calls: 1, input_tokens: 2500, output_tokens: 500, effort: 'low' })
    }),
    http.post(`${API}/organize/run`, async ({ request }) => {
      sent.push(['run', await request.json()])
      state.view = { ...state.view, run: run() }
      return ok(state.view.run)
    }),
    http.post(`${API}/organize/run/pause`, () => {
      state.view = { ...state.view, run: run({ state: 'paused' }) }
      return ok(state.view.run)
    }),
    http.delete(`${API}/organize/run`, () => {
      sent.push(['discard'])
      state.view = { ...state.view, run: null }
      return new HttpResponse(null, { status: 204 })
    }),
    http.post(`${API}/organize/apply`, async ({ request }) => {
      sent.push(['apply', (await request.json() as { decisions: unknown }).decisions])
      state.view = rest
      return ok({ receipt_id: 8, updated: 1, ...applied })
    }),
    http.post(`${API}/organize/suggestions/:action`, async ({ request, params }) => {
      const body = await request.json() as { key: string, version?: string }
      sent.push([params.action as string, body])
      drop(body.key)
      return ok(params.action === 'apply' ? { receipt_id: 8, updated: 1 } : null)
    }),
    http.post(`${API}/changes/8/undo`, () => ok({ restored: 1, kept: 0, kept_categories: 0 })),
  )
  return { state, sent }
}

const press = (name: string | RegExp) => fireEvent.click(screen.getByRole('button', { name }))
const row = (merchant: string) => screen.getByRole('button', { name: `Category for ${merchant}` })
const box = (merchant: string) => screen.getByRole('checkbox', { name: `Select ${merchant}` })
function choose(merchant: string, option: string | RegExp) {
  fireEvent.click(row(merchant))
  fireEvent.click(within(screen.getByRole('listbox')).getByRole('option', { name: option }))
}
async function open() {
  const page = renderPage(<OrganizeTransactions onChange={changed} accountName={() => 'Checking'} />)
  press('Organize transactions')
  await waitFor(() => expect(screen.queryByText(/Checking transactions/)).toBeNull())
  return page
}
const changed = vi.fn()

beforeEach(() => {
  resetStores()
  window.localStorage.clear()
  changed.mockClear()
})

const cafe = group('Cafe', [1], { suggestion: { category_id: 1 }, source: 'history', reason: '3 earlier purchases', ready: true })
const kiosk = group('Kiosk', [2], { reason: 'No reliable match' })

it('applies ready suggestions and the owner’s choices together, then offers undo', async () => {
  const { sent } = serve(view([cafe, kiosk]))
  await open()
  expect(sent).toEqual([])
  expect(box('Cafe')).toBeChecked()
  expect(screen.queryByRole('checkbox', { name: 'Select Kiosk' })).toBeNull()
  expect(screen.getByText('3 earlier purchases')).toBeVisible()
  choose('Kiosk', 'Travel › Hotels')
  expect(box('Kiosk')).toBeChecked()
  press('Continue')
  expect(screen.getByText('Uncategorized → Dining')).toBeVisible()
  expect(screen.getByText('Budget · No active budget → Food')).toBeVisible()
  expect(screen.getByText('Uncategorized → Travel › Hotels')).toBeVisible()
  expect(screen.getByText('Nothing left to organize')).toBeVisible()
  press('Apply to 2 transactions')
  expect(await screen.findByText('Saved 2 transactions. Nothing left to organize.')).toBeVisible()
  expect(sent).toEqual([['apply', [
    { key: 'kiosk', transaction_ids: [2], category_id: 3 },
    { key: 'cafe', transaction_ids: [1], category_id: 1 },
  ]]])
  expect(changed).toHaveBeenCalledOnce()
  expect(window.localStorage).toHaveLength(0)
  press('Undo')
  expect(await screen.findByText(/1 transaction is back/)).toBeVisible()
})

it('keeps every choice through a reload, a failed save and a refused merchant', async () => {
  const { sent } = serve(view([cafe, kiosk]), { refused: [{ key: 'kiosk', reason: 'That category no longer exists.' }] }, view([kiosk]))
  const page = await open()
  choose('Kiosk', 'Travel')
  page.unmount()
  await open()
  expect(row('Kiosk')).toHaveTextContent('Travel')
  expect(box('Kiosk')).toBeChecked()

  server.use(http.post(`${API}/organize/apply`, () => HttpResponse.json({ error: 'database is busy' }, { status: 503 }), { once: true }))
  press('Continue')
  press('Apply to 2 transactions')
  expect(await screen.findByText('The server could not save your choices. database is busy')).toBeVisible()
  press('Try again')
  expect(await screen.findByText('Saved 1 transaction. 1 transaction left to organize.')).toBeVisible()
  expect(screen.getByRole('alert')).toHaveTextContent('Kiosk: That category no longer exists.')
  expect(sent).toHaveLength(1)

  press('Review the rest')
  expect(await screen.findByRole('button', { name: 'Category for Kiosk' })).toHaveTextContent('Travel')
  expect(screen.queryByRole('button', { name: 'Category for Cafe' })).toBeNull()
})

it('says what was split meanwhile, and does not save twice', async () => {
  const { sent } = serve(view([cafe]), { updated: 0, receipt_id: undefined, skipped: [1] }, view([kiosk]))
  await open()
  press('Continue')
  server.use(http.get(`${API}/organize`, () => HttpResponse.json({ error: 'database is busy' }, { status: 503 }), { once: true }))
  press('Apply to 1 transaction')
  expect(await screen.findByText('The server could not load your transactions. database is busy')).toBeVisible()
  press('Try again')
  expect(await screen.findByText(/^Nothing was saved\. 1 transaction was removed or split .* 1 transaction left to organize\.$/)).toBeVisible()
  expect(screen.getByRole('button', { name: 'Review the rest' })).toBeVisible()
  expect(sent).toHaveLength(1)
})

it('confirms suggested categories first and creates one added in a row only on apply', async () => {
  const { sent } = serve(view([group('Vet', [1], { suggestion: { new: { name: 'Pets' } }, source: 'ai', confidence: .8, ready: true }), kiosk]))
  await open()
  expect(screen.getByRole('heading', { name: 'Confirm new categories' })).toBeVisible()
  const name = screen.getByLabelText('Category name')
  fireEvent.change(name, { target: { value: '' } })
  expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()
  fireEvent.change(name, { target: { value: 'Animals' } })
  press('Continue')
  expect(row('Vet')).toHaveTextContent('Animals')

  choose('Kiosk', '+ New category')
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Snacks' } })
  fireEvent.change(screen.getByLabelText('Group under (optional)'), { target: { value: '1' } })
  press('Add')
  expect(row('Kiosk')).toHaveTextContent('Dining › Snacks')
  press('Continue')
  expect(screen.getByText('New categories · Dining › Snacks, Animals')).toBeVisible()
  press('Apply to 2 transactions')
  await screen.findByText(/^Saved 2/)
  expect(sent).toEqual([['apply', [
    { key: 'kiosk', transaction_ids: [2], new: { name: 'Snacks', parent_id: 1 } },
    { key: 'vet', transaction_ids: [1], new: { name: 'Animals' } },
  ]]])
})

it('asks the model only when told to, follows the analysis and continues after a stop', async () => {
  const { state, sent } = serve(view([kiosk], { pending: 2 }))
  await open()
  expect(screen.getByText('2 merchants not analyzed yet. Nothing is sent to demo until you choose.')).toBeVisible()
  press('Analyze new merchants')
  expect(await screen.findByText('1 of 2 merchants')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Category for Kiosk' })).toBeNull()
  press('Pause')
  expect(await screen.findByText(/^Paused/)).toBeVisible()
  press('Continue')
  await waitFor(() => expect(sent).toHaveLength(2))
  state.view = view([{ ...kiosk, suggestion: { category_id: 1 }, source: 'ai', confidence: .95, reason: 'A snack stand' }],
    { run: run({ state: 'failed', error_code: 'ANALYSIS_QUOTA' }), pending: 1 })
  expect(await screen.findByText(/out of quota. 1 merchant not analyzed/, {}, { timeout: 4000 })).toBeVisible()
  expect(screen.getByText('AI 95%')).toBeVisible()
  press('Try again')
  await waitFor(() => expect(sent).toHaveLength(3))
  expect(sent.every(([what, body]) => what === 'run' && !(body as { everything: boolean }).everything)).toBe(true)
})

it('shows the size of a full re-analysis before starting it, and saves preferences first', async () => {
  const { sent } = serve(view([]))
  await open()
  expect(screen.getByText('Nothing to organize.')).toBeVisible()
  press('Re-analyze all merchants')
  expect(await screen.findByText(/12 merchants · 1 AI call · about 3k tokens/)).toBeVisible()
  press('Cancel')
  press('Re-analyze all merchants')
  const preferences = await screen.findByLabelText('Your preferences (optional)')
  expect(preferences).toHaveValue('')
  fireEvent.change(preferences, { target: { value: ' Coffee is Dining. ' } })
  press('Start')
  await screen.findByText('Analyzing transactions')
  expect(sent.slice(-2)).toEqual([['preferences', 'Coffee is Dining.'], ['run', { everything: true }]])
})

it('keeps preferences for later without starting an analysis', async () => {
  const { sent } = serve(view([kiosk], { preferences: 'Tea is Dining.' }))
  await open()
  press('Preferences')
  expect(screen.getByText('Sort these.')).toBeInTheDocument()
  const box = screen.getByLabelText('Your preferences (optional)')
  expect(box).toHaveValue('Tea is Dining.')
  fireEvent.change(box, { target: { value: '' } })
  press('Save')
  expect(await screen.findByRole('button', { name: 'Category for Kiosk' })).toBeVisible()
  expect(sent).toEqual([['preferences', '']])
})

it('asks before discarding an analysis together with choices', async () => {
  const { sent } = serve(view([kiosk], { run: run({ state: 'done', remaining: 0 }) }))
  await open()
  expect(screen.getByText('Results from the analysis on Jun 1, 2026')).toBeVisible()
  choose('Kiosk', 'Dining')
  press('Discard')
  const ask = () => within(screen.getByRole('dialog', { name: 'Discard this analysis?' }))
  fireEvent.click(ask().getByRole('button', { name: 'Cancel' }))
  expect(sent).toEqual([])
  press('Discard')
  fireEvent.click(ask().getByRole('button', { name: 'Discard' }))
  await waitFor(() => expect(sent).toEqual([['discard']]))
  await waitFor(() => expect(row('Kiosk')).toHaveTextContent('Choose a category…'))
})

it('applies an improvement on its own, moves choices with a merge, and can undo it', async () => {
  const merge = improvement('merge:2:3', {
    version: 'merge:v2', kind: 'merge', subject: 'Travel › Hotels', target: 'Travel', category_id: 3, target_id: 2, reason: 'Same thing', count: 2, rules: 1,
    impact: [{ from: 'Travel › Hotels', to: 'Travel', count: 2, totals: [{ currency: 'USD', amount: '-84.5' }] }],
    budget_moves: [{ to: 'Travel' }],
    transactions: [entry(7, { name: 'Night train', category_id: 3 }), entry(8, { category_id: 3 })],
  })
  const { sent } = serve(view([kiosk], { suggestions: [merge] }))
  await open()
  press('Continue')
  choose('Kiosk', 'Travel › Hotels')
  press('Back')
  const line = within(screen.getByRole('article', { name: 'Merge Travel › Hotels into Travel' }))
  expect(line.getByText(/^Same thing/).closest('p')).toHaveTextContent(
    'Same thing · 2 transactions · Moves −$84.50 in reports · Personal budget none → Travel · Includes 1 rule')
  expect(line.queryByText('Night train')).toBeNull()
  fireEvent.click(line.getByRole('button', { name: /^Show transactions/ }))
  expect(line.getByText('Night train')).toBeVisible()
  fireEvent.click(line.getByRole('button', { name: 'Apply' }))
  expect(await screen.findByText('Done: Merge Travel › Hotels into Travel.')).toBeVisible()
  await waitFor(() => expect(screen.queryByRole('article')).toBeNull())
  expect(sent).toEqual([['apply', { key: 'merge:2:3', version: 'merge:v2' }]])
  expect(changed).toHaveBeenCalledOnce()
  expect(row('Kiosk')).toHaveTextContent('Travel')
  expect(row('Kiosk')).not.toHaveTextContent('Hotels')
  await waitFor(() => expect(screen.getByRole('button', { name: 'Undo' })).toBeEnabled())
  press('Undo')
  expect(await screen.findByText(/1 transaction is back/)).toBeVisible()
  expect(screen.queryByText(/^Done/)).toBeNull()
})

it('asks about improvements on one page only, and keeps a dismissal', async () => {
  const list = [improvement('rename:1'), improvement('rename:2', { subject: 'Travel', target: 'Trips' })]
  const { sent } = serve(view([kiosk], { pending: 1, suggestions: list }))
  server.use(http.post(`${API}/organize/suggestions/dismiss`, () => HttpResponse.json({ error: 'database is busy' }, { status: 503 }), { once: true }))
  await open()
  const dismiss = () => fireEvent.click(screen.getAllByRole('button', { name: 'Dismiss' })[0])
  dismiss()
  expect(await screen.findByText('The server could not dismiss this suggestion. database is busy')).toBeVisible()
  dismiss()
  await waitFor(() => expect(screen.queryByText(/Rename Dining/)).toBeNull())
  expect(sent).toEqual([['dismiss', { key: 'rename:1' }]])

  await waitFor(() => expect(screen.getByRole('button', { name: 'Continue' })).toBeEnabled())
  press('Continue')
  expect(screen.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
  expect(screen.queryByText(/Rename/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Analyze new merchants' })).toBeNull()
  press('Back')
  expect(screen.getByText(/Rename Travel/)).toBeVisible()
  dismiss()
  // Nothing left to suggest, so the review comes up.
  expect(await screen.findByRole('heading', { name: 'Review transactions' })).toBeVisible()
})

it('tells rules and spelling fixes apart from what changes reports', async () => {
  serve(view([], { suggestions: [
    improvement('rule:a:1', { kind: 'rule', subject: 'Corner Cafe', target: 'Dining', reason: 'You chose this 3 times by hand', count: 0 }),
    improvement('merge_tag:trip', { kind: 'merge_tag', subject: 'trip', target: 'Trip', reason: 'Two spellings of one tag' }),
    improvement('unused:9', { kind: 'remove', subject: 'Hobbies', target: undefined, reason: 'Nothing is in it', count: 0, transactions: [] }),
    improvement('file:b:1', { kind: 'file', subject: 'Market', target: 'Dining', reason: '8 of 11 transactions are there', count: 3, budget_moves: [{ to: 'Food' }], impact: [
      { from: 'Travel', to: 'Dining', count: 2, totals: [{ currency: 'USD', amount: '-20' }] },
      { from: 'Uncategorized', to: 'Dining', count: 1, totals: [{ currency: 'USD', amount: '-5' }, { currency: 'CAD', amount: '-7' }] },
    ] }),
  ] }))
  await open()
  const line = (name: string) => screen.getByRole('article', { name })
  expect(line('Always file Corner Cafe under Dining')).toHaveTextContent('New transactions only · Reports and budgets stay the same')
  fireEvent.click(within(line('Always file Corner Cafe under Dining')).getByRole('button', { name: /^Show/ }))
  expect(line('Always file Corner Cafe under Dining')).toHaveTextContent('You filed the rest yourself; those stay as they are.')
  expect(line('Merge tag trip into Trip')).toHaveTextContent('1 transaction · Reports and budgets stay the same')
  expect(within(line('Remove Hobbies')).queryByRole('button', { name: /^Show/ })).toBeNull()
  expect(line('File Market under Dining')).toHaveTextContent('Moves −$25.00, −CA$7.00 in reports from 2 categories · Personal budget none → Food')
  expect(screen.queryByText('Nothing to organize.')).toBeNull()
})

it('shows household budgets with combined limits and other members’ work without saying nothing changes', async () => {
  serve(view([], { suggestions: [
    improvement('merge:1:2', { kind: 'merge', subject: 'Dining', target: 'Travel', category_id: 1, target_id: 2, reason: 'Same as Travel', count: 0,
      budgets: 1, transactions: [], budget_moves: [{ household: true, from: 'Dining', to: 'Travel', added: true }] }),
    improvement('move:1:2', { kind: 'move', subject: 'Dining', target: 'Travel', reason: 'Others filed here', count: 0, others: 4, transactions: [] }),
  ] }))
  await open()
  const merged = screen.getByRole('article', { name: 'Merge Dining into Travel' })
  expect(merged).toHaveTextContent('Same as Travel · 0 transactions · Household budget Dining → Travel (limits combined) · Includes 1 budget')
  expect(merged).not.toHaveTextContent('Reports and budgets stay the same')
  const moved = screen.getByRole('article', { name: 'Move Dining to Travel' })
  expect(moved).toHaveTextContent('Others filed here · 0 transactions · Includes 4 transactions of other members')
  expect(moved).not.toHaveTextContent('Reports and budgets stay the same')
})

it('shows target existing spending moving with a household budget', async () => {
  serve(view([], { suggestions: [
    improvement('merge:1:3', { kind: 'merge', subject: 'Dining', target: 'Travel › Hotels', category_id: 1, target_id: 3, reason: 'Same place',
      count: 0, transactions: [], budget_moves: [
        { household: true, from: 'Dining', to: 'Travel › Hotels' },
        { household: true, from: 'Travel', to: 'Travel › Hotels', existing: true },
      ] }),
  ] }))
  await open()
  expect(screen.getByRole('article', { name: 'Merge Dining into Travel › Hotels' }))
    .toHaveTextContent('Same place · 0 transactions · Household budget Dining → Travel › Hotels · Household budget Travel → Travel › Hotels (existing spending)')
})

it('reads the list again when a suggestion is out of date', async () => {
  const { state } = serve(view([], { suggestions: [improvement('rename:1')] }))
  server.use(http.post(`${API}/organize/suggestions/apply`, () => {
    state.view = view([])
    return HttpResponse.json({ code: 'SUGGESTION_GONE', error: 'gone' }, { status: 409 })
  }))
  await open()
  press('Apply')
  expect(await screen.findByText('That suggestion no longer applies, so nothing changed.')).toBeVisible()
  expect(screen.getByText('Nothing to organize.')).toBeVisible()
  expect(changed).not.toHaveBeenCalled()
})

it('refreshes and asks to check a suggestion that changed since it was shown', async () => {
  const { state } = serve(view([], { suggestions: [improvement('rename:1', { version: 'old' })] }))
  let sent: unknown
  server.use(http.post(`${API}/organize/suggestions/apply`, async ({ request }) => {
    sent = await request.json()
    state.view = view([], { suggestions: [improvement('rename:1', { version: 'new', reason: 'Now two more' })] })
    return HttpResponse.json({ code: 'SUGGESTION_CHANGED', error: 'changed' }, { status: 409 })
  }))
  await open()
  press('Apply')
  expect(await screen.findByText('That suggestion changed, so nothing was applied. Check it and try again.')).toBeVisible()
  expect(sent).toEqual({ key: 'rename:1', version: 'old' })
  expect(await screen.findByText(/^Now two more/)).toBeVisible()
  expect(changed).not.toHaveBeenCalled()
})

it('shows one merchant’s transactions, and lets one be left out', async () => {
  const shop = { ...group('Shop', [1, 2, 3], { from_id: 1, suggestion: { category_id: 2 }, source: 'ai', confidence: .6 }) }
  serve(view([shop, { ...group('Cash', []), transactions: [entry(5, { currency: 'CAD' }), entry(6)] }]))
  await open()
  fireEvent.click(box('Shop'))
  press('Show transactions for Shop')
  fireEvent.click(screen.getByRole('checkbox', { name: 'Select Entry 2 2' }))
  expect(screen.getByText('1 merchant · 2 transactions selected')).toBeVisible()
  expect(screen.getByText('BANK 2')).toBeVisible()
})

it('shows the whole bank text, and the original records without losing a choice', async () => {
  const long = 'PAYMENT TO FABRIKAM CARD-HOUSING Q1W2E3R4T5 0001112223334445556667778889990 SPRINGFIELD BRANCH OFFICE'
  const records: string[] = []
  server.use(http.get(`${API}/accounts/:account/source-records`, ({ request, params }) => {
    records.push(`${params.account} ${new URL(request.url).searchParams.get('transaction_id')}`)
    return HttpResponse.json({ data: [], total: 0 })
  }))
  serve(view([
    { ...group('Fabrikam rent payment', []), transactions: [entry(1, { name: 'Fabrikam rent payment', bank_description: long })] },
    { ...group('Corner Cafe', []), transactions: [entry(2, { name: 'Corner Cafe', bank_description: 'CORNER CAFE' })] },
    { ...group('Cash', []), transactions: [entry(3, { name: 'Cash', bank_description: '' })] },
    group('Shop', [4, 5]),
  ]))
  await open()
  // One transaction needs no opening; several do.
  expect(screen.getByText(long)).toBeVisible()
  expect(screen.getByText('Same as the name')).toBeVisible()
  expect(screen.getByText('None')).toBeVisible()
  expect(screen.queryByText('BANK 4')).toBeNull()

  choose('Shop', 'Travel')
  press('Show transactions for Shop')
  fireEvent.click(screen.getByRole('checkbox', { name: 'Select Entry 4 4' }))
  press('Original records for Entry 5 5')
  const dialog = await screen.findByRole('dialog', { name: 'Original records' })
  expect(dialog).toHaveTextContent('Entry 5')
  await waitFor(() => expect(records).toEqual(['1 5']))
  fireEvent.keyDown(window, { key: 'Escape' })
  expect(screen.queryByRole('dialog', { name: 'Original records' })).toBeNull()
  expect(screen.getByRole('dialog', { name: 'Organize transactions' })).toBeVisible()
  expect(row('Shop')).toHaveTextContent('Travel')
  expect(screen.getByRole('checkbox', { name: 'Select Entry 4 4' })).not.toBeChecked()
  expect(screen.getByRole('checkbox', { name: 'Select Entry 5 5' })).toBeChecked()
})

const styledOptions = [
  { id: 1, name: 'Dining', can_parent: true, budget: 'Food' },
  { id: 2, name: 'Travel', can_parent: true, budget: '' },
  { id: 3, name: 'Hotels', parent_id: 2, can_parent: false, budget: '' },
  { id: 4, name: 'Cafe', parent_id: 1, can_parent: false, budget: '' },
  { id: 5, name: 'Bakery', parent_id: 1, can_parent: false, budget: '' },
]
const styledCategories = [
  { ...fx.categoryGroceries, id: 1, name: 'Dining', icon: 'utensils', color: '#F59E0B' },
  { ...fx.categoryGroceries, id: 2, name: 'Travel', icon: 'plane', color: '#3B82F6' },
  { ...fx.categoryGroceries, id: 3, name: 'Hotels', parent_id: 2, icon: 'building', color: '#8B5CF6' },
  { ...fx.categoryGroceries, id: 4, name: 'Cafe', parent_id: 1, icon: 'landmark', color: '#10B981' },
  { ...fx.categoryGroceries, id: 5, name: 'Bakery', parent_id: 1, icon: 'gift', color: '#EC4899' },
]
const styledCategoriesHandler = () => http.get(`${API}/categories`, () =>
  HttpResponse.json({ data: styledCategories, total: styledCategories.length }))

it('keeps subcategory paths and real icons when the current category is the excluded parent', async () => {
  const shop = group('Shop', [1], { from_id: 1, suggestion: { category_id: 4 }, source: 'ai', confidence: .9, ready: false })
  serve(view([shop], { options: styledOptions }))
  server.use(styledCategoriesHandler())
  await open()
  await waitFor(() => expect(useCategoriesStore.getState().categories).toHaveLength(5))
  const trigger = row('Shop')
  expect(trigger).toHaveClass('min-h-9')
  fireEvent.click(trigger)
  const list = screen.getByRole('listbox', { name: 'Category for Shop' })
  const options = within(list).getAllByRole('option')
  expect(options.map((o) => o.textContent)).toEqual([
    'Suggested · Dining › Cafe', 'Keep Dining', 'Dining › Cafe', 'Dining › Bakery', 'Travel', 'Travel › Hotels', '+ New category',
  ])
  expect(within(list).queryByRole('option', { name: 'Dining' })).toBeNull()
  expect(options[2].querySelector('.lucide-landmark')).not.toBeNull()
  expect(options[2].querySelector('svg')).toHaveAttribute('width', '10')
  expect(options[2].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#10B981')
  expect(options[3].querySelector('.lucide-gift')).not.toBeNull()
  expect(options[3].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#EC4899')
  expect(options[5].querySelector('.lucide-building')).not.toBeNull()

  fireEvent.click(options[5])
  expect(trigger).toHaveTextContent('Travel › Hotels')
  expect(trigger.querySelector('svg.lucide-building')).toHaveAttribute('width', '9')
  expect(trigger.querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#8B5CF6')
})

it('shows real category icons and colors in the new-category replacement picker', async () => {
  const vet = group('Vet', [1], { suggestion: { new: { name: 'Pets' } }, source: 'ai', confidence: .8, ready: true })
  serve(view([vet], { options: styledOptions }))
  server.use(styledCategoriesHandler())
  await open()
  await waitFor(() => expect(useCategoriesStore.getState().categories).toHaveLength(5))
  expect(screen.getByRole('heading', { name: 'Confirm new categories' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Use existing' }))
  fireEvent.click(screen.getByRole('button', { name: 'Existing category' }))
  const list = screen.getByRole('listbox', { name: 'Existing category' })
  const options = within(list).getAllByRole('option')
  expect(options.map((o) => o.textContent)).toEqual(['Dining', 'Cafe', 'Bakery', 'Travel', 'Hotels'])
  expect(options[1]).toHaveClass('pl-8')
  expect(options[1].querySelector('.lucide-landmark')).not.toBeNull()
  expect(options[1].querySelector<HTMLElement>('span[style]')?.getAttribute('style')).toContain('#10B981')
  expect(options[4].querySelector('.lucide-building')).not.toBeNull()
  fireEvent.click(options[1])
  const trigger = screen.getByRole('button', { name: 'Existing category' })
  expect(trigger).toHaveTextContent('Dining / Cafe')
  expect(trigger.querySelector('.lucide-landmark')).not.toBeNull()
})

it('works on a member’s own transactions without category administration', async () => {
  useAuthStore.setState({ user: { id: 2, is_admin: false } })
  serve(view([group('Vet', [1], { suggestion: { new: { name: 'Pets' } }, ready: true })]))
  await open()
  expect(screen.getByRole('heading', { name: 'Review transactions' })).toBeVisible()
  fireEvent.click(row('Vet'))
  expect(screen.queryByRole('option', { name: '+ New category' })).toBeNull()
})

it('says how to fix missing model settings', async () => {
  serve(view([kiosk], { pending: 1 }))
  server.use(http.post(`${API}/organize/run`, () => HttpResponse.json({ code: 'ANALYSIS_SETTINGS', error: 'x' }, { status: 409 })))
  await open()
  press('Analyze new merchants')
  expect(await screen.findByText('Choose a model and turn on categorization in Settings.')).toBeVisible()
})
