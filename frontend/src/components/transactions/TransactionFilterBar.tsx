import { useState } from 'react'
import { Eye, SlidersHorizontal, X } from 'lucide-react'
import type { TransactionFilters } from '../../hooks/useTransactionFilters'
import type { Account } from '../../types/account'
import type { Category } from '../../types/category'
import type { TagCount } from '../../types/transaction'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'

// TransactionFilterBar narrows the list. A phone shows only the search and one
// chip for each filter in use; the other fields open on request, so that the
// list starts on the first screen. `scoped` is a list of one account or asset.
export function TransactionFilterBar({ filters, scoped, accounts, categories, tags, reviewCount }: {
  filters: TransactionFilters
  scoped: boolean
  accounts: Account[]
  categories: Category[]
  tags: TagCount[]
  reviewCount: number | null
}) {
  const [open, setOpen] = useState(false)
  const { chips, needsReview, tag } = filters
  const fieldClass = open ? 'block' : 'hidden md:block'
  const pill = 'inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium'
  const plain = 'border-gray-300 bg-surface text-gray-700 hover:bg-gray-50'
  return (
    <>
      <div className="mt-4 flex flex-wrap items-center gap-2">
        <button
          type="button"
          onClick={() => filters.setNeedsReview(!needsReview)}
          aria-pressed={needsReview}
          className={`${pill} ${needsReview ? 'border-amber-400 bg-amber-50 text-amber-800' : plain}`}
        >
          <Eye size={12} />
          Needs review
          {reviewCount != null && reviewCount > 0 && (
            <span className={needsReview ? 'text-amber-700' : 'text-gray-500'}>· {reviewCount}</span>
          )}
        </button>
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          aria-expanded={open}
          aria-controls="transaction-filters"
          className={`${pill} md:hidden ${chips.length > 0 ? 'border-indigo-300 bg-indigo-50 text-indigo-800' : plain}`}
        >
          <SlidersHorizontal size={12} />
          Filters
          {chips.length > 0 && <span className="text-indigo-700">· {chips.length}</span>}
        </button>
      </div>

      {chips.length > 0 && !open && (
        <ul aria-label="Active filters" className="mt-2 flex flex-wrap gap-1.5 md:hidden">
          {chips.map((chip) => (
            <li key={chip.key} className="max-w-full">
              <button
                type="button"
                onClick={chip.clear}
                aria-label={`Remove filter ${chip.text}`}
                className="inline-flex min-h-8 max-w-full items-center gap-1 rounded-full border border-indigo-200 bg-indigo-50 px-2.5 text-xs font-medium text-indigo-800 hover:bg-indigo-100"
              >
                <span className="truncate">{chip.text}</span>
                <X size={12} className="shrink-0" aria-hidden="true" />
              </button>
            </li>
          ))}
        </ul>
      )}

      <div id="transaction-filters" className="mt-3 grid grid-cols-1 gap-3 md:grid-cols-4 xl:grid-cols-7">
        {!scoped && (
          <Field label="Account" className={fieldClass}>
            <select className={inputClass} value={filters.accountID} onChange={(e) => filters.setAccountID(e.target.value)}>
              <option value="">All</option>
              {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
            </select>
          </Field>
        )}
        <Field label="Category" className={fieldClass}>
          <select className={inputClass} value={filters.categoryID} onChange={(e) => filters.setCategoryID(e.target.value)}>
            <option value="">All</option>
            <option value="null">Uncategorized</option>
            {categories.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
          </select>
        </Field>
        <Field label="From" className={fieldClass}>
          <input type="date" className={inputClass} value={filters.from} onChange={(e) => filters.setFrom(e.target.value)} />
        </Field>
        <Field label="To" className={fieldClass}>
          <input type="date" className={inputClass} value={filters.to} onChange={(e) => filters.setTo(e.target.value)} />
        </Field>
        <Field label="Tag" className={fieldClass}>
          <select className={inputClass} value={tag} onChange={(e) => filters.setTag(e.target.value)}>
            <option value="">All</option>
            {/* A tag picked from a row works before the list of tags loads. */}
            {tag !== '' && !tags.some((o) => o.name === tag) && <option value={tag}>{tag}</option>}
            {tags.map((o) => <option key={o.name} value={o.name}>{scoped ? o.name : `${o.name} (${o.count})`}</option>)}
          </select>
        </Field>
        {/* Two columns, so that the placeholder fits. */}
        <Field label="Search" className="block md:col-span-2">
          <input
            className={inputClass}
            placeholder="description or merchant"
            value={filters.searchInput}
            onChange={(e) => filters.setSearchInput(e.target.value)}
          />
        </Field>
      </div>
    </>
  )
}
