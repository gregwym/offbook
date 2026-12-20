import { useState } from 'react'
import { cardStatement, type StatementPreview } from '../api/reconciliation'
import { addDecimal, subDecimal } from '../lib/decimal'
import type { Account } from '../types/account'
import type { ReconciliationCheckpoint } from '../types/reconciliation'
import { AccountBalance } from './AccountBalance'
import { TimeAgo } from './TimeAgo'

export function CardStatement({ account, checkpoints, onSaved }: {
  account: Account
  checkpoints: ReconciliationCheckpoint[]
  onSaved: () => void
}) {
  const last = checkpoints.find(c => c.resolution)
  const imported = checkpoints.find(c => c.source === 'statement' && !c.resolution && (!last || c.as_of.slice(0, 10) > last.as_of.slice(0, 10)))
  const [day, setDay] = useState(imported?.as_of.slice(0, 10) ?? '')
  const [owed, setOwed] = useState(imported ? subDecimal('0', imported.observed_quantity) : '')
  const [preview, setPreview] = useState<StatementPreview>()
  const [excluded, setExcluded] = useState<number[]>([])
  const [confirmed, setConfirmed] = useState(false)
  const [action, setAction] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const amount = (value: string) => <AccountBalance liability balance={value} currency={account.currency} />
  const match = preview?.difference === '0'

  async function submit(ids: number[], save = false) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const result = await cardStatement(account.id, {
        day, balance: subDecimal('0', owed), excluded: ids,
        ...(save ? { confirmed, action: match ? 'match' : action, version: preview?.version } : {}),
      })
      if (save) {
        setPreview(undefined)
        setDay('')
        setOwed('')
        onSaved()
      } else {
        setPreview(result)
        setExcluded(ids)
      }
    } catch {
      setPreview(undefined)
      setError('Check the date and balance. This statement may already be saved or the ledger may have changed.')
    } finally {
      setAction('')
      setConfirmed(false)
      setBusy(false)
    }
  }

  return (
    <div className="space-y-3">
      {account.last_observed_balance != null && <p>Bank reported {amount(account.last_observed_balance)} {account.last_observed_at && <TimeAgo when={account.last_observed_at} />}</p>}
      {last?.resolution
        ? <p>Statement confirmed · {last.as_of.slice(0, 10)} · {amount(last.observed_quantity)} · {last.resolution.action === 'opening' ? 'Opening corrected' : last.resolution.action === 'adjustment' ? 'Adjustment recorded' : 'Matched'}</p>
        : <h2 className="font-medium">Statement not verified</h2>}
      <form onSubmit={event => { event.preventDefault(); void submit([]) }}>
        <fieldset disabled={busy} className="space-y-3 rounded-lg border border-gray-200 bg-surface p-4">
          <legend className="px-1 font-semibold">Reconcile a closed statement</legend>
          <p>Use the closing balance on your statement. Leave out payments and charges made after it closed.</p>
          <div className="flex flex-wrap items-end gap-3">
            <label>Closing date<input type="date" required value={day} onChange={e => { setDay(e.target.value); setPreview(undefined) }} className="block rounded border p-2" /></label>
            <label>Amount owed ({account.currency})<input type="text" inputMode="decimal" required pattern="-?[0-9]{1,12}([.][0-9]{1,18})?" value={owed} onChange={e => { setOwed(e.target.value); setPreview(undefined) }} className="block w-40 rounded border p-2" /></label>
            <button className="rounded border border-indigo-600 px-3 py-2 text-indigo-700" type="submit">Preview statement</button>
          </div>
          <p className="text-xs text-gray-600">Enter debt as positive and a credit as negative.</p>
          {error && <p role="alert">{error}</p>}
          {preview && <>
            {preview.closing_day.length > 0 && <div>
              <p>Keep only closing-day entries on this statement checked.</p>
              {preview.closing_day.map(row => <label key={row.id} className="flex items-center gap-2 py-1">
                <input type="checkbox" checked={!excluded.includes(row.id)} onChange={e => void submit(e.target.checked ? excluded.filter(id => id !== row.id) : [...excluded, row.id])} />
                {row.description} {amount(row.amount)}
              </label>)}
            </div>}
            <p>Posted through {day} {amount(preview.ledger)} · Statement {amount(subDecimal('0', owed))}</p>
            {match ? <p>The posted balance matches.</p> : <>
              <p>Difference {amount(preview.difference)} · Today's balance including pending changes from {amount(preview.current)} to {amount(addDecimal(preview.current, preview.difference))}.</p>
              <label className="block"><input type="radio" name="resolution" checked={action === 'opening'} onChange={() => setAction('opening')} /> Correct opening from {amount(preview.opening)} to {amount(addDecimal(preview.opening, preview.difference))}. This changes balances and net worth from the beginning.</label>
              <label className="block"><input type="radio" name="resolution" checked={action === 'adjustment'} onChange={() => setAction('adjustment')} /> Record an adjustment on {day}. Keep the opening and all earlier balances.</label>
            </>}
            <label className="block"><input type="checkbox" checked={confirmed} onChange={e => setConfirmed(e.target.checked)} /> I checked the closing balance and which entries belong to this statement.</label>
            <button type="button" disabled={!confirmed || (!match && !action)} onClick={() => void submit(excluded, true)} className="rounded bg-indigo-700 px-3 py-2 text-white disabled:opacity-40">Confirm statement</button>
          </>}
        </fieldset>
      </form>
    </div>
  )
}
