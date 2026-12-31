import { useState } from 'react'
import { chooseHolding } from '../api/accounts'
import { addDecimal, isZero } from '../lib/decimal'
import { useAssetsStore } from '../store/assetsStore'
import type { Account, HoldingSource } from '../types/account'
import { DateDisplay } from './DateDisplay'
import { DetailLine } from './DetailLine'
import { ModalShell } from './ModalShell'
import { RowLink } from './RowLink'

type Props = { account: Account; refreshAccount: () => void }
const reasons = { duplicate: 'Duplicate, excluded', total: 'Total', included: 'Included in total' }

function total(sources: HoldingSource[]) {
  const current = sources.filter((s) => !s.activity_only)
  if (!current.length) return null
  return current.reduce<string | null>((sum, s) =>
    sum === null || s.quantity === null ? null : addDecimal(sum, s.quantity), '0')
}

// ReportedHoldings lists what the bank says is held, next to the ledger, and
// lets the owner say which asset each report is. With `assetId` it is about
// that asset only.
export function ReportedHoldings({ account, assetId, refreshAccount }: Props & { assetId?: number }) {
  const [open, setOpen] = useState<{ target: number | null } | null>(null)
  const sources = (account.holding_sources ?? []).filter((s) => assetId === undefined || s.target_id === assetId)
  if (sources.length === 0) return null
  const groups = Array.from(new Set(sources.map((s) => s.target_id)), (target) => {
    const members = sources.filter((s) => s.target_id === target)
    const label = target === null
      ? 'Unconfirmed'
      : account.positions?.find((p) => p.asset_id === target)?.symbol ?? members.map((s) => s.symbol).join(' + ')
    const reported = total(members)
    const ledger = members.find((s) => !s.activity_only)?.ledger ?? null
    const targetDifference = members.find((s) => s.target_difference !== undefined)?.target_difference ?? null
    const difference = target !== null ? targetDifference : null
    const targetVesting = members.find((s) => s.target_vesting)?.target_vesting
    return { target, label, members, reported, ledger, difference, targetVesting }
  })
  const shown = open && groups.find((g) => g.target === open.target)
  return (
    <section aria-label="Reported holdings" className="card">
      <h2 className="card-title px-3.5 py-3.5 md:px-5">Reported holdings</h2>
      <ul>
        {groups.map((g) => (
          <li key={g.target ?? 'unconfirmed'} className="relative flex items-center gap-3 border-t border-line px-3.5 py-3 hover:bg-canvas md:px-5">
            <div className="min-w-0 flex-1">
              <div className="font-semibold text-ink wrap-anywhere">{g.label}</div>
              <div className="text-xs text-sub">
                {g.members.every((s) => s.activity_only)
                  ? 'Historical activity'
                  : <>Plaid · <DateDisplay value={g.members.reduce((last, s) => s.as_of > last ? s.as_of : last, '')} /></>}
              </div>
              {g.difference !== null && !isZero(g.difference) && <span className="badge badge-warn mt-1 whitespace-normal">Difference to review: {g.difference}</span>}
            </div>
            {g.reported !== null && <span className="text-right text-body wrap-anywhere">{g.reported} units</span>}
            <RowLink wide onOpen={() => setOpen({ target: g.target })} label={`Reported ${g.label}`} />
          </li>
        ))}
      </ul>
      {shown && (
        <ModalShell title={shown.label} sub="Reported holding" dismissable onClose={() => setOpen(null)}>
          <div className="sheet-body space-y-4 wrap-anywhere">
            <dl className="divide-y divide-line">
              {shown.reported !== null && <DetailLine label="Plaid">{shown.reported}</DetailLine>}
              {shown.ledger !== null && <DetailLine label="Ledger">{shown.ledger}</DetailLine>}
              {shown.difference !== null && !isZero(shown.difference) && <DetailLine label="Difference"><span className="text-warn">{shown.difference}</span></DetailLine>}
            </dl>
            {shown.targetVesting && <VestingSummary vesting={shown.targetVesting} />}
            {shown.members.map((source) => <Source key={source.id} account={account} source={source} refreshAccount={refreshAccount} hideVesting={!!shown.targetVesting} />)}
          </div>
        </ModalShell>
      )}
    </section>
  )
}

type Vesting = {
  vested_quantity?: string
  unvested_quantity?: string
  unknown_vesting_quantity?: string
  vested_value?: string
  vesting_state?: string
  vesting_reason?: string
  last_vested_quantity?: string
  last_vesting_as_of?: string
}

// VestingSummary names the vested, unvested and unknown parts without
// describing vested units as immediately sellable. An explicit zero is shown;
// missing state is shown as unknown rather than zero.
export function VestingSummary({ vesting, className = '' }: { vesting: Vesting; className?: string }) {
  if (!vesting.vesting_state) return null
  const partial = vesting.vesting_state === 'partial'
  const unknown = vesting.vesting_state === 'unknown'
  const parts: string[] = []
  if (vesting.vested_quantity !== undefined) parts.push(`Vested ${vesting.vested_quantity}`)
  if (!partial && !unknown && vesting.unvested_quantity !== undefined) parts.push(`Unvested ${vesting.unvested_quantity}`)
  if (partial && vesting.unvested_quantity !== undefined) parts.push(`Unvested ${vesting.unvested_quantity}`)
  if (unknown && vesting.unvested_quantity !== undefined) parts.push(`Unvested ${vesting.unvested_quantity}`)
  if (vesting.unknown_vesting_quantity !== undefined && (partial || unknown)) parts.push(`Vesting unknown ${vesting.unknown_vesting_quantity}`)
  const status = partial ? 'Partial' : unknown ? 'Vesting unknown' : ''
  return (
    <div className={`space-y-1 text-xs text-sub ${className}`}>
      <div className="flex flex-wrap items-center gap-1.5">
        {status && <span className="badge badge-warn whitespace-normal">{status}</span>}
        {parts.length > 0 && <span className="wrap-anywhere">{parts.join(' · ')}</span>}
      </div>
      {vesting.vested_value !== undefined && <p className="wrap-anywhere">Reported vested value {vesting.vested_value}</p>}
      {vesting.vesting_reason && <p className="text-warn wrap-anywhere">{vesting.vesting_reason}</p>}
      {vesting.last_vested_quantity !== undefined && vesting.last_vesting_as_of && (
        <p className="wrap-anywhere">Last confirmed vesting: {vesting.last_vested_quantity} on <DateDisplay value={vesting.last_vesting_as_of} /></p>
      )}
    </div>
  )
}

function Source({ account, source, refreshAccount, hideVesting = false }: Props & { source: HoldingSource; hideVesting?: boolean }) {
  return (
    <section className="inset space-y-2">
      <div className="flex items-start justify-between gap-3">
        <h3 className="font-semibold text-ink">
          {source.symbol}
          {source.security_name && source.security_name !== source.symbol && <span className="block text-xs font-normal text-sub">{source.security_name}</span>}
        </h3>
        <span className="badge bg-surface">{source.chosen_asset_id ? 'Chosen by you' : source.target_id ? 'Automatic' : 'Needs a match'}</span>
      </div>
      <p>{source.activity_only ? `Ledger ${source.activity_units} · No current report` : source.quantity ?? 'Quantity unconfirmed'}</p>
      <p className="text-xs text-sub">{source.activity_only ? 'Last activity update' : 'Reported'} {new Date(source.as_of).toLocaleString()}</p>
      {!hideVesting && <VestingSummary vesting={source} />}
      {source.parts.length > 0 && (
        <ul className="list-inside list-disc text-[0.8125rem]">
          {source.parts.map((part, i) => {
            const vesting = hideVesting ? ''
              : part.vested_quantity !== undefined
                ? ` · vested ${part.vested_quantity}`
                : part.vesting_state === 'unknown' ? ' · vesting unknown' : ''
            return <li key={i} className="wrap-anywhere">{part.quantity ?? 'Unavailable'}{part.reason && ' · ' + reasons[part.reason]}{vesting}{!hideVesting && part.vesting_reason && ` · ${part.vesting_reason}`}</li>
          })}
        </ul>
      )}
      <Match account={account} source={source} refreshAccount={refreshAccount} />
    </section>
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
      <button type="button" aria-label={`Change match for ${source.symbol}`} className="btn btn-sm" onClick={() => { void fetch(); setChoice(current) }}>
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
  const previewDifference = target ? source.match_differences?.[String(target)] ?? null : null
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
    <fieldset className="space-y-3 border-t border-line pt-3" disabled={saving}>
      <label className="field-label">
        Match {source.symbol} to
        <select className="input mt-1.5 block w-full" value={choice} onChange={(e) => setChoice(Number(e.target.value))}>
          <option value={0}>Automatic</option>
          {assets.filter((a) => a.kind !== 'fiat' && (!source.activity_only || account.holding_sources?.some((s) => !s.activity_only && s.target_id === a.id && s.quantity != null))).map((a) => (
            <option key={a.id} value={a.id}>{a.symbol} · {a.display_name ?? a.kind} ({a.kind})</option>
          ))}
        </select>
      </label>
      {error ? <p role="alert" className="text-loss">Could not load assets.</p> : (
        <p className="text-[0.8125rem]">{target ? `After saving: ${asset?.symbol ?? source.symbol} · ${preview ?? 'Quantity unconfirmed'}` : 'Automatic match unresolved.'} {source.activity_only ? "Past totals and income use this asset's price for the historical units. The current holding is counted once." : 'Only current holdings change.'} Transactions stay as recorded.</p>
      )}
      {projected != null && preview != null && (
        <p className="text-[0.8125rem]">Ledger {projected}{previewDifference != null ? ` · Difference ${previewDifference}` : ''}</p>
      )}
      {failed && <p role="alert" className="text-loss">Could not save. Refresh and review the latest quantities.</p>}
      <div className="flex gap-2">
        <button type="button" className="btn btn-sm btn-primary" disabled={current === choice || (!!target && !asset)} onClick={() => void save()}>Save match</button>
        <button type="button" className="btn btn-sm" onClick={() => { setChoice(null); setFailed(false) }}>Cancel</button>
      </div>
    </fieldset>
  )
}
