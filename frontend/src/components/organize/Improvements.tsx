import { useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { useMinWidth } from '../../hooks/useMinWidth'
import { alongside, budgetMoves, improvementTitle, moved } from '../../lib/improvements'
import { number, transactions } from '../../lib/organize'
import type { Improvement, OrganizeOption, OrganizeTransaction } from '../../types/organize'
import { AmountDisplay } from '../AmountDisplay'
import { Entries } from './Entries'

type Shared = {
  options: OrganizeOption[]
  busy: boolean
  accountName: (id: number) => string | undefined
  onRecords: (t: OrganizeTransaction) => void
  // Both return what went wrong, or ''.
  onApply: (v: Improvement) => Promise<string>
  onDismiss: (v: Improvement) => Promise<string>
}

// Improvements lists changes to the categories, tags and rules. Each is one
// line, applied or dismissed as a whole; opening it shows its transactions.
export function Improvements({ list, ...shared }: Shared & { list: Improvement[] }) {
  return <section aria-label="Suggestions" className="card card-pad space-y-2">
    <h3 className="text-base font-semibold text-ink">{list.length} {list.length === 1 ? 'suggestion' : 'suggestions'}</h3>
    <div className="divide-y divide-line">
      {list.map(v => <Line key={v.key} v={v} {...shared} />)}
    </div>
  </section>
}

const opener = 'icon-btn -mx-1.5 -my-1 shrink-0 pointer-coarse:-my-2.5'

function Line({ v, options, busy, accountName, onRecords, onApply, onDismiss }: Shared & { v: Improvement }) {
  const [open, setOpen] = useState(false)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const wide = useMinWidth(1200)
  const title = improvementTitle(v)
  const facts = v.transactions.length > 0
  const blocked = busy || saving

  async function answer(save: typeof onApply) {
    setSaving(true)
    setError('')
    setError(await save(v))
    setSaving(false)
  }

  return <article aria-label={title} className="py-2">
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
      <div className="flex min-w-0 grow basis-72 items-start gap-1.5">
        {facts ? <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} aria-label={`${open ? 'Hide' : 'Show'} transactions for ${title}`}
          className={opener}><ChevronRight size={16} className={open ? 'rotate-90' : ''} /></button>
          : <span aria-hidden="true" className={opener + ' invisible'} />}
        <div className="min-w-0">
          <p className="break-words font-medium text-ink">{title}</p>
          <p className="break-words text-xs text-sub"><Why v={v} /></p>
          {error && <p role="alert" className="text-xs text-loss">{error}</p>}
        </div>
      </div>
      <div className="ml-auto flex shrink-0 items-center gap-1.5">
        <button type="button" disabled={blocked} onClick={() => void answer(onDismiss)} className="btn btn-sm">Dismiss</button>
        <button type="button" disabled={blocked} onClick={() => void answer(onApply)} className="btn btn-sm btn-primary">Apply</button>
      </div>
    </div>
    {open && <div className="inset mt-2 space-y-2">
      {(v.impact?.length ?? 0) > 1 && <ul className="space-y-0.5 text-xs text-sub">
        {v.impact!.map(i => <li key={i.from}>{i.from} → {i.to} · {transactions(i.count)}
          {i.totals.map(t => <span key={t.currency}> · <AmountDisplay amount={t.amount} currency={t.currency} /></span>)}</li>)}
      </ul>}
      <Scope v={v} />
      <Entries list={v.transactions} options={options} accountName={accountName} onRecords={onRecords} wide={wide} />
    </div>}
  </article>
}

// Why is the reason, how many transactions change, and what that does to the
// spending report and the budgets.
function Why({ v }: { v: Improvement }) {
  const totals = moved(v)
  const from = v.impact ?? []
  const budgets = budgetMoves(v)
  const parts = [
    v.reason,
    !v.count && v.kind === 'rule' ? 'New transactions only' : transactions(v.count),
    totals.length > 0 && <>Moves {totals.map((t, i) => <span key={t.currency}>{i > 0 && ', '}<AmountDisplay amount={t.amount} currency={t.currency} /></span>)} in
      reports{from.length > 1 ? ` from ${from.length} categories` : from[0].from === v.subject ? '' : ` from ${from[0].from}`}</>,
    ...budgets,
    !totals.length && !budgets.length && !v.budgets && !v.others && 'Reports and budgets stay the same',
    alongside(v),
  ].filter(Boolean)
  // The dot stays with the words before it when a line breaks.
  return <>{parts.map((part, i) => <span key={i}>{part}{i < parts.length - 1 && '\u00a0· '}</span>)}</>
}

// Scope tells what changes from what only explains the suggestion.
function Scope({ v }: { v: Improvement }) {
  const { count, transactions: list, kind } = v
  const text = kind === 'rule' && list.length > count
    ? (count ? `The first ${number(count)} would change. ` : '') + 'You filed the rest yourself; those stay as they are.'
    : ''
  return text ? <p className="text-xs text-sub">{text}</p> : null
}
