import { useEffect, useState } from 'react'
import { activityEvidence } from '../api/transactions'
import type { ActivityEvidence as Evidence } from '../types/transaction'
import { sourceLabel } from '../lib/balanceSource'
import { exactDigits } from '../lib/money'
import { AmountDisplay } from './AmountDisplay'
import { Disclosure } from './Disclosure'
import { MatchOptions } from './ImportDecisions'

const waitingFirst = (rows: Evidence[]) =>
  rows.sort((a, b) => Number(!!a.transaction_id) - Number(!!b.transaction_id) || (a.transaction_id ?? 0) - (b.transaction_id ?? 0))

type Props = { accountId: number; imports: number; unit: (id: number) => string; changed: () => void }

export function ActivityEvidence({ accountId, imports, unit, changed }: Props) {
  const [rows, setRows] = useState<Evidence[]>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function fetchRows(choice?: { id: number; match: number; version: string }) {
    setBusy(true)
    setError('')
    try {
      setRows(waitingFirst(await activityEvidence(accountId, choice)))
      if (choice) changed()
    } catch {
      setError('Could not verify these records. Refresh the evidence and check the posting date and amount.')
    } finally {
      setBusy(false)
    }
  }
  // The closed card says how many entries wait for a choice.
  useEffect(() => {
    let current = true
    activityEvidence(accountId).then((result) => { if (current) setRows(waitingFirst(result)) }, () => {})
    return () => { current = false }
  }, [accountId, imports])
  const waiting = rows?.filter((e) => e.outcome === 'pending_review' && e.reason === 'possible_overlap').length
  const title = <span className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
    <span>Transaction evidence &amp; possible duplicates</span>
    {!!waiting && <span className="badge badge-warn">{waiting} to check</span>}
  </span>
  return (
    <Disclosure title={title} onOpen={() => { if (!rows) void fetchRows() }}>
      {error && <p role="alert" className="note note-error mx-3.5 mb-3.5 md:mx-5">{error} <button type="button" className="underline" onClick={() => void fetchRows()}>Refresh</button></p>}
      {busy && <p role="status" className="px-3.5 pb-3.5 text-sub md:px-5">Checking entries…</p>}
      {rows?.length === 0 && <p className="px-3.5 pb-3.5 text-sub md:px-5">No imported evidence or overlapping sync entries.</p>}
      <div className="max-h-96 overflow-auto">
        {rows?.map((e) => (
          <div key={e.id} className="space-y-1.5 border-t border-line px-3.5 py-3 wrap-anywhere md:px-5">
            <div className="flex items-start justify-between gap-3">
              <p className="font-medium text-ink">{e.original.activity?.toLowerCase() !== e.original.description?.toLowerCase() && e.original.activity} {e.original.description}</p>
              <p className="shrink-0 font-medium text-ink"><AmountDisplay amount={e.amount} currency={unit(e.asset_id)} fractionDigits={exactDigits(e.amount ?? '', unit(e.asset_id))} /></p>
            </div>
            <p className="text-xs text-sub">{e.transaction_id ? `Entry #${e.transaction_id}` : 'Not booked'} · {sourceLabel(e.source)} · {e.booked_date}</p>
            {e.reason === 'conflict' && <p className="text-xs text-warn">Conflicting source details.</p>}
            {e.original.cash && <p className="text-xs text-sub">Cash {e.original.cash}</p>}
            <details className="text-xs text-sub">
              <summary className="cursor-pointer">Original details</summary>
              {e.original.raw?.join(' · ') ?? e.original.reference ?? e.original.description}
            </details>
            {(e.outcome === 'linked' || e.reason === 'possible_overlap') && (
              <form className="flex flex-wrap gap-2 pt-1" onSubmit={(event) => {
                event.preventDefault()
                const match = Number(new FormData(event.currentTarget).get('match'))
                if (match && match !== e.transaction_id) void fetchRows({ id: e.id, version: e.version, match })
              }}>
                <select required aria-label={`Match evidence #${e.id}`} name="match" className="input input-sm min-w-0 flex-1" defaultValue={e.transaction_id ?? 0}>
                  <MatchOptions candidates={e.candidates} cash={e.original.cash} distinct={e.outcome !== 'linked'} />
                </select>
                <button type="submit" disabled={busy} className="btn btn-sm">Confirm choice</button>
              </form>
            )}
          </div>
        ))}
      </div>
    </Disclosure>
  )
}
