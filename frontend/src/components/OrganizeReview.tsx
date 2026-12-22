import { Fragment, useState } from 'react'
import type { PatternGroup, PatternOption } from '../types/categorizationRule'
import { useMinWidth } from '../hooks/useMinWidth'
import {
  buildMerchantMatchers, categoryPath, clean, destinationPath, effectiveCount, effectiveTotals,
  firstSentence, isReviewRiskyPrepared, mentionsAnotherMerchantPrepared,
  number, transactions, type Assignment, type CurrencyTotal, type MerchantMatcher, type Proposal,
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
  const id = g.existing ?? g.to_id
  if (id) {
    const path = categoryPath(options, id)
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
      : confidence >= .7 ? 'bg-amber-50 text-amber-800' : 'bg-gray-200 text-gray-700'
    return { label: `AI ${Math.round(confidence * 100)}%`, tone }
  }
  if (/earlier reviewed purchase/i.test(group.reason ?? '')) return { label: 'History', tone: 'bg-indigo-50 text-indigo-800' }
  if ((group.evidence ?? '').trim()) return { label: 'Bank', tone: 'bg-indigo-50 text-indigo-800' }
  return { label: 'Rules', tone: 'bg-gray-200 text-gray-700' }
}

function statusSentence(group: Assignment) {
  if (group.markOnly) {
    if (group.mark_only) return group.status ? group.status + ' · marks reviewed only' : 'Marks reviewed only'
    if (group.from_id === 0 && (group.status ?? '').split(' · ').includes('Pending')) return 'Pending · waiting for the bank to post'
    return group.status || reasonText(group)
  }
  return reasonText(group)
}

function warningText(group: Assignment, matchers: MerchantMatcher[]) {
  if (group.conflict) return 'AI suggested different categories'
  return mentionsAnotherMerchantPrepared(group, matchers) ? 'Reason mentions another merchant' : ''
}

function reviewBucket(group: Assignment, risky: boolean) {
  if (risky || group.markOnly) return 0
  if (isAiChange(group)) return 1
  if (group.review && !group.ready) return 0
  return 2
}

function TotalLines({ totals, alignEnd }: { totals: CurrencyTotal[], alignEnd?: boolean }) {
  return <div className={'flex flex-col gap-0.5 tabular-nums ' + (alignEnd ? 'items-end' : 'items-start')}>
    {totals.map(total => <AmountDisplay key={total.currency} amount={total.amount} currency={total.currency} showPlus />)}
  </div>
}

function CategoryChoice({ group, fromLabel, targetLabel, showStrike, editable, options, choices, extras, onChoose, onRequestNewCategory, canManageCategories, busy, compact }: {
  group: Assignment
  fromLabel: string
  targetLabel: string
  showStrike: boolean
  editable: boolean
  options: PatternOption[]
  choices: Record<string, string>
  extras: { value: string, label: string, display?: string }[]
  onChoose: (key: string, value: string) => void
  onRequestNewCategory: (key: string, name: string) => void
  canManageCategories: boolean
  busy: boolean
  compact?: boolean
}) {
  return <div className="min-w-0 space-y-0.5">
    {showStrike && <p className={'truncate text-xs ' + (group.from_mixed ? 'text-amber-800' : 'text-gray-500 line-through')}
      title={group.from_mixed ? 'Original categories differ' : fromLabel}>{fromLabel}</p>}
    {editable
      ? <div className="min-w-0">
        <CategoryPicker label={'Category for ' + group.merchant} disabled={busy} value={choices[group.key] ?? ''}
          placeholder="Choose a category…" extras={extras}
          categories={options.filter(o => !group.can_keep || o.id !== group.from_id)}
          pathSeparator=" › " showFullPath compact={compact}
          onChange={value => onChoose(group.key, value)}
          onNew={canManageCategories ? name => onRequestNewCategory(group.key, name) : undefined} />
      </div>
      : <p className="truncate text-sm text-gray-800" title={targetLabel}>{targetLabel}</p>}
  </div>
}

function AiCell({ group, badge, warning, reason }: {
  group: Assignment
  badge: { label: string, tone: string }
  warning: string
  reason: string
}) {
  return <div className="flex min-w-0 flex-col items-start gap-0.5">
    <span className={'rounded-full px-2 py-0.5 text-[11px] font-medium ' + badge.tone} title={group.evidence}>{badge.label}</span>
    {warning && <p className="text-xs font-medium text-amber-800">{warning}</p>}
    <p className={'text-xs text-gray-600 ' + (group.markOnly ? '' : 'line-clamp-2')} title={group.reason}>{reason || '—'}</p>
    {group.pending && !group.markOnly && <p className="truncate text-xs text-amber-800">Pending · posts later</p>}
  </div>
}

function DesktopDetails({ group, options, accountName, selected, onToggle, showAll, onShowAll }: {
  group: Assignment
  options: PatternOption[]
  accountName: (id: number) => string | undefined
  selected: (id: number) => boolean
  onToggle: (id: number) => void
  showAll: boolean
  onShowAll: () => void
}) {
  const txs = group.transactions ?? []
  const shown = showAll ? txs : txs.slice(0, 10)
  return <div className="space-y-1.5">
    <table className="w-full table-fixed text-left text-xs [overflow-wrap:normal]">
      <colgroup>
        <col className="w-8" />
        <col className="w-20" />
        <col className="w-40" />
        <col />
        <col className="w-28" />
        <col className="w-32" />
        <col className="w-44" />
      </colgroup>
      <thead className="text-[10px] uppercase tracking-wide text-gray-500">
        <tr>
          <th className="px-2 py-1" />
          <th className="whitespace-nowrap px-2 py-1">Date</th>
          <th className="whitespace-nowrap px-2 py-1">Name</th>
          <th className="whitespace-nowrap px-2 py-1">Bank description</th>
          <th className="whitespace-nowrap px-2 py-1 text-right">Amount</th>
          <th className="whitespace-nowrap px-2 py-1">Account</th>
          <th className="whitespace-nowrap px-2 py-1">Category</th>
        </tr>
      </thead>
      <tbody>
        {shown.map(tx => <tr key={tx.id} className="border-t border-gray-200">
          <td className="px-2 py-1.5 align-middle">
            <input type="checkbox" checked={selected(tx.id)} disabled={group.blocked} onChange={() => onToggle(tx.id)}
              aria-label={`Select ${tx.name || 'transaction'} ${tx.id}`} />
          </td>
          <td className="whitespace-nowrap px-2 py-1.5 text-gray-700"><DateDisplay value={tx.date} /></td>
          <td className="truncate px-2 py-1.5 font-medium text-gray-900" title={tx.name}>{tx.name || '—'}</td>
          <td className="truncate px-2 py-1.5 text-gray-500" title={tx.bank_description}>{tx.bank_description || '—'}</td>
          <td className="whitespace-nowrap px-2 py-1.5 text-right">
            <AmountDisplay amount={tx.amount} currency={tx.currency} signed />
          </td>
          <td className="truncate px-2 py-1.5 text-gray-700">{accountName(tx.account_id) ?? `#${tx.account_id}`}</td>
          <td className="truncate px-2 py-1.5">
            <span className="inline-block max-w-full truncate rounded border border-gray-300 px-1.5 py-0.5 text-xs text-gray-700">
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

function MobileDetails({ group, options, accountName, selected, onToggle, showAll, onShowAll }: {
  group: Assignment
  options: PatternOption[]
  accountName: (id: number) => string | undefined
  selected: (id: number) => boolean
  onToggle: (id: number) => void
  showAll: boolean
  onShowAll: () => void
}) {
  const txs = group.transactions ?? []
  const shown = showAll ? txs : txs.slice(0, 10)
  return <div className="space-y-1.5">
    {shown.map(tx => {
      const details = [
        tx.bank_description,
        accountName(tx.account_id) ?? `#${tx.account_id}`,
        categoryPath(options, tx.category_id) || 'Uncategorized',
      ].filter(Boolean).join(' · ')
      return <div key={tx.id} className="rounded-lg border border-gray-200 bg-surface px-2.5 py-1.5">
        <div className="flex min-w-0 items-center gap-2 text-xs">
          <input type="checkbox" className="shrink-0" checked={selected(tx.id)} disabled={group.blocked} onChange={() => onToggle(tx.id)}
            aria-label={`Select ${tx.name || 'transaction'} ${tx.id}`} />
          <span className="shrink-0 whitespace-nowrap text-gray-500"><DateDisplay value={tx.date} /></span>
          <span className="min-w-0 flex-1 truncate font-medium text-gray-900">{tx.name || '—'}</span>
          <span className="shrink-0 whitespace-nowrap text-right"><AmountDisplay amount={tx.amount} currency={tx.currency} signed /></span>
        </div>
        <div className="mt-0.5 truncate pl-6 text-[11px] text-gray-500" title={details}>{details}</div>
      </div>
    })}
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
  const wide = useMinWidth(1200)
  const matchers = buildMerchantMatchers(allGroups)
  const riskByKey = new Map(groups.map(g => [g.key, isReviewRiskyPrepared(g, matchers)]))
  const riskyOf = (g: Assignment) => riskByKey.get(g.key) ?? false
  const defaultPicked = (g: Assignment) => g.ready && !riskyOf(g)
  const picked = (g: Assignment) => picks[g.key] ?? defaultPicked(g)
  // Sorted by the suggestion, so a row stays in place when its category changes.
  const bucket = (g: Assignment) => reviewBucket(originals?.get(g.key) ?? g, riskyOf(g))
  const sorted = [...groups].sort((a, b) =>
    bucket(a) - bucket(b) ||
    b.count - a.count ||
    a.merchant.localeCompare(b.merchant))
  const selectable = sorted.filter(g => !g.blocked)
  const allChecked = selectable.length > 0 && selectable.every(picked)
  const toggleAll = (checked: boolean) => {
    for (const g of selectable) onPick(g, checked)
  }

  const rows = sorted.map(g => {
    const txs = g.transactions ?? []
    const open = !!expanded[g.key]
    const warning = warningText(g, matchers)
    const badge = basis(g)
    const fromLabel = fromCategoryLabel(g, options)
    const targetLabel = targetCategoryLabel(g, options)
    const original = originals?.get(g.key) ?? g
    const originalTarget = targetCategoryLabel(original, options)
    const keepLabel = g.from_mixed ? 'Keep current categories' : g.from_id ? 'Keep ' + fromLabel : 'Leave uncategorized'
    const defaultLabel = original.markOnly || original.keepOnly ? keepLabel : original.blocked ? 'Choose a category…' : ''
    const editable = !g.mark_only
    const count = effectiveCount(g, excluded)
    const totals = effectiveTotals([g], excluded)
    const showStrike = !!g.from_mixed || !!g.changes_category || !!g.create ||
      (g.existing != null && g.existing !== g.from_id) || !!g.creation
    const reason = g.markOnly ? statusSentence(g) : reasonText(g)
    const extras = [
      {
        value: '',
        label: defaultLabel || (original.creation ? 'Create ' : 'Suggested · ') + originalTarget,
        display: defaultLabel || originalTarget,
      },
      ...staged.filter(p => p.draft.mode === 'create' && !p.groups.some(row => row.key === g.key))
        .map(p => ({ value: p.key, label: 'Create ' + destinationPath(p.draft, options), display: destinationPath(p.draft, options) })),
      ...(g.can_keep && !original.keepOnly && !original.markOnly ? [{ value: String(g.from_id), label: keepLabel, display: keepLabel }] : []),
    ]
    const categoryProps = {
      group: g, fromLabel, targetLabel, showStrike, editable, options, choices, extras,
      onChoose, onRequestNewCategory, canManageCategories, busy,
    }
    const toggle = () => setExpanded(e => ({ ...e, [g.key]: !e[g.key] }))
    const on = !g.blocked && picked(g)
    const selected = (id: number) => on && !excluded.has(id)
    // Rows follow their merchant: checking one row of an unchecked merchant
    // selects only that row; unchecking the last row unchecks the merchant.
    const toggleRow = (id: number) => {
      const next = on ? txs.filter(t => (t.id === id) !== selected(t.id)) : txs.filter(t => t.id === id)
      const keep = new Set((next.length ? next : txs).map(t => t.id))
      for (const t of txs) if (excluded.has(t.id) === keep.has(t.id)) onToggleExcluded(t.id)
      if (on !== next.length > 0) onPick(g, !on)
    }
    return { g, txs, open, warning, badge, count, totals, reason, categoryProps, toggle, selected, toggleRow }
  })

  return <section aria-label="Category changes by merchant" className="space-y-2">
    <h3 className="text-base font-semibold text-gray-900">Category changes by merchant</h3>
    {wide
      ? <div className="overflow-hidden rounded-xl border border-gray-200">
        <table className="w-full table-fixed text-left text-sm [overflow-wrap:normal]">
          <caption className="sr-only">Category changes by merchant</caption>
          <colgroup>
            <col className="w-9" />
            <col />
            <col className="w-14" />
            <col className="w-36" />
            <col className="w-36" />
            <col className="w-72" />
            <col className="w-64" />
          </colgroup>
          <thead className="border-b border-gray-200 bg-gray-50 text-[11px] uppercase tracking-wide text-gray-500">
            <tr>
              <th className="px-2 py-2">
                <input type="checkbox" aria-label="Select all" checked={allChecked} disabled={busy}
                  onChange={e => toggleAll(e.target.checked)} />
              </th>
              <th className="whitespace-nowrap px-3 py-2">Merchant</th>
              <th className="whitespace-nowrap px-2 py-2 text-right">Txns</th>
              <th className="whitespace-nowrap px-3 py-2 text-right">Total</th>
              <th className="whitespace-nowrap px-3 py-2">Accounts</th>
              <th className="whitespace-nowrap px-3 py-2">Category</th>
              <th className="whitespace-nowrap px-3 py-2">AI</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-gray-200">
            {rows.map(({ g, txs, open, warning, badge, count, totals, reason, categoryProps, toggle, selected, toggleRow }) => <Fragment key={g.key}>
              <tr>
                <td className="px-2 py-2 align-middle">
                  {!g.blocked && <input type="checkbox" aria-label={`Select ${g.merchant}`} checked={picked(g)} disabled={busy}
                    onChange={e => onPick(g, e.target.checked)} />}
                </td>
                <td className="min-w-0 px-3 py-2 align-middle">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <button type="button" onClick={toggle} aria-expanded={open}
                      aria-label={`${open ? 'Hide' : 'Show'} transactions for ${g.merchant}`}
                      className="inline-flex h-5 w-4 shrink-0 items-center justify-center text-gray-500 hover:text-gray-800">
                      {open ? '▾' : '▸'}
                    </button>
                    <div className="min-w-0 flex-1">
                      <button type="button" onClick={toggle} title={g.merchant}
                        className="block max-w-full truncate whitespace-nowrap text-left font-semibold text-gray-900 hover:underline">
                        {g.merchant}
                      </button>
                      <div className="whitespace-nowrap text-xs text-gray-500"><DateRange group={g} /></div>
                    </div>
                  </div>
                </td>
                <td className="whitespace-nowrap px-2 py-2 text-right align-middle tabular-nums text-gray-700">{number(count)}</td>
                <td className="px-3 py-2 text-right align-middle text-sm">
                  <TotalLines totals={totals} alignEnd />
                </td>
                <td className="truncate px-3 py-2 align-middle text-gray-600"
                  title={accountsLabel(g, accountName)}>{accountsLabel(g, accountName)}</td>
                <td className="min-w-0 px-3 py-2 align-middle">
                  <CategoryChoice {...categoryProps} compact />
                </td>
                <td className="min-w-0 px-3 py-2 align-middle">
                  <AiCell group={g} badge={badge} warning={warning} reason={reason} />
                </td>
              </tr>
              {open && <tr className="bg-gray-50/60">
                <td colSpan={7} className="px-4 py-2">
                  {txs.length > 0
                    ? <DesktopDetails group={g} options={options} accountName={accountName} selected={selected}
                      onToggle={toggleRow} showAll={!!showAll[g.key]}
                      onShowAll={() => setShowAll(s => ({ ...s, [g.key]: true }))} />
                    : <p className="text-xs text-gray-500">Latest {g.sample} · {accountsLabel(g, accountName)}</p>}
                </td>
              </tr>}
            </Fragment>)}
          </tbody>
        </table>
      </div>
      : <div className="divide-y divide-gray-200 rounded-xl border border-gray-200">
        {rows.map(({ g, txs, open, warning, badge, count, totals, reason, categoryProps, toggle, selected, toggleRow }) => <div key={g.key} className="space-y-1.5 p-3">
          <div className="flex min-w-0 items-center gap-2">
            {!g.blocked && <input type="checkbox" className="shrink-0" aria-label={`Select ${g.merchant}`} checked={picked(g)} disabled={busy}
              onChange={e => onPick(g, e.target.checked)} />}
            <button type="button" onClick={toggle} aria-expanded={open}
              aria-label={`${open ? 'Hide' : 'Show'} transactions for ${g.merchant}`}
              className="inline-flex h-5 w-4 shrink-0 items-center justify-center text-gray-500 hover:text-gray-800">
              {open ? '▾' : '▸'}
            </button>
            <button type="button" onClick={toggle} title={g.merchant}
              className="min-w-0 flex-1 truncate whitespace-nowrap text-left font-semibold text-gray-900 hover:underline">
              {g.merchant}
            </button>
          </div>
          <div className="whitespace-nowrap pl-6 text-sm text-gray-700">
            <span>{transactions(count)}</span>
            {totals.map(total => <span key={total.currency}>{' · '}<AmountDisplay amount={total.amount} currency={total.currency} showPlus /></span>)}
          </div>
          <div className="min-w-0 pl-6">
            <CategoryChoice {...categoryProps} />
          </div>
          <div className="min-w-0 pl-6">
            <AiCell group={g} badge={badge} warning={warning} reason={reason} />
          </div>
          {open && <div className="pt-1 pl-6">
            {txs.length > 0
              ? <MobileDetails group={g} options={options} accountName={accountName} selected={selected}
                onToggle={toggleRow} showAll={!!showAll[g.key]}
                onShowAll={() => setShowAll(s => ({ ...s, [g.key]: true }))} />
              : <p className="text-xs text-gray-500">Latest {g.sample} · {accountsLabel(g, accountName)}</p>}
          </div>}
        </div>)}
      </div>}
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
