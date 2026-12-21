import { Fragment, useState } from 'react'
import type { PatternGroup, PatternOption } from '../types/categorizationRule'
import { addDecimal } from '../lib/decimal'
import {
  categoryPath, clean, destinationPath, effectiveTransactions, effectiveCount, firstSentence,
  isReviewRisky, number, type Assignment, type Proposal,
} from '../lib/organization'
import { AmountDisplay } from './AmountDisplay'
import { DateDisplay } from './DateDisplay'
import { CategoryPicker } from './CategoryPicker'

const isAiChange = (g: Assignment) => g.review && !g.create && !g.markOnly && g.from !== 'Uncategorized' && g.changes_category

function fromCategoryLabel(g: Assignment, options: PatternOption[]) {
  if (g.from_mixed) return 'Mixed categories'
  return categoryPath(options, g.from_id) || g.from || 'Uncategorized'
}

function targetCategoryLabel(g: Assignment, options: PatternOption[]) {
  if (g.creation) {
    const parent = g.creation.parent_id != null ? options.find(o => o.id === g.creation!.parent_id)?.name : undefined
    const parentName = parent ?? g.creation.parent_name
    const name = clean(g.creation.name)
    return parentName ? parentName + ' › ' + name : name
  }
  if (g.existing != null) {
    const path = categoryPath(options, g.existing)
    if (path) return path
  }
  if (g.create && g.parent) return g.parent + ' › ' + g.to
  if (!g.to || g.to === 'Uncategorized') return 'Uncategorized'
  const matching = options.filter(o => o.name === g.to)
  const preferred = g.parent
    ? matching.find(o => options.find(p => p.id === o.parent_id)?.name === g.parent)
    : undefined
  const target = preferred ?? matching[0]
  return target ? categoryPath(options, target.id) : g.to
}

function DateRange({ group }: { group: PatternGroup }) {
  const dates = (group.transactions ?? []).map(t => t.date).filter(Boolean).sort()
  if (dates.length) {
    const first = dates[0]
    const last = dates[dates.length - 1]
    if (first === last) return <DateDisplay value={first} />
    return <><DateDisplay value={first} /> – <DateDisplay value={last} /></>
  }
  const sample = (group.sample ?? '').slice(0, 10)
  if (/^\d{4}-\d{2}-\d{2}$/.test(sample)) return <DateDisplay value={sample} />
  return null
}

function accountsLabel(group: PatternGroup, accountName: (id: number) => string | undefined) {
  const ids = [...new Set(group.transactions?.length ? group.transactions.map(t => t.account_id) : [group.account_id])]
  if (ids.length > 2) return `${ids.length} accounts`
  return ids.map(id => accountName(id) ?? `#${id}`).join(', ')
}

function reasonText(group: PatternGroup) {
  const raw = group.reason ?? ''
  const prefix = (group.confidence ?? 0) > 0 ? raw.replace(/^AI\s+\d+%\s*·\s*/i, '') : raw
  return firstSentence(prefix)
}

function basis(group: PatternGroup) {
  if ((group.confidence ?? 0) > 0) {
    const confidence = group.confidence ?? 0
    const tone = confidence >= .9
      ? 'bg-emerald-50 text-emerald-800'
      : confidence >= .7 ? 'bg-amber-50 text-amber-800' : 'bg-gray-100 text-gray-700'
    return { label: `AI ${Math.round(confidence * 100)}%`, tone }
  }
  if (/earlier reviewed purchase/i.test(group.reason ?? '')) return { label: 'History', tone: 'bg-indigo-50 text-indigo-800' }
  if ((group.evidence ?? '').trim()) return { label: 'Bank', tone: 'bg-indigo-50 text-indigo-800' }
  return { label: 'Rules', tone: 'bg-gray-100 text-gray-700' }
}

function statusSentence(group: Assignment) {
  if (group.markOnly) {
    const pendingWaiting = !!group.review_only && group.from_id === 0 && (group.status ?? '').split(' · ').includes('Pending')
    if (pendingWaiting) return 'Pending · waiting for the bank to post'
    return group.status ? group.status + ' · marks reviewed only' : 'Marks reviewed only'
  }
  return reasonText(group)
}

function warningText(group: Assignment, all: Pick<PatternGroup, 'merchant'>[]) {
  if (group.conflict) return 'AI suggested different categories'
  return isReviewRisky(group, all) ? 'Reason mentions another merchant' : ''
}

function reviewBucket(group: Assignment, risky: boolean) {
  if (risky || group.markOnly) return 0
  if (isAiChange(group)) return 1
  if (group.review && !group.ready) return 0
  return 2
}

function DetailsTable({ group, options, accountName, excluded, onToggleExcluded, showAll, onShowAll }: {
  group: Assignment
  options: PatternOption[]
  accountName: (id: number) => string | undefined
  excluded: Set<number>
  onToggleExcluded: (id: number) => void
  showAll: boolean
  onShowAll: () => void
}) {
  const txs = group.transactions ?? []
  const shown = showAll ? txs : txs.slice(0, 10)
  return <div className="space-y-2">
    <table className="block w-full text-left text-xs md:table">
      <thead className="hidden text-[10px] uppercase tracking-wide text-gray-500 md:table-header-group">
        <tr>
          <th className="w-8 px-2 py-1" />
          <th className="px-2 py-1">Date</th>
          <th className="px-2 py-1">Name</th>
          <th className="px-2 py-1">Bank description</th>
          <th className="px-2 py-1 text-right">Amount</th>
          <th className="px-2 py-1">Account</th>
          <th className="px-2 py-1">Category</th>
        </tr>
      </thead>
      <tbody className="block md:table-row-group">
        {shown.map(tx => <tr key={tx.id} className="grid grid-cols-2 gap-x-3 gap-y-0.5 border-t border-gray-200 py-1.5 md:table-row md:py-0">
          <td className="block md:table-cell md:px-2 md:py-1.5">
            <input type="checkbox" checked={!excluded.has(tx.id)} onChange={() => onToggleExcluded(tx.id)}
              aria-label={`Select ${tx.name || 'transaction'} ${tx.id}`} />
          </td>
          <td className="block text-gray-700 md:table-cell md:px-2 md:py-1.5"><DateDisplay value={tx.date} /></td>
          <td className="block font-medium text-gray-900 md:table-cell md:px-2 md:py-1.5">{tx.name || '—'}</td>
          <td className="block min-w-0 text-gray-500 md:table-cell md:max-w-56 md:px-2 md:py-1.5">
            <span className="block truncate" title={tx.bank_description}>{tx.bank_description || '—'}</span>
          </td>
          <td className="block text-right tabular-nums md:table-cell md:px-2 md:py-1.5">
            <AmountDisplay amount={tx.amount} currency={tx.currency} signed />
          </td>
          <td className="block text-gray-700 md:table-cell md:px-2 md:py-1.5">{accountName(tx.account_id) ?? `#${tx.account_id}`}</td>
          <td className="block md:table-cell md:px-2 md:py-1.5">
            <span className="inline-block rounded border border-gray-300 px-1.5 py-0.5 text-xs text-gray-700">
              {categoryPath(options, tx.category_id) || 'Uncategorized'}
            </span>
          </td>
        </tr>)}
      </tbody>
    </table>
    {txs.length > 10 && !showAll && <button type="button" onClick={onShowAll}
      className="text-xs font-medium text-indigo-700 hover:underline">Show all {number(txs.length)}</button>}
  </div>
}

export function OrganizeReviewTable({ groups, originals, allGroups, options, staged, excluded, onToggleExcluded, picks, onPick, choices, onChoose, onRequestNewCategory, canManageCategories, accountName, busy }: {
  groups: Assignment[]
  originals?: Map<string, Assignment>
  allGroups: PatternGroup[]
  options: PatternOption[]
  staged: Proposal[]
  excluded: Set<number>
  onToggleExcluded: (id: number) => void
  picks: Record<string, boolean>
  onPick: (group: Assignment, checked: boolean) => void
  choices: Record<string, string>
  onChoose: (key: string, value: string) => void
  onRequestNewCategory: (key: string, name: string) => void
  canManageCategories: boolean
  accountName: (id: number) => string | undefined
  busy: boolean
}) {
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const [showAll, setShowAll] = useState<Record<string, boolean>>({})
  const riskyOf = (g: Assignment) => isReviewRisky(g, allGroups)
  const defaultPicked = (g: Assignment) => g.ready && !riskyOf(g)
  const picked = (g: Assignment) => picks[g.key] ?? defaultPicked(g)
  const sorted = [...groups].sort((a, b) =>
    reviewBucket(a, riskyOf(a)) - reviewBucket(b, riskyOf(b)) ||
    b.count - a.count ||
    a.merchant.localeCompare(b.merchant))
  const selectable = sorted.filter(g => !g.blocked)
  const allChecked = selectable.length > 0 && selectable.every(picked)
  const toggleAll = (checked: boolean) => {
    for (const g of selectable) onPick(g, checked)
  }

  return <section aria-label="Category changes by merchant" className="space-y-2">
    <div className="flex flex-wrap items-baseline justify-between gap-2">
      <h3 className="text-base font-semibold text-gray-900">Category changes by merchant</h3>
      <span className="text-xs text-gray-500">one decision per merchant · same columns as Transactions</span>
    </div>
    <div className="overflow-x-auto rounded-xl border border-gray-200">
      <table className="block w-full text-left text-sm md:table">
        <caption className="sr-only">Category changes by merchant</caption>
        <thead className="hidden border-b border-gray-200 bg-gray-50 text-[11px] uppercase tracking-wide text-gray-500 md:table-header-group">
          <tr>
            <th className="w-9 px-3 py-2">
              <input type="checkbox" aria-label="Select all" checked={allChecked} disabled={busy}
                onChange={e => toggleAll(e.target.checked)} />
            </th>
            <th className="px-3 py-2">Merchant</th>
            <th className="px-3 py-2 text-right">Txns</th>
            <th className="px-3 py-2 text-right">Total</th>
            <th className="px-3 py-2">Accounts</th>
            <th className="px-3 py-2">Category</th>
            <th className="px-3 py-2">AI</th>
          </tr>
        </thead>
        <tbody className="block divide-y divide-gray-200 md:table-row-group">
          {sorted.map(g => {
            const txs = g.transactions ?? []
            const open = !!expanded[g.key]
            const warning = warningText(g, allGroups)
            const badge = basis(g)
            const fromLabel = fromCategoryLabel(g, options)
            const targetLabel = targetCategoryLabel(g, options)
            const original = originals?.get(g.key) ?? g
            const originalTarget = targetCategoryLabel(original, options)
            const keepLabel = 'Keep ' + fromLabel
            const editable = g.review && !g.markOnly
            const remaining = effectiveTransactions(g, excluded)
            const count = effectiveCount(g, excluded)
            const amount = txs.length
              ? remaining.reduce((sum, tx) => addDecimal(sum, tx.amount), '0')
              : g.amount
            const currency = txs[0]?.currency ?? g.symbol
            const showStrike = !!g.from_mixed || !!g.changes_category || !!g.create ||
              (g.existing != null && g.existing !== g.from_id) || !!g.creation
            const reason = g.markOnly ? statusSentence(g) : reasonText(g)
            const extras = [
              {
                value: '',
                label: original.keepOnly ? keepLabel : original.blocked ? 'Choose a category…'
                  : (original.creation ? 'Create ' : 'Suggested · ') + originalTarget,
              },
              ...staged.filter(p => p.draft.mode === 'create' && !p.groups.some(row => row.key === g.key))
                .map(p => ({ value: p.key, label: 'Create ' + destinationPath(p.draft, options) })),
              ...(g.can_keep && !original.keepOnly ? [{ value: String(g.from_id), label: keepLabel }] : []),
            ]
            return <Fragment key={g.key}>
              <tr className="block p-3 md:table-row md:p-0">
                <td className="mb-2 block md:mb-0 md:table-cell md:px-3 md:py-3 md:align-middle">
                  {!g.blocked && <input type="checkbox" aria-label={`Select ${g.merchant}`} checked={picked(g)} disabled={busy}
                    onChange={e => onPick(g, e.target.checked)} />}
                </td>
                <td className="block md:table-cell md:px-3 md:py-3 md:align-middle">
                  <div className="flex items-start gap-1.5">
                    <button type="button" onClick={() => setExpanded(e => ({ ...e, [g.key]: !e[g.key] }))}
                      aria-expanded={open} aria-label={`${open ? 'Hide' : 'Show'} transactions for ${g.merchant}`}
                      className="mt-0.5 inline-flex h-6 w-5 shrink-0 items-center justify-center text-gray-500 hover:text-gray-800">
                      {open ? '▾' : '▸'}
                    </button>
                    <div className="min-w-0">
                      <button type="button" onClick={() => setExpanded(e => ({ ...e, [g.key]: !e[g.key] }))}
                        className="text-left font-semibold text-gray-900 hover:underline">{g.merchant}</button>
                      <div className="text-xs text-gray-500"><DateRange group={g} /></div>
                    </div>
                  </div>
                </td>
                <td className="inline-block text-sm tabular-nums text-gray-700 md:table-cell md:px-3 md:py-3 md:text-right md:align-middle">
                  {number(count)}<span className="md:hidden"> · </span>
                </td>
                <td className="inline-block text-sm tabular-nums text-gray-700 md:table-cell md:px-3 md:py-3 md:text-right md:align-middle">
                  <AmountDisplay amount={amount} currency={currency} showPlus />
                </td>
                <td className="hidden text-gray-600 md:table-cell md:px-3 md:py-3 md:align-middle">
                  {accountsLabel(g, accountName)}
                </td>
                <td className="mt-2 block md:mt-0 md:table-cell md:px-3 md:py-3 md:align-middle">
                  <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
                    {showStrike && <span className={'text-xs ' + (g.from_mixed ? 'text-amber-800' : 'text-gray-500 line-through')}
                      title={g.from_mixed ? 'Original categories differ' : undefined}>{fromLabel}</span>}
                    {showStrike && <span aria-hidden="true" className="text-gray-400">→</span>}
                    {editable
                      ? <div className="min-w-0 w-full max-w-[calc(100vw-3rem)] sm:max-w-64">
                        <CategoryPicker label={'Category for ' + g.merchant} disabled={busy} value={choices[g.key] ?? ''}
                          placeholder="Choose a category…" extras={extras}
                          categories={options.filter(o => !g.can_keep || o.id !== g.from_id)}
                          pathSeparator=" › " showFullPath
                          onChange={value => onChoose(g.key, value)}
                          onNew={canManageCategories ? name => onRequestNewCategory(g.key, name) : undefined} />
                      </div>
                      : <span className="text-sm text-gray-800">{targetLabel}</span>}
                  </div>
                </td>
                <td className="mt-2 block md:mt-0 md:table-cell md:px-3 md:py-3 md:align-middle">
                  <div className="flex min-w-0 flex-col gap-0.5 md:max-w-64">
                    <div>
                      <span className={'inline-block rounded-full px-2 py-0.5 text-[11px] font-medium ' + badge.tone}
                        title={g.evidence}>{badge.label}</span>
                    </div>
                    {warning && <p className="text-xs font-medium text-amber-800">{warning}</p>}
                    <p className="truncate text-xs text-gray-600" title={g.reason}>{reason || '—'}</p>
                    {g.limitation && <p className="truncate text-xs text-amber-800" title={g.limitation}>{firstSentence(g.limitation)}</p>}
                    {g.pending && !g.markOnly && <p className="truncate text-xs text-amber-800">Pending · posts later</p>}
                  </div>
                </td>
              </tr>
              {open && <tr className="block bg-gray-50/60 md:table-row">
                <td colSpan={7} className="block px-3 pb-3 md:table-cell md:px-4 md:py-2">
                  {txs.length > 0
                    ? <DetailsTable group={g} options={options} accountName={accountName} excluded={excluded}
                      onToggleExcluded={onToggleExcluded} showAll={!!showAll[g.key]}
                      onShowAll={() => setShowAll(s => ({ ...s, [g.key]: true }))} />
                    : <p className="text-xs text-gray-500">Latest {g.sample} · {accountsLabel(g, accountName)}</p>}
                </td>
              </tr>}
            </Fragment>
          })}
        </tbody>
      </table>
    </div>
  </section>
}

export function ReviewSummary({ groups, onDiscard, busy, onSelectAll, onSelectHigh }: {
  groups: Assignment[]
  onDiscard?: () => void
  busy?: boolean
  onSelectAll: () => void
  onSelectHigh: () => void
}) {
  const total = groups.reduce((n, g) => n + g.count, 0)
  return <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm text-gray-600">
    <span><b className="text-gray-900">{number(groups.length)}</b> {groups.length === 1 ? 'merchant' : 'merchants'} · <b className="text-gray-900">{number(total)}</b> {total === 1 ? 'transaction' : 'transactions'} to change</span>
    {onDiscard && <button type="button" disabled={busy} onClick={onDiscard}
      className="min-h-9 text-xs font-medium text-indigo-700 hover:underline">Discard</button>}
    <span className="ml-auto flex items-center gap-3 text-xs">
      <button type="button" disabled={busy} onClick={onSelectHigh} className="text-indigo-700 hover:underline">Select ≥ 90%</button>
      <span aria-hidden="true" className="text-gray-400">·</span>
      <button type="button" disabled={busy} onClick={onSelectAll} className="text-indigo-700 hover:underline">Select all</button>
    </span>
  </div>
}
