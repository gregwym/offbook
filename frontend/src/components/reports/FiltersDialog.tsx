import { useState } from 'react'
import { Field } from '../Field'
import { ModalShell } from '../ModalShell'
import { EMPTY_REPORT_FILTERS, type ReportViewFilters } from '../../lib/reports'
import type { ReportOptions } from '../../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../../types/scope'

const cloneFilters = (filters: ReportViewFilters): ReportViewFilters => ({
  accounts: [...filters.accounts],
  categories: [...filters.categories],
  merchant: filters.merchant,
  tag: filters.tag,
})

const toggleNumber = (list: number[], id: number): number[] =>
  list.includes(id) ? list.filter((value) => value !== id) : [...list, id]

const toggleKey = (list: string[], key: string): string[] =>
  list.includes(key) ? list.filter((value) => value !== key) : [...list, key]

// FiltersDialog stages the shared filters of all Reports tabs. Account and
// Category are multi-select (values within one field are alternatives, so
// they union); Merchant and Tag are single choices that intersect the rest.
export function FiltersDialog({ scope, options, filters, onApply, onClose }: {
  scope: Scope
  options: ReportOptions
  filters: ReportViewFilters
  onApply: (filters: ReportViewFilters) => void
  onClose: () => void
}) {
  const [draft, setDraft] = useState<ReportViewFilters>(() => cloneFilters(filters))
  const personal = scope !== SCOPE_HOUSEHOLD
  const accounts = options.accounts ?? []
  const merchants = options.merchants ?? []
  const tags = options.tags ?? []
  // Keep a selected value visible even if a fresh options read no longer
  // offers it, so Apply never silently drops the user's choice.
  const merchantChoices = draft.merchant && !merchants.includes(draft.merchant) ? [draft.merchant, ...merchants] : merchants
  const tagChoices = draft.tag && !tags.includes(draft.tag) ? [draft.tag, ...tags] : tags

  return (
    <ModalShell
      title="Filters"
      sub={personal ? 'Personal · Filters apply across reports' : 'Household · Shared categories only'}
      onClose={onClose}
      dismissable
    >
      <form onSubmit={(event) => { event.preventDefault(); onApply(draft) }}>
        <div className="sheet-body space-y-4">
          {personal && (
            <fieldset>
              <legend className="field-label mb-1">Account</legend>
              {accounts.length === 0 ? (
                <p className="text-xs text-sub">No accounts in these transactions.</p>
              ) : (
                <div className="divide-y divide-line">
                  {accounts.map((account) => (
                    <label key={account.id} className="flex min-h-10 items-center gap-2.5 text-sm text-body">
                      <input
                        type="checkbox"
                        checked={draft.accounts.includes(account.id)}
                        onChange={() => setDraft((now) => ({ ...now, accounts: toggleNumber(now.accounts, account.id) }))}
                      />
                      {account.name}
                    </label>
                  ))}
                </div>
              )}
            </fieldset>
          )}

          <fieldset>
            <legend className="field-label mb-1">Category</legend>
            {options.categories.length === 0 ? (
              <p className="text-xs text-sub">No categories in these transactions.</p>
            ) : (
              <div className="divide-y divide-line">
                {options.categories.map((category) => (
                  <label key={category.key} className="flex min-h-10 items-center gap-2.5 text-sm text-body">
                    <input
                      type="checkbox"
                      checked={draft.categories.includes(category.key)}
                      onChange={() => setDraft((now) => ({ ...now, categories: toggleKey(now.categories, category.key) }))}
                    />
                    {category.color && <span className="dot" style={{ background: category.color }} aria-hidden="true" />}
                    {category.name}
                  </label>
                ))}
              </div>
            )}
          </fieldset>

          {personal && (
            <>
              <Field label="Merchant">
                <select
                  aria-label="Merchant"
                  className="input w-full"
                  value={draft.merchant}
                  onChange={(event) => setDraft((now) => ({ ...now, merchant: event.target.value }))}
                >
                  <option value="">All</option>
                  {merchantChoices.map((merchant) => <option key={merchant} value={merchant}>{merchant}</option>)}
                </select>
              </Field>
              <Field label="Tag">
                <select
                  aria-label="Tag"
                  className="input w-full"
                  value={draft.tag}
                  onChange={(event) => setDraft((now) => ({ ...now, tag: event.target.value }))}
                >
                  <option value="">All</option>
                  {tagChoices.map((tag) => <option key={tag} value={tag}>{tag}</option>)}
                </select>
              </Field>
            </>
          )}

          <p className="text-xs text-sub">Select none for all. Filters apply across reports.</p>
        </div>
        <div className="sheet-foot">
          <button type="button" className="btn mr-auto" onClick={() => onApply(EMPTY_REPORT_FILTERS)}>Clear all</button>
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn btn-primary">Apply filters</button>
        </div>
      </form>
    </ModalShell>
  )
}
