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
import { isBrokerage } from '../lib/accountActions'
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
        <button type="button" className="btn btn-tint" onClick={() => setImporting(true)}>Import statement</button>
      </div>
      {importing && <ImportTransactionsModal initialAccountID={accountId} accounts={[account]} onClose={() => setImporting(false)} onImported={refresh} onUndone={refresh} />}
      {report?.totals?.map((total) => {
        const reports = report.checkpoints.filter((p) => p.asset_id === total.asset_id)
        const latest = reports.find((p) => !p.resolution && p.report_kind !== 'closing')
        const statement = reports.find((p) => p.resolution || p.report_kind === 'closing')
        return <section key={total.asset_id} className="card card-pad mb-3 grid gap-2 text-sm tabular-nums sm:grid-cols-2">
          <div>
            <p className="font-medium">Posted ledger · {symbol(total.asset_id)}</p>
            <p className="text-lg">{total.posted}</p>
            <p>Pending {total.pending}</p>
            {report.ledger_as_of && <p className="text-xs text-sub">Checked {new Date(report.ledger_as_of).toLocaleString()}</p>}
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
      {!unverified && account.balance_unconfirmed && <p className="note note-warn mb-3">
        {isBrokerage(account)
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
        <p className="mb-3 font-medium text-gain">Reported balances match · {report.checkpoints[0].as_of.slice(0, 10)}</p>
      )}
      {differences.map((cp) => {
        const unit = symbol(cp.asset_id)
        const entries = report?.related?.[cp.asset_id] ?? []
        return (
          <section key={cp.observation_id} className="mb-4 space-y-3 rounded-lg border border-warn/30 bg-surface p-4 text-sm wrap-anywhere">
            <h2 className="font-semibold text-warn">{unit} difference · {cp.difference} {unit}</h2>
            <p>{reportedSubject(cp.source)} {cp.observed_quantity} {unit} on {cp.as_of.slice(0, 10)}. Your ledger on that date shows {cp.ledger} {unit}.</p>
            <p>Check for missing, pending or duplicate transactions first.</p>
            {cp.unmatched_transfers && cp.unmatched_transfers.length > 0 && (
              <div>
                <h3 className="font-medium">Transfers with no matching entry on the other side</h3>
                <p className="text-sub">These may explain the difference. Nothing is changed.</p>
                <ul className="max-h-72 divide-y overflow-auto">
                  {cp.unmatched_transfers.map((t) => (
                    <li key={t.id}>
                      <Link className="flex items-center justify-between gap-2 py-2 hover:bg-muted" to={`/accounts/${accountId}?transaction=${t.id}`}>
                        <span>{t.date} · {t.description || '—'}</span>
                        <span className="whitespace-nowrap font-medium">{t.amount} {unit}</span>
                      </Link>
                    </li>
                  ))}
                </ul>
              </div>
            )}
            <details>
              <summary className="cursor-pointer py-2 font-medium text-accent">Related transactions ({entries.length})</summary>
              <ul className="max-h-72 divide-y overflow-auto">
                {entries.map((r) => (
                  <li key={r.id} className="py-2">
                    <span className="float-right ml-2 font-medium">{r.amount} {unit}</span>
                    {r.date} · {r.description || sourceLabel(r.source)}
                    <div className="text-xs text-sub">{sourceLabel(r.source)}{r.pending && ' · Pending'}{r.late && ' · Arrived late'}{r.possible_duplicate && ' · Possible duplicate'}</div>
                  </li>
                ))}
              </ul>
              <Link className="link inline-flex py-2" to={`/accounts/${accountId}`}>Open transactions</Link>
            </details>
            {cp.can_confirm && (preview === cp.observation_id ? (
              <div className="note note-warn space-y-2">
                <p>Post {cp.difference} {unit} on {cp.as_of.slice(0, 10)}. Today’s ledger will change from {cp.current} to {cp.after} {unit}. This affects net worth from that date, not income or spending.</p>
                <button type="button" disabled={posting} onClick={() => void confirm(cp)} className="btn btn-primary">Confirm adjustment</button>
                <button type="button" disabled={posting} onClick={() => setPreview(null)} className="min-h-11 px-4">Cancel</button>
              </div>
            ) : (
              <button type="button" disabled={posting} onClick={() => setPreview(cp.observation_id)} className="btn">Preview adjustment</button>
            ))}
            {!cp.can_confirm && <p>Review the existing entry or wait for a new report before adjusting.</p>}
          </section>
        )
      })}

      {error && (
        <div className="note note-error mt-4">
          {error}
        </div>
      )}

      {loading && <p className="mt-6 text-sm text-sub">Loading…</p>}

      {!loading && report && report.checkpoints.length === 0 && (
        <p className="card mt-6 px-4 py-6 text-center text-sm text-sub">
          No balances reported yet.
        </p>
      )}

      {report && report.checkpoints.length > 0 && <details>
        <summary className="cursor-pointer py-3 font-medium">Balance history ({report.checkpoints.length})</summary>
        <p className="text-sm text-sub">{unverified ? 'These reports show past balances. Differences here do not call for an adjustment.' : RECONCILIATION_INTRO}</p>
      {!loading && report && report.checkpoints.length > 0 && wide && (
        <div className="card table-scroll mt-6">
          <table className="min-w-full divide-y divide-line text-sm">
            <thead className="table-head">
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
            <tbody className="divide-y divide-line">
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
      <tr className={cp.needs_attention ? 'bg-warn-wash' : undefined}>
        <td className="whitespace-nowrap px-4 py-2">
          <TimeAgo when={cp.as_of} /> · {props.unit}
        </td>
        <td className="whitespace-nowrap px-4 py-2 text-sub">{sourceLabel(cp.source)}</td>
        <td className="whitespace-nowrap px-4 py-2 text-right">
          <AmountDisplay amount={cp.observed_quantity} fractionDigits={2} />
        </td>
        <td className="whitespace-nowrap px-4 py-2 text-right text-sub">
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
        <tr className="bg-warn-wash">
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
      className={`rounded-lg border px-4 py-3 text-sm ${cp.needs_attention ? 'border-warn/30 bg-warn-wash' : 'border-line bg-surface'}`}
    >
      <div className="flex items-center justify-between gap-2 text-xs text-sub">
        <TimeAgo when={cp.as_of} /> · {props.unit}
        {!cp.resolution && <KindChip kind={cp.kind} />}
      </div>
      <dl className="mt-2 grid grid-cols-[1fr_auto] gap-x-3 gap-y-1">
        <dt className="text-sub">{sourceLabel(cp.source)} reported</dt>
        <dd className="text-right font-medium text-ink">
          <AmountDisplay amount={cp.observed_quantity} fractionDigits={2} />
        </dd>
        <dt className="text-sub">Your transactions added up to</dt>
        <dd className="text-right text-body">
          <AmountDisplay amount={cp.prior_fold} fractionDigits={2} />
        </dd>
        <dt className="text-sub">Difference</dt>
        <dd className="text-right">
          <AmountDisplay amount={cp.delta} fractionDigits={2} signed />
        </dd>
      </dl>
      <p className="mt-2 text-xs text-sub">{props.unverified && !cp.kind && !cp.resolution ? 'Balance report only' : explain(cp)}</p>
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
  if (!kind) return <span className="text-xs text-soft">{recordedAsLabel(kind)}</span>
  return (
    <span className="badge">
      {recordedAsLabel(kind)}
    </span>
  )
}

function Status({ cp, acknowledging, onStartAcknowledge }: CheckpointProps) {
  if (cp.kind === 'adjustment' && cp.needs_attention && !acknowledging) {
    return (
      <button
        onClick={onStartAcknowledge}
        className="btn btn-sm text-left"
      >
        <AlertTriangle size={12} className="shrink-0" /> Large difference — mark as reviewed
      </button>
    )
  }
  if (!cp.needs_attention && cp.kind === 'adjustment' && cp.acknowledged) {
    return (
      <span title={cp.acknowledged_note ?? undefined} className="inline-flex items-center gap-1 whitespace-nowrap text-xs text-gain">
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
        className="input input-sm min-w-0 flex-1 basis-full sm:basis-auto"
      />
      <button
        onClick={onSubmitAcknowledge}
        className="btn btn-sm btn-primary"
      >
        Mark reviewed
      </button>
      <button
        onClick={onCancelAcknowledge}
        className="btn btn-sm"
      >
        Cancel
      </button>
    </div>
  )
}
