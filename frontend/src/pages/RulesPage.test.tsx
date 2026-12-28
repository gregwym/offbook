import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import * as fx from '../test/fixtures'
import { server } from '../test/server'
import { expectHealthySmoke, renderPage, resetStores } from '../test/testUtils'
import { RulesPage } from './RulesPage'

const API = '/api/v1'

function pickCategory(name: string) {
  fireEvent.click(screen.getByRole('button', { name: 'Category' }))
  fireEvent.click(screen.getByRole('option', { name }))
}

// The way to what a run did, and to its undo.
async function openRuns() {
  fireEvent.click(await screen.findByRole('button', { name: 'Runs' }))
  return within(screen.getByRole('dialog', { name: 'Runs' }))
}

const editRule = (pattern: string) => fireEvent.click(screen.getByRole('button', { name: `Edit "${pattern}"` }))

describe('RulesPage smoke', () => {
  beforeEach(() => {
    resetStores()
  })

  it('renders the rules list without a stuck loading state or error banner', async () => {
    renderPage(<RulesPage />)
    await expectHealthySmoke()
  })

  it('previews rule impact as a dry run, then applies on confirmation', async () => {
    const bodies: unknown[] = []
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = (await request.json()) as { dry_run?: boolean }
        bodies.push(body)
        return HttpResponse.json({
          data: { scanned: 40, updated: 7, skipped_manual: 2, recategorized: 0, renamed: 7, hidden: 0, tagged: 3, dry_run: !!body.dry_run },
        })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Re-apply' }))
    // A rename-and-tag rule reads as such, not as "re-categorized" (#552).
    expect(await screen.findByText(/^7 transactions: 7 would be renamed, 3 tagged; 2 manual picks stay as they are\./)).toBeTruthy()
    expect(screen.queryByText(/re-categorized|change category/)).toBeNull()
    expect(bodies).toEqual([{ dry_run: true, include_manual: true }])

    fireEvent.click(screen.getByRole('button', { name: 'Apply changes' }))
    await waitFor(() => expect(screen.getByText('Updated 7 transactions: 7 renamed, 3 tagged; 2 manual picks stayed as they were.')).toBeTruthy())
    expect(bodies[1]).toEqual({ include_manual: true })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  // #1198: manual picks are included by default and the checkbox re-previews
  // without them, with skipped_manual counting only matched manual rows.
  it('re-previews without manual picks when Include manually categorized transactions is unticked', async () => {
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const body = (await request.json()) as { dry_run?: boolean; include_manual?: boolean }
        bodies.push(body)
        if (body.include_manual === false) {
          return HttpResponse.json({
            data: { scanned: 28, updated: 0, skipped_manual: 8, recategorized: 0, renamed: 0, hidden: 0, tagged: 0, dry_run: !!body.dry_run },
          })
        }
        return HttpResponse.json({
          data: { scanned: 28, updated: 8, skipped_manual: 0, recategorized: 0, renamed: 8, hidden: 0, tagged: 0, dry_run: !!body.dry_run },
        })
      }),
    )
    renderPage(<RulesPage />)
    expect(screen.getByText('Rules run top to bottom; the first match wins. New imports keep manual picks.')).toBeTruthy()
    fireEvent.click(await screen.findByRole('button', { name: 'Re-apply' }))
    const checkbox = (await screen.findByLabelText('Include manually categorized transactions')) as HTMLInputElement
    expect(checkbox.checked).toBe(true)
    expect(await screen.findByText('8 transactions: 8 would be renamed.')).toBeTruthy()
    expect(bodies[0]).toEqual({ dry_run: true, include_manual: true })

    fireEvent.click(checkbox)
    expect(checkbox.checked).toBe(false)
    expect(await screen.findByText('No transactions would change; 8 manual picks stay as they are.')).toBeTruthy()
    expect(bodies[1]).toEqual({ dry_run: true, include_manual: false })
    expect((screen.getByRole('button', { name: 'Apply changes' }) as HTMLButtonElement).disabled).toBe(true)

    fireEvent.click(checkbox)
    await waitFor(() => expect((screen.getByRole('button', { name: 'Apply changes' }) as HTMLButtonElement).disabled).toBe(false))
    expect(bodies[2]).toEqual({ dry_run: true, include_manual: true })
    expect(screen.getByText('8 transactions: 8 would be renamed.')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Apply changes' }))
    await waitFor(() => expect(screen.getByText('Updated 8 transactions: 8 renamed.')).toBeTruthy())
    expect(bodies[3]).toEqual({ include_manual: true })
  })

  it('checks again when the preview could not be read', async () => {
    let reads = 0
    server.use(
      http.post(`${API}/categorization-rules/apply`, () => {
        reads++
        if (reads === 1) return HttpResponse.json({ error: 'internal error', code: 'INTERNAL' }, { status: 500 })
        return HttpResponse.json({
          data: { scanned: 4, updated: 2, skipped_manual: 0, recategorized: 2, renamed: 0, hidden: 0, tagged: 0, dry_run: true },
        })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Re-apply' }))
    expect(await screen.findByText('Couldn’t load what would change.')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Apply changes' })).toBeEnabled())
    expect(screen.queryByRole('alert')).toBeNull()
  })

  // #565: a committed re-apply offers Undo; undoing reports what came back
  // and what was kept, and the offer goes away.
  it('undoes a re-apply and says what was restored and kept', async () => {
    const undone: string[] = []
    let applied = false
    server.use(
      http.get(`${API}/changes/runs`, () => {
        const list = applied && undone.length === 0 ? [{ id: 31, origin: 'rules', changed: 12, created_at: '2026-10-21T12:00:00Z' }] : []
        return HttpResponse.json({ data: list, total: list.length })
      }),
      http.post(`${API}/categorization-rules/apply`, async ({ request }) => {
        const { dry_run } = (await request.json()) as { dry_run?: boolean }
        applied = !dry_run
        return HttpResponse.json({
          data: { scanned: 40, updated: 12, skipped_manual: 0, recategorized: 12, renamed: 0, hidden: 0, tagged: 0, dry_run: !!dry_run, receipt_id: dry_run ? undefined : 31 },
        })
      }),
      http.post(`${API}/changes/:id/undo`, ({ params }) => {
        undone.push(String(params.id))
        return HttpResponse.json({
          data: { restored: 11, kept: 1, kept_categories: 0 },
        })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Re-apply' }))
    expect(screen.queryByRole('button', { name: 'Runs' })).toBeNull()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Apply changes' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Apply changes' }))
    const runs = await openRuns()
    expect(runs.getByText('Last re-apply changed 12 transactions.')).toBeTruthy()
    fireEvent.click(runs.getByRole('button', { name: 'Undo re-apply' }))
    expect(
      await screen.findByText('Undone: 11 transactions are back as they were; 1 transaction changed since then stays as it is.'),
    ).toBeTruthy()
    expect(undone).toEqual(['31'])
    expect(screen.queryByRole('button', { name: 'Runs' })).toBeNull()
  })

  it('offers undo for the last re-apply after a reload, and keeps the offer when it fails', async () => {
    server.use(
      http.get(`${API}/changes/runs`, () =>
        HttpResponse.json({ data: [{ id: 8, origin: 'rules', changed: 1, created_at: '2026-10-21T12:00:00Z' }], total: 1 }),
      ),
      http.post(`${API}/changes/:id/undo`, () => HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })),
    )
    renderPage(<RulesPage />)
    expect((await openRuns()).getByText('Last re-apply changed 1 transaction.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Undo re-apply' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not undo that run. Nothing was changed; try again.')
    expect(screen.getByRole('button', { name: 'Undo re-apply' })).toBeTruthy()
  })

  it('offers undo for the last bulk edit', async () => {
    let undone = false
    server.use(
      http.get(`${API}/changes/runs`, () =>
        HttpResponse.json({ data: undone ? [] : [{ id: 9, origin: 'bulk_edit', changed: 3, created_at: '2026-10-21T12:00:00Z' }], total: 1 }),
      ),
      http.post(`${API}/changes/9/undo`, () => {
        undone = true
        return HttpResponse.json({ data: { restored: 3, kept: 0, kept_categories: 0 } })
      }),
    )
    renderPage(<RulesPage />)
    expect((await openRuns()).getByText('Last bulk edit changed 3 transactions.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Undo bulk edit' }))
    expect(await screen.findByText('Undone: 3 transactions are back as they were.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Runs' })).toBeNull()
  })

  it('shows the draft rule impact in the form before saving', async () => {
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post(`${API}/categorization-rules/preview`, async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json({
          data: { scanned: 40, matched: 3, would_change: 2, would_recategorize: 2, would_rename: 0, would_hide: 0, would_tag: 0, skipped_manual: 1, samples: ['WHOLEFDS #1', 'WHOLEFDS #2'] },
        })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new rule/i }))
    fireEvent.change(screen.getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'WHOLEFDS' } })
    expect(screen.getByText(/Fill in pattern and category/)).toBeTruthy()

    pickCategory('Income')

    expect(await screen.findByText(/Applies to 3 existing transactions: 2 would change category\. 1 manual pick stays as it is\./)).toBeTruthy()
    expect(screen.getByText('WHOLEFDS #1')).toBeTruthy()
    expect(bodies).toHaveLength(1)
    expect(bodies[0]).toMatchObject({ pattern: 'WHOLEFDS', match_type: 'contains', include_manual: true })
    expect(bodies[0]).not.toHaveProperty('rule_id')
  })

  // #534: a rule can also rename the merchant. The draft preview carries the
  // rename and says how many rows would show it; saving sends it; the list
  // shows it; clearing it on edit sends '' so the backend drops it.
  it('renames the merchant from a rule, previews it, and clears it on edit', async () => {
    const previews: Record<string, unknown>[] = []
    const creates: Record<string, unknown>[] = []
    const patches: Record<string, unknown>[] = []
    let stored = [...fx.rules]
    server.use(
      http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: stored, total: stored.length })),
      http.post(`${API}/categorization-rules/preview`, async ({ request }) => {
        previews.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json({
          data: { scanned: 10, matched: 2, would_change: 2, would_recategorize: 0, would_rename: 2, would_hide: 0, would_tag: 0, skipped_manual: 0, samples: ['AMZN MKTP US*2K4'] },
        })
      }),
      http.post(`${API}/categorization-rules`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        creates.push(body)
        const r = { ...fx.rule1, id: 2, pattern: 'AMZN', rename_merchant: 'Amazon' }
        stored = [...stored, r]
        return HttpResponse.json({ data: r }, { status: 201 })
      }),
      http.patch(`${API}/categorization-rules/:id`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        patches.push(body)
        stored = stored.map((r) => (r.id === 2 ? { ...r, rename_merchant: null } : r))
        return HttpResponse.json({ data: stored.find((r) => r.id === 2) })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new rule/i }))
    fireEvent.change(screen.getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'AMZN' } })
    pickCategory('Income')
    fireEvent.change(screen.getByLabelText(/Rename merchant to/), { target: { value: '  Amazon ' } })
    // Run order lives only in the list (#552): no Priority field, and the
    // form says where a new rule lands.
    expect(screen.queryByLabelText(/Priority/)).toBeNull()
    expect(screen.getByText(/^New rules run first; reorder them on the Rules page\./)).toBeTruthy()

    expect(await screen.findByText(/2 would be renamed\. Renamed ones show merchant “Amazon”/)).toBeTruthy()
    expect(previews.at(-1)).toMatchObject({ pattern: 'AMZN', rename_merchant: 'Amazon' })

    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    expect(await screen.findByText('Renames to Amazon')).toBeTruthy()
    expect(creates[0]).toMatchObject({ pattern: 'AMZN', rename_merchant: 'Amazon', priority: 10 })

    editRule('AMZN')
    const input = screen.getByLabelText(/Rename merchant to/) as HTMLInputElement
    expect(input.value).toBe('Amazon')
    fireEvent.change(input, { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.queryByText('Renames to Amazon')).toBeNull())
    expect(patches[0]).toMatchObject({ rename_merchant: '' })
    // Editing never moves the rule.
    expect(patches[0]).not.toHaveProperty('priority')
  })

  // #536: a rule can also hide its matches. The draft preview carries the
  // flag and says how many rows would be hidden; saving sends it; the list
  // marks the rule; unticking on edit sends false.
  it('hides matching transactions from a rule, previews it, and turns it off on edit', async () => {
    const previews: Record<string, unknown>[] = []
    const creates: Record<string, unknown>[] = []
    const patches: Record<string, unknown>[] = []
    let stored = [...fx.rules]
    server.use(
      http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: stored, total: stored.length })),
      http.post(`${API}/categorization-rules/preview`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        previews.push(body)
        return HttpResponse.json({
          data: { scanned: 10, matched: 3, would_change: 3, would_recategorize: 0, would_rename: 0, would_hide: body.hide_matches ? 3 : 0, would_tag: 0, skipped_manual: 0, samples: ['CASH SWEEP'] },
        })
      }),
      http.post(`${API}/categorization-rules`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        creates.push(body)
        const r = { ...fx.rule1, id: 3, pattern: 'SWEEP', hide_matches: true }
        stored = [...stored, r]
        return HttpResponse.json({ data: r }, { status: 201 })
      }),
      http.patch(`${API}/categorization-rules/:id`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        patches.push(body)
        stored = stored.map((r) => (r.id === 3 ? { ...r, hide_matches: false } : r))
        return HttpResponse.json({ data: stored.find((r) => r.id === 3) })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new rule/i }))
    fireEvent.change(screen.getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'SWEEP' } })
    pickCategory('Income')
    fireEvent.click(screen.getByLabelText(/Also hide matching transactions/))

    expect(await screen.findByText(/3 would be hidden\. Hidden ones leave spending and budgets/)).toBeTruthy()
    expect(previews.at(-1)).toMatchObject({ pattern: 'SWEEP', hide_matches: true })

    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    expect(await screen.findByText('Hides matches')).toBeTruthy()
    expect(creates[0]).toMatchObject({ pattern: 'SWEEP', hide_matches: true })

    editRule('SWEEP')
    const box = screen.getByLabelText(/Also hide matching transactions/) as HTMLInputElement
    expect(box.checked).toBe(true)
    fireEvent.click(box)
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.queryByText('Hides matches')).toBeNull())
    expect(patches[0]).toMatchObject({ hide_matches: false })
  })

  // #540: rules run top to bottom; moving one sends the full new order and
  // a rejected reorder puts the list back to the server order.
  describe('run order', () => {
    const amazon = { ...fx.rules[0], id: 11, pattern: 'AMAZON', priority: 20 }
    const prime = { ...fx.rules[0], id: 12, pattern: 'AMAZON PRIME', priority: 10 }
    const order = () =>
      screen.getAllByRole('button', { name: /^Edit / }).map((b) => b.getAttribute('aria-label')!.slice(6, -1))

    it('moves a rule up and saves the whole order', async () => {
      const bodies: unknown[] = []
      server.use(
        http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: [amazon, prime], total: 2 })),
        http.post(`${API}/categorization-rules/reorder`, async ({ request }) => {
          bodies.push(await request.json())
          return HttpResponse.json({ data: [{ ...prime, priority: 20 }, { ...amazon, priority: 10 }], total: 2 })
        }),
      )
      renderPage(<RulesPage />)
      expect(await screen.findByText('AMAZON PRIME')).toBeTruthy()
      expect(screen.getByText(/the first match wins/)).toBeTruthy()
      expect(order()).toEqual(['AMAZON', 'AMAZON PRIME'])
      expect((screen.getByRole('button', { name: 'Move "AMAZON" up' }) as HTMLButtonElement).disabled).toBe(true)
      expect((screen.getByRole('button', { name: 'Move "AMAZON PRIME" down' }) as HTMLButtonElement).disabled).toBe(true)

      fireEvent.click(screen.getByRole('button', { name: 'Move "AMAZON PRIME" up' }))
      await waitFor(() => expect(bodies).toEqual([{ rule_ids: [12, 11] }]))
      expect(order()).toEqual(['AMAZON PRIME', 'AMAZON'])
      expect(screen.queryByText(/rule order must/)).toBeNull()
    })

    it('shows the error and restores the server order when a reorder fails', async () => {
      server.use(
        http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: [amazon, prime], total: 2 })),
        http.post(`${API}/categorization-rules/reorder`, () =>
          HttpResponse.json(
            { error: 'rule order must list each of your rules exactly once', code: 'INVALID_RULE_ORDER' },
            { status: 400 },
          ),
        ),
      )
      renderPage(<RulesPage />)
      expect(await screen.findByText('AMAZON PRIME')).toBeTruthy()
      fireEvent.click(screen.getByRole('button', { name: 'Move "AMAZON" down' }))
      expect(await screen.findByText(/rule order must list each of your rules exactly once/)).toBeTruthy()
      expect(order()).toEqual(['AMAZON', 'AMAZON PRIME'])
    })
  })
  // #546: a rule can also add tags. Typed tags are normalized (dedupe, the
  // user's spelling), a suggestion chip appends one, the preview counts the
  // rows it would tag, the list shows them, and clearing on edit sends [].
  it('adds tags from a rule, previews them, and clears them on edit', async () => {
    const previews: Record<string, unknown>[] = []
    const creates: Record<string, unknown>[] = []
    const patches: Record<string, unknown>[] = []
    let stored = [...fx.rules]
    server.use(
      http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: stored, total: stored.length })),
      http.post(`${API}/categorization-rules/preview`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        previews.push(body)
        return HttpResponse.json({
          data: { scanned: 10, matched: 3, would_change: 3, would_recategorize: 0, would_rename: 0, would_hide: 0, would_tag: body.add_tags ? 3 : 0, skipped_manual: 0, samples: ['UBER TRIP'] },
        })
      }),
      http.post(`${API}/categorization-rules`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        creates.push(body)
        const r = { ...fx.rule1, id: 5, pattern: 'UBER', add_tags: body.add_tags as string[] }
        stored = [...stored, r]
        return HttpResponse.json({ data: r }, { status: 201 })
      }),
      http.patch(`${API}/categorization-rules/:id`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        patches.push(body)
        stored = stored.map((r) => (r.id === 5 ? { ...r, add_tags: body.add_tags as string[] } : r))
        return HttpResponse.json({ data: stored.find((r) => r.id === 5) })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new rule/i }))
    fireEvent.change(screen.getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'UBER' } })
    pickCategory('Income')
    fireEvent.change(screen.getByLabelText(/Also add tags/), { target: { value: 'work trip, reimbursable, Reimbursable' } })
    fireEvent.click(await screen.findByRole('button', { name: 'Add tag vacation to this rule' }))

    expect(await screen.findByText(/3 would be tagged\. Tags: Work trip, reimbursable, vacation/)).toBeTruthy()
    expect(previews.at(-1)).toMatchObject({ pattern: 'UBER', add_tags: ['Work trip', 'reimbursable', 'vacation'] })

    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    expect(await screen.findByText('Adds tags: Work trip, reimbursable, vacation')).toBeTruthy()
    expect(creates[0]).toMatchObject({ pattern: 'UBER', add_tags: ['Work trip', 'reimbursable', 'vacation'] })

    editRule('UBER')
    const input = screen.getByLabelText(/Also add tags/) as HTMLInputElement
    expect(input.value).toBe('Work trip, reimbursable, vacation')
    fireEvent.change(input, { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.queryByText(/Adds tags:/)).toBeNull())
    expect(patches[0]).toMatchObject({ add_tags: [] })
  })

  // #553: "Keep current category" makes a tag-only rule: no category_id is
  // sent, the list says "Category unchanged", a rule with no other action is
  // blocked, and editing back to keep sends clear_category_id.
  it('creates a tag-only rule that keeps the category, then clears a category on edit', async () => {
    const previews: Record<string, unknown>[] = []
    const creates: Record<string, unknown>[] = []
    const patches: Record<string, unknown>[] = []
    let stored = [...fx.rules]
    server.use(
      http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: stored, total: stored.length })),
      http.post(`${API}/categorization-rules/preview`, async ({ request }) => {
        previews.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json({
          data: { scanned: 10, matched: 2, would_change: 2, would_recategorize: 0, would_rename: 0, would_hide: 0, would_tag: 2, skipped_manual: 0, samples: ['UBER TRIP'] },
        })
      }),
      http.post(`${API}/categorization-rules`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        creates.push(body)
        const r = { ...fx.rule1, id: 6, pattern: 'UBER', category_id: null, add_tags: body.add_tags as string[] }
        stored = [...stored, r]
        return HttpResponse.json({ data: r }, { status: 201 })
      }),
      http.patch(`${API}/categorization-rules/:id`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        patches.push(body)
        stored = stored.map((r) => (r.id === fx.rule1.id ? { ...r, category_id: null, hide_matches: true } : r))
        return HttpResponse.json({ data: stored.find((r) => r.id === fx.rule1.id) })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new rule/i }))
    fireEvent.change(screen.getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'UBER' } })
    expect(screen.getByText(/This rule stops later rules from running on the same transaction/)).toBeTruthy()
    pickCategory('Keep current category')

    // Keep category alone does nothing: no preview, and saving is blocked.
    expect(screen.getByText(/Add a rename, tags or hide to see/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    expect(await screen.findByText(/This rule would change nothing/)).toBeTruthy()
    expect(creates).toHaveLength(0)

    fireEvent.change(screen.getByLabelText(/Also add tags/), { target: { value: 'reimbursable' } })
    expect(screen.queryByText(/This rule would change nothing/)).toBeNull()
    expect(await screen.findByText(/2 would be tagged\. Tags: reimbursable\. Categories stay as they are\./)).toBeTruthy()
    expect(previews.at(-1)).not.toHaveProperty('category_id')

    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    const row = (await screen.findByText('Adds tags: reimbursable')).closest('li')!
    expect(within(row).getByText(/Category unchanged/)).toBeTruthy()
    expect(creates[0]).toMatchObject({ pattern: 'UBER', add_tags: ['reimbursable'] })
    expect(creates[0]).not.toHaveProperty('category_id')

    // Editing a categorizing rule to keep the category sends clear_category_id.
    editRule(fx.rule1.pattern)
    pickCategory('Keep current category')
    fireEvent.click(screen.getByLabelText(/Also hide matching transactions/))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(patches).toHaveLength(1))
    expect(patches[0]).toMatchObject({ clear_category_id: true, hide_matches: true })
    expect(patches[0]).not.toHaveProperty('category_id')
    await waitFor(() => expect(within(screen.getByText(fx.rule1.pattern).closest('li')!).getByText(/Category unchanged/)).toBeTruthy())
  })

  it('blocks saving a rule tag that is too long', async () => {
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new rule/i }))
    fireEvent.change(screen.getByLabelText(/Also add tags/), { target: { value: 'x'.repeat(41) } })
    expect(await screen.findByText(/Keep each tag to 40 characters or fewer/)).toBeTruthy()
  })
  // #550: account + amount-band conditions round-trip through the form, the
  // draft preview, the rules list wording, and clear_* on edit.
  it('narrows a rule to an account and an amount band, then clears the band on edit', async () => {
    const previews: Record<string, unknown>[] = []
    const creates: Record<string, unknown>[] = []
    const patches: Record<string, unknown>[] = []
    let stored = [...fx.rules]
    server.use(
      http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: stored, total: stored.length })),
      http.post(`${API}/categorization-rules/preview`, async ({ request }) => {
        previews.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json({
          data: { scanned: 10, matched: 1, would_change: 1, would_recategorize: 0, would_rename: 0, would_hide: 0, would_tag: 0, skipped_manual: 0, samples: ['AMZN Mktp US'] },
        })
      }),
      http.post(`${API}/categorization-rules`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        creates.push(body)
        const r = {
          ...fx.rule1, id: 6, pattern: 'AMZN',
          account_id: body.account_id as number,
          amount_min: '10.000000000000000000', amount_max: '20.000000000000000000',
        }
        stored = [...stored, r]
        return HttpResponse.json({ data: r }, { status: 201 })
      }),
      http.patch(`${API}/categorization-rules/:id`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>
        patches.push(body)
        stored = stored.map((r) => (r.id === 6 ? { ...r, amount_min: null, amount_max: null } : r))
        return HttpResponse.json({ data: stored.find((r) => r.id === 6) })
      }),
    )
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: /new rule/i }))
    fireEvent.change(screen.getByPlaceholderText('e.g. WHOLEFDS'), { target: { value: 'AMZN' } })
    pickCategory('Income')
    const accountSelect = screen.getByLabelText('Account') as HTMLSelectElement
    await waitFor(() => expect(accountSelect.options.length).toBeGreaterThan(1))
    fireEvent.change(accountSelect, { target: { value: String(fx.account1.id) } })

    // An inverted band is caught before anything is sent.
    fireEvent.change(screen.getByLabelText('Lowest amount'), { target: { value: '30' } })
    fireEvent.change(screen.getByLabelText('Highest amount'), { target: { value: '$20' } })
    expect(await screen.findByText(/lower amount must not be more/)).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Lowest amount'), { target: { value: '10' } })

    expect(await screen.findByText(/Applies to 1 existing transaction/)).toBeTruthy()
    expect(previews.at(-1)).toMatchObject({ pattern: 'AMZN', account_id: fx.account1.id, amount_min: '10', amount_max: '20' })

    fireEvent.click(screen.getByRole('button', { name: 'Create' }))
    expect(await screen.findByText(`Only in ${fx.account1.name}`)).toBeTruthy()
    expect(screen.getByText(`Only in ${fx.account1.name}`).closest('li')!.textContent).toMatch(/Amount \$10\.00 to \$20\.00/)
    expect(creates[0]).toMatchObject({ account_id: fx.account1.id, amount_min: '10', amount_max: '20' })

    editRule('AMZN')
    const low = screen.getByLabelText('Lowest amount') as HTMLInputElement
    expect(low.value).toBe('10')
    fireEvent.change(low, { target: { value: '' } })
    fireEvent.change(screen.getByLabelText('Highest amount'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.getByText(`Only in ${fx.account1.name}`).closest('li')!.textContent).not.toMatch(/Amount/))
    expect(patches[0]).toMatchObject({ account_id: fx.account1.id, clear_amount_min: true, clear_amount_max: true })
  })
})

describe('RulesPage changing a rule', () => {
  beforeEach(() => {
    resetStores()
  })

  it('turns a rule off and on from the list', async () => {
    let rule = { ...fx.rule1 }
    server.use(
      http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: [rule], total: 1 })),
      http.patch(`${API}/categorization-rules/:id`, async ({ request }) => {
        rule = { ...rule, ...((await request.json()) as object) }
        return HttpResponse.json({ data: rule })
      }),
    )
    renderPage(<RulesPage />)
    const toggle = await screen.findByRole('button', { name: `"${fx.rule1.pattern}" enabled` })
    expect(toggle).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(toggle)
    await waitFor(() => expect(toggle).toHaveAttribute('aria-pressed', 'false'))
    expect(toggle).toHaveTextContent('Disabled')
    expect(screen.getByText('0 enabled')).toBeTruthy()
  })

  it('deletes a rule after asking, and says why when it cannot', async () => {
    let tries = 0
    server.use(
      http.delete(`${API}/categorization-rules/:id`, () => {
        tries++
        return tries === 1
          ? HttpResponse.json({ error: 'the database is away', code: 'INTERNAL' }, { status: 500 })
          : new HttpResponse(null, { status: 204 })
      }),
    )
    renderPage(<RulesPage />)
    await screen.findByText(fx.rule1.pattern)
    editRule(fx.rule1.pattern)
    fireEvent.click(screen.getByRole('button', { name: 'Delete rule' }))
    expect(tries).toBe(0)
    const ask = within(screen.getByRole('dialog', { name: 'Delete this rule?' }))
    fireEvent.click(ask.getByRole('button', { name: 'Delete' }))
    expect(await ask.findByRole('alert')).toHaveTextContent('the database is away')
    fireEvent.click(ask.getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.queryByText(fx.rule1.pattern)).toBeNull()
  })
})

describe('RulesPage empty state (#627)', () => {
  beforeEach(() => {
    resetStores()
  })

  it('hides bulk actions and offers to create the first rule', async () => {
    server.use(http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: [], total: 0 })))
    renderPage(<RulesPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Create your first rule' }))
    expect(screen.queryByRole('button', { name: 'Re-apply' })).toBeNull()
    expect(await screen.findByRole('dialog', { name: 'New rule' })).toBeTruthy()
  })
  it('offers undo for the last automatic run and the owner’s own run', async () => {
    const undone: string[] = []
    server.use(
      http.get(`${API}/changes/runs`, () => {
        const list = [
          { id: 44, origin: 'auto', changed: 2, created_at: '2026-12-18T08:00:00Z' },
          { id: 43, origin: 'organize', changed: 5, created_at: '2026-12-18T07:00:00Z' },
        ].filter(run => !undone.includes(String(run.id)))
        return HttpResponse.json({ data: list, total: list.length })
      }),
      http.post(`${API}/changes/:id/undo`, ({ params }) => {
        undone.push(String(params.id))
        return HttpResponse.json({ data: { restored: 2, kept: 0, kept_categories: 0 } })
      }),
    )
    renderPage(<RulesPage />)
    expect((await openRuns()).getByText('Last automatic classification changed 2 transactions.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Undo automatic changes' }))
    await waitFor(() => expect(undone).toEqual(['44']))
    expect(await screen.findByText(/Undone: 2 transactions are back as they were/)).toBeTruthy()
    const left = await openRuns()
    expect(left.queryByText(/Last automatic classification/)).toBeNull()
    expect(left.getByText('Last Organize run changed 5 transactions.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Undo Organize' }))
    await waitFor(() => expect(undone).toEqual(['44', '43']))
  })

  it('keeps the account and tags of a rule when the lists could not be read', async () => {
    let down = true
    const unavailable = () => (down ? new HttpResponse(null, { status: 500 }) : undefined)
    server.use(
      http.get(`${API}/categorization-rules`, () => HttpResponse.json({ data: [{ ...fx.rule1, pattern: 'ALDER', account_id: fx.account1.id }], total: 1 })),
      http.get(`${API}/accounts`, unavailable),
      http.get(`${API}/transactions/tags`, unavailable),
    )
    renderPage(<RulesPage />)
    await screen.findByRole('button', { name: 'Edit "ALDER"' })
    editRule('ALDER')
    const account = screen.getByRole('combobox', { name: 'Account' })
    const retry = async (what: string) => within((await screen.findByText(`Couldn’t load ${what}.`)).closest('div')!).getByRole('button', { name: 'Retry' })
    const [accounts, tags] = [await retry('your accounts'), await retry('your tags')]
    expect(account).toHaveDisplayValue('The chosen account')
    down = false
    fireEvent.click(accounts)
    fireEvent.click(tags)
    await waitFor(() => expect(account).toHaveDisplayValue(fx.account1.name))
    expect(await screen.findByRole('button', { name: 'Add tag vacation to this rule' })).toBeTruthy()
    expect(screen.queryByText(/Couldn’t load/)).toBeNull()
  })
})
