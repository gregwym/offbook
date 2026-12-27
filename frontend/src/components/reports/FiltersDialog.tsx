import { useEffect, useMemo, useRef, useState } from 'react'
import { Field } from '../Field'
import { ModalShell } from '../ModalShell'
import { CategoryExpandButton } from '../CategoryExpandButton'
import { categoryDisplayColor } from '../../lib/categoryColor'
import { categoryIDFromKey, categoryKey, parentOf, type CategoryCatalog } from '../../lib/categoryTree'
import { EMPTY_REPORT_FILTERS, type ReportViewFilters } from '../../lib/reports'
import type { ReportCategoryOption, ReportOptions } from '../../types/reports'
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

type FilterGroup = {
  key: string
  name: string
  color?: string
  // The parent's own option when the server offers it, plus every offered
  // child. Only offered keys are ever checked, so applying never invents a
  // category or widens an exact saved selection.
  own?: ReportCategoryOption
  children: ReportCategoryOption[]
  options: ReportCategoryOption[]
}

// filterGroups arranges the server's offered category options under the
// shared catalog parents. A parent without direct activity still names and
// holds its offered children, but only actual options are selectable.
function filterGroups(options: ReportOptions, catalog: CategoryCatalog): FilterGroup[] {
  const offered = options.categories
  const byKey = new Map(offered.map((option) => [option.key, option]))
  const groups = new Map<string, FilterGroup>()
  const make = (key: string, name: string, color: string | undefined): FilterGroup => ({
    key, name, color, children: [], options: [],
  })
  for (const option of offered) {
    const id = option.uncategorized ? null : categoryIDFromKey(option.key)
    const parentID = id == null ? null : parentOf(catalog, id)
    if (parentID == null) {
      if (!groups.has(option.key)) groups.set(option.key, make(option.key, option.name, option.color))
      const group = groups.get(option.key)!
      group.own = option
      group.options = [option]
    } else {
      const key = categoryKey(parentID)
      if (!groups.has(key)) {
        const parentOption = byKey.get(key)
        const entry = catalog.get(parentID)
        groups.set(key, make(key, parentOption?.name ?? entry?.name ?? option.name, parentOption?.color ?? entry?.color ?? undefined))
      }
      const group = groups.get(key)!
      group.children.push(option)
      if (option.key === key) group.own = option
    }
  }
  for (const group of groups.values()) {
    const parentOption = byKey.get(group.key)
    if (group.children.length > 0) {
      group.own = parentOption
      group.options = [...(parentOption ? [parentOption] : []), ...group.children.filter((child) => child.key !== group.key)]
      group.name = parentOption?.name ?? group.name
      group.color = parentOption?.color ?? group.color
    } else if (group.own) {
      group.options = [group.own]
    }
  }
  return [...groups.values()]
}

function OptionDot({ color }: { color?: string }) {
  return color ? <span className="dot" style={{ background: color }} aria-hidden="true" /> : null
}

function GroupCheckbox({ label, color, checked, indeterminate, onChange }: {
  label: string
  color?: string
  checked: boolean
  indeterminate: boolean
  onChange: () => void
}) {
  const ref = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = indeterminate
  }, [indeterminate])
  return (
    <label className="flex min-h-10 min-w-0 flex-1 items-center gap-2.5 text-sm text-body">
      <input
        ref={ref}
        type="checkbox"
        checked={checked}
        onChange={onChange}
      />
      <OptionDot color={color} />
      <span className="min-w-0 break-words">{label}</span>
    </label>
  )
}

// FiltersDialog stages the shared filters of all Reports tabs. Account and
// Category are multi-select (values within one field are alternatives, so
// they union); Merchant and Tag are single choices that intersect the rest.
// Categories follow the shared catalog hierarchy: collapsing is separate
// from checking, and a parent checkbox selects every currently offered item
// in its group (its own direct posting and its offered children).
export function FiltersDialog({ scope, options, filters, catalog, onApply, onClose }: {
  scope: Scope
  options: ReportOptions
  filters: ReportViewFilters
  catalog: CategoryCatalog
  onApply: (filters: ReportViewFilters) => void
  onClose: () => void
}) {
  const [draft, setDraft] = useState<ReportViewFilters>(() => cloneFilters(filters))
  const personal = scope !== SCOPE_HOUSEHOLD
  const accounts = options.accounts ?? []
  const merchants = options.merchants ?? []
  const tags = options.tags ?? []
  const groups = useMemo(() => filterGroups(options, catalog), [options, catalog])
  // Open groups that already hold a selection so reopening a saved or URL
  // filter shows exactly which child or direct choice is selected.
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set(
    groups.filter((group) => group.children.length > 0 && group.options.some((option) => filters.categories.includes(option.key))).map((group) => group.key),
  ))
  // Keep a selected value visible even if a fresh options read no longer
  // offers it, so Apply never silently drops the user's choice.
  const merchantChoices = draft.merchant && !merchants.includes(draft.merchant) ? [draft.merchant, ...merchants] : merchants
  const tagChoices = draft.tag && !tags.includes(draft.tag) ? [draft.tag, ...tags] : tags

  const toggleExpanded = (key: string) => setExpanded((now) => {
    const next = new Set(now)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    return next
  })

  const toggleGroup = (group: FilterGroup) => {
    const keys = group.options.map((option) => option.key)
    if (keys.length === 0) return
    setDraft((now) => {
      const all = keys.every((key) => now.categories.includes(key))
      const categories = all
        ? now.categories.filter((key) => !keys.includes(key))
        : [...now.categories, ...keys.filter((key) => !now.categories.includes(key))]
      return { ...now, categories }
    })
  }

  const groupColor = (group: FilterGroup): string | undefined => {
    if (group.own) return categoryDisplayColor(group.own, group.color)
    const id = categoryIDFromKey(group.key)
    return categoryDisplayColor(id != null ? (catalog.get(id) ?? { id, color: group.color ?? null }) : null, group.color)
  }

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
                {groups.map((group) => {
                  const keys = group.options.map((option) => option.key)
                  const selected = keys.filter((key) => draft.categories.includes(key)).length
                  const all = keys.length > 0 && selected === keys.length
                  const some = selected > 0 && !all
                  if (group.children.length === 0 && group.own) {
                    const option = group.own
                    return (
                      <label key={option.key} className="flex min-h-10 items-center gap-2.5 text-sm text-body">
                        <input
                          type="checkbox"
                          checked={draft.categories.includes(option.key)}
                          onChange={() => setDraft((now) => ({ ...now, categories: toggleKey(now.categories, option.key) }))}
                        />
                        {(option.color || groupColor(group)) && <OptionDot color={option.color ?? groupColor(group)} />}
                        {option.name}
                      </label>
                    )
                  }
                  const open = expanded.has(group.key)
                  return (
                    <div key={group.key}>
                      <div className="flex items-center gap-0.5">
                        <CategoryExpandButton expanded={open} name={group.name} onToggle={() => toggleExpanded(group.key)} />
                        <GroupCheckbox
                          label={group.name}
                          color={groupColor(group)}
                          checked={all}
                          indeterminate={some}
                          onChange={() => toggleGroup(group)}
                        />
                      </div>
                      {open && (
                        <div className="divide-y divide-line pl-7">
                          {[...group.children, ...(group.own ? [{ ...group.own, name: `Directly in ${group.name}` }] : [])].map((option) => (
                            <label key={option.key} className="flex min-h-10 items-center gap-2.5 text-sm text-body">
                              <input
                                type="checkbox"
                                checked={draft.categories.includes(option.key)}
                                onChange={() => setDraft((now) => ({ ...now, categories: toggleKey(now.categories, option.key) }))}
                              />
                              <OptionDot color={option.color ?? categoryDisplayColor({ id: option.id ?? undefined, color: option.color ?? null })} />
                              <span className="min-w-0 break-words">{option.name}</span>
                            </label>
                          ))}
                        </div>
                      )}
                    </div>
                  )
                })}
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
