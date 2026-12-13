import { useState } from 'react'
import { activityEvidence } from '../api/transactions'
import type { ActivityEvidence as Evidence } from '../types/transaction'
import { MatchOptions } from './ImportDecisions'

export function ActivityEvidence({ accountId, unit, changed }: { accountId: number; unit: (id: number) => string; changed: () => void }) {
  const [rows, setRows] = useState<Evidence[]>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function fetchRows(choice?: { id: number; match: number; version: string }) {
    setBusy(true)
    setError('')
    try {
      const result = await activityEvidence(accountId, choice)
      setRows(result.sort((a, b) => Number(!!a.transaction_id) - Number(!!b.transaction_id) || (a.transaction_id ?? 0) - (b.transaction_id ?? 0)))
      if (choice) changed()
    } catch {
      setError('Could not verify these records. Refresh the evidence and check the posting date and amount.')
    } finally {
      setBusy(false)
    }
  }
  return <details className="mb-4 rounded-lg border border-gray-200 bg-white px-4 text-sm"
    onToggle={(e) => { if (e.currentTarget.open) void fetchRows() }}>
    <summary className="cursor-pointer py-3 font-medium">Transaction evidence &amp; possible duplicates</summary>
    {error && <p role="alert" className="pb-2 text-amber-900">{error} <button type="button" className="underline" onClick={() => void fetchRows()}>Refresh</button></p>}
    {busy && <p role="status">Checking entries…</p>}
    {rows?.length === 0 && <p className="pb-3">No imported evidence or overlapping sync entries.</p>}
    <div className="max-h-96 divide-y overflow-auto">
      {rows?.map((e) => <div key={e.id} className="space-y-1 py-3 wrap-anywhere">
        <p className="font-medium">{e.transaction_id ? `Entry #${e.transaction_id}` : e.decision} · {e.source} · {e.posted.slice(0, 10)} · {e.amount} {unit(e.asset_id)}</p>
        {e.decision === 'conflict' && <p className="text-amber-900">Conflicting source details. The original entry has not changed.</p>}
        {e.original.cash && <p>Cash {e.original.cash}</p>}
        <p>{e.original.activity?.toLowerCase() !== e.original.description?.toLowerCase() && e.original.activity} {e.original.description}</p>
        <details className="text-xs text-slate-600">
          <summary className="cursor-pointer">Original details</summary>
          {e.original.raw?.join(' · ') ?? e.original.reference ?? e.original.description}
        </details>
        {['linked', 'review'].includes(e.decision) && <form className="flex flex-wrap gap-2" onSubmit={(event) => {
          event.preventDefault()
          const match = Number(new FormData(event.currentTarget).get('match'))
          if (match && match !== e.transaction_id) void fetchRows({ id: e.id, version: e.version, match })
        }}>
          <select required aria-label={`Match evidence #${e.id}`} name="match" className="max-w-full rounded border p-2" defaultValue={e.transaction_id ?? 0}>
            <MatchOptions candidates={e.candidates} distinct={e.decision === 'review'} />
          </select>
          <button type="submit" disabled={busy} className="rounded border px-3 py-2 text-indigo-800">Confirm choice</button>
        </form>}
      </div>)}
    </div>
  </details>
}
