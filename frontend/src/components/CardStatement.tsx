import { useState } from 'react'
import { cardStatement, type StatementPreview } from '../api/reconciliation'
import { addDecimal, subDecimal } from '../lib/decimal'
import type { Account } from '../types/account'
import type { ReconciliationCheckpoint } from '../types/reconciliation'
import { AccountBalance } from './AccountBalance'
import { DateDisplay } from './DateDisplay'
import { Field } from './Field'
import { Stat, Stats } from './Stats'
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
        ...(save ? { action: match ? 'match' : action, version: preview?.version } : {}),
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
      setBusy(false)
    }
  }

  return (
    <section className="card card-pad space-y-4" aria-labelledby="statement-title">
      <div>
        <h2 id="statement-title" className="card-title">Reconcile a closed statement</h2>
        {account.last_observed_balance != null && (
          <p className="mt-1 text-[0.8125rem] text-sub">Bank reported {amount(account.last_observed_balance)} {account.last_observed_at && <TimeAgo when={account.last_observed_at} />}</p>
        )}
        <p className="mt-1 text-[0.8125rem] text-sub">
          {last?.resolution
            ? <>Statement confirmed · <DateDisplay value={last.as_of} /> · {amount(last.observed_quantity)} · {last.resolution.action === 'opening' ? 'Opening corrected' : last.resolution.action === 'adjustment' ? 'Adjustment recorded' : 'Matched'}</>
            : 'Statement not verified'}
        </p>
      </div>
      <form onSubmit={event => { event.preventDefault(); void submit([]) }}>
        <fieldset disabled={busy} className="space-y-4">
          <p>Use the closing balance on your statement. Leave out payments and charges made after it closed.</p>
          <div className="grid items-end gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]">
            <Field label="Closing date"><input type="date" required value={day} onChange={e => { setDay(e.target.value); setPreview(undefined) }} className="input w-full" /></Field>
            <Field label={`Amount owed (${account.currency})`}><input type="text" inputMode="decimal" required pattern="-?[0-9]{1,12}([.][0-9]{1,18})?" value={owed} onChange={e => { setOwed(e.target.value); setPreview(undefined) }} className="input w-full" /></Field>
            <button className="btn btn-tint" type="submit">Preview statement</button>
          </div>
          <p className="text-xs text-sub">Enter debt as positive and a credit as negative.</p>
          {error && <p role="alert" className="note note-error">{error}</p>}
          {preview && (
            <div className="inset space-y-4">
              {preview.closing_day.length > 0 && (
                <div>
                  <p>Keep only closing-day entries on this statement checked.</p>
                  {preview.closing_day.map(row => (
                    <label key={row.id} className="flex min-h-10 items-center gap-2.5">
                      <input type="checkbox" checked={!excluded.includes(row.id)} onChange={e => void submit(e.target.checked ? excluded.filter(id => id !== row.id) : [...excluded, row.id])} />
                      <span className="min-w-0 flex-1 wrap-anywhere">{row.description}</span> {amount(row.amount)}
                    </label>
                  ))}
                </div>
              )}
              <Stats label="Statement check">
                <Stat label={`Posted through ${day}`}>{amount(preview.ledger)}</Stat>
                <Stat label="Statement">{amount(subDecimal('0', owed))}</Stat>
                {!match && <Stat label="Difference"><span className="text-warn">{amount(preview.difference)}</span></Stat>}
              </Stats>
              {match ? <p className="font-medium text-gain">The posted balance matches.</p> : (
                <div className="space-y-2">
                  <p className="text-[0.8125rem]">Today's balance including pending changes from {amount(preview.current)} to {amount(addDecimal(preview.current, preview.difference))}.</p>
                  <label className="flex items-start gap-2.5"><input type="radio" className="mt-1" name="resolution" checked={action === 'opening'} onChange={() => setAction('opening')} /> <span>Correct opening from {amount(preview.opening)} to {amount(addDecimal(preview.opening, preview.difference))}. This changes balances and net worth from the beginning.</span></label>
                  <label className="flex items-start gap-2.5"><input type="radio" className="mt-1" name="resolution" checked={action === 'adjustment'} onChange={() => setAction('adjustment')} /> <span>Record an adjustment on {day}. Keep the opening and all earlier balances.</span></label>
                </div>
              )}
              <button type="button" disabled={!match && !action} onClick={() => void submit(excluded, true)} className="btn btn-primary">Confirm statement</button>
            </div>
          )}
        </fieldset>
      </form>
    </section>
  )
}
