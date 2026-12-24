import { useState } from 'react'
import { chooseHolding } from '../api/accounts'
import { addDecimal, subDecimal } from '../lib/decimal'
import { useAssetsStore } from '../store/assetsStore'
import type { Account, HoldingSource } from '../types/account'

type Props = { account: Account; refreshAccount: () => void }
const reasons = { duplicate: 'Duplicate, excluded', total: 'Total', included: 'Included in total' }

function total(sources: HoldingSource[]) {
  const current = sources.filter((s) => !s.activity_only)
  if (!current.length) return null
  return current.reduce<string | null>((sum, s) =>
    sum === null || s.quantity === null ? null : addDecimal(sum, s.quantity), '0')
}

export function HoldingSources({ account, refreshAccount, label, sources }: Props & { label: string; sources: HoldingSource[] }) {
  const reported = total(sources)
  const ledger = sources.find((s) => !s.activity_only)?.ledger ?? null
  const diff = reported !== null && ledger !== null && sources[0].target_id !== null ? subDecimal(reported, ledger) : null
  return (
    <details className="wrap-anywhere px-3 pb-2 text-sm sm:px-4">
      <summary className="cursor-pointer py-1 text-indigo-700">
        {label} · {sources.every((s) => s.activity_only) ? 'Historical activity' : 'Plaid details'}
        {diff && diff !== '0' && <span className="text-amber-800"> · Difference to review: {diff}</span>}
      </summary>
      {diff && diff !== '0' && <p>Plaid {reported} · Ledger {ledger}</p>}
      {sources.map((source) => (
        <section key={source.id} className="mt-2 rounded bg-gray-50 p-3">
          <p className="font-medium">{source.symbol}{source.security_name && source.security_name !== source.symbol && ' · ' + source.security_name} · {source.activity_only ? 'Ledger ' + source.activity_units + ' · No current report' : source.quantity ?? 'Quantity unconfirmed'} · {
            source.chosen_asset_id ? 'Chosen by you' : source.target_id ? 'Automatic' : 'Needs a match'
          }</p>
          <p className="text-xs text-gray-600">{source.activity_only ? 'Last activity update' : 'Source #' + source.id + ' · Reported'} {new Date(source.as_of).toLocaleString()}</p>
          <ul className="list-inside list-disc tabular-nums">
            {source.parts.map((part, i) => <li key={i}>{part.quantity ?? 'Unavailable'}{part.reason && ' · ' + reasons[part.reason]}</li>)}
          </ul>
          <Match account={account} source={source} refreshAccount={refreshAccount} />
        </section>
      ))}
    </details>
  )
}

function Match({ account, source, refreshAccount }: Props & { source: HoldingSource }) {
  const { assets, fetch, error } = useAssetsStore()
  const [choice, setChoice] = useState<number | null>(null)
  const [saving, setSaving] = useState(false)
  const [failed, setFailed] = useState(false)
  const current = source.chosen_asset_id ?? 0
  if (choice === null) {
    return (
      <button aria-label={`Change match for ${source.symbol}`} className="py-2 text-indigo-700 underline" onClick={() => { void fetch(); setChoice(current) }}>
        Change match
      </button>
    )
  }
  const target = choice || source.automatic_id
  const asset = assets.find((a) => a.id === target)
  const others = account.holding_sources?.filter((s) => s.id !== source.id && s.target_id === target) ?? []
  const preview = total([...others, source])
  const currentLedger = others.find((s) => !s.activity_only)?.ledger
  const projected = source.activity_only && source.activity_units && currentLedger != null && target !== source.target_id
    ? addDecimal(currentLedger, source.activity_units) : null
  async function save() {
    if (choice === null) return
    setSaving(true)
    try {
      await chooseHolding(account.id, source, choice)
      setChoice(null)
      refreshAccount()
    } catch {
      setFailed(true)
    } finally {
      setSaving(false)
    }
  }
  return (
    <fieldset className="mt-2 space-y-2" disabled={saving}>
      <label>
        Match {source.symbol} to
        <select className="block w-full rounded border p-2" value={choice} onChange={(e) => setChoice(Number(e.target.value))}>
          <option value={0}>Automatic</option>
          {assets.filter((a) => a.kind !== 'fiat' && (!source.activity_only || account.holding_sources?.some((s) => !s.activity_only && s.target_id === a.id && s.quantity != null))).map((a) => (
            <option key={a.id} value={a.id}>{a.symbol} · {a.display_name ?? a.kind} ({a.kind})</option>
          ))}
        </select>
      </label>
      {error ? <p role="alert">Could not load assets.</p> : (
        <p>{target ? `After saving: ${asset?.symbol ?? source.symbol} · ${preview ?? 'Quantity unconfirmed'}` : 'Automatic match unresolved.'} {source.activity_only ? "Past totals and income use this asset's price for the historical units. The current holding is counted once." : 'Only current holdings change.'} Transactions stay as recorded.</p>
      )}
      {projected != null && preview != null && <p>Ledger {projected} · Difference {subDecimal(preview, projected)}</p>}
      {failed && <p role="alert">Could not save. Refresh and review the latest quantities.</p>}
      <button className="rounded bg-indigo-700 px-3 py-2 text-white disabled:opacity-50" disabled={current === choice || (!!target && !asset)} onClick={save}>Save match</button>
      <button className="ml-3 py-2" onClick={() => { setChoice(null); setFailed(false) }}>Cancel</button>
    </fieldset>
  )
}
