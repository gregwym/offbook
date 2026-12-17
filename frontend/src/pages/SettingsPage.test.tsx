import { act, cleanup, fireEvent, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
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

    expect(await screen.findByText(/You haven't added any yet/)).toBeInTheDocument()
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

    await screen.findByText(/You haven't added any yet/)
    fireEvent.change(screen.getByLabelText('New category'), { target: { value: 'groceries' } })
    fireEvent.click(screen.getByRole('button', { name: /Add category/ }))

    expect(await screen.findByRole('alert')).toHaveTextContent('“groceries” already exists. Pick a different name.')
    expect(screen.getByLabelText('New category')).toHaveValue('groceries')
  })

  it('asks for a name instead of posting a blank one', async () => {
    renderPage(<SettingsPage />)
    await screen.findByText(/You haven't added any yet/)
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
