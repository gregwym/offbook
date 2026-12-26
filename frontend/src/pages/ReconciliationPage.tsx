import { Fragment, useCallback, useEffect, useState } from 'react'
import { AlertTriangle, CheckCircle2, Upload } from 'lucide-react'
import { acknowledgeAdjustment, confirmDifference, getReconciliation } from '../api/reconciliation'
import { CardStatement } from '../components/CardStatement'
import { DateDisplay } from '../components/DateDisplay'
import { AmountDisplay } from '../components/AmountDisplay'
import { subDecimal } from '../lib/decimal'
import { ActivityEvidence } from '../components/ActivityEvidence'
import { Disclosure, Summary } from '../components/Disclosure'
import { ImportTransactionsModal } from '../components/ImportTransactionsModal'
import { reportedSubject, sourceLabel } from '../lib/balanceSource'
import { RowLink } from '../components/RowLink'
import { Stat, Stats } from '../components/Stats'
import { TimeAgo } from '../components/TimeAgo'
import { useMinWidth } from '../hooks/useMinWidth'
import { isBrokerage } from '../lib/accountActions'
import { exactDigits } from '../lib/money'
import { formatReportedAt } from '../lib/reportedBalance'
import type { ReconciliationCheckpoint, ReconciliationReport, RelatedEntry } from '../types/reconciliation'
import type { Account } from '../types/account'
import { useAssetsStore } from '../store/assetsStore'

export function ReconciliationPage({ account, refreshAccount }: { account: Account; refreshAccount: () => void }) {
  const accountId = account.id
  const { assets, loaded, fetch } = useAssetsStore()
  useEffect(() => { if (!loaded) void fetch() }, [fetch, loaded])
  const symbol = (id: number) => id === account.primary_quote_asset_id ? account.currency
    : account.positions?.find((p) => p.asset_id === id)?.symbol ?? assets.find((a) => a.id === id)?.symbol ?? `Asset #${id}`
  const [importing, setImporting] = useState(false)
  const [preview, setPreview] = useState<number | 'all' | null>(null)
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

  const confirm = async (cps: ReconciliationCheckpoint[]) => {
    if (posting) return
    setPosting(true)
    setNotice('')
    let done = 0
    try {
      for (const cp of cps) {
        await confirmDifference(accountId, cp)
        done++
      }
      setNotice(done === 1 ? 'Adjustment recorded. The ledger has been updated.' : `${done} adjustments recorded. The ledger has been updated.`)
    } catch {
      setNotice(done === 0
        ? 'Could not confirm this difference. Check the updated report before trying again.'
        : `${done} of ${cps.length} adjustments recorded. Check the updated report before confirming the rest.`)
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

  const confirmable = differences.filter((cp) => cp.can_confirm)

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

  const settled = report && !unverified && !account.balance_unconfirmed && differences.length === 0 && report.checkpoints.length > 0
    && !report.totals?.some((t) => t.pending !== '0') && !report.checkpoints.some((c) => c.cutoff_uncertain)

  return (
    <div className="space-y-4">
      <section className="card" aria-labelledby="reconciliation-title">
        <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-3 md:px-5">
          <h2 id="reconciliation-title" className="card-title">Ledger and reports</h2>
          <button type="button" className="btn btn-sm" onClick={() => setImporting(true)}><Upload size={15} /> Import statement</button>
        </div>
        {report?.totals?.map((total) => (
          <Standing
            key={total.asset_id}
            total={total}
            unit={symbol(total.asset_id)}
            named={(report.totals?.length ?? 0) > 1}
            checkpoints={report.checkpoints.filter((p) => p.asset_id === total.asset_id)}
            waiting={report.open_difference != null && total.asset_id === account.primary_quote_asset_id}
          />
        ))}
        {loading && <p role="status" className="empty border-t border-line">Loading…</p>}
        {!loading && report?.checkpoints.length === 0 && <p className="border-t border-line px-3.5 py-3 text-sub md:px-5">No balances reported yet.</p>}
        {report?.ledger_as_of && (
          <p className="border-t border-line px-3.5 py-3 text-xs text-sub md:px-5">
            Checked {new Date(report.ledger_as_of).toLocaleString()}
          </p>
        )}
      </section>
      {importing && <ImportTransactionsModal initialAccountID={accountId} accounts={[account]} onClose={() => setImporting(false)} onImported={refresh} onUndone={refresh} />}

      {error && <p role="alert" className="note note-error">{error}</p>}
      {notice && <p role="status" className="note">{notice}</p>}
      {settled && <p className="note note-ok font-medium">Reported balances match · <DateDisplay value={report.checkpoints[0].as_of} /></p>}
      {!unverified && account.balance_unconfirmed && (
        <p className="note note-warn">
          {isBrokerage(account)
            ? 'Some holdings have no reported quantity. Their ledger values are unverified.'
            : 'Opening balance unconfirmed. This total shows recorded transactions only. Import a statement, or a CSV that shows balances, to settle it.'}
        </p>
      )}

      {confirmable.length > 1 && (
        <AllDifferences
          differences={confirmable}
          symbol={symbol}
          posting={posting}
          previewing={preview === 'all'}
          onPreview={(open) => setPreview(open ? 'all' : null)}
          onConfirm={() => void confirm(confirmable)}
        />
      )}
      {preview !== 'all' && differences.map((cp) => (
        <Difference
          key={cp.observation_id}
          cp={cp}
          unit={symbol(cp.asset_id)}
          accountId={accountId}
          entries={report?.related?.[cp.asset_id] ?? []}
          posting={posting}
          previewing={preview === cp.observation_id}
          onPreview={(open) => setPreview(open ? cp.observation_id : null)}
          onConfirm={() => void confirm([cp])}
        />
      ))}

      {unverified && (
        <CardStatement key={account.id} account={account} checkpoints={report.checkpoints} onSaved={() => {
          setNotice('Statement confirmed.')
          void load()
          refreshAccount()
        }} />
      )}

      <ActivityEvidence key={accountId} accountId={accountId} unit={symbol} changed={refresh} />

      {report && report.checkpoints.length > 0 && (
        <Disclosure title={`Balance history (${report.checkpoints.length})`}>
          <p className="px-3.5 pb-3.5 text-[0.8125rem] text-sub md:px-5">
            {unverified ? 'These reports show past balances. Differences here do not call for an adjustment.' : RECONCILIATION_INTRO}
          </p>
          {wide ? (
            <div className="table-scroll">
              <table className="min-w-full text-[0.8125rem]">
                <thead className="table-head">
                  <tr>
                    <th className="px-5 py-2 text-left">Date</th>
                    <th className="px-3 py-2 text-left">Reported by</th>
                    <th className="px-3 py-2 text-right">Reported balance</th>
                    <th className="px-3 py-2 text-right">Your transactions</th>
                    <th className="px-3 py-2 text-right">Difference</th>
                    <th className="px-3 py-2 text-left">Recorded as</th>
                    <th className="px-5 py-2 text-left">Status</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {report.checkpoints.map((cp) => <CheckpointRow key={cp.observation_id} {...ackProps(cp)} />)}
                </tbody>
              </table>
            </div>
          ) : (
            // Narrow screens (#512): one stacked entry per observation, so the
            // dates, amounts and the acknowledge form fit without scrolling sideways.
            <ul className="border-t border-line" aria-label="Recorded balances">
              {report.checkpoints.map((cp) => <CheckpointCard key={cp.observation_id} {...ackProps(cp)} />)}
            </ul>
          )}
        </Disclosure>
      )}
    </div>
  )
}

function Quantity({ value, unit, signed }: { value: string | undefined; unit: string; signed?: boolean }) {
  return <AmountDisplay amount={value} currency={unit} fractionDigits={value == null ? undefined : exactDigits(value, unit)} signed={signed} />
}

// Standing sets one asset's ledger beside the last thing reported about it.
function Standing({ total, unit, named, checkpoints, waiting }: {
  total: NonNullable<ReconciliationReport['totals']>[number]
  unit: string
  // The account holds more than one asset, so each says which it is.
  named: boolean
  checkpoints: ReconciliationCheckpoint[]
  // The difference is open until this period's statement comes.
  waiting: boolean
}) {
  const latest = checkpoints.find((p) => !p.resolution && p.report_kind !== 'closing')
  const statement = checkpoints.find((p) => p.resolution || p.report_kind === 'closing')
  return (
    <div className="space-y-3 border-t border-line px-3.5 py-4 md:px-5">
      {named && <h3 className="font-semibold text-ink">{unit}</h3>}
      <Stats label={`${unit} ledger and report`}>
        <Stat label="Posted ledger"><Quantity value={total.posted} unit={unit} /></Stat>
        {total.pending !== '0' && <Stat label="Pending"><Quantity value={total.pending} unit={unit} /></Stat>}
        {latest && <Stat label="Latest report"><Quantity value={latest.observed_quantity} unit={unit} /></Stat>}
        {latest?.difference && (
          <Stat label="Difference">{waiting ? <Quantity value={latest.difference} unit={unit} /> : <Gap value={latest.difference} unit={unit} />}</Stat>
        )}
      </Stats>
      {latest && (
        <p className="text-xs text-sub">
          {sourceLabel(latest.source)} · {formatReportedAt(latest.as_of)}
          {latest.ledger && latest.ledger !== total.posted && <> · Ledger then <Quantity value={latest.ledger} unit={unit} /></>}
        </p>
      )}
      {waiting && <p className="text-[0.8125rem] text-body">Waiting for this period’s statement. Import it to find entries the bank sent twice. Nothing is adjusted until then.</p>}
      {statement && (
        <dl className="inset grid grid-cols-[minmax(0,1fr)_auto] gap-x-4 gap-y-1 text-[0.8125rem]">
          <dt className="font-medium text-ink">Statement · <DateDisplay value={statement.as_of} /></dt>
          <dd className="text-right font-medium text-ink"><Quantity value={statement.observed_quantity} unit={unit} /></dd>
          <dt className="text-sub">Ledger at close</dt>
          <dd className="text-right"><Quantity value={statement.ledger} unit={unit} /></dd>
          {statement.cutoff_uncertain ? (
            <dt className="col-span-2 text-warn">Check closing-day entries</dt>
          ) : (
            <>
              <dt className="text-sub">Difference</dt>
              <dd className="text-right"><Gap value={statement.difference} unit={unit} /></dd>
              {statement.ledger && (
                <>
                  <dt className="text-sub">Posted after close</dt>
                  <dd className="text-right"><Quantity value={subDecimal(total.posted, statement.ledger)} unit={unit} /></dd>
                </>
              )}
            </>
          )}
        </dl>
      )}
    </div>
  )
}

function Gap({ value, unit }: { value: string | undefined; unit: string }) {
  if (value === '0') return <span className="text-gain">None</span>
  return <span className="text-warn"><Quantity value={value} unit={unit} /></span>
}

// AllDifferences settles every reported balance the ledger does not reach in
// one step, such as the holdings of a newly imported file.
function AllDifferences({ differences, symbol, posting, previewing, onPreview, onConfirm }: {
  differences: ReconciliationCheckpoint[]
  symbol: (id: number) => string
  posting: boolean
  previewing: boolean
  onPreview: (open: boolean) => void
  onConfirm: () => void
}) {
  const count = differences.length
  return (
    <section className="card overflow-clip" aria-labelledby="all-differences">
      <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-3 md:px-5">
        <h2 id="all-differences" className="card-title">{count} differences</h2>
        {!previewing && <button type="button" disabled={posting} onClick={() => onPreview(true)} className="btn btn-sm">Preview all adjustments</button>}
      </div>
      {previewing && <>
        <ul className="border-t border-line">
          {differences.map((cp) => {
            const unit = symbol(cp.asset_id)
            return (
              <li key={cp.observation_id} className="flex items-baseline justify-between gap-3 border-b border-line px-3.5 py-2.5 md:px-5">
                <span className="min-w-0 wrap-anywhere">
                  <span className="font-medium text-ink">{unit}</span>
                  <span className="block text-xs text-sub"><DateDisplay value={cp.as_of} /></span>
                </span>
                <span className="text-right">
                  <Quantity value={cp.difference} unit={unit} />
                  <span className="block text-xs text-sub">Today <Quantity value={cp.current} unit={unit} /> → <Quantity value={cp.after} unit={unit} /></span>
                </span>
              </li>
            )
          })}
        </ul>
        <div className="space-y-3 px-3.5 py-3 md:px-5">
          <p className="text-[0.8125rem] text-sub">Each is posted on the day of its report. This affects net worth from that date, not income or spending.</p>
          <div className="flex flex-wrap gap-2">
            <button type="button" disabled={posting} onClick={onConfirm} className="btn btn-primary">{posting ? 'Recording…' : `Confirm ${count} adjustments`}</button>
            <button type="button" disabled={posting} onClick={() => onPreview(false)} className="btn">Cancel</button>
          </div>
        </div>
      </>}
    </section>
  )
}

// Difference is a reported balance the ledger does not reach: what may explain
// it, and the adjustment that would close it.
function Difference({ cp, unit, accountId, entries, posting, previewing, onPreview, onConfirm }: {
  cp: ReconciliationCheckpoint
  unit: string
  accountId: number
  entries: RelatedEntry[]
  posting: boolean
  previewing: boolean
  onPreview: (open: boolean) => void
  onConfirm: () => void
}) {
  const day = cp.as_of.slice(0, 10)
  return (
    <section className="card overflow-clip wrap-anywhere">
      <div className="space-y-3 p-3.5 md:p-5">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="card-title">{unit} difference</h2>
          <span className="badge badge-warn"><Quantity value={cp.difference} unit={unit} /></span>
        </div>
        <Stats label={`${unit} difference on ${day}`}>
          <Stat label={reportedSubject(cp.source)}><Quantity value={cp.observed_quantity} unit={unit} /></Stat>
          <Stat label="Your ledger showed"><Quantity value={cp.ledger} unit={unit} /></Stat>
        </Stats>
        <p className="text-[0.8125rem] text-sub">On <DateDisplay value={day} />. Check for missing, pending or duplicate transactions first.</p>
        {cp.can_confirm && (previewing ? (
          <div className="note note-warn space-y-3">
            <p>
              Post <Quantity value={cp.difference} unit={unit} /> on <DateDisplay value={day} />. Today’s ledger will change from <Quantity value={cp.current} unit={unit} /> to{' '}
              <Quantity value={cp.after} unit={unit} />. This affects net worth from that date, not income or spending.
            </p>
            <div className="flex flex-wrap gap-2">
              <button type="button" disabled={posting} onClick={onConfirm} className="btn btn-primary">Confirm adjustment</button>
              <button type="button" disabled={posting} onClick={() => onPreview(false)} className="btn">Cancel</button>
            </div>
          </div>
        ) : (
          <button type="button" disabled={posting} onClick={() => onPreview(true)} className="btn">Preview adjustment</button>
        ))}
        {!cp.can_confirm && <p className="text-[0.8125rem]">Review the existing entry or wait for a new report before adjusting.</p>}
      </div>
      {cp.unmatched_transfers && cp.unmatched_transfers.length > 0 && (
        <div className="border-t border-line">
          <div className="px-3.5 py-3 md:px-5">
            <h3 className="font-semibold text-ink">Transfers with no matching entry on the other side</h3>
            <p className="text-xs text-sub">These may explain the difference. Nothing is changed.</p>
          </div>
          <ul className="max-h-72 overflow-auto">
            {cp.unmatched_transfers.map((t) => <Entry key={t.id} accountId={accountId} id={t.id} name={t.description || '—'} date={t.date} amount={t.amount} unit={unit} />)}
          </ul>
        </div>
      )}
      {entries.length > 0 && (
        <details className="group border-t border-line">
          <Summary>Related transactions ({entries.length})</Summary>
          <ul className="max-h-72 overflow-auto">
            {entries.map((r) => (
              <Entry
                key={r.id}
                accountId={accountId}
                id={r.id}
                name={r.description || sourceLabel(r.source)}
                date={r.date}
                amount={r.amount}
                unit={unit}
                facts={[sourceLabel(r.source), r.pending && 'Pending', r.late && 'Arrived late', r.possible_duplicate && 'Possible duplicate']}
              />
            ))}
          </ul>
        </details>
      )}
    </section>
  )
}

// Entry is one transaction that bears on a difference; the row opens it.
function Entry({ accountId, id, name, date, amount, unit, facts = [] }: {
  accountId: number
  id: number
  name: string
  date: string
  amount: string
  unit: string
  facts?: (string | false | undefined)[]
}) {
  return (
    <li className="relative flex items-center gap-3 border-t border-line px-3.5 py-2.5 hover:bg-canvas md:px-5">
      <div className="min-w-0 flex-1">
        <div className="font-medium text-ink">{name}</div>
        <div className="text-xs text-sub">{[<DateDisplay value={date} />, ...facts].filter(Boolean).map((fact, i) => <Fragment key={i}>{i > 0 && ' · '}{fact}</Fragment>)}</div>
      </div>
      <span className="font-medium text-ink"><Quantity value={amount} unit={unit} /></span>
      <RowLink wide to={`/accounts/${accountId}?transaction=${id}`} label={`Open ${name} ${date}`} />
    </li>
  )
}

const RECONCILIATION_INTRO =
  'Each time your bank, a statement or you report a balance, Offbook compares it with what your transactions add up ' +
  'to. In a bank or card account, a statement sets the opening balance and at most one adjustment for its period. ' +
  'Only you can confirm any other adjustment.'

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
        <td className="whitespace-nowrap px-5 py-3">
          <TimeAgo when={cp.as_of} /> · {props.unit}
        </td>
        <td className="whitespace-nowrap px-3 py-3 text-sub">{sourceLabel(cp.source)}</td>
        <td className="whitespace-nowrap px-3 py-3 text-right">
          <Quantity value={cp.observed_quantity} unit={props.unit} />
        </td>
        <td className="whitespace-nowrap px-3 py-3 text-right text-sub">
          <Quantity value={cp.prior_fold} unit={props.unit} />
        </td>
        <td className="whitespace-nowrap px-3 py-3 text-right">
          <Quantity value={cp.delta} unit={props.unit} signed />
        </td>
        <td className="px-3 py-3">
          {cp.resolution ? explain(cp) : <KindChip kind={cp.kind} />}
        </td>
        <td className="px-5 py-3">
          <Status {...props} />
        </td>
      </tr>
      {acknowledging && (
        <tr className="bg-warn-wash">
          <td colSpan={7} className="px-5 pb-3">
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
      className={`border-t border-line px-3.5 py-3 text-[0.8125rem] first:border-t-0 ${cp.needs_attention ? 'bg-warn-wash' : ''}`}
    >
      <div className="flex items-center justify-between gap-2 text-xs text-sub">
        <span><TimeAgo when={cp.as_of} /> · {props.unit}</span>
        {!cp.resolution && <KindChip kind={cp.kind} />}
      </div>
      <dl className="mt-2 grid grid-cols-[1fr_auto] gap-x-3 gap-y-1">
        <dt className="text-sub">{sourceLabel(cp.source)} reported</dt>
        <dd className="text-right font-medium text-ink">
          <Quantity value={cp.observed_quantity} unit={props.unit} />
        </dd>
        <dt className="text-sub">Your transactions added up to</dt>
        <dd className="text-right text-body">
          <Quantity value={cp.prior_fold} unit={props.unit} />
        </dd>
        <dt className="text-sub">Difference</dt>
        <dd className="text-right">
          <Quantity value={cp.delta} unit={props.unit} signed />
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
  if (cp.resolution) return ['Confirmed statement', cp.resolution.action ?? (cp.kind && recordedAsLabel(cp.kind).toLowerCase())].filter(Boolean).join(' · ')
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
