import { Fragment, useState } from 'react'
import { AlertTriangle, CheckCircle2, ChevronDown } from 'lucide-react'
import { useMinWidth } from '../../hooks/useMinWidth'
import { sourceLabel } from '../../lib/balanceSource'
import { subDecimal } from '../../lib/decimal'
import { formatReportedAt, formatReportedRange } from '../../lib/reportedBalance'
import type { ReconciliationCheckpoint } from '../../types/reconciliation'
import { Disclosure } from '../Disclosure'
import { TimeAgo } from '../TimeAgo'
import { groupReports } from './history'
import { Quantity, type QuantityAsset } from './Quantity'

const INTRO =
  'Each time your bank, a statement or you report a balance, Offbook compares it with what your transactions add up ' +
  'to. In a bank or card account, a statement sets the opening balance and at most one adjustment for its period. ' +
  'Only you can confirm any other adjustment.'

// BalanceHistory lists every report. Reports in a row that repeat the same
// matched balance take one line until they are opened.
export function BalanceHistory({ checkpoints, asset, unverified, onAcknowledge }: {
  checkpoints: ReconciliationCheckpoint[]
  asset: (id: number) => QuantityAsset
  unverified: boolean
  // Settles once the review is saved, or fails with a message on the page.
  onAcknowledge: (transactionId: number, note: string | undefined) => Promise<void>
}) {
  const wide = useMinWidth(768)
  const [opened, setOpened] = useState<number[]>([])
  const [acknowledging, setAcknowledging] = useState<number | null>(null)
  const [note, setNote] = useState('')

  const groups = groupReports(checkpoints)
  const folded = groups.some((group) => group.length > 1)
  const only = groups.length === 1 && folded ? asset(checkpoints[0].asset_id) : null

  const checkpoint = (cp: ReconciliationCheckpoint): CheckpointProps => ({
    cp,
    asset: asset(cp.asset_id),
    unverified,
    acknowledging: cp.transaction_id != null && acknowledging === cp.transaction_id,
    note,
    onNoteChange: setNote,
    onStartAcknowledge: () => {
      setAcknowledging(cp.transaction_id ?? null)
      setNote('')
    },
    onCancelAcknowledge: () => setAcknowledging(null),
    onSubmitAcknowledge: () => {
      if (!cp.transaction_id) return
      void onAcknowledge(cp.transaction_id, note.trim() || undefined).then(() => setAcknowledging(null), () => {})
    },
  })
  const fold = (group: ReconciliationCheckpoint[]) => {
    const id = group[0].observation_id
    const open = opened.includes(id)
    return { group, asset: asset(group[0].asset_id), open, onToggle: () => setOpened(open ? opened.filter((o) => o !== id) : [...opened, id]) }
  }

  return (
    <Disclosure title={<>
      <span>Balance history ({checkpoints.length})</span>
      {only && <span className="ml-auto text-xs font-normal text-sub group-open:hidden">{named(only)} unchanged</span>}
    </>}>
      <p className="px-3.5 pb-3.5 text-[0.8125rem] text-sub md:px-5">
        {unverified ? 'These reports show past balances. Differences here do not call for an adjustment.' : INTRO}
        {folded && ' Expand a group to see each report and its date.'}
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
              {groups.map((group) => {
                if (group.length === 1) return <CheckpointRow key={group[0].observation_id} {...checkpoint(group[0])} />
                const folding = fold(group)
                return (
                  <Fragment key={group[0].observation_id}>
                    <tr><td colSpan={7} className="px-5 py-2.5"><Unchanged {...folding} /></td></tr>
                    {folding.open && group.map((cp) => <CheckpointRow key={cp.observation_id} {...checkpoint(cp)} />)}
                  </Fragment>
                )
              })}
            </tbody>
          </table>
        </div>
      ) : (
        // Narrow screens (#512): one stacked entry per observation, so the
        // dates, amounts and the acknowledge form fit without scrolling sideways.
        <ul className="border-t border-line" aria-label="Recorded balances">
          {groups.map((group) => {
            if (group.length === 1) return <CheckpointCard key={group[0].observation_id} {...checkpoint(group[0])} />
            const folding = fold(group)
            return (
              <Fragment key={group[0].observation_id}>
                <li className="border-t border-line px-3.5 py-2.5 first:border-t-0"><Unchanged {...folding} /></li>
                {folding.open && group.map((cp) => <CheckpointCard key={cp.observation_id} {...checkpoint(cp)} />)}
              </Fragment>
            )
          })}
        </ul>
      )}
    </Disclosure>
  )
}

const named = ({ symbol, kind }: QuantityAsset) => kind === 'fiat' ? `${symbol} cash` : symbol

// Unchanged is one line for reports in a row that repeat a matched balance.
function Unchanged({ group, asset, open, onToggle }: { group: ReconciliationCheckpoint[]; asset: QuantityAsset; open: boolean; onToggle: () => void }) {
  const newest = group[0]
  return (
    <div className="flex items-center justify-between gap-3">
      <div className="min-w-0">
        <div className="font-medium text-ink">{named(asset)} · <Quantity value={newest.observed_quantity} asset={asset} /> unchanged</div>
        <div className="text-xs text-sub">
          {sourceLabel(newest.source)} · {formatReportedRange(group[group.length - 1].as_of, newest.as_of)} · {group.length} reports
        </div>
      </div>
      <button type="button" aria-expanded={open} onClick={onToggle} className="link inline-flex min-h-10 shrink-0 items-center gap-2 text-[0.8125rem]">
        {open ? 'Hide reports' : 'View reports'}
        <ChevronDown size={16} aria-hidden="true" className={`transition-transform ${open ? 'rotate-180' : ''}`} />
      </button>
    </div>
  )
}

function recordedAsLabel(kind: string | undefined): string {
  if (kind === 'opening_balance') return 'Opening balance'
  if (kind === 'adjustment') return 'Adjustment'
  return 'Report only'
}

type CheckpointProps = {
  unverified: boolean
  cp: ReconciliationCheckpoint
  asset: QuantityAsset
  acknowledging: boolean
  note: string
  onNoteChange: (v: string) => void
  onStartAcknowledge: () => void
  onCancelAcknowledge: () => void
  onSubmitAcknowledge: () => void
}

function CheckpointRow(props: CheckpointProps) {
  const { cp, asset, acknowledging } = props
  return (
    <>
      <tr className={cp.needs_attention ? 'bg-warn-wash' : undefined}>
        <td className="whitespace-nowrap px-5 py-3">
          <ReportedOn cp={cp} /> · {asset.symbol}
        </td>
        <td className="whitespace-nowrap px-3 py-3 text-sub">{sourceLabel(cp.source)}</td>
        <td className="whitespace-nowrap px-3 py-3 text-right">
          <Quantity value={cp.observed_quantity} asset={asset} />
        </td>
        <td className="whitespace-nowrap px-3 py-3 text-right text-sub">
          <Quantity value={cp.prior_fold} asset={asset} />
        </td>
        <td className="whitespace-nowrap px-3 py-3 text-right">
          <Quantity value={cp.delta} asset={asset} signed />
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
  const { cp, asset, acknowledging } = props
  return (
    <li
      className={`border-t border-line px-3.5 py-3 text-[0.8125rem] first:border-t-0 ${cp.needs_attention ? 'bg-warn-wash' : ''}`}
    >
      <div className="flex items-center justify-between gap-2 text-xs text-sub">
        <span><ReportedOn cp={cp} /> · {asset.symbol}</span>
        {!cp.resolution && <KindChip kind={cp.kind} />}
      </div>
      <dl className="mt-2 grid grid-cols-[1fr_auto] gap-x-3 gap-y-1">
        <dt className="text-sub">{sourceLabel(cp.source)} reported</dt>
        <dd className="text-right font-medium text-ink">
          <Quantity value={cp.observed_quantity} asset={asset} />
        </dd>
        <dt className="text-sub">Your transactions added up to</dt>
        <dd className="text-right text-body">
          <Quantity value={cp.prior_fold} asset={asset} />
        </dd>
        <dt className="text-sub">Difference</dt>
        <dd className="text-right">
          <Quantity value={cp.delta} asset={asset} signed />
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

const ReportedOn = ({ cp }: { cp: ReconciliationCheckpoint }) => <time dateTime={cp.as_of} title={cp.as_of}>{formatReportedAt(cp.as_of)}</time>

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
