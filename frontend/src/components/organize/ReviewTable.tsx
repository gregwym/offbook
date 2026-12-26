import { Fragment, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { useMinWidth } from '../../hooks/useMinWidth'
import {
  categoryPath, choose, draftTarget, KEEP, number, pick, targetPath, totals, transactions,
  type OrganizeDraft, type OrganizeRow, type Proposal,
} from '../../lib/organize'
import type { OrganizeOption, OrganizeTransaction } from '../../types/organize'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryPicker } from '../CategoryPicker'
import { DateDisplay } from '../DateDisplay'
import { BankLine, Entries } from './Entries'

type Shared = {
  options: OrganizeOption[]
  proposals: Proposal[]
  draft: OrganizeDraft
  busy: boolean
  accountName: (id: number) => string | undefined
  onChange: (draft: OrganizeDraft) => void
  onRecords: (t: OrganizeTransaction) => void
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
  const link = 'text-accent hover:underline'
  return <>
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm text-sub">
      <span><b className="text-ink">{number(rows.length)}</b> {rows.length === 1 ? 'merchant' : 'merchants'} · <b className="text-ink">{number(count)}</b> {count === 1 ? 'transaction' : 'transactions'} to review</span>
      <span className="ml-auto flex items-center gap-3 text-xs">
        <button type="button" disabled={busy} className={link}
          onClick={() => pickRows(usable.filter(r => !r.group.conflict && (r.group.confidence ?? 0) >= .9), true)}>Select ≥ 90%</button>
        <span aria-hidden="true" className="text-soft">·</span>
        <button type="button" disabled={busy} className={link} onClick={() => pickRows(usable, true)}>Select all</button>
      </span>
    </div>
    <section aria-label="Category changes by merchant" className="space-y-2">
      {/* Nothing here clips, so a list opened from the last row stays whole. */}
      {wide ? <div className="border-b border-line">
        <table className="w-full table-fixed text-left text-sm [overflow-wrap:normal]">
          <caption className="sr-only">Category changes by merchant</caption>
          <colgroup>{['w-9', '', 'w-14', 'w-32', 'w-36', 'w-64', 'w-52'].map((w, i) => <col key={i} className={w} />)}</colgroup>
          <thead className="table-head">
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
          <tbody className="divide-y divide-line">
            {rows.map(row => <TableLine key={row.key} {...line(row)} />)}
          </tbody>
        </table>
      </div> : <div className="divide-y divide-line rounded-xl border border-line">
        {rows.map(row => <CardLine key={row.key} {...line(row)} />)}
      </div>}
    </section>
  </>
}

type Line = Shared & { row: OrganizeRow, open: boolean, toggle: () => void }

const counted = (row: OrganizeRow) => row.selected.length ? row.selected : row.transactions

function TableLine(line: Line) {
  const { row, open, accountName } = line
  const accounts = accountsOf(row, accountName)
  return <Fragment>
    <tr className="*:min-w-0 *:px-3 *:py-2 *:align-middle">
      <td className="px-2!"><PickBox {...line} /></td>
      <td>
        <div className="flex min-w-0 items-center gap-1.5">
          <Opener {...line} />
          <div className="min-w-0 flex-1">
            <Merchant {...line} />
            <div className="whitespace-nowrap text-xs text-sub"><Dates list={row.transactions} /></div>
            <OnlyBankLine {...line} />
          </div>
        </div>
      </td>
      <td className="whitespace-nowrap px-2! text-right tabular-nums text-body">{number(counted(row).length)}</td>
      <td className="text-right">
        <div className="flex flex-col items-end gap-0.5 tabular-nums">
          {totals(counted(row)).map(t => <AmountDisplay key={t.currency} amount={t.amount} currency={t.currency} showPlus />)}
        </div>
      </td>
      <td className="text-sub wrap-anywhere">{accounts}</td>
      <td><Choice {...line} compact /></td>
      <td><Reason row={row} /></td>
    </tr>
    {open && <tr className="bg-muted/60"><td colSpan={7} className="px-4 py-2">
      <Transactions {...line} wide />
    </td></tr>}
  </Fragment>
}

function CardLine(line: Line) {
  const { row, open } = line
  return <div className="space-y-1.5 p-3">
    <div className="flex min-w-0 items-center gap-2"><PickBox {...line} /><Opener {...line} /><Merchant {...line} /></div>
    <div className="min-w-0 pl-6"><OnlyBankLine {...line} /></div>
    <div className="whitespace-nowrap pl-6 text-sm text-body">
      <span>{transactions(counted(row).length)}</span>
      {totals(counted(row)).map(t => <span key={t.currency}>{' · '}<AmountDisplay amount={t.amount} currency={t.currency} showPlus /></span>)}
    </div>
    <div className="min-w-0 pl-6"><Choice {...line} /></div>
    <div className="min-w-0 pl-6"><Reason row={row} /></div>
    {open && <div className="pt-1 pl-6">
      <Transactions {...line} />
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
    className="icon-btn -mx-1.5 shrink-0"><ChevronRight size={16} className={open ? 'rotate-90' : ''} /></button>
}

function Merchant({ row, toggle }: Line) {
  return <button type="button" onClick={toggle}
    className="block min-w-0 max-w-full text-left font-semibold text-ink wrap-anywhere hover:underline">{row.group.merchant}</button>
}

// OnlyBankLine saves opening a line that holds one transaction.
function OnlyBankLine({ row, open }: Line) {
  const [t, more] = row.transactions
  return more || open ? null : <BankLine t={t} name={row.group.merchant} />
}

function Transactions({ row, draft, busy, options, accountName, onChange, onRecords, wide = false }: Line & { wide?: boolean }) {
  const picked = new Set(row.selected.map(t => t.id))
  return <Entries list={row.transactions} options={options} accountName={accountName} onRecords={onRecords} wide={wide}
    box={t => <input type="checkbox" className="shrink-0" checked={picked.has(t.id)}
      disabled={busy || !row.target} aria-label={`Select ${t.name} ${t.id}`} onChange={e => onChange(pick(draft, [t], e.target.checked))} />} />
}

// Choice is the row's destination: the suggestion, or what the owner picked.
function Choice({ row, options, proposals, draft, busy, onChange, onNew, compact }: Line & { compact?: boolean }) {
  const { group, choice, suggested, target } = row
  const from = group.from_mixed ? 'Mixed categories' : categoryPath(options, group.from_id)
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
    {target && target.kind !== 'keep' && <p className={'text-xs wrap-anywhere ' + (group.from_mixed ? 'text-warn' : 'text-sub line-through')}>{from}</p>}
    <CategoryPicker label={'Category for ' + group.merchant} disabled={busy} value={choice} placeholder="Choose a category…" extras={extras}
      categories={options.filter(o => group.from_mixed || o.id !== group.from_id)} pathSeparator=" › " showFullPath compact={compact}
      onChange={value => onChange(choose(draft, row, value))} onNew={onNew && (name => onNew(row.key, name))} />
  </div>
}

const sources = { current: 'Current', rule: 'Rule', history: 'History', bank: 'Bank', ai: 'AI' }

// Reason says in one line where the suggestion comes from.
function Reason({ row: { group } }: { row: OrganizeRow }) {
  const confidence = group.confidence ?? 0
  const tone = group.source !== 'ai' ? 'badge-accent'
    : confidence >= .9 ? 'badge-gain' : confidence >= .7 ? 'badge-warn' : 'text-body'
  return <div className="flex min-w-0 flex-col items-start gap-0.5">
    {group.source && <span className={'badge ' + tone}>
      {sources[group.source]}{group.source === 'ai' && confidence > 0 && ` ${Math.round(confidence * 100)}%`}</span>}
    {group.conflict && <p className="text-xs font-medium text-warn">Different suggestions for this merchant</p>}
    {group.reason && <p className="text-xs text-sub wrap-anywhere">{group.reason}</p>}
    {group.pending && <p className="text-xs text-sub">Not analyzed yet</p>}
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
