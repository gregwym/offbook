import { Fragment, useState } from 'react'
import { useMinWidth } from '../../hooks/useMinWidth'
import {
  categoryPath, choose, draftTarget, KEEP, number, pick, targetPath, totals, transactions,
  type OrganizeDraft, type OrganizeRow, type Proposal,
} from '../../lib/organize'
import type { OrganizeOption, OrganizeTransaction } from '../../types/organize'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryPicker } from '../CategoryPicker'
import { DateDisplay } from '../DateDisplay'

type Shared = {
  options: OrganizeOption[]
  proposals: Proposal[]
  draft: OrganizeDraft
  busy: boolean
  accountName: (id: number) => string | undefined
  onChange: (draft: OrganizeDraft) => void
  // Adds a new category for a row; missing when the owner may not.
  onNew?: (key: string, name: string) => void
}

// ReviewTable is one line per merchant. Opening a line shows its
// transactions with the columns of the Transactions page.
export function ReviewTable({ rows, ...shared }: Shared & { rows: OrganizeRow[] }) {
  const { draft, busy, onChange } = shared
  const [opened, setOpened] = useState<Record<string, boolean>>({})
  const wide = useMinWidth(1200)
  const usable = rows.filter(r => r.target)
  const count = rows.reduce((n, r) => n + r.transactions.length, 0)
  const all = usable.length > 0 && usable.every(r => r.selected.length === r.transactions.length)
  const pickRows = (list: OrganizeRow[], on: boolean) => onChange(pick(draft, list.flatMap(r => r.transactions), on))
  const line = (row: OrganizeRow) => ({
    row, open: !!opened[row.key], toggle: () => setOpened(o => ({ ...o, [row.key]: !o[row.key] })), ...shared,
  })
  const link = 'text-indigo-700 hover:underline'
  return <>
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm text-gray-600">
      <span><b className="text-gray-900">{number(rows.length)}</b> {rows.length === 1 ? 'merchant' : 'merchants'} · <b className="text-gray-900">{number(count)}</b> {count === 1 ? 'transaction' : 'transactions'} to review</span>
      <span className="ml-auto flex items-center gap-3 text-xs">
        <button type="button" disabled={busy} className={link}
          onClick={() => pickRows(usable.filter(r => !r.group.conflict && (r.group.confidence ?? 0) >= .9), true)}>Select ≥ 90%</button>
        <span aria-hidden="true" className="text-gray-400">·</span>
        <button type="button" disabled={busy} className={link} onClick={() => pickRows(usable, true)}>Select all</button>
      </span>
    </div>
    <section aria-label="Category changes by merchant" className="space-y-2">
      {wide ? <div className="overflow-hidden rounded-xl border border-gray-200">
        <table className="w-full table-fixed text-left text-sm [overflow-wrap:normal]">
          <caption className="sr-only">Category changes by merchant</caption>
          <colgroup>{['w-9', '', 'w-14', 'w-36', 'w-36', 'w-72', 'w-64'].map((w, i) => <col key={i} className={w} />)}</colgroup>
          <thead className="border-b border-gray-200 bg-gray-50 text-[11px] uppercase tracking-wide text-gray-500">
            <tr className="*:whitespace-nowrap *:px-3 *:py-2">
              <th className="px-2!"><input type="checkbox" aria-label="Select all" checked={all} disabled={busy} onChange={e => pickRows(usable, e.target.checked)} /></th>
              <th>Merchant</th>
              <th className="px-2! text-right">Txns</th>
              <th className="text-right">Total</th>
              <th>Accounts</th>
              <th>Category</th>
              <th>Why</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-gray-200">
            {rows.map(row => <TableLine key={row.key} {...line(row)} />)}
          </tbody>
        </table>
      </div> : <div className="divide-y divide-gray-200 rounded-xl border border-gray-200">
        {rows.map(row => <CardLine key={row.key} {...line(row)} />)}
      </div>}
    </section>
  </>
}

type Line = Shared & { row: OrganizeRow, open: boolean, toggle: () => void }

const counted = (row: OrganizeRow) => row.selected.length ? row.selected : row.transactions

function TableLine(line: Line) {
  const { row, open, options, accountName } = line
  const accounts = accountsOf(row, accountName)
  return <Fragment>
    <tr className="*:min-w-0 *:px-3 *:py-2 *:align-middle">
      <td className="px-2!"><PickBox {...line} /></td>
      <td>
        <div className="flex min-w-0 items-center gap-1.5">
          <Opener {...line} />
          <div className="min-w-0 flex-1">
            <Merchant {...line} />
            <div className="whitespace-nowrap text-xs text-gray-500"><Dates list={row.transactions} /></div>
          </div>
        </div>
      </td>
      <td className="whitespace-nowrap px-2! text-right tabular-nums text-gray-700">{number(counted(row).length)}</td>
      <td className="text-right">
        <div className="flex flex-col items-end gap-0.5 tabular-nums">
          {totals(counted(row)).map(t => <AmountDisplay key={t.currency} amount={t.amount} currency={t.currency} showPlus />)}
        </div>
      </td>
      <td className="truncate text-gray-600" title={accounts}>{accounts}</td>
      <td><Choice {...line} compact /></td>
      <td><Reason row={row} /></td>
    </tr>
    {open && <tr className="bg-gray-50/60"><td colSpan={7} className="px-4 py-2">
      <Transactions {...line} render={(list, box) => <table className="w-full table-fixed text-left text-xs [overflow-wrap:normal]">
        <colgroup>{['w-8', 'w-20', 'w-40', '', 'w-28', 'w-32', 'w-44'].map((w, i) => <col key={i} className={w} />)}</colgroup>
        <thead className="text-[10px] uppercase tracking-wide text-gray-500">
          <tr className="*:whitespace-nowrap *:px-2 *:py-1">
            <th /><th>Date</th><th>Name</th><th>Bank description</th><th className="text-right">Amount</th><th>Account</th><th>Category</th>
          </tr>
        </thead>
        <tbody>
          {list.map(t => <tr key={t.id} className="border-t border-gray-200 *:truncate *:px-2 *:py-1.5">
            <td>{box(t)}</td>
            <td className="text-gray-700"><DateDisplay value={t.date} /></td>
            <td className="font-medium text-gray-900" title={t.name}>{t.name}</td>
            <td className="text-gray-500" title={t.bank_description}>{t.bank_description || '—'}</td>
            <td className="text-right"><AmountDisplay amount={t.amount} currency={t.currency} signed /></td>
            <td className="text-gray-700">{accountName(t.account_id) ?? `#${t.account_id}`}</td>
            <td><span className="inline-block max-w-full truncate rounded border border-gray-300 px-1.5 py-0.5 text-gray-700">{categoryPath(options, t.category_id)}</span></td>
          </tr>)}
        </tbody>
      </table>} />
    </td></tr>}
  </Fragment>
}

function CardLine(line: Line) {
  const { row, open, options, accountName } = line
  return <div className="space-y-1.5 p-3">
    <div className="flex min-w-0 items-center gap-2"><PickBox {...line} /><Opener {...line} /><Merchant {...line} /></div>
    <div className="whitespace-nowrap pl-6 text-sm text-gray-700">
      <span>{transactions(counted(row).length)}</span>
      {totals(counted(row)).map(t => <span key={t.currency}>{' · '}<AmountDisplay amount={t.amount} currency={t.currency} showPlus /></span>)}
    </div>
    <div className="min-w-0 pl-6"><Choice {...line} /></div>
    <div className="min-w-0 pl-6"><Reason row={row} /></div>
    {open && <div className="pt-1 pl-6">
      <Transactions {...line} render={(list, box) => list.map(t => {
        const details = [t.bank_description, accountName(t.account_id) ?? `#${t.account_id}`, categoryPath(options, t.category_id)].filter(Boolean).join(' · ')
        return <div key={t.id} className="mb-1.5 rounded-lg border border-gray-200 bg-surface px-2.5 py-1.5">
          <div className="flex min-w-0 items-center gap-2 text-xs">
            {box(t)}
            <span className="shrink-0 whitespace-nowrap text-gray-500"><DateDisplay value={t.date} /></span>
            <span className="min-w-0 flex-1 truncate font-medium text-gray-900">{t.name}</span>
            <span className="shrink-0 whitespace-nowrap text-right"><AmountDisplay amount={t.amount} currency={t.currency} signed /></span>
          </div>
          <div className="mt-0.5 truncate pl-6 text-[11px] text-gray-500" title={details}>{details}</div>
        </div>
      })} />
    </div>}
  </div>
}

function PickBox({ row, draft, busy, onChange }: Line) {
  if (!row.target) return null
  return <input type="checkbox" className="shrink-0" aria-label={`Select ${row.group.merchant}`} checked={row.selected.length > 0} disabled={busy}
    onChange={e => onChange(pick(draft, row.transactions, e.target.checked))} />
}

function Opener({ row, open, toggle }: Line) {
  return <button type="button" onClick={toggle} aria-expanded={open} aria-label={`${open ? 'Hide' : 'Show'} transactions for ${row.group.merchant}`}
    className="inline-flex h-5 w-4 shrink-0 items-center justify-center text-gray-500 hover:text-gray-800">{open ? '▾' : '▸'}</button>
}

function Merchant({ row, toggle }: Line) {
  return <button type="button" onClick={toggle} title={row.group.merchant}
    className="block min-w-0 max-w-full truncate whitespace-nowrap text-left font-semibold text-gray-900 hover:underline">{row.group.merchant}</button>
}

// Transactions lists a row's entries, the first ten until asked for all.
function Transactions({ row, draft, busy, onChange, render }: Line & {
  render: (list: OrganizeTransaction[], box: (t: OrganizeTransaction) => React.ReactNode) => React.ReactNode
}) {
  const [all, setAll] = useState(false)
  const picked = new Set(row.selected.map(t => t.id))
  return <>
    {render(all ? row.transactions : row.transactions.slice(0, 10), t => <input type="checkbox" className="shrink-0" checked={picked.has(t.id)}
      disabled={busy || !row.target} aria-label={`Select ${t.name} ${t.id}`} onChange={e => onChange(pick(draft, [t], e.target.checked))} />)}
    {row.transactions.length > 10 && !all && <button type="button" onClick={() => setAll(true)}
      className="text-xs font-medium text-indigo-700 hover:underline">Show all {number(row.transactions.length)}</button>}
  </>
}

// Choice is the row's destination: the suggestion, or what the owner picked.
function Choice({ row, options, proposals, draft, busy, onChange, onNew, compact }: Line & { compact?: boolean }) {
  const { group, choice, suggested, target } = row
  const from = group.from_mixed ? 'Mixed categories' : categoryPath(options, group.from_id)
  if (group.mark_only) return <p className="truncate text-sm text-gray-800">Split · marks reviewed only</p>
  const keep = group.from_mixed ? 'Keep current categories' : group.from_id ? 'Keep ' + from : 'Leave uncategorized'
  const label = suggested?.kind === 'keep' ? keep : suggested ? targetPath(suggested, options) : 'Choose a category…'
  const ownSuggestion = group.suggestion?.new && suggested?.kind === 'create' ? suggested.key : ''
  // New categories that other rows create can be used here too.
  const waiting = new Map([...proposals.map(p => [p.key, p.draft] as const),
    ...Object.entries(draft.created).filter(([key]) => Object.values(draft.choices).includes(key))])
  const extras = [
    { value: '', label: (suggested?.kind === 'create' ? 'Create ' : suggested && suggested.kind !== 'keep' ? 'Suggested · ' : '') + label, display: label },
    ...[...waiting].flatMap(([key, d]) => {
      const t = draftTarget(key, d, options)
      const path = t?.kind === 'create' && key !== ownSuggestion ? targetPath(t, options) : ''
      return path ? [{ value: key, label: 'Create ' + path, display: path }] : []
    }),
    ...(suggested?.kind === 'keep' ? [] : [{ value: KEEP, label: keep, display: keep }]),
  ]
  return <div className="min-w-0 space-y-0.5">
    {target && target.kind !== 'keep' && <p className={'truncate text-xs ' + (group.from_mixed ? 'text-amber-800' : 'text-gray-500 line-through')} title={from}>{from}</p>}
    <CategoryPicker label={'Category for ' + group.merchant} disabled={busy} value={choice} placeholder="Choose a category…" extras={extras}
      categories={options.filter(o => group.from_mixed || o.id !== group.from_id)} pathSeparator=" › " showFullPath compact={compact}
      onChange={value => onChange(choose(draft, row, value))} onNew={onNew && (name => onNew(row.key, name))} />
  </div>
}

const sources = { current: 'Current', rule: 'Rule', history: 'History', bank: 'Bank', ai: 'AI' }

// Reason says in one line where the suggestion comes from.
function Reason({ row: { group } }: { row: OrganizeRow }) {
  const confidence = group.confidence ?? 0
  const tone = group.source !== 'ai' ? 'bg-indigo-50 text-indigo-800'
    : confidence >= .9 ? 'bg-emerald-50 text-emerald-800' : confidence >= .7 ? 'bg-amber-50 text-amber-800' : 'bg-gray-200 text-gray-700'
  return <div className="flex min-w-0 flex-col items-start gap-0.5">
    {group.source && <span className={'rounded-full px-2 py-0.5 text-[11px] font-medium ' + tone}>
      {sources[group.source]}{group.source === 'ai' && confidence > 0 && ` ${Math.round(confidence * 100)}%`}</span>}
    {group.conflict && <p className="text-xs font-medium text-amber-800">Different suggestions for this merchant</p>}
    {group.reason && <p className="line-clamp-2 text-xs text-gray-600" title={group.reason}>{group.reason}</p>}
    {group.pending && <p className="text-xs text-gray-600">Not analyzed yet</p>}
  </div>
}

function Dates({ list }: { list: OrganizeTransaction[] }) {
  const dates = list.map(t => t.date).sort()
  const [first, last] = [dates[0], dates[dates.length - 1]]
  return first === last ? <DateDisplay value={first} /> : <><DateDisplay value={first} /> – <DateDisplay value={last} /></>
}

function accountsOf(row: OrganizeRow, name: (id: number) => string | undefined) {
  const ids = [...new Set(row.transactions.map(t => t.account_id))]
  return ids.length > 2 ? `${ids.length} accounts` : ids.map(id => name(id) ?? `#${id}`).join(', ')
}
