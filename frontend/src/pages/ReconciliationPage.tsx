import { useCallback, useEffect, useState } from 'react'
import { AlertTriangle, CheckCircle2 } from 'lucide-react'
import { acknowledgeAdjustment, confirmDifference, getReconciliation } from '../api/reconciliation'
import { CardStatement } from '../components/CardStatement'
import { AmountDisplay } from '../components/AmountDisplay'
import { subDecimal } from '../lib/decimal'
import { ActivityEvidence } from '../components/ActivityEvidence'
import { ImportTransactionsModal } from '../components/ImportTransactionsModal'
import { reportedSubject, sourceLabel } from '../lib/balanceSource'
import { TimeAgo } from '../components/TimeAgo'
import { useMinWidth } from '../hooks/useMinWidth'
import type { ReconciliationCheckpoint, ReconciliationReport } from '../types/reconciliation'

import type { Account } from '../types/account'
import { useAssetsStore } from '../store/assetsStore'
import { Link } from 'react-router-dom'

export function ReconciliationPage({ account, refreshAccount }: { account: Account; refreshAccount: () => void }) {
  const accountId = account.id
  const { assets, loaded, fetch } = useAssetsStore()
  useEffect(() => { if (!loaded) void fetch() }, [fetch, loaded])
  const symbol = (id: number) => id === account.primary_quote_asset_id ? account.currency
    : account.positions?.find((p) => p.asset_id === id)?.symbol ?? assets.find((a) => a.id === id)?.symbol ?? `Asset #${id}`
  const [importing, setImporting] = useState(false)
  const [preview, setPreview] = useState<number | null>(null)
  const [posting, setPosting] = useState(false)
  const [notice, setNotice] = useState('')
  const [report, setReport] = useState<ReconciliationReport | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [acknowledging, setAcknowledging] = useState<number | null>(null)
  const [note, setNote] = useState('')
  const wide = useMinWidth(768)

  // setState only fires inside the then/catch/finally callbacks — the effect
  // body itself stays sync-pure, satisfying react-hooks/set-state-in-effect
  // (see SettingsPage's `refresh` for the same pattern).
  const load = useCallback(() => {
    return getReconciliation(accountId)
      .then((rep) => {
        setReport(rep)
        setError(null)
      })
      .catch((err: unknown) => {
        setError(err instanceof Error ? err.message : 'Failed to load reconciliation data.')
      })
      .finally(() => setLoading(false))
  }, [accountId])

  useEffect(() => {
    void load()
  }, [load])

  const submitAcknowledge = async (txnId: number) => {
    try {
      await acknowledgeAdjustment(txnId, note.trim() || undefined)
      setAcknowledging(null)
      setNote('')
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to acknowledge adjustment.')
    }
  }

  const confirm = async (cp: ReconciliationCheckpoint) => {
    if (posting) return
    setPosting(true)
    setNotice('')
    try {
      await confirmDifference(accountId, cp)
      setNotice('Adjustment recorded. The ledger has been updated.')
    } catch {
      setNotice('Could not confirm this difference. Check the updated report before trying again.')
    } finally {
      setPreview(null)
      setReport(null)
      await load()
      refreshAccount()
      setPosting(false)
    }
  }
  const unverified = report?.statement_status === 'unverified'
  const differences = report?.checkpoints.filter((cp) => cp.latest && !cp.cutoff_uncertain && cp.difference && cp.difference !== '0') ?? []

  const refresh = () => {
    setPreview(null)
    void load()
    refreshAccount()
  }
  const ackProps = (cp: ReconciliationCheckpoint) => ({
    cp,
    unit: symbol(cp.asset_id),
    unverified,
    acknowledging: cp.transaction_id != null && acknowledging === cp.transaction_id,
    note,
    onNoteChange: setNote,
    onStartAcknowledge: () => {
      setAcknowledging(cp.transaction_id ?? null)
      setNote('')
    },
    onCancelAcknowledge: () => setAcknowledging(null),
    onSubmitAcknowledge: () => cp.transaction_id && void submitAcknowledge(cp.transaction_id),
  })

  return (
    <div>
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <h2 className="font-semibold">Ledger and reports</h2>
        <button type="button" className="rounded-md border bg-surface px-3 py-2 text-sm text-indigo-800" onClick={() => setImporting(true)}>Import statement</button>
      </div>
      {importing && <ImportTransactionsModal initialAccountID={accountId} accounts={[account]} onClose={() => setImporting(false)} onImported={refresh} onUndone={refresh} />}
      {report?.totals?.map((total) => {
        const reports = report.checkpoints.filter((p) => p.asset_id === total.asset_id)
        const latest = reports.find((p) => !p.resolution && p.report_kind !== 'closing')
        const statement = reports.find((p) => p.resolution || p.report_kind === 'closing')
        return <section key={total.asset_id} className="mb-3 grid gap-2 rounded-lg border border-gray-200 bg-surface p-4 text-sm tabular-nums sm:grid-cols-2">
          <div>
            <p className="font-medium">Posted ledger · {symbol(total.asset_id)}</p>
            <p className="text-lg">{total.posted}</p>
            <p>Pending {total.pending}</p>
            {report.ledger_as_of && <p className="text-xs text-gray-500">Checked {new Date(report.ledger_as_of).toLocaleString()}</p>}
          </div>
          <div className="space-y-1">
            <p className="font-medium">Latest report</p>
            {latest ? <><p>{sourceLabel(latest.source)} · {latest.observed_quantity} · {new Date(latest.as_of).toLocaleString()}</p>
              <p>Ledger then {latest.ledger} · Gap {latest.difference}</p></> : <p>No current report</p>}
            {statement && <p>Statement · {statement.as_of.slice(0, 10)} · {statement.observed_quantity} · Ledger {statement.ledger} · {statement.cutoff_uncertain ? 'Check closing-day entries' : `Gap ${statement.difference}`}</p>}
            {statement?.ledger && !statement.cutoff_uncertain && <p>Posted after close {subDecimal(total.posted, statement.ledger)}</p>}
          </div>
        </section>
      })}
      <ActivityEvidence key={accountId} accountId={accountId} unit={symbol} changed={refresh} />
      {notice && <p role="status" className="mb-2 text-sm">{notice}</p>}
      {!unverified && account.balance_unconfirmed && <p className="mb-3 rounded-md bg-amber-50 p-3 text-sm">
        {account.account_type === 'investment' || account.account_type === 'crypto'
          ? 'Some holdings have no reported quantity. Their ledger values are unverified.'
          : 'Opening balance unconfirmed. This total shows recorded transactions only. Check again after history loads and pending transactions settle.'}
      </p>}
      {unverified && (
        <section className="mb-3 space-y-1 text-sm">
          <CardStatement key={account.id} account={account} checkpoints={report.checkpoints} onSaved={() => {
            setNotice('Statement confirmed.')
            void load()
            refreshAccount()
          }} />
        </section>
      )}
      {report && !unverified && !account.balance_unconfirmed && !differences.length && !report.totals?.some((t) => t.pending !== '0') && !report.checkpoints.some((c) => c.cutoff_uncertain) && report.checkpoints.length > 0 && (
        <p className="mb-3 font-medium text-emerald-800">Reported balances match · {report.checkpoints[0].as_of.slice(0, 10)}</p>
      )}
      {differences.map((cp) => {
        const unit = symbol(cp.asset_id)
        const entries = report?.related?.[cp.asset_id] ?? []
        return (
          <section key={cp.observation_id} className="mb-4 space-y-3 rounded-lg border border-amber-200 bg-surface p-4 text-sm wrap-anywhere">
            <h2 className="font-semibold text-amber-900">{unit} difference · {cp.difference} {unit}</h2>
            <p>{reportedSubject(cp.source)} {cp.observed_quantity} {unit} on {cp.as_of.slice(0, 10)}. Your ledger on that date shows {cp.ledger} {unit}.</p>
            <p>Check for missing, pending or duplicate transactions first.</p>
            {cp.unmatched_transfers && cp.unmatched_transfers.length > 0 && (
              <div>
                <h3 className="font-medium">Transfers with no matching entry on the other side</h3>
                <p className="text-gray-600">These may explain the difference. Nothing is changed.</p>
                <ul className="max-h-72 divide-y overflow-auto">
                  {cp.unmatched_transfers.map((t) => (
                    <li key={t.id}>
                      <Link className="flex items-center justify-between gap-2 py-2 hover:bg-gray-50" to={`/accounts/${accountId}?transaction=${t.id}`}>
                        <span>{t.date} · {t.description || '—'}</span>
                        <span className="whitespace-nowrap font-medium">{t.amount} {unit}</span>
                      </Link>
                    </li>
                  ))}
                </ul>
              </div>
            )}
            <details>
              <summary className="cursor-pointer py-2 font-medium text-indigo-700">Related transactions ({entries.length})</summary>
              <ul className="max-h-72 divide-y overflow-auto">
                {entries.map((r) => (
                  <li key={r.id} className="py-2">
                    <span className="float-right ml-2 font-medium">{r.amount} {unit}</span>
                    {r.date} · {r.description || sourceLabel(r.source)}
                    <div className="text-xs text-gray-500">{sourceLabel(r.source)}{r.pending && ' · Pending'}{r.late && ' · Arrived late'}{r.possible_duplicate && ' · Possible duplicate'}</div>
                  </li>
                ))}
              </ul>
              <Link className="inline-flex py-2 text-indigo-700 underline" to={`/accounts/${accountId}`}>Open transactions</Link>
            </details>
            {cp.can_confirm && (preview === cp.observation_id ? (
              <div className="space-y-2 rounded-md bg-amber-50 p-3">
                <p>Post {cp.difference} {unit} on {cp.as_of.slice(0, 10)}. Today’s ledger will change from {cp.current} to {cp.after} {unit}. This affects net worth from that date, not income or spending.</p>
                <button type="button" disabled={posting} onClick={() => void confirm(cp)} className="min-h-11 rounded-md bg-indigo-700 px-3 text-white disabled:opacity-50">Confirm adjustment</button>
                <button type="button" disabled={posting} onClick={() => setPreview(null)} className="min-h-11 px-4">Cancel</button>
              </div>
            ) : (
              <button type="button" disabled={posting} onClick={() => setPreview(cp.observation_id)} className="min-h-11 rounded-md border px-3 font-medium">Preview adjustment</button>
            ))}
            {!cp.can_confirm && <p>Review the existing entry or wait for a new report before adjusting.</p>}
          </section>
        )
      })}

      {error && (
        <div className="mt-4 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          {error}
        </div>
      )}

      {loading && <p className="mt-6 text-sm text-gray-500">Loading…</p>}

      {!loading && report && report.checkpoints.length === 0 && (
        <p className="mt-6 rounded-lg border border-gray-200 bg-surface px-4 py-6 text-center text-sm text-gray-500">
          No balances reported yet.
        </p>
      )}

      {report && report.checkpoints.length > 0 && <details>
        <summary className="cursor-pointer py-3 font-medium">Balance history ({report.checkpoints.length})</summary>
        <p className="text-sm text-gray-500">{unverified ? 'These reports show past balances. Differences here do not call for an adjustment.' : RECONCILIATION_INTRO}</p>
      {!loading && report && report.checkpoints.length > 0 && wide && (
        <div className="table-scroll mt-6 rounded-lg border border-gray-200 bg-surface">
          <table className="min-w-full divide-y divide-gray-200 text-sm">
            <thead className="bg-gray-50 text-xs font-medium uppercase tracking-wider text-gray-500">
              <tr>
                <th className="px-4 py-2 text-left">Date</th>
                <th className="px-4 py-2 text-left">Reported by</th>
                <th className="px-4 py-2 text-right">Reported balance</th>
                <th className="px-4 py-2 text-right">Your transactions</th>
                <th className="px-4 py-2 text-right">Difference</th>
                <th className="px-4 py-2 text-left">Recorded as</th>
                <th className="px-4 py-2 text-left">Status</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-gray-100">
              {report.checkpoints.map((cp) => (
                <CheckpointRow key={cp.observation_id} {...ackProps(cp)} />
              ))}
            </tbody>
          </table>
        </div>
      )}

      {/* Narrow screens (#512): one stacked card per observation, so the
          dates, amounts and the acknowledge form are all on screen without
          scrolling sideways. */}
      {!loading && report && report.checkpoints.length > 0 && !wide && (
        <ul className="mt-6 space-y-3" aria-label="Recorded balances">
          {report.checkpoints.map((cp) => (
            <CheckpointCard key={cp.observation_id} {...ackProps(cp)} />
          ))}
        </ul>
      )}
      </details>}
    </div>
  )
}

const RECONCILIATION_INTRO =
  'Each time your bank, a statement or you report a balance, Offbook compares it with what your transactions add up ' +
  'to. The first report may set an opening balance. Only you can confirm a later adjustment.'

function recordedAsLabel(kind: string | undefined): string {
  if (kind === 'opening_balance') return 'Opening balance'
  if (kind === 'adjustment') return 'Adjustment'
  return 'Report only'
}

type CheckpointProps = {
  unverified: boolean
  cp: ReconciliationCheckpoint
  unit: string
  acknowledging: boolean
  note: string
  onNoteChange: (v: string) => void
  onStartAcknowledge: () => void
  onCancelAcknowledge: () => void
  onSubmitAcknowledge: () => void
}

function CheckpointRow(props: CheckpointProps) {
  const { cp, acknowledging } = props
  return (
    <>
      <tr className={cp.needs_attention ? 'bg-amber-50' : undefined}>
        <td className="whitespace-nowrap px-4 py-2">
          <TimeAgo when={cp.as_of} /> · {props.unit}
        </td>
        <td className="whitespace-nowrap px-4 py-2 text-gray-500">{sourceLabel(cp.source)}</td>
        <td className="whitespace-nowrap px-4 py-2 text-right">
          <AmountDisplay amount={cp.observed_quantity} fractionDigits={2} />
        </td>
        <td className="whitespace-nowrap px-4 py-2 text-right text-gray-500">
          <AmountDisplay amount={cp.prior_fold} fractionDigits={2} />
        </td>
        <td className="whitespace-nowrap px-4 py-2 text-right">
          <AmountDisplay amount={cp.delta} fractionDigits={2} signed />
        </td>
        <td className="px-4 py-2">
          {cp.resolution ? explain(cp) : <KindChip kind={cp.kind} />}
        </td>
        <td className="px-4 py-2">
          <Status {...props} />
        </td>
      </tr>
      {acknowledging && (
        <tr className="bg-amber-50">
          <td colSpan={7} className="px-4 pb-3">
            <AcknowledgeForm {...props} />
          </td>
        </tr>
      )}
    </>
  )
}

function CheckpointCard(props: CheckpointProps) {
  const { cp, acknowledging } = props
  return (
    <li
      className={`rounded-lg border px-4 py-3 text-sm ${cp.needs_attention ? 'border-amber-300 bg-amber-50' : 'border-gray-200 bg-surface'}`}
    >
      <div className="flex items-center justify-between gap-2 text-xs text-gray-500">
        <TimeAgo when={cp.as_of} /> · {props.unit}
        {!cp.resolution && <KindChip kind={cp.kind} />}
      </div>
      <dl className="mt-2 grid grid-cols-[1fr_auto] gap-x-3 gap-y-1">
        <dt className="text-gray-600">{sourceLabel(cp.source)} reported</dt>
        <dd className="text-right font-medium text-gray-900">
          <AmountDisplay amount={cp.observed_quantity} fractionDigits={2} />
        </dd>
        <dt className="text-gray-600">Your transactions added up to</dt>
        <dd className="text-right text-gray-700">
          <AmountDisplay amount={cp.prior_fold} fractionDigits={2} />
        </dd>
        <dt className="text-gray-600">Difference</dt>
        <dd className="text-right">
          <AmountDisplay amount={cp.delta} fractionDigits={2} signed />
        </dd>
      </dl>
      <p className="mt-2 text-xs text-gray-500">{props.unverified && !cp.kind && !cp.resolution ? 'Balance report only' : explain(cp)}</p>
      {(cp.needs_attention || cp.acknowledged) && (
        <div className="mt-2">
          <Status {...props} />
        </div>
      )}
      {acknowledging && (
        <div className="mt-2">
          <AcknowledgeForm {...props} />
        </div>
      )}
    </li>
  )
}

// explain is the card's one-line plain-language reading of a checkpoint.
function explain(cp: ReconciliationCheckpoint): string {
  if (cp.cutoff_uncertain) return 'Check which closing-day entries belong to this statement.'
  if (cp.resolution?.action === 'adjustment') {
    const original = subDecimal(cp.observed_quantity, cp.resolution.ledger)
    return `Confirmed statement · adjustment ${original} · Now ${cp.delta} · Remaining gap ${cp.difference ?? 'unknown'}`
  }
  if (cp.resolution) return 'Confirmed statement · ' + cp.resolution.action
  if (cp.kind === 'opening_balance') return 'The difference was recorded as this account’s opening balance.'
  if (cp.kind === 'adjustment') return 'The difference was recorded as an adjustment.'
  return cp.difference && cp.difference !== '0' ? 'No adjustment was recorded.' : 'Your transactions matched.'
}

function KindChip({ kind }: { kind?: string }) {
  if (!kind) return <span className="text-xs text-gray-400">{recordedAsLabel(kind)}</span>
  return (
    <span className="inline-flex items-center whitespace-nowrap rounded border border-gray-200 bg-gray-50 px-1.5 py-0.5 text-xs font-medium text-gray-600">
      {recordedAsLabel(kind)}
    </span>
  )
}

function Status({ cp, acknowledging, onStartAcknowledge }: CheckpointProps) {
  if (cp.kind === 'adjustment' && cp.needs_attention && !acknowledging) {
    return (
      <button
        onClick={onStartAcknowledge}
        className="inline-flex min-h-9 items-center gap-1 rounded-md border border-amber-300 bg-amber-50 px-2 py-1 text-left text-xs font-medium text-amber-800 hover:bg-amber-100"
      >
        <AlertTriangle size={12} className="shrink-0" /> Large difference — mark as reviewed
      </button>
    )
  }
  if (!cp.needs_attention && cp.kind === 'adjustment' && cp.acknowledged) {
    return (
      <span title={cp.acknowledged_note ?? undefined} className="inline-flex items-center gap-1 whitespace-nowrap text-xs text-emerald-700">
        <CheckCircle2 size={12} /> Reviewed
        {cp.acknowledged_at && (
          <>
            {' '}
            <TimeAgo when={cp.acknowledged_at} />
          </>
        )}
      </span>
    )
  }
  return null
}

function AcknowledgeForm({ note, onNoteChange, onSubmitAcknowledge, onCancelAcknowledge }: CheckpointProps) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <input
        type="text"
        value={note}
        onChange={(e) => onNoteChange(e.target.value)}
        aria-label="Note"
        placeholder="Optional note, e.g. bank fee"
        className="min-w-0 flex-1 basis-full rounded-md border border-gray-300 px-2 py-1 text-sm sm:basis-auto"
      />
      <button
        onClick={onSubmitAcknowledge}
        className="rounded-md bg-indigo-600 px-3 py-1 text-sm font-medium text-white hover:bg-indigo-700"
      >
        Mark reviewed
      </button>
      <button
        onClick={onCancelAcknowledge}
        className="rounded-md border border-gray-300 px-3 py-1 text-sm text-gray-600 hover:bg-gray-50"
      >
        Cancel
      </button>
    </div>
  )
}
