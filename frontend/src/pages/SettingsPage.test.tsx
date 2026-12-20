import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import { useAuthStore } from '../store/authStore'
import { useCategoriesStore } from '../store/categoriesStore'
import { SettingsPage } from './SettingsPage'

import { loadPendingLink } from '../lib/plaidOAuth'

const plaid = vi.hoisted((): {
  open: ReturnType<typeof vi.fn>
  onSuccess?: () => void
  onExit?: (error: unknown) => void
} => ({ open: vi.fn() }))
vi.mock('react-plaid-link', () => ({
  usePlaidLink: (options: { token: string | null; onSuccess: () => void; onExit?: (error: unknown) => void }) => {
    plaid.onSuccess = options.onSuccess
    plaid.onExit = options.onExit
    return { open: plaid.open, ready: !!options.token }
  },
}))

const API = '/api/v1'

describe('SettingsPage smoke', () => {
  beforeEach(() => {
    resetStores()
    window.sessionStorage.clear()
    plaid.open.mockClear()
  })

  it('renders AI, price, and linked-institution sections without a stuck loading state or error banner', async () => {
    renderPage(<SettingsPage />)
    await expectHealthySmoke()
  })

  it('distinguishes a holdings notice from actual import errors', async () => {
    const common = { user_id: 1, status: 'active', last_sync_status: 'ok_with_errors' }
    server.use(http.get(`${API}/plaid/items`, () => HttpResponse.json({
      data: [
        { ...common, id: 1, plaid_item_id: 'mixed', institution_name: 'Mixed', holdings_notice: 'Some holdings were not updated.' },
        { ...common, id: 2, plaid_item_id: 'bank', institution_name: 'Bank', last_sync_error: '1 row failed to import', unresolved_sync_errors: 1 },
      ], total: 2,
    })))
    renderPage(<SettingsPage />)
    expect(await screen.findByText('Some holdings were not updated.')).toBeVisible()
    expect(screen.getAllByText(/with errors/)).toHaveLength(1)
    expect(screen.getByText(/1 row failed to import/)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Review 1 sync errors for Bank' })).toBeVisible()
  })

  it('reviews a relink from Linked Institutions and syncs the original connection choice', async () => {
    let confirmed = false
    let synced = false
    server.use(
      http.get(`${API}/plaid/items`, () => HttpResponse.json({
        data: [{
          id: 1, user_id: 1, plaid_item_id: 'relink-bank', institution_name: 'Test Bank',
          status: 'active', last_sync_status: synced ? 'ok' : 'error', needs_relink_review: !synced,
        }],
        total: 1,
      })),
      http.get(`${API}/plaid/items/relink-bank/relink`, () => HttpResponse.json({
        data: confirmed ? null : {
          kind: 'account',
          account: { id: 11, name: 'Incoming checking', mask: '1234', account_type: 'checking', currency: 'USD' },
          accounts: [{ id: 2, name: 'Original checking', last_four: '1234' }],
        },
      })),
      http.post(`${API}/plaid/items/relink-bank/relink`, async ({ request }) => {
        expect(await request.json()).toEqual({ kind: 'account', review_id: 11, match_id: 2 })
        confirmed = true
        return new HttpResponse(null, { status: 204 })
      }),
      http.post(`${API}/plaid/items/relink-bank/sync`, () => {
        synced = true
        return new HttpResponse(null, { status: 204 })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Review connection for Test Bank' }))
    expect(await screen.findByRole('dialog', { name: 'Review Plaid connection' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Confirm' })).toBeDisabled()
    fireEvent.change(await screen.findByLabelText('Which existing account matches?'), { target: { value: '2' } })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(synced).toBe(true)
  })

  // #364: a plaid_item stuck in reauth_required is an expected, actionable
  // state — not a page error — so it must render a "Reauthorize" CTA without
  // tripping the shared error-banner smoke check.
  it('shows a Reauthorize CTA for a reauth_required item, not an error banner', async () => {
    server.use(
      http.get(`${API}/plaid/items`, () =>
        HttpResponse.json({
          data: [
            {
              id: 1,
              user_id: 1,
              plaid_item_id: 'item-reauth-1',
              institution_name: 'Test Bank',
              status: 'active',
              last_sync_status: 'reauth_required',
              last_sync_error: 'ITEM_LOGIN_REQUIRED: the login details of this item have changed',
              unresolved_sync_errors: 0,
              created_at: '2026-01-01T00:00:00Z',
              updated_at: '2026-01-01T00:00:00Z',
            },
          ],
          total: 1,
        }),
      ),
    )

    renderPage(<SettingsPage />)

    expect(await screen.findByRole('button', { name: 'Reauthorize Test Bank' })).toBeInTheDocument()
    expect(screen.getByText(/needs you to sign in again/)).toBeInTheDocument()
    // #641: the raw Plaid code tells the user nothing they can act on.
    expect(screen.queryByText(/ITEM_LOGIN_REQUIRED/)).not.toBeInTheDocument()
    expect(document.getElementById('linked-institutions')).not.toBeNull()
    await expectHealthySmoke()
  })

  // #641: a failed reauthorization used to clear its own message (the error was
  // tied to the in-flight item id, which the failure resets).
  it('keeps a failed reauthorization message on the row', async () => {
    server.use(
      http.get(`${API}/plaid/items`, () =>
        HttpResponse.json({
          data: [
            {
              id: 1, user_id: 1, plaid_item_id: 'item-reauth-1', institution_name: 'Test Bank', status: 'active',
              last_sync_status: 'reauth_required', last_sync_error: null, unresolved_sync_errors: 0,
              created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
            },
          ],
          total: 1,
        }),
      ),
      http.post(`${API}/plaid/link/token`, () =>
        HttpResponse.json({ error: 'plaid is not configured on this instance', code: 'PLAID_NOT_CONFIGURED' }, { status: 503 }),
      ),
    )
    renderPage(<SettingsPage />)

    fireEvent.click(await screen.findByRole('button', { name: 'Reauthorize Test Bank' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Couldn’t start reauthorization: Plaid is not configured on this instance.',
    )
    expect(screen.getByRole('button', { name: 'Reauthorize Test Bank' })).toHaveTextContent('Reauthorize')
  })

  it('reauthorizes the original mixed connection using only its item ID', async () => {
    const calls: unknown[] = []
    const connection = { user_id: 1, status: 'active', last_sync_status: 'ok' }
    server.use(
      http.get(`${API}/plaid/items`, () => HttpResponse.json({
        data: [
          { ...connection, id: 1, plaid_item_id: 'card-item', institution_name: 'Mixed Institution', reauthorize_for: ['investments'] },
          { ...connection, id: 2, plaid_item_id: 'broker-item', institution_name: 'Healthy Bank' },
        ],
        total: 2,
      })),
      http.post(`${API}/plaid/link/token`, async ({ request }) => {
        calls.push(await request.json())
        return HttpResponse.json({ data: {
          link_token: 'link-card-test',
          expiration: new Date(Date.now() + 60_000).toISOString(),
        } })
      }),
      http.post(`${API}/plaid/items/card-item/sync`, ({ request }) => {
        calls.push(new URL(request.url).search)
        return new HttpResponse(null, { status: 204 })
      }),
    )

    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Reauthorize Mixed Institution' }))
    expect(screen.getByRole('button', { name: 'Reauthorize Healthy Bank' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Sync Healthy Bank' })).toBeInTheDocument()
    await waitFor(() => expect(plaid.open).toHaveBeenCalledOnce())
    expect(loadPendingLink()).toMatchObject({ mode: 'update', itemId: 'card-item' })
    act(() => plaid.onSuccess?.())
    await waitFor(() => expect(calls).toEqual([{ plaid_item_id: 'card-item' }, '']))
  })

  it('says when an authorized connection is waiting for its first transactions', async () => {
    server.use(
      http.get(`${API}/plaid/items`, () => HttpResponse.json({
        data: [{
          id: 1, user_id: 1, plaid_item_id: 'pending-bank', institution_name: 'Pending Bank',
          status: 'active', last_sync_status: 'ok', last_synced_at: '2026-12-15T00:00:00Z',
          transactions_pending: true,
        }],
        total: 1,
      })),
    )
    renderPage(<SettingsPage />)
    expect(await screen.findByText(/Waiting for the bank's first transactions/)).toBeVisible()
    expect(screen.queryByText(/Reauthorize to share/)).not.toBeInTheDocument()
  })

  it('shows a Link exit error under the connection that was being reauthorized', async () => {
    const connection = { user_id: 1, status: 'active', last_sync_status: 'reauth_required' }
    server.use(
      http.get(`${API}/plaid/items`, () => HttpResponse.json({
        data: [{ ...connection, id: 1, plaid_item_id: 'exit-bank', institution_name: 'Exit Bank' }],
        total: 1,
      })),
      http.post(`${API}/plaid/link/token`, () => HttpResponse.json({ data: {
        link_token: 'link-exit-test',
        expiration: new Date(Date.now() + 60_000).toISOString(),
      } })),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Reauthorize Exit Bank' }))
    await waitFor(() => expect(plaid.open).toHaveBeenCalledOnce())
    act(() => plaid.onExit?.({ error_code: 'INSTITUTION_DOWN', display_message: 'Bank offline' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Reauthorization didn’t finish: Bank offline')
  })

  it('does not offer a consent prompt when reauthorize_for is empty', async () => {
    server.use(
      http.get(`${API}/plaid/items`, () => HttpResponse.json({
        data: [{
          id: 1, user_id: 1, plaid_item_id: 'consented-bank', institution_name: 'Consented Bank',
          status: 'active', last_sync_status: 'ok', reauthorize_for: [],
        }],
        total: 1,
      })),
    )
    renderPage(<SettingsPage />)
    expect(await screen.findByRole('button', { name: 'Reauthorize Consented Bank' })).toBeInTheDocument()
    expect(screen.queryByText(/Reauthorize to share/)).not.toBeInTheDocument()
  })

  it('undoes a pending replacement and resumes the original connection from Settings', async () => {
    const confirmation = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const connection = { user_id: 1, status: 'active', last_sync_status: 'ok', institution_name: 'Example Bank' }
    const original = { ...connection, id: 1, plaid_item_id: 'original', created_at: '2026-01-01T00:00:00Z' }
    const replacement = { ...connection, id: 2, plaid_item_id: 'replacement', created_at: '2026-02-01T00:00:00Z', replaces_item_id: 'original', replacement_pending: true, needs_relink_review: true }
    let rows = [original, replacement]
    const calls: string[] = []
    server.use(
      http.get(`${API}/plaid/items`, () => HttpResponse.json({ data: rows, total: rows.length })),
      http.delete(`${API}/plaid/items/replacement`, ({ request }) => {
        calls.push(new URL(request.url).search)
        rows = [original]
        return HttpResponse.json({ data: { item_id: 'original' } })
      }),
      http.post(`${API}/plaid/items/original/sync`, () => {
        calls.push('original sync')
        return new HttpResponse(null, { status: 204 })
      }),
    )
    try {
      renderPage(<SettingsPage />)
      const undo = await screen.findByRole('button', { name: /^Undo replacement Example Bank/ })
      expect(screen.getByRole('button', { name: /^Review connection for Example Bank, connected/ })).toBeInTheDocument()
      expect(screen.getAllByRole('button', { name: /^Sync Example Bank, connected/ })).toHaveLength(2)
      expect(screen.getByRole('button', { name: /^Disconnect Example Bank, connected/ })).toBeDisabled()
      fireEvent.click(undo)
      expect(confirmation).toHaveBeenCalledWith(expect.stringContaining('original connection'))
      await waitFor(() => expect(undo).not.toBeInTheDocument())
      expect(calls).toEqual(['?undo_replacement=true', 'original sync'])
      expect(screen.getByRole('button', { name: 'Disconnect Example Bank' })).toBeEnabled()
    } finally {
      confirmation.mockRestore()
    }
  })


})

// #573: a user adds a category (optionally grouped), sees it listed and
// shared with every picker, renames it, and sees duplicate errors inline.
describe('SettingsPage categories', () => {
  beforeEach(() => {
    resetStores()
  })

  it('adds a category under a group, then renames it', async () => {
    const created = {
      id: 99, user_id: 1, parent_id: 1, name: 'Coffee', slug: 'coffee', is_system: false,
      created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    }
    let posted: unknown = null
    server.use(
      http.post(`${API}/categories`, async ({ request }) => {
        posted = await request.json()
        return HttpResponse.json({ data: created }, { status: 201 })
      }),
      http.patch(`${API}/categories/99`, async ({ request }) => {
        const body = (await request.json()) as { name: string }
        return HttpResponse.json({ data: { ...created, name: body.name } })
      }),
    )
    renderPage(<SettingsPage />)

    await screen.findByLabelText('New category')
    fireEvent.change(screen.getByLabelText('New category'), { target: { value: 'Coffee' } })
    fireEvent.change(screen.getByLabelText('Group under (optional)'), { target: { value: '1' } })
    fireEvent.click(screen.getByRole('button', { name: /Add category/ }))

    expect(await screen.findByText('in Groceries')).toBeInTheDocument()
    expect(posted).toEqual({ name: 'Coffee', parent_id: 1 })
    expect(useCategoriesStore.getState().categories.map((c) => c.name)).toContain('Coffee')

    fireEvent.click(screen.getByRole('button', { name: 'Rename Coffee' }))
    fireEvent.change(screen.getByLabelText('New name for Coffee'), { target: { value: 'Coffee shops' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Coffee shops')).toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('Renamed to “Coffee shops”')
    await expectHealthySmoke()
  })

  it('shows a duplicate name inline and keeps the typed name', async () => {
    server.use(
      http.post(`${API}/categories`, () =>
        HttpResponse.json(
          { error: 'a category with this name already exists', code: 'CATEGORY_NAME_TAKEN' },
          { status: 409 },
        ),
      ),
    )
    renderPage(<SettingsPage />)

    fireEvent.change(screen.getByLabelText('New category'), { target: { value: 'groceries' } })
    fireEvent.click(screen.getByRole('button', { name: /Add category/ }))

    expect(await screen.findByRole('alert')).toHaveTextContent('“groceries” already exists. Pick a different name.')
    expect(screen.getByLabelText('New category')).toHaveValue('groceries')
  })

  it('asks for a name instead of posting a blank one', async () => {
    renderPage(<SettingsPage />)
    fireEvent.click(screen.getByRole('button', { name: /Add category/ }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Enter a name for the category.')
  })

  // #575: delete or merge your own category, with a required destination.
  describe('delete or merge', () => {
    const mk = (id: number, name: string) => ({
      id, user_id: 1, parent_id: null, name, slug: name.toLowerCase(), is_system: false,
      created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    })
    const coffee = mk(98, 'Coffee')
    const cafes = mk(99, 'Cafes')
    const usage = { transactions: 3, splits: 1, rules: 1, budgets: 1, subcategories: 0 }

    it('requires a destination, then merges into the chosen category', async () => {
      let deleted: string | null = null
      let list = [coffee, cafes]
      server.use(
        http.get(`${API}/categories`, () => HttpResponse.json({ data: list, total: list.length })),
        http.get(`${API}/categories/98/usage`, () => HttpResponse.json({ data: usage })),
        http.delete(`${API}/categories/98`, ({ request }) => {
          deleted = new URL(request.url).searchParams.get('replace_with')
          list = [cafes]
          return HttpResponse.json({ data: usage })
        }),
      )
      renderPage(<SettingsPage />)

      fireEvent.click(await screen.findByRole('button', { name: 'Delete or merge Coffee' }))
      expect(await screen.findByText('Used by 3 transactions, 1 split line, 1 rule and 1 budget.')).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Delete “Coffee”' }))
      expect(await screen.findByRole('alert')).toHaveTextContent('Choose where to move what uses this category.')
      expect(deleted).toBeNull()

      fireEvent.change(screen.getByLabelText('Move everything to'), { target: { value: '99' } })
      expect(screen.getByText(/moves to “Cafes”, which merges the two/)).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Merge into “Cafes”' }))

      await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Merged “Coffee” into “Cafes”'))
      expect(deleted).toBe('99')
      expect(useCategoriesStore.getState().categories.map((c) => c.name)).toEqual(['Cafes'])
      expect(screen.queryByRole('button', { name: 'Delete or merge Coffee' })).not.toBeInTheDocument()
      await expectHealthySmoke()
    })

    it('deletes to Uncategorized and explains what happens to rules and budgets', async () => {
      let deleted: string | null = null
      server.use(
        http.get(`${API}/categories`, () => HttpResponse.json({ data: [coffee], total: 1 })),
        http.get(`${API}/categories/98/usage`, () => HttpResponse.json({ data: usage })),
        http.delete(`${API}/categories/98`, ({ request }) => {
          deleted = new URL(request.url).searchParams.get('replace_with')
          return HttpResponse.json({ data: usage })
        }),
      )
      renderPage(<SettingsPage />)

      fireEvent.click(await screen.findByRole('button', { name: 'Delete or merge Coffee' }))
      fireEvent.change(await screen.findByLabelText('Move everything to'), { target: { value: 'none' } })
      expect(screen.getByText(/become uncategorized/)).toHaveTextContent('Budgets for “Coffee” are removed.')
      fireEvent.click(screen.getByRole('button', { name: 'Delete “Coffee”' }))

      await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Deleted “Coffee” and moved 4 transactions'))
      expect(deleted).toBe('none')
    })

    it('keeps the panel open with a sentence when the delete fails', async () => {
      server.use(
        http.get(`${API}/categories`, () => HttpResponse.json({ data: [coffee, cafes], total: 2 })),
        http.get(`${API}/categories/98/usage`, () => HttpResponse.json({ data: usage })),
        http.delete(`${API}/categories/98`, () =>
          HttpResponse.json({ error: 'pick another', code: 'INVALID_REPLACEMENT' }, { status: 400 })),
      )
      renderPage(<SettingsPage />)

      fireEvent.click(await screen.findByRole('button', { name: 'Delete or merge Coffee' }))
      fireEvent.change(await screen.findByLabelText('Move everything to'), { target: { value: '99' } })
      fireEvent.click(screen.getByRole('button', { name: 'Merge into “Cafes”' }))
      expect(await screen.findByRole('alert')).toHaveTextContent('That category is no longer available. Pick another one.')
      expect(screen.getByRole('button', { name: 'Merge into “Cafes”' })).toBeEnabled()
    })
  })
})

// #971: Settings → Categories groups the unified built-in and custom list
// under collapsible top-level rows, with temporary search expansion.
describe('SettingsPage grouped category list', () => {
  const stamp = '2026-07-01T00:00:00Z'
  const mk = (id: number, name: string, parent_id: number | null, user_id: number | null) => ({
    id, user_id, parent_id, name, slug: `${name.toLowerCase()}-${id}`,
    is_system: user_id == null, created_at: stamp, updated_at: stamp,
  })
  const grouped = [
    mk(1, 'Food', null, null),
    mk(11, 'Restaurants', 1, null),
    mk(12, 'Coffee', 1, 1),
    mk(2, 'Transport', null, null),
    mk(21, 'Trains', 2, null),
    mk(22, 'Coffee', 2, 1),
    mk(23, 'Ferry', 2, 1),
    mk(3, 'Bills', null, null),
    mk(4, 'Hobbies', null, 1),
    mk(41, 'Coffee', 4, 1),
    mk(42, 'Books', 4, 1),
    mk(5, 'Other', null, 1),
    mk(6, 'Coffee', null, 1),
    mk(61, 'Stray', 999, 1),
  ]
  const section = () => document.getElementById('categories') as HTMLElement
  const rowIDs = () => Array.from(section().querySelectorAll<HTMLElement>('[data-category-id]'))
    .map((el) => Number(el.dataset.categoryId))
  const row = (id: number) => section().querySelector<HTMLElement>(`[data-category-id="${id}"]`)
  const childIDs = (id: number) => Array.from(
    section().querySelectorAll<HTMLElement>(`[data-category-id][data-parent-id="${id}"]`),
  ).map((el) => Number(el.dataset.categoryId))

  function installGrouped() {
    const writes: string[] = []
    let reads = 0
    server.use(
      http.get(`${API}/categories`, () => {
        reads++
        return HttpResponse.json({ data: grouped, total: grouped.length })
      }),
      http.post(`${API}/categories`, () => {
        writes.push('POST')
        return HttpResponse.json({ error: 'unexpected write' }, { status: 500 })
      }),
      http.patch(`${API}/categories/:id`, () => {
        writes.push('PATCH')
        return HttpResponse.json({ error: 'unexpected write' }, { status: 500 })
      }),
      http.delete(`${API}/categories/:id`, () => {
        writes.push('DELETE')
        return HttpResponse.json({ error: 'unexpected write' }, { status: 500 })
      }),
    )
    return { writes, reads: () => reads }
  }

  beforeEach(() => {
    resetStores()
  })

  it('starts at the top level, expands in place and shows every ID exactly once', async () => {
    installGrouped()
    renderPage(<SettingsPage />)
    await waitFor(() => expect(rowIDs()).toHaveLength(7))

    expect(rowIDs()).toEqual([1, 2, 3, 4, 5, 6, 61])
    for (const id of [11, 12, 21, 22, 23, 41, 42]) expect(row(id)).toBeNull()
    expect(within(row(1)!).getByText('Food')).toBeVisible()
    expect(within(row(1)!).getByText('(2)')).toBeVisible()
    expect(within(row(2)!).getByText('(3)')).toBeVisible()
    expect(within(row(4)!).getByText('(2)')).toBeVisible()

    for (const id of [3, 5, 6, 61]) {
      expect(within(row(id)!).queryByRole('button', { name: /^(Expand|Collapse)/ })).toBeNull()
    }
    const foodToggle = screen.getByRole('button', { name: 'Expand Food' })
    expect(foodToggle.tagName).toBe('BUTTON')
    expect(foodToggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('button', { name: 'Expand Transport' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('button', { name: 'Expand Hobbies' })).toHaveAttribute('aria-expanded', 'false')
    expect(within(row(1)!).getByRole('button', { name: 'Rename Food' })).toBeVisible()
    expect(within(row(1)!).getByRole('button', { name: 'Delete or merge Food' })).toBeVisible()
    expect(within(row(3)!).getByRole('button', { name: 'Rename Bills' })).toBeVisible()
    expect(within(row(5)!).getByRole('button', { name: 'Rename Other' })).toBeVisible()
    expect(within(row(6)!).getByRole('button', { name: 'Delete or merge Coffee' })).toBeVisible()
    expect(within(row(61)!).getByRole('button', { name: 'Rename Stray' })).toBeVisible()

    foodToggle.focus()
    expect(foodToggle).toHaveFocus()
    fireEvent.click(foodToggle)

    const collapseFood = screen.getByRole('button', { name: 'Collapse Food' })
    expect(collapseFood).toHaveAttribute('aria-expanded', 'true')
    const controlledIDs = collapseFood.getAttribute('aria-controls')!.split(' ')
    expect(controlledIDs).toEqual(['category-row-11', 'category-row-12'])
    for (const controlledID of controlledIDs) expect(document.getElementById(controlledID)).toBeVisible()
    expect(rowIDs()).toEqual([1, 11, 12, 2, 3, 4, 5, 6, 61])
    expect(within(row(1)!.closest('li')!).queryByText('Coffee')).toBeNull()
    expect(childIDs(1)).toEqual([11, 12])
    expect(row(11)!.dataset.depth).toBe('1')
    expect(row(12)!.dataset.depth).toBe('1')
    expect(within(row(12)!).getByText('in Food')).toBeVisible()
    expect(within(row(11)!).getByRole('button', { name: 'Rename Restaurants' })).toBeVisible()
    expect(within(row(12)!).getByRole('button', { name: 'Rename Coffee' })).toBeVisible()
    expect(within(row(12)!).getByRole('button', { name: 'Delete or merge Coffee' })).toBeVisible()
    expect(within(row(4)!).getByRole('button', { name: 'Rename Hobbies' })).toBeVisible()
    expect(within(row(4)!).getByRole('button', { name: 'Delete or merge Hobbies' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Expand Transport' }))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Hobbies' }))
    const allIDs = rowIDs()
    expect(allIDs).toHaveLength(grouped.length)
    expect(new Set(allIDs).size).toBe(grouped.length)
    expect(allIDs).toEqual([1, 11, 12, 2, 21, 22, 23, 3, 4, 41, 42, 5, 6, 61])
    expect(childIDs(1)).toEqual([11, 12])
    expect(childIDs(2)).toEqual([21, 22, 23])
    expect(childIDs(4)).toEqual([41, 42])
    expect(childIDs(61)).toEqual([])
    expect(within(row(41)!).getByText('in Hobbies')).toBeVisible()
    expect(within(row(61)!).getByText('Stray')).toBeVisible()
    expect(within(row(61)!).getByRole('button', { name: 'Rename Stray' })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Collapse Food' }))
    expect(screen.getByRole('button', { name: 'Expand Food' })).toHaveAttribute('aria-expanded', 'false')
    expect(row(11)).toBeNull()
    expect(row(12)).toBeNull()
    expect(rowIDs()).toHaveLength(12)
  })

  it('searches matching child paths temporarily and restores the earlier expanded state', async () => {
    const { writes, reads } = installGrouped()
    renderPage(<SettingsPage />)
    await waitFor(() => expect(rowIDs()).toHaveLength(7))
    const search = screen.getByRole('searchbox', { name: 'Search categories' })

    fireEvent.click(screen.getByRole('button', { name: 'Expand Transport' }))
    expect(rowIDs()).toHaveLength(10)

    fireEvent.change(search, { target: { value: 'coffee' } })
    expect(rowIDs()).toEqual([1, 12, 2, 22, 4, 41, 6])
    expect(new Set(rowIDs()).size).toBe(7)
    expect(childIDs(1)).toEqual([12])
    expect(childIDs(2)).toEqual([22])
    expect(childIDs(4)).toEqual([41])
    expect(within(row(12)!).getByText('in Food')).toBeVisible()
    expect(within(row(41)!).getByText('in Hobbies')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Collapse Food' })).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByRole('button', { name: 'Collapse Transport' })).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByRole('button', { name: 'Collapse Hobbies' })).toHaveAttribute('aria-expanded', 'true')

    fireEvent.change(search, { target: { value: 'transport' } })
    expect(rowIDs()).toEqual([2, 21, 22, 23])
    expect(childIDs(2)).toEqual([21, 22, 23])

    fireEvent.change(search, { target: { value: 'zzz' } })
    expect(rowIDs()).toEqual([])
    expect(screen.getByText('No matching categories')).toBeVisible()

    fireEvent.change(search, { target: { value: '' } })
    expect(rowIDs()).toEqual([1, 2, 21, 22, 23, 3, 4, 5, 6, 61])
    expect(screen.getByRole('button', { name: 'Expand Food' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('button', { name: 'Expand Hobbies' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('button', { name: 'Collapse Transport' })).toHaveAttribute('aria-expanded', 'true')
    expect(writes).toEqual([])
    expect(reads()).toBe(1)
  })

  it('shows the shared catalog read-only to an ordinary member', async () => {
    const { writes } = installGrouped()
    useAuthStore.setState({ user: { id: 2, is_admin: false } })
    renderPage(<SettingsPage />)
    await waitFor(() => expect(rowIDs()).toHaveLength(7))
    expect(screen.queryByLabelText('New category')).toBeNull()
    expect(within(section()).queryByRole('button', { name: /Rename|Delete/ })).toBeNull()
    expect(screen.getByText(/administrator manages its names and hierarchy/)).toBeVisible()
    expect(writes).toEqual([])
  })

  it('lets an administrator move a category to another parent', async () => {
    const patches: unknown[] = []
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: grouped, total: grouped.length })),
      http.patch(`${API}/categories/:id`, async ({ request }) => {
        const body = await request.json() as { name?: string; parent_id?: number | null }
        patches.push(body)
        const base = grouped.find((c) => c.id === 22)!
        return HttpResponse.json({ data: { ...base, parent_id: body.parent_id ?? null } })
      }),
    )
    renderPage(<SettingsPage />)
    await waitFor(() => expect(rowIDs()).toHaveLength(7))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Transport' }))
    const coffeeRow = row(22)!
    fireEvent.click(within(coffeeRow).getByRole('button', { name: 'Rename Coffee' }))
    fireEvent.change(within(row(22)!).getByLabelText('Group for Coffee'), { target: { value: '4' } })
    fireEvent.click(within(row(22)!).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(patches).toEqual([{ parent_id: 4 }]))
    expect(await screen.findByRole('status')).toHaveTextContent('Moved “Coffee”')
    await expectHealthySmoke()
  })

  it('shows a newly added child inside its parent even after an old search hid everything', async () => {
    const { writes } = installGrouped()
    const created = mk(99, 'Tea', 1, 1)
    server.use(http.post(`${API}/categories`, async ({ request }) => {
      expect(await request.json()).toEqual({ name: 'Tea', parent_id: 1 })
      writes.push('POST')
      return HttpResponse.json({ data: created }, { status: 201 })
    }))
    renderPage(<SettingsPage />)
    await waitFor(() => expect(rowIDs()).toHaveLength(7))
    const search = screen.getByRole('searchbox', { name: 'Search categories' })

    fireEvent.change(search, { target: { value: 'zzz' } })
    expect(rowIDs()).toEqual([])
    fireEvent.change(screen.getByLabelText('New category'), { target: { value: 'Tea' } })
    fireEvent.change(screen.getByLabelText('Group under (optional)'), { target: { value: '1' } })
    fireEvent.click(screen.getByRole('button', { name: /Add category/ }))

    await waitFor(() => expect(row(99)).not.toBeNull())
    expect(search).toHaveValue('')
    expect(screen.getByRole('button', { name: 'Collapse Food' })).toHaveAttribute('aria-expanded', 'true')
    expect(childIDs(1)).toHaveLength(3)
    expect(childIDs(1)).toEqual(expect.arrayContaining([11, 12, 99]))
    expect(row(99)!.dataset.depth).toBe('1')
    expect(within(row(99)!).getByText('in Food')).toBeVisible()
    expect(within(row(99)!).getByRole('button', { name: 'Rename Tea' })).toBeVisible()
    expect(screen.getByRole('status')).toHaveTextContent('Added “Tea”')
    expect(writes).toEqual(['POST'])
  })

  it('keeps rename and merge working on a custom child under a built-in parent', async () => {
    resetStores()
    let current = [...grouped]
    let patched: unknown = null
    let deleted: string | null = null
    const usage = { transactions: 2, splits: 0, rules: 0, budgets: 0, subcategories: 0 }
    server.use(
      http.get(`${API}/categories`, () => HttpResponse.json({ data: current, total: current.length })),
      http.patch(`${API}/categories/12`, async ({ request }) => {
        patched = await request.json()
        const next = { ...current.find((c) => c.id === 12)!, name: 'Flat white' }
        current = current.map((c) => (c.id === 12 ? next : c))
        return HttpResponse.json({ data: next })
      }),
      http.get(`${API}/categories/12/usage`, () => HttpResponse.json({ data: usage })),
      http.delete(`${API}/categories/12`, ({ request }) => {
        deleted = new URL(request.url).searchParams.get('replace_with')
        current = current.filter((c) => c.id !== 12)
        return HttpResponse.json({ data: usage })
      }),
    )
    renderPage(<SettingsPage />)
    await waitFor(() => expect(rowIDs()).toHaveLength(7))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Food' }))

    fireEvent.click(within(row(12)!).getByRole('button', { name: 'Rename Coffee' }))
    fireEvent.change(screen.getByLabelText('New name for Coffee'), { target: { value: 'Flat white' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(within(row(12)!).getByText('Flat white')).toBeVisible())
    expect(patched).toEqual({ name: 'Flat white' })
    expect(screen.getByRole('status')).toHaveTextContent('Renamed to “Flat white”')

    fireEvent.click(within(row(12)!).getByRole('button', { name: 'Delete or merge Flat white' }))
    expect(await screen.findByText('Used by 2 transactions.')).toBeVisible()
    fireEvent.change(screen.getByLabelText('Move everything to'), { target: { value: '5' } })
    fireEvent.click(screen.getByRole('button', { name: 'Merge into “Other”' }))
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Merged “Flat white” into “Other”'))
    expect(deleted).toBe('5')
    expect(row(12)).toBeNull()
  })
})

// #960: AI provider connections and use cases are global and administrator-managed.
describe('SettingsPage global AI settings', () => {
  beforeEach(() => {
    resetStores()
  })

  it('saves a chosen connection, model and explicit effort for everyone with the config version', async () => {
    let saved: Record<string, unknown> | null = null
    server.use(
      http.put(`${API}/ai/use-cases/categorization`, async ({ request }) => {
        saved = await request.json() as Record<string, unknown>
        return HttpResponse.json({ data: { ...(await import('../test/fixtures')).globalAISettings } })
      }),
    )
    renderPage(<SettingsPage />)
    expect(await screen.findByText('Applies to everyone on this Offbook instance.')).toBeVisible()
    expect(screen.getByText(/API key|Key configured/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Categorization.*Edit/ }))
    fireEvent.change(await screen.findByLabelText('Connection'), { target: { value: '1' } })
    fireEvent.change(screen.getByLabelText('Model'), { target: { value: 'gpt-6-luna' } })
    await waitFor(() => expect(screen.getByLabelText('Reasoning effort')).toBeEnabled())
    fireEvent.change(screen.getByLabelText('Reasoning effort'), { target: { value: 'high' } })
    const save = screen.getByRole('button', { name: 'Save for everyone' })
    expect(save).toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: /applies only from now to new transactions/i }))
    fireEvent.click(save)
    await waitFor(() => expect(saved).not.toBeNull())
    expect(saved).toEqual({
      connection_id: 1, model: 'gpt-6-luna', effort: 'high', revision: 0,
      config_version: 'v1', confirm: true,
    })
  })

  it('shows the full adoption preview and requires explicit confirmation', async () => {
    const offPreview = {
      can_manage: true, version: 'v1', connections: [],
      use_cases: [
        { key: 'categorization', enabled: false, model: '', effort: null, revision: 0 },
        { key: 'statement_extraction', enabled: false, model: '', effort: null, revision: 0 },
        { key: 'personal_qa', enabled: false, model: '', effort: null, revision: 0 },
        { key: 'household_qa', enabled: false, model: '', effort: null, revision: 0 },
      ],
      adoption: {
        preview_version: 'preview-123', connection_name: 'Existing OpenAI connection', protocol: 'openai', host: 'api.openai.com',
        model: 'gpt-6-luna', bill_payer: true, auto_categorize: true,
        use_cases: [
          { key: 'categorization', enabled: true, model: 'gpt-6-luna', effort: 'high', revision: 0 },
          { key: 'statement_extraction', enabled: true, model: 'gpt-6-luna', effort: null, revision: 0 },
          { key: 'personal_qa', enabled: true, model: 'gpt-4o-mini', effort: null, revision: 0 },
          { key: 'household_qa', enabled: true, model: 'gpt-4o-mini', effort: null, revision: 0 },
        ],
      },
    }
    let adopted: unknown = null
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: offPreview })),
      http.post(`${API}/ai/connections`, async ({ request }) => {
        adopted = await request.json()
        const fx = await import('../test/fixtures')
        return HttpResponse.json({ data: fx.globalAISettings })
      }),
    )
    renderPage(<SettingsPage />)
    expect(await screen.findByRole('heading', { name: 'Use my existing connection for everyone' })).toBeVisible()
    expect(screen.getByText(/You remain billed for all requests/)).toBeVisible()
    expect(screen.getByText(/Automatic categorization applies across the instance to new transactions only/)).toBeVisible()
    expect(screen.getAllByText(/gpt-4o-mini/).length).toBeGreaterThanOrEqual(1)
    const confirm = screen.getByRole('button', { name: 'Use my existing connection for everyone' })
    expect(confirm).toBeDisabled()
    expect(adopted).toBeNull()
    fireEvent.click(screen.getByRole('checkbox', { name: /shares my connection/ }))
    fireEvent.click(confirm)
    await waitFor(() => expect(adopted).toEqual({ adopt_existing: true, confirm: true, preview_version: 'preview-123' }))
  })

  it('shows non-administrators only active use-case summaries and consent text', async () => {
    server.use(http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: {
      can_manage: false, version: 'v1', use_cases: [
        { key: 'statement_extraction', enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', model: 'gpt-6-luna', effort: null, revision: 1 },
      ],
    } })))
    renderPage(<SettingsPage />)
    expect(await screen.findByText(/Only after you click Send & preview/)).toBeVisible()
    expect(screen.getByText(/OpenAI primary/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Add connection/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Edit$/ })).not.toBeInTheDocument()
    expect(screen.queryByText(/Connections$/)).not.toBeInTheDocument()
  })

  it('Test classification checks permission, unsaved state, confirmation, cancel, duplicate blocking, failure and success feedback', async () => {
    const enabledSettings = {
      can_manage: true,
      version: 'v-sample',
      connections: [{
        id: 1, name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', key_set: true, revision: 1, used_by: ['categorization'],
      }],
      use_cases: [
        { key: 'categorization', enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', model: 'gpt-6-luna', effort: 'medium', efforts: ['none', 'low', 'medium', 'high'], revision: 2 },
        { key: 'statement_extraction', enabled: false, model: '', effort: null, revision: 0 },
        { key: 'personal_qa', enabled: false, model: '', effort: null, revision: 0 },
        { key: 'household_qa', enabled: false, model: '', effort: null, revision: 0 },
      ],
    }
    const reset = () => {
      cleanup()
      server.resetHandlers()
    }

    // Non-administrators see no test button at all.
    server.use(http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: {
      can_manage: false, version: 'v1', use_cases: [
        { key: 'categorization', enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', model: 'gpt-6-luna', effort: 'medium', revision: 2 },
      ],
    } })))
    renderPage(<SettingsPage />)
    expect(await screen.findByText(/An instance administrator manages these AI services/)).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Test classification' })).not.toBeInTheDocument()
    expect(screen.queryByText('Test classification')).not.toBeInTheDocument()
    reset()

    // An off or unsaved target explains why no request can be sent.
    const callsBefore = { count: 0 }
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: {
        ...enabledSettings,
        use_cases: [
          { key: 'categorization', enabled: false, model: '', effort: null, revision: 0 },
          ...enabledSettings.use_cases.slice(1),
        ],
      } })),
      http.post(`${API}/ai/use-cases/categorization/sample`, () => {
        callsBefore.count += 1
        return HttpResponse.json({ data: { success: true, category_slug: 'coffee', category_name: 'Coffee', confidence: 0.9 } })
      }),
    )
    renderPage(<SettingsPage />)
    expect(await screen.findByText('Applies to everyone on this Offbook instance.')).toBeVisible()
    const offButton = screen.getByRole('button', { name: 'Test classification' })
    expect(offButton).toBeDisabled()
    expect(screen.getByText('Turn on and save Categorization before running the test.')).toBeVisible()
    fireEvent.click(offButton)
    expect(screen.queryByText('Confirm test classification')).not.toBeInTheDocument()
    expect(callsBefore.count).toBe(0)
    reset()

    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: enabledSettings })),
      http.post(`${API}/ai/use-cases/categorization/sample`, () => {
        callsBefore.count += 1
        return HttpResponse.json({ data: { success: true, category_slug: 'coffee', category_name: 'Coffee', confidence: 0.9 } })
      }),
    )
    renderPage(<SettingsPage />)
    expect(await screen.findByText('Applies to everyone on this Offbook instance.')).toBeVisible()
    const enabledButton = screen.getByRole('button', { name: 'Test classification' })
    expect(enabledButton).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: /Categorization.*Edit/ }))
    fireEvent.change(await screen.findByLabelText('Reasoning effort'), { target: { value: 'high' } })
    expect(screen.getByRole('button', { name: 'Test classification' })).toBeDisabled()
    expect(screen.getByText('Save your categorization changes before testing.')).toBeVisible()
    expect(callsBefore.count).toBe(0)
    reset()

    // Confirmation, cancel, single in-flight submit, failure and success.
    const sampleCalls: unknown[] = []
    let releaseFirst: (() => void) | null = null
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: enabledSettings })),
      http.post(`${API}/ai/use-cases/categorization/sample`, async ({ request }) => {
        sampleCalls.push(await request.json())
        if (sampleCalls.length === 1) {
          await new Promise<void>((resolve) => { releaseFirst = resolve })
          return HttpResponse.json(
            { error: 'The test response was not a single valid classification; it may have been charged and was not retried', code: 'AI_SAMPLE_INVALID_RESPONSE' },
            { status: 502 },
          )
        }
        return HttpResponse.json({
          data: { success: true, category_slug: 'coffee', category_name: 'Coffee', confidence: 0.97, reason: 'Example Coffee is a coffee shop' },
        })
      }),
    )
    renderPage(<SettingsPage />)
    expect(await screen.findByText('Applies to everyone on this Offbook instance.')).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: 'Test classification' }))
    expect(screen.getByText('Confirm test classification')).toBeVisible()
    expect(screen.getByText('Example Coffee · debit expense')).toBeVisible()
    expect(screen.getByText('Coffee, Groceries')).toBeVisible()
    expect(screen.getByText('OpenAI · api.openai.com · gpt-6-luna · Medium')).toBeVisible()
    expect(screen.getByText('$0.01 USD · one request, no automatic retry')).toBeVisible()
    const send = screen.getByRole('button', { name: 'Send test request' })
    expect(send).toBeDisabled()
    expect(sampleCalls).toHaveLength(0)

    // Cancel closes the confirmation without sending anything.
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByText('Confirm test classification')).not.toBeInTheDocument()
    expect(sampleCalls).toHaveLength(0)

    fireEvent.click(screen.getByRole('button', { name: 'Test classification' }))
    fireEvent.click(screen.getByRole('checkbox', { name: /makes one paid request/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Send test request' }))
    await waitFor(() => expect(sampleCalls).toHaveLength(1))
    const pending = screen.getByRole('button', { name: 'Testing…' })
    expect(pending).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    fireEvent.click(pending)
    expect(sampleCalls).toHaveLength(1)

    // The delayed failure says it may have been charged and never retries itself.
    act(() => { releaseFirst?.() })
    expect(await screen.findByRole('alert')).toHaveTextContent('may have been charged and was not retried')
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 25)) })
    expect(sampleCalls).toHaveLength(1)
    expect(screen.queryByText('Test succeeded')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Send test request' })).toBeDisabled()

    // A fresh confirmation succeeds and shows only the single preview.
    fireEvent.click(screen.getByRole('checkbox', { name: /makes one paid request/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Send test request' }))
    expect(await screen.findByText('Test succeeded')).toBeVisible()
    expect(screen.getByText(/Preview: Coffee \(coffee\) · 97% confidence/)).toBeVisible()
    expect(screen.getByText('Reason: Example Coffee is a coffee shop')).toBeVisible()
    expect(screen.getByText('Preview only. Nothing was saved to your ledger.')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Testing…' })).not.toBeInTheDocument()
    expect(sampleCalls).toEqual([
      { confirm: true, config_version: 'v-sample' },
      { confirm: true, config_version: 'v-sample' },
    ])
    reset()
  })
})

// #970: each AI use case has an explicit searchable model picker, even when a
// model is already saved. Browsing and picking never saves or calls the model.
describe('SettingsPage model picker', () => {
  beforeEach(() => {
    resetStores()
  })

  const connection = (overrides: Record<string, unknown> = {}) => ({
    id: 1, name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', key_set: true,
    revision: 1, used_by: ['statement_extraction'], ...overrides,
  })
  const aiUseCase = (key: string, overrides: Record<string, unknown> = {}) => ({
    key, enabled: false, model: '', effort: null, revision: 0, ...overrides,
  })
  type TestSettings = {
    can_manage: boolean
    version: string
    connections: Array<Record<string, unknown>>
    use_cases: Array<Record<string, unknown>>
  }
  const makeSettings = (overrides: Partial<TestSettings> = {}): TestSettings => ({
    can_manage: true,
    version: 'v1',
    connections: [connection()],
    use_cases: [
      aiUseCase('categorization'),
      aiUseCase('statement_extraction', {
        enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
        host: 'api.openai.com', model: 'gpt-6-luna', effort: null, revision: 1,
      }),
      aiUseCase('personal_qa'),
      aiUseCase('household_qa'),
    ],
    ...overrides,
  })
  const modelList = () => screen.getByRole('listbox')
  const modelOptions = () => within(modelList()).getAllByRole('option')
  const optionTexts = () => modelOptions().map((o) => o.textContent)
  const option = (name: string) => within(modelList()).getByRole('option', { name })
  const findOption = (name: string) => within(modelList()).findByRole('option', { name })
  const noOptions = () => expect(within(modelList()).queryAllByRole('option')).toHaveLength(0)

  it('opens the full list from a saved model without typing, selects by click, cancels and reopens', async () => {
    const settings = makeSettings({
      use_cases: [
        aiUseCase('categorization'),
        aiUseCase('statement_extraction', {
          enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
          host: 'api.openai.com', model: 'gpt-5.6-sol', effort: 'high', revision: 1,
        }),
        aiUseCase('personal_qa'),
        aiUseCase('household_qa'),
      ],
    })
    const writes: unknown[] = []
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/1/models`, () => HttpResponse.json({
        data: { models: ['alpha-one', 'beta-two', 'gpt-6-luna', 'zeta-last'] },
      })),
      http.put(`${API}/ai/use-cases/:key`, async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ data: settings })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))

    // The saved ID shows as-is from the first render; no retyping is needed.
    const input = await screen.findByLabelText('Model') as HTMLInputElement
    expect(input).toHaveValue('gpt-5.6-sol')
    const browse = screen.getByRole('button', { name: 'Browse models' })
    expect(browse).toBeVisible()
    expect(browse).toHaveAttribute('aria-haspopup', 'listbox')
    expect(browse).toHaveAttribute('aria-expanded', 'false')

    fireEvent.click(browse)
    expect(browse).toHaveAttribute('aria-expanded', 'true')
    expect(await findOption('zeta-last')).toBeVisible()
    // Every returned ID is listed, including models outside the depth table.
    expect(optionTexts())
      .toEqual(['alpha-one', 'beta-two', 'gpt-6-luna', 'zeta-last'])
    // The search box starts empty instead of filtering by the saved model.
    expect(screen.getByRole('combobox', { name: 'Search models' })).toHaveValue('')
    expect(input).toHaveValue('gpt-5.6-sol')

    fireEvent.click(option('zeta-last'))
    expect(input).toHaveValue('zeta-last')
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
    expect(writes).toHaveLength(0)

    // Reopening shows the whole list again, not just the current value.
    fireEvent.click(browse)
    expect(modelOptions()).toHaveLength(4)
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search models' }), { key: 'Escape' })
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
    expect(input).toHaveValue('zeta-last')
    expect(writes).toHaveLength(0)

    // Canceling the use-case edit discards the draft; reopening shows the saved model.
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.getByRole('button', { name: /Statement extraction.*gpt-5\.6-sol/ })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: /Statement extraction.*Edit/ }))
    expect(screen.getByLabelText('Model')).toHaveValue('gpt-5.6-sol')
    expect(writes).toHaveLength(0)
  })

  it('searches, navigates by keyboard, cancels on Escape and keeps effort tiers the same as typing', async () => {
    const settings = makeSettings({
      use_cases: [
        aiUseCase('categorization'),
        aiUseCase('statement_extraction', {
          enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
          host: 'api.openai.com', model: 'gpt-5.6-sol', effort: 'high', revision: 1,
        }),
        aiUseCase('personal_qa'),
        aiUseCase('household_qa'),
      ],
    })
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/1/models`, () => HttpResponse.json({
        data: {
          models: ['alpha-small', 'gpt-5.6-sol', 'gpt-6-luna', 'omega-large'],
          capabilities: {
            'gpt-5.6-sol': { effort: { status: 'supported', options: ['none', 'low', 'medium', 'high', 'xhigh', 'max'] } },
            'gpt-6-luna': { effort: { status: 'supported', options: ['none', 'low', 'medium', 'high', 'xhigh', 'max'] } },
            'omega-large': { effort: { status: 'unsupported', options: [] } },
          },
        },
      })),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    const input = await screen.findByLabelText('Model') as HTMLInputElement
    const browse = screen.getByRole('button', { name: 'Browse models' })
    const effort = () => screen.getByLabelText('Reasoning effort') as HTMLSelectElement
    const effortValues = () => Array.from(effort().options).map((o) => o.value)
    expect(effort()).toBeEnabled()
    expect(effort()).toHaveValue('high')

    fireEvent.click(browse)
    const search = await screen.findByRole('combobox', { name: 'Search models' })
    await findOption('alpha-small')
    expect(search).toHaveFocus()
    expect(input).toHaveValue('gpt-5.6-sol')

    fireEvent.change(search, { target: { value: 'OMEGA' } })
    expect(optionTexts()).toEqual(['omega-large'])
    expect(input).toHaveValue('gpt-5.6-sol')

    fireEvent.change(search, { target: { value: 'zzz' } })
    noOptions()
    expect(screen.getByText('No matching models')).toBeVisible()
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(input).toHaveValue('gpt-5.6-sol')

    fireEvent.keyDown(search, { key: 'Escape' })
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
    expect(input).toHaveValue('gpt-5.6-sol')
    expect(screen.getByRole('button', { name: 'Browse models' })).toHaveFocus()

    // ArrowDown on the field also opens the picker and focuses its search.
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    const reopened = await screen.findByRole('combobox', { name: 'Search models' })
    expect(reopened).toHaveFocus()
    expect(reopened).toHaveValue('')
    expect(modelOptions()).toHaveLength(4)
    fireEvent.change(reopened, { target: { value: 'gpt' } })
    expect(optionTexts()).toEqual(['gpt-5.6-sol', 'gpt-6-luna'])
    fireEvent.keyDown(reopened, { key: 'ArrowUp' })
    expect(reopened).toHaveAttribute('aria-activedescendant', option('gpt-6-luna').id)
    fireEvent.keyDown(reopened, { key: 'ArrowDown' })
    expect(reopened).toHaveAttribute('aria-activedescendant', option('gpt-5.6-sol').id)
    fireEvent.keyDown(reopened, { key: 'ArrowDown' })
    fireEvent.keyDown(reopened, { key: 'Enter' })
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
    expect(input).toHaveValue('gpt-6-luna')
    expect(screen.getByRole('button', { name: 'Browse models' })).toHaveFocus()
    expect(effort()).toBeEnabled()
    expect(effort()).toHaveValue('high')
    const pickedSupported = effortValues()
    expect(pickedSupported).toEqual(['', 'none', 'low', 'medium', 'high', 'xhigh', 'max'])

    // Typing a supported model exposes the same effort choices as picking it.
    fireEvent.change(input, { target: { value: 'gpt-5.6-sol' } })
    fireEvent.change(effort(), { target: { value: 'high' } })
    fireEvent.change(input, { target: { value: 'gpt-6-luna' } })
    expect(effort()).toBeEnabled()
    expect(effortValues()).toEqual(pickedSupported)

    // Typing or picking a model without depth both reset and disable effort.
    fireEvent.change(input, { target: { value: 'omega-large' } })
    expect(effort()).toBeDisabled()
    expect(effort()).toHaveValue('')
    expect(effortValues()).toEqual([''])
    fireEvent.change(input, { target: { value: 'gpt-5.6-sol' } })
    fireEvent.change(effort(), { target: { value: 'high' } })
    fireEvent.click(browse)
    await findOption('omega-large')
    fireEvent.click(option('omega-large'))
    expect(input).toHaveValue('omega-large')
    expect(effort()).toBeDisabled()
    expect(effort()).toHaveValue('')
    expect(effortValues()).toEqual([''])
  })

  it('saves a picked new model or a typed custom ID only on save and reopens with it', async () => {
    let current = makeSettings({
      use_cases: [
        aiUseCase('categorization'),
        aiUseCase('statement_extraction', {
          enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
          host: 'api.openai.com', model: 'gpt-6-luna', effort: null, revision: 1,
        }),
        aiUseCase('personal_qa'),
        aiUseCase('household_qa'),
      ],
    })
    const saved: Array<Record<string, unknown>> = []
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: current })),
      http.get(`${API}/ai/connections/1/models`, () => HttpResponse.json({
        data: { models: ['gpt-6-luna', 'acme-new-model-9'] },
      })),
      http.put(`${API}/ai/use-cases/:key`, async ({ request, params }) => {
        const body = await request.json() as Record<string, unknown>
        saved.push(body)
        const key = String(params.key)
        current = {
          ...current,
          version: `v${saved.length + 1}`,
          use_cases: current.use_cases.map((uc) => uc.key === key ? {
            ...uc,
            enabled: body.connection_id !== null,
            connection_id: body.connection_id,
            model: body.model,
            effort: body.effort,
            revision: Number(uc.revision) + 1,
          } : uc),
        }
        return HttpResponse.json({ data: current })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    const input = await screen.findByLabelText('Model') as HTMLInputElement
    expect(input).toHaveValue('gpt-6-luna')

    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    await findOption('acme-new-model-9')
    expect(optionTexts()).toEqual(['gpt-6-luna', 'acme-new-model-9'])
    fireEvent.click(option('acme-new-model-9'))
    expect(input).toHaveValue('acme-new-model-9')
    expect(screen.getByLabelText('Reasoning effort')).toBeDisabled()
    expect(saved).toHaveLength(0)

    fireEvent.click(screen.getByRole('button', { name: 'Save for everyone' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toEqual({
      connection_id: 1, model: 'acme-new-model-9', effort: null, revision: 1, config_version: 'v1', confirm: false,
    })
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Statement extraction saved for everyone'))
    expect(screen.getByRole('button', { name: /Statement extraction.*acme-new-model-9/ })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: /Statement extraction.*Edit/ }))
    expect(screen.getByLabelText('Model')).toHaveValue('acme-new-model-9')

    fireEvent.change(screen.getByLabelText('Model'), { target: { value: 'org/private-model:v7' } })
    expect(saved).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: 'Save for everyone' }))
    await waitFor(() => expect(saved).toHaveLength(2))
    expect(saved[1]).toEqual({
      connection_id: 1, model: 'org/private-model:v7', effort: null, revision: 2, config_version: 'v2', confirm: false,
    })
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Statement extraction saved for everyone'))
    expect(screen.getByRole('button', { name: /Statement extraction.*org\/private-model:v7/ })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: /Statement extraction.*Edit/ }))
    expect(screen.getByLabelText('Model')).toHaveValue('org/private-model:v7')
  })

  it('offers the picker on all four use cases and filters only by the search text', async () => {
    const enabled = (key: string) => aiUseCase(key, {
      enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
      host: 'api.openai.com', model: 'gpt-6-luna', effort: null, revision: 1,
    })
    const settings = makeSettings({
      use_cases: [enabled('categorization'), enabled('statement_extraction'), enabled('personal_qa'), enabled('household_qa')],
    })
    const writes: unknown[] = []
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/1/models`, () => HttpResponse.json({
        data: { models: ['first-model', 'gpt-6-luna', 'last-model'] },
      })),
      http.put(`${API}/ai/use-cases/:key`, async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ data: settings })
      }),
    )
    renderPage(<SettingsPage />)
    for (const label of ['Categorization', 'Statement extraction', 'Personal Q&A', 'Household Q&A']) {
      fireEvent.click(await screen.findByRole('button', { name: new RegExp(`${label}.*Edit`) }))
      const input = await screen.findByLabelText('Model') as HTMLInputElement
      expect(input).toHaveValue('gpt-6-luna')
      fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
      await findOption('last-model')
      expect(optionTexts())
        .toEqual(['first-model', 'gpt-6-luna', 'last-model'])
      fireEvent.click(option('last-model'))
      expect(input).toHaveValue('last-model')
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
      expect(screen.queryByLabelText('Model')).not.toBeInTheDocument()
    }
    expect(writes).toHaveLength(0)
  })

  it('keeps the categorization confirmation on save and never runs inference when picking', async () => {
    const settings = makeSettings({
      use_cases: [aiUseCase('categorization'), aiUseCase('statement_extraction'), aiUseCase('personal_qa'), aiUseCase('household_qa')],
    })
    const saved: Array<Record<string, unknown>> = []
    let sampleCalls = 0
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.put(`${API}/ai/use-cases/:key`, async ({ request }) => {
        saved.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: settings })
      }),
      http.post(`${API}/ai/use-cases/categorization/sample`, () => {
        sampleCalls += 1
        return HttpResponse.json({ data: { success: true, category_slug: 'coffee', category_name: 'Coffee', confidence: 0.9 } })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Categorization.*Edit/ }))
    fireEvent.change(await screen.findByLabelText('Connection'), { target: { value: '1' } })
    const input = await screen.findByLabelText('Model')
    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    await findOption('gpt-6-luna')
    fireEvent.click(option('gpt-6-luna'))
    expect(input).toHaveValue('gpt-6-luna')
    expect(saved).toHaveLength(0)
    expect(sampleCalls).toBe(0)
    expect(screen.queryByText('Confirm test classification')).not.toBeInTheDocument()

    const save = screen.getByRole('button', { name: 'Save for everyone' })
    const ack = screen.getByRole('checkbox', { name: /applies only from now to new transactions/i })
    expect(ack).not.toBeChecked()
    expect(save).toBeDisabled()
    fireEvent.click(ack)
    expect(save).toBeEnabled()
    fireEvent.click(save)
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toEqual({
      connection_id: 1, model: 'gpt-6-luna', effort: null, revision: 0, config_version: 'v1', confirm: true,
    })
    expect(sampleCalls).toBe(0)
  })

  it('shows the saved ID while loading and fills the list when the request finishes', async () => {
    const settings = makeSettings()
    let release: (() => void) | null = null
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/1/models`, async () => {
        await new Promise<void>((resolve) => { release = resolve })
        return HttpResponse.json({ data: { models: ['loaded-first', 'loaded-last'] } })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    const input = await screen.findByLabelText('Model') as HTMLInputElement
    expect(input).toHaveValue('gpt-6-luna')
    expect(screen.getByText('Loading models from this connection…')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    expect(screen.getByRole('listbox')).toHaveTextContent('Loading models…')
    noOptions()

    await waitFor(() => expect(release).not.toBeNull())
    await act(async () => { release?.(); await Promise.resolve() })
    expect(await findOption('loaded-last')).toBeVisible()
    expect(optionTexts()).toEqual(['loaded-first', 'loaded-last'])
    expect(input).toHaveValue('gpt-6-luna')
  })

  it('explains an empty list, keeps manual entry and retries loading', async () => {
    const settings = makeSettings()
    let attempts = 0
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/1/models`, () => {
        attempts += 1
        return HttpResponse.json({ data: { models: attempts === 1 ? [] : ['recovered-first', 'recovered-last'] } })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    const input = await screen.findByLabelText('Model') as HTMLInputElement
    expect(input).toHaveValue('gpt-6-luna')
    expect(await screen.findByText('This connection returned no models. Type a model ID.')).toBeVisible()
    const retry = screen.getByRole('button', { name: 'Retry loading models' })
    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    expect(screen.getByRole('listbox')).toHaveTextContent('No models returned by this connection.')
    noOptions()

    fireEvent.change(input, { target: { value: 'manual-empty-model' } })
    expect(input).toHaveValue('manual-empty-model')
    fireEvent.click(retry)
    expect(await findOption('recovered-last')).toBeVisible()
    expect(attempts).toBe(2)
    expect(input).toHaveValue('manual-empty-model')
    expect(screen.getByText('2 models available. Pick one or type an ID.')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Retry loading models' })).not.toBeInTheDocument()
    fireEvent.click(option('recovered-last'))
    expect(input).toHaveValue('recovered-last')
  })

  it('keeps the saved model on a failed list, allows custom IDs and retries', async () => {
    const settings = makeSettings()
    let attempts = 0
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/1/models`, () => {
        attempts += 1
        if (attempts === 1) {
          return HttpResponse.json({ error: 'models unavailable', code: 'MODELS_UNAVAILABLE' }, { status: 502 })
        }
        return HttpResponse.json({ data: { models: ['gpt-6-luna', 'recovered-after-error'] } })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    const input = await screen.findByLabelText('Model') as HTMLInputElement
    expect(input).toHaveValue('gpt-6-luna')
    expect(await screen.findByText(/Could not load the model list\. Type a model ID/)).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    expect(screen.getByRole('listbox')).toHaveTextContent('Model list unavailable.')
    noOptions()

    fireEvent.click(screen.getByRole('button', { name: 'Retry loading models' }))
    expect(await findOption('recovered-after-error')).toBeVisible()
    expect(attempts).toBe(2)
    expect(input).toHaveValue('gpt-6-luna')
    expect(option('gpt-6-luna')).toHaveAttribute('aria-selected', 'true')

    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search models' }), { key: 'Escape' })
    fireEvent.change(input, { target: { value: 'typed-custom-id' } })
    expect(input).toHaveValue('typed-custom-id')
  })

  it('refreshes on connection switches and ignores stale responses', async () => {
    const settings = makeSettings({
      connections: [connection(), connection({
        id: 2, name: 'Local Ollama', protocol: 'ollama', host: 'localhost:11434', key_set: false, used_by: [],
      })],
      use_cases: [aiUseCase('categorization'), aiUseCase('statement_extraction'), aiUseCase('personal_qa'), aiUseCase('household_qa')],
    })
    const pending: Record<string, Array<(models: string[]) => void>> = { '1': [], '2': [] }
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/:id/models`, async ({ params }) => {
        const id = String(params.id)
        const models = await new Promise<string[]>((resolve) => { pending[id].push(resolve) })
        return HttpResponse.json({ data: { models } })
      }),
      http.put(`${API}/ai/use-cases/:key`, async ({ request }) => {
        await request.json()
        return HttpResponse.json({ data: settings })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Categorization.*Edit/ }))
    const connSelect = screen.getByLabelText('Connection')
    fireEvent.change(connSelect, { target: { value: '1' } })
    await waitFor(() => expect(pending['1']).toHaveLength(1))
    fireEvent.change(connSelect, { target: { value: '2' } })
    await waitFor(() => expect(pending['2']).toHaveLength(1))
    await act(async () => { pending['2'][0](['two-first', 'two-last']); await Promise.resolve() })
    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    expect(await findOption('two-last')).toBeVisible()
    expect(optionTexts()).toEqual(['two-first', 'two-last'])

    // Switching back starts a fresh request for connection 1. Its stale first
    // response must not overwrite the newer list.
    fireEvent.change(connSelect, { target: { value: '1' } })
    await waitFor(() => expect(pending['1']).toHaveLength(2))
    await act(async () => { pending['1'][1](['one-new']); await Promise.resolve() })
    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    expect(await findOption('one-new')).toBeVisible()
    expect(optionTexts()).toEqual(['one-new'])
    await act(async () => { pending['1'][0](['one-old-stale']); await Promise.resolve() })
    expect(optionTexts()).toEqual(['one-new'])
    expect(within(modelList()).queryByRole('option', { name: 'one-old-stale' })).not.toBeInTheDocument()
  })

  it('refreshes the connection model list after a connection edit without replacing the saved model', async () => {
    const settings = makeSettings()
    let attempts = 0
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/1/models`, () => {
        attempts += 1
        return HttpResponse.json({
          data: { models: attempts === 1 ? ['old-first'] : ['new-first', 'new-last'] },
        })
      }),
      http.patch(`${API}/ai/connections/1`, () => HttpResponse.json({
        data: connection({ revision: 2 }),
      })),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    const input = await screen.findByLabelText('Model') as HTMLInputElement
    expect(input).toHaveValue('gpt-6-luna')
    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    expect(await findOption('old-first')).toBeVisible()
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search models' }), { key: 'Escape' })

    fireEvent.click(screen.getByRole('button', { name: /^Edit$/ }))
    fireEvent.change(screen.getByLabelText('Replace API key'), { target: { value: 'sk-replacement' } })
    fireEvent.click(screen.getByRole('checkbox', { name: /Replacing this key affects/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(attempts).toBe(2))
    expect(input).toHaveValue('gpt-6-luna')
    expect(screen.getByText('2 models available. Pick one or type an ID.')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Browse models' }))
    expect(await findOption('new-last')).toBeVisible()
    expect(optionTexts()).toEqual(['new-first', 'new-last'])
  })
})

// #970 + #978: reasoning effort options are server-owned per connection/model.
describe('SettingsPage reasoning effort capabilities', () => {
  beforeEach(() => {
    resetStores()
  })

  const connection = (overrides: Record<string, unknown> = {}) => ({
    id: 1, name: 'OpenAI primary', protocol: 'openai', host: 'api.openai.com', key_set: true,
    revision: 1, used_by: ['statement_extraction'], ...overrides,
  })
  const aiUseCase = (key: string, overrides: Record<string, unknown> = {}) => ({
    key, enabled: false, model: '', effort: null, revision: 0, ...overrides,
  })
  const makeSettings = (overrides: Record<string, unknown> = {}) => ({
    can_manage: true,
    version: 'v1',
    connections: [connection()],
    use_cases: [
      aiUseCase('categorization'),
      aiUseCase('statement_extraction', {
        enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
        host: 'api.openai.com', model: 'old-model', effort: null, revision: 1,
      }),
      aiUseCase('personal_qa'),
      aiUseCase('household_qa'),
    ],
    ...overrides,
  })
  const effortSelect = () => screen.getByLabelText('Reasoning effort') as HTMLSelectElement
  const effortOptions = () => Array.from(effortSelect().options).map((o) => o.value)
  const effortLabels = () => Array.from(effortSelect().options).map((o) => o.textContent)

  it('uses server options for a new model, saves an explicit level, defaults omit effort and reopen saved values', async () => {
    let current = makeSettings({
      use_cases: [
        aiUseCase('categorization'),
        aiUseCase('statement_extraction', {
          enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
          host: 'api.openai.com', model: 'old-model', effort: 'low', revision: 1,
        }),
        aiUseCase('personal_qa'),
        aiUseCase('household_qa'),
      ],
    })
    const saved: Array<Record<string, unknown>> = []
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: current })),
      http.get(`${API}/ai/connections/1/models`, () => HttpResponse.json({
        data: {
          models: ['old-model', 'new-future-model', 'gpt-6.2-sol'],
          capabilities: {
            'old-model': { effort: { status: 'supported', options: ['low', 'high'] } },
            'new-future-model': { effort: { status: 'supported', options: ['minimal', 'low', 'xhigh', 'max', 'future-level'] } },
            'gpt-6.2-sol': { effort: { status: 'supported', options: ['low', 'medium', 'high', 'xhigh', 'max'] } },
          },
        },
      })),
      http.put(`${API}/ai/use-cases/:key`, async ({ request, params }) => {
        const body = await request.json() as Record<string, unknown>
        saved.push(body)
        current = {
          ...current,
          version: `v${saved.length + 1}`,
          use_cases: current.use_cases.map((uc) => uc.key === String(params.key) ? {
            ...uc, model: String(body.model ?? ''), effort: body.effort, revision: Number(uc.revision) + 1,
          } : uc),
        } as typeof current
        return HttpResponse.json({ data: current })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    await waitFor(() => expect(effortSelect()).toBeEnabled())
    expect(effortSelect()).toHaveValue('low')
    expect(effortOptions()).toEqual(['', 'low', 'high'])

    // Typing a listed model ID shows its server-returned options, including a
    // level unknown to this frontend build, and keeps an applicable old level.
    fireEvent.change(screen.getByLabelText('Model'), { target: { value: 'new-future-model' } })
    expect(effortSelect()).toBeEnabled()
    expect(effortSelect()).toHaveValue('low')
    expect(effortOptions()).toEqual(['', 'minimal', 'low', 'xhigh', 'max', 'future-level'])
    fireEvent.change(effortSelect(), { target: { value: 'future-level' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save for everyone' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toEqual({
      connection_id: 1, model: 'new-future-model', effort: 'future-level', revision: 1, config_version: 'v1', confirm: false,
    })
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Statement extraction saved for everyone'))
    expect(screen.getByRole('button', { name: /Statement extraction.*new-future-model.*future-level/ })).toBeVisible()

    // Reopen shows the saved explicit level; choosing Model default saves null.
    fireEvent.click(screen.getByRole('button', { name: /Statement extraction.*Edit/ }))
    await waitFor(() => expect(effortSelect()).toBeEnabled())
    expect(effortSelect()).toHaveValue('future-level')
    expect(effortOptions()).toContain('future-level')
    fireEvent.change(effortSelect(), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save for everyone' }))
    await waitFor(() => expect(saved).toHaveLength(2))
    expect(saved[1]).toEqual({
      connection_id: 1, model: 'new-future-model', effort: null, revision: 2, config_version: 'v2', confirm: false,
    })
    expect(current.use_cases.find((uc) => uc.key === 'statement_extraction')?.effort).toBeNull()
  })

  it('shows server options for all four use cases without any frontend model-name list', async () => {
    const enabled = (key: string) => aiUseCase(key, {
      enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
      host: 'api.openai.com', model: 'future-model', effort: 'xhigh', revision: 1,
    })
    const settings = makeSettings({
      use_cases: [enabled('categorization'), enabled('statement_extraction'), enabled('personal_qa'), enabled('household_qa')],
    })
    const writes: unknown[] = []
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/1/models`, () => HttpResponse.json({
        data: {
          models: ['future-model'],
          capabilities: {
            'future-model': { effort: { status: 'supported', options: ['minimal', 'xhigh', 'future-level'] } },
          },
        },
      })),
      http.put(`${API}/ai/use-cases/:key`, async ({ request }) => {
        writes.push(await request.json())
        return HttpResponse.json({ data: settings })
      }),
    )
    renderPage(<SettingsPage />)
    for (const label of ['Categorization', 'Statement extraction', 'Personal Q&A', 'Household Q&A']) {
      fireEvent.click(await screen.findByRole('button', { name: new RegExp(`${label}.*Edit`) }))
      await waitFor(() => expect(effortSelect()).toBeEnabled())
      expect(effortSelect()).toHaveValue('xhigh')
      expect(effortOptions()).toEqual(['', 'minimal', 'xhigh', 'future-level'])
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
      expect(screen.queryByLabelText('Reasoning effort')).not.toBeInTheDocument()
    }
    expect(writes).toHaveLength(0)
  })

  it('distinguishes default, unsupported and unknown models, clears incompatible draft depth with notice and keeps saved on cancel', async () => {
    const current = makeSettings({
      use_cases: [
        aiUseCase('categorization'),
        aiUseCase('statement_extraction', {
          enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
          host: 'api.openai.com', model: 'supported-a', effort: 'none', revision: 1,
        }),
        aiUseCase('personal_qa'),
        aiUseCase('household_qa'),
      ],
    })
    const saved: Array<Record<string, unknown>> = []
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: current })),
      http.get(`${API}/ai/connections/1/models`, () => HttpResponse.json({
        data: {
          models: ['supported-a', 'sol-model', 'off-model', 'unknown-model'],
          capabilities: {
            'supported-a': { effort: { status: 'supported', options: ['none', 'low', 'xhigh'] } },
            'sol-model': { effort: { status: 'supported', options: ['low', 'medium', 'high'] } },
            'off-model': { effort: { status: 'unsupported', options: [] } },
          },
        },
      })),
      http.put(`${API}/ai/use-cases/:key`, async ({ request }) => {
        saved.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: current })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    await waitFor(() => expect(effortSelect()).toBeEnabled())
    expect(effortSelect()).toHaveValue('none')
    expect(effortOptions()).toEqual(['', 'none', 'low', 'xhigh'])

    // Switching to a model without the saved depth clears only the draft and
    // explains it; Cancel keeps the stored value untouched.
    fireEvent.change(screen.getByLabelText('Model'), { target: { value: 'sol-model' } })
    expect(effortSelect()).toHaveValue('')
    expect(effortOptions()).toEqual(['', 'low', 'medium', 'high'])
    expect(screen.getByText(/not available for this model and was cleared in this draft/i)).toBeVisible()
    expect(screen.getByText(/Model default sends no effort field/)).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(saved).toHaveLength(0)
    expect(screen.getByRole('button', { name: /Statement extraction.*supported-a.*None \(explicitly off\)/ })).toBeVisible()

    fireEvent.click(screen.getByRole('button', { name: /Statement extraction.*Edit/ }))
    await waitFor(() => expect(effortSelect()).toBeEnabled())
    expect(effortSelect()).toHaveValue('none')
    fireEvent.change(screen.getByLabelText('Model'), { target: { value: 'off-model' } })
    expect(effortSelect()).toBeDisabled()
    expect(effortOptions()).toEqual([''])
    expect(screen.getByText(/does not support reasoning effort/)).toBeVisible()

    fireEvent.change(screen.getByLabelText('Model'), { target: { value: 'unknown-model' } })
    expect(effortSelect()).toBeDisabled()
    expect(effortOptions()).toEqual([''])
    expect(screen.getByText(/No effort metadata was returned for this model ID/)).toBeVisible()
    // Changing neither target nor effort cannot accidentally write.
    expect(saved).toHaveLength(0)
  })

  it('keeps an unchanged saved depth through a failed metadata lookup, still saves it and refreshes on retry', async () => {
    let current = makeSettings({
      use_cases: [
        aiUseCase('categorization'),
        aiUseCase('statement_extraction', {
          enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai',
          host: 'api.openai.com', model: 'saved-model', effort: 'xhigh', revision: 1,
        }),
        aiUseCase('personal_qa'),
        aiUseCase('household_qa'),
      ],
    })
    let attempts = 0
    const saved: Array<Record<string, unknown>> = []
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: current })),
      http.get(`${API}/ai/connections/1/models`, () => {
        attempts += 1
        if (attempts === 1) return HttpResponse.json({ error: 'models unavailable', code: 'MODELS_UNAVAILABLE' }, { status: 502 })
        return HttpResponse.json({
          data: {
            models: ['saved-model'],
            capabilities: { 'saved-model': { effort: { status: 'supported', options: ['low', 'xhigh'] } } },
          },
        })
      }),
      http.put(`${API}/ai/use-cases/:key`, async ({ request }) => {
        saved.push(await request.json() as Record<string, unknown>)
        current = { ...current, version: 'v2' }
        return HttpResponse.json({ data: current })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    expect(await screen.findByText(/Could not load effort levels\. The saved depth is kept/)).toBeVisible()
    expect(effortSelect()).toBeEnabled()
    expect(effortSelect()).toHaveValue('xhigh')
    expect(effortOptions()).toEqual(['', 'xhigh'])

    fireEvent.click(screen.getByRole('button', { name: 'Save for everyone' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toMatchObject({ model: 'saved-model', effort: 'xhigh' })

    fireEvent.click(screen.getByRole('button', { name: /Statement extraction.*Edit/ }))
    expect(attempts).toBe(1)
    fireEvent.click(screen.getByRole('button', { name: 'Retry loading models' }))
    await waitFor(() => expect(attempts).toBe(2))
    await waitFor(() => expect(effortOptions()).toEqual(['', 'low', 'xhigh']))
    expect(effortSelect()).toHaveValue('xhigh')
  })

  it('labels Ollama boolean thinking choices distinctly and saves the exact encoded choice', async () => {
    const settings = makeSettings({
      connections: [connection({ id: 2, name: 'Local Ollama', protocol: 'ollama', host: 'localhost:11434', key_set: false })],
      use_cases: [
        aiUseCase('categorization'),
        aiUseCase('statement_extraction', {
          enabled: true, connection_id: 2, connection_name: 'Local Ollama', protocol: 'ollama',
          host: 'localhost:11434', model: 'qwen3', effort: null, revision: 1,
        }),
        aiUseCase('personal_qa'),
        aiUseCase('household_qa'),
      ],
    })
    const saved: Array<Record<string, unknown>> = []
    server.use(
      http.get(`${API}/ai/settings`, () => HttpResponse.json({ data: settings })),
      http.get(`${API}/ai/connections/2/models`, () => HttpResponse.json({
        data: {
          models: ['qwen3'],
          capabilities: { 'qwen3': { effort: { status: 'supported', options: ['bool:false', 'bool:true'] } } },
        },
      })),
      http.put(`${API}/ai/use-cases/:key`, async ({ request }) => {
        saved.push(await request.json() as Record<string, unknown>)
        return HttpResponse.json({ data: settings })
      }),
    )
    renderPage(<SettingsPage />)
    fireEvent.click(await screen.findByRole('button', { name: /Statement extraction.*Edit/ }))
    await waitFor(() => expect(effortSelect()).toBeEnabled())
    expect(effortLabels()).toEqual(['Model default', 'Thinking off', 'Thinking on'])
    expect(effortOptions()).toEqual(['', 'bool:false', 'bool:true'])
    fireEvent.change(effortSelect(), { target: { value: 'bool:true' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save for everyone' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toMatchObject({ model: 'qwen3', effort: 'bool:true' })
  })
})
