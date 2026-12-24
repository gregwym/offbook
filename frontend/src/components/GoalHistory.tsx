// GoalHistory — a goal's contribution history (#682): date, signed amount
// and the goal's total after each entry, newest first. Loads when mounted;
// the card re-mounts it after a contribution so it never shows a stale list.
import { useEffect, useState } from 'react'
import type { GoalContribution } from '../types/savingsGoal'
import { goalHistoryRows } from '../lib/goalHistory'
import { AmountDisplay } from './AmountDisplay'

type Props = {
  goalName: string
  currentAmount: string
  load: () => Promise<GoalContribution[]>
}

type State =
  | { status: 'loading' }
  | { status: 'error'; message: string }
  | { status: 'ready'; items: GoalContribution[] }

export function GoalHistory({ goalName, currentAmount, load }: Props) {
  const [state, setState] = useState<State>({ status: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let cancelled = false
    load().then(
      (items) => { if (!cancelled) setState({ status: 'ready', items }) },
      (e: unknown) => { if (!cancelled) setState({ status: 'error', message: e instanceof Error ? e.message : 'request failed' }) },
    )
    return () => { cancelled = true }
  }, [load, attempt])

  if (state.status === 'loading') {
    return <p className="mt-2 text-xs text-sub" role="status">Loading history…</p>
  }
  if (state.status === 'error') {
    return (
      <div className="note note-warn mt-2 flex items-center justify-between gap-2" role="alert">
        <span>Couldn’t load the history.</span>
        <button
          type="button"
          onClick={() => {
            setState({ status: 'loading' })
            setAttempt((n) => n + 1)
          }}
          className="font-medium underline hover:text-warn"
        >
          Try again
        </button>
      </div>
    )
  }

  const rows = goalHistoryRows(state.items, currentAmount)
  if (rows.length === 0) {
    return <p className="mt-2 text-xs text-sub">No contributions yet.</p>
  }
  return (
    <ol aria-label={`Contribution history for ${goalName}`} className="mt-2 divide-y divide-line border-t border-line text-sm">
      {rows.map((r) =>
        r.kind === 'entry' ? (
          <li key={r.id} className="flex items-baseline justify-between gap-3 py-1.5">
            <span className="min-w-0">
              <span className="block text-body">{r.amount.startsWith('-') ? 'Withdrawal' : 'Contribution'}</span>
              <span className="block text-xs text-sub">{formatDay(r.at)}</span>
            </span>
            <span className="shrink-0 text-right">
              <span className={['block font-medium', r.amount.startsWith('-') ? 'text-loss' : 'text-gain'].join(' ')}>
                {r.amount.startsWith('-') ? '−' : '+'}
                <AmountDisplay amount={r.amount.replace(/^-/, '')} currency="USD" />
              </span>
              <span className="block text-xs text-sub">
                Total <AmountDisplay amount={r.total} currency="USD" />
              </span>
            </span>
          </li>
        ) : (
          <li key="before" className="flex items-baseline justify-between gap-3 py-1.5 text-sub">
            <span className="text-xs">Saved before history was kept</span>
            <span className="shrink-0 text-xs">
              Total <AmountDisplay amount={r.total} currency="USD" />
            </span>
          </li>
        ),
      )}
    </ol>
  )
}

function formatDay(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
}
