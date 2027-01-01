import { useState } from 'react'
import { ListChecks, Search, SlidersHorizontal, SquareCheckBig, X } from 'lucide-react'
import { Link } from 'react-router-dom'
import type { TransactionFilters } from '../../hooks/useTransactionFilters'
import { transactionCount } from '../../lib/transactionRows'
import type { Account } from '../../types/account'
import type { Category } from '../../types/category'
import type { TagCount } from '../../types/transaction'
import { CategoryPicker } from '../CategoryPicker'
import { Field } from '../Field'
import { inputClass } from '../fieldStyles'
import { ModalShell } from '../ModalShell'

// TransactionFilterBar narrows the list: the search and one chip for each
// filter in use. The other fields open on request. `scoped` is a list of one
// account or asset.
export function TransactionFilterBar({ filters, scoped, total, accounts, categories, tags, canSelect, selecting, onToggleSelecting }: {
  filters: TransactionFilters
  scoped: boolean
  total: number
  accounts: Account[]
  categories: Category[]
  tags: TagCount[]
  // Offered only when a row on this page can be changed in bulk.
  canSelect: boolean
  selecting: boolean
  onToggleSelecting: () => void
}) {
  const [open, setOpen] = useState(false)
  const { chips, tag } = filters
  return (
    <div className="space-y-3 p-3.5 md:px-5 md:py-4">
      <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
        <div className="relative min-w-[11rem] flex-1">
          <Search size={17} aria-hidden="true" className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-soft" />
          <input
            type="search"
            aria-label="Search"
            placeholder="Description or merchant"
            value={filters.searchInput}
            onChange={(e) => filters.setSearchInput(e.target.value)}
            className="input w-full pl-9.5 placeholder:text-sm"
          />
        </div>
        <div className="ml-auto flex items-center gap-1.5 sm:gap-2">
          <button type="button" onClick={() => setOpen(true)} aria-haspopup="dialog" aria-label={`Filters${chips.length > 0 ? ` · ${chips.length}` : ''}`} className={`btn min-h-10.75 ${chips.length > 0 ? 'btn-tint' : ''}`}>
            <SlidersHorizontal size={16} /><span className="max-sm:hidden">Filters</span>{chips.length > 0 && <span className="badge badge-accent">{chips.length}</span>}
          </button>
          {!scoped && (
            <Link to="/rules" className="btn min-h-10.75" aria-label="Rules"><ListChecks size={16} /><span className="max-md:hidden">Rules</span></Link>
          )}
          {canSelect && (
            <button type="button" onClick={onToggleSelecting} aria-pressed={selecting} className={`btn min-h-10.75 shrink-0 px-2.5 sm:px-3.5 ${selecting ? 'btn-tint' : ''}`}>
              {selecting ? <X size={16} aria-hidden="true" /> : <SquareCheckBig size={16} aria-hidden="true" />}
              <span>{selecting ? 'Cancel' : 'Select'}</span>
            </button>
          )}
        </div>
      </div>

      {chips.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <ul aria-label="Active filters" className="contents">
            {chips.map((chip) => (
              <li key={chip.key} className="max-w-full">
                <button type="button" onClick={chip.clear} aria-label={`Remove filter ${chip.text}`} className="btn btn-sm btn-tint max-w-full">
                  <span className="truncate">{chip.text}</span>
                  <X size={13} className="shrink-0" aria-hidden="true" />
                </button>
              </li>
            ))}
          </ul>
          <button type="button" onClick={filters.clear} className="link min-h-8 px-2 text-xs">Clear all</button>
        </div>
      )}

      {open && (
        <ModalShell title="Filters" dismissable onClose={() => setOpen(false)}>
          <div className="sheet-body space-y-4">
            {!scoped && (
              <Field label="Account">
                <select className={inputClass} value={filters.accountID} onChange={(e) => filters.setAccountID(e.target.value)}>
                  <option value="">All</option>
                  {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
                </select>
              </Field>
            )}
            <Field label="Category" plain>
              <CategoryPicker
                label="Category"
                value={filters.categoryID}
                placeholder="All"
                categories={categories}
                extras={[
                  { value: '', label: 'All' },
                  { value: 'null', label: 'Uncategorized' },
                ]}
                onChange={filters.setCategoryID}
              />
            </Field>
            <div className="grid grid-cols-2 gap-3">
              <Field label="From" className="block min-w-0">
                <input type="date" className={inputClass} value={filters.from} onChange={(e) => filters.setFrom(e.target.value)} />
              </Field>
              <Field label="To" className="block min-w-0">
                <input type="date" className={inputClass} value={filters.to} onChange={(e) => filters.setTo(e.target.value)} />
              </Field>
            </div>
            <Field label="Tag">
              <select className={inputClass} value={tag} onChange={(e) => filters.setTag(e.target.value)}>
                <option value="">All</option>
                {/* A tag picked from a row works before the list of tags loads. */}
                {tag !== '' && !tags.some((o) => o.name === tag) && <option value={tag}>{tag}</option>}
                {tags.map((o) => <option key={o.name} value={o.name}>{scoped ? o.name : `${o.name} (${o.count})`}</option>)}
              </select>
            </Field>
          </div>
          <div className="sheet-foot">
            <button type="button" onClick={filters.clear} disabled={!filters.active} className="btn">Clear</button>
            <button type="button" onClick={() => setOpen(false)} className="btn btn-primary">Show {transactionCount(total)}</button>
          </div>
        </ModalShell>
      )}
    </div>
  )
}
