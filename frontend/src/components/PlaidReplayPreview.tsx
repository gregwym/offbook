import { useEffect, useState } from 'react'
import { previewPlaidSources } from '../api/plaidSources'
import type { PlaidPreviewLine, PlaidSourcePreview } from '../types/plaidSource'
import { DateDisplay } from './DateDisplay'

const KINDS: Record<string, string> = {
  flow: 'Transaction',
  trade_leg: 'Trade entry',
  opening_balance: 'Opening balance',
  adjustment: 'Adjustment',
}

function Entry({ line }: { line: PlaidPreviewLine }) {
  return (
    <span>
      <DateDisplay value={line.date} /> · {KINDS[line.kind] ?? line.kind} · {line.amount} {line.symbol}
      {line.pending && ' · Pending'}
      {line.description && <> · {line.description}</>}
      {line.merchant && line.merchant !== line.description && <> · {line.merchant}</>}
      {line.posted_date && <> · Authorized <DateDisplay value={line.posted_date} /></>}
    </span>
  )
}

export function PlaidReplayPreview({ accountID, from, to, reasonLabel, onClose }: {
  accountID: number
  from: string
  to: string
  reasonLabel: (reason: string) => string
  onClose: () => void
}) {
  const [state, setState] = useState<{ state: 'loading' | 'error' } | { state: 'ready'; data: PlaidSourcePreview }>({ state: 'loading' })
  useEffect(() => {
    const request = new AbortController()
    void previewPlaidSources(accountID, from, to, request.signal).then(
      (data) => { if (!request.signal.aborted) setState({ state: 'ready', data }) },
      () => { if (!request.signal.aborted) setState({ state: 'error' }) },
    )
    return () => request.abort()
  }, [accountID, from, to])

  return (
    <section aria-labelledby="plaid-replay-title" className="space-y-3 rounded border border-gray-200 p-3">
      <div className="flex items-center justify-between gap-2">
        <h3 id="plaid-replay-title" className="font-medium">Backfill preview</h3>
        <button type="button" onClick={onClose} className="min-h-10 underline" aria-label="Close backfill preview">Close</button>
      </div>
      {state.state === 'loading' && <p role="status">Checking the saved Plaid records…</p>}
      {state.state === 'error' && <p role="alert">Could not preview these records. Close the preview and try again.</p>}
      {state.state === 'ready' && (
        <>
          <p>{state.data.sources === 0
            ? 'No saved Plaid records in this date range.'
            : `${state.data.sources} saved records checked. No changes have been applied.`}</p>
          {state.data.sources > 0 && state.data.changes.length === 0 && <p>No ledger changes proposed.</p>}
          {state.data.changes.length > 0 && (
            <ul aria-label="Proposed ledger changes" className="divide-y divide-gray-200">
              {state.data.changes.map((change, index) => (
                <li key={`${change.source_id ?? 'system'}-${index}`} className="break-words py-2">
                  <p className="font-medium">{change.before ? change.after ? 'Change' : 'Remove adjustment' : 'Add entry'}</p>
                  {change.before && <p>Before <Entry line={change.before} /></p>}
                  {change.after && <p>After <Entry line={change.after} /></p>}
                </li>
              ))}
            </ul>
          )}
          {state.data.balances.length > 0 && (
            <div className="overflow-x-auto">
              <table className="w-full text-left">
                <caption className="text-left font-medium">Projected account balances</caption>
                <thead><tr><th>Date</th><th>Asset</th><th>Before</th><th>After</th><th>Difference</th></tr></thead>
                <tbody>
                  {state.data.balances.map((point) => (
                    <tr key={`${point.asset_id}-${point.date}`} className="border-t border-gray-200">
                      <td className="whitespace-nowrap pr-2"><DateDisplay value={point.date} /></td>
                      <td className="pr-2">{point.symbol}</td>
                      <td className="pr-2">{point.before ?? 'Unknown'}</td>
                      <td className="pr-2">{point.after ?? 'Unknown'}</td>
                      <td className="pr-2">{point.difference}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {state.data.balances.some((point) => point.before === undefined || point.after === undefined) &&
                <p className="mt-2 text-gray-600">For dates without a confirmed starting balance, only the ledger difference is shown.</p>}
            </div>
          )}
          {state.data.excluded.length > 0 && (
            <details>
              <summary className="cursor-pointer">{state.data.excluded.length} records could not be replayed</summary>
              <ul className="list-disc space-y-1 pl-5">
                {state.data.excluded.map((row) => <li key={row.source_id}>{reasonLabel(row.reason)}</li>)}
              </ul>
            </details>
          )}
        </>
      )}
    </section>
  )
}
