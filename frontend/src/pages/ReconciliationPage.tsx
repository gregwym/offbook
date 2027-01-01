import { useEffect, useState } from 'react'
import { Upload } from 'lucide-react'
import { acknowledgeAdjustment, confirmDifference, getReconciliation } from '../api/reconciliation'
import { ActivityEvidence } from '../components/ActivityEvidence'
import { CardStatement } from '../components/CardStatement'
import { ImportTransactionsModal } from '../components/ImportTransactionsModal'
import { BalanceHistory } from '../components/reconciliation/BalanceHistory'
import { countDifferences, openDifferences } from '../components/reconciliation/holdings'
import { StaleNote } from '../components/StaleNote'
import { useAnswer } from '../hooks/useAnswer'
import { unchanged } from '../lib/readCache'
import { CashReports, HoldingReports, SettleAll, type Settling } from '../components/reconciliation/LedgerReports'
import type { QuantityAsset } from '../components/reconciliation/Quantity'
import { StatementDifferenceLine } from '../components/import/BalancePlan'
import { isBrokerage } from '../lib/accountActions'
import { formatReportedAt } from '../lib/reportedBalance'
import type { ReconciliationCheckpoint, ReconciliationReport } from '../types/reconciliation'
import type { Account } from '../types/account'
import { useAssetsStore } from '../store/assetsStore'

type Preview =
  | { kind: 'one'; observationId: number; figures: string }
  | { kind: 'all'; figures: string[] }

// adjustmentFigures names what a preview shows and confirms. A newer report
// with the same figures keeps the preview, even under a newer observation id.
const adjustmentFigures = (cp: ReconciliationCheckpoint) => JSON.stringify([
  cp.asset_id, cp.as_of, cp.difference, cp.current, cp.after, cp.split?.before ?? null, cp.split?.after ?? null,
])

// previewTarget is what the current report can still show for a preview, if anything.
function previewTarget(preview: Preview | null, checkpoints: ReconciliationCheckpoint[]): number | 'all' | null {
  if (!preview) return null
  if (preview.kind === 'all') {
    const figures = checkpoints.map(adjustmentFigures)
    return figures.length === preview.figures.length && figures.every((figure, i) => figure === preview.figures[i]) ? 'all' : null
  }
  const same = checkpoints.filter((cp) => adjustmentFigures(cp) === preview.figures)
  const own = same.find((cp) => cp.observation_id === preview.observationId)
  if (own) return own.observation_id
  return same.length === 1 ? same[0].observation_id : null
}

export function ReconciliationPage({ account, refreshAccount }: { account: Account; refreshAccount: () => void }) {
  const accountId = account.id
  const { assets, loaded, fetch } = useAssetsStore()
  useEffect(() => { if (!loaded) void fetch() }, [fetch, loaded])
  const asset = (id: number): QuantityAsset => id === account.primary_quote_asset_id ? { symbol: account.currency, kind: 'fiat' }
    : account.positions?.find((p) => p.asset_id === id) ?? assets.find((a) => a.id === id) ?? { symbol: `Asset #${id}`, kind: '' }
  const symbol = (id: number) => asset(id).symbol
  const [importing, setImporting] = useState(false)
  const [preview, setPreview] = useState<Preview | null>(null)
  const [posting, setPosting] = useState(false)
  const [notice, setNotice] = useState('')
  const [imports, setImports] = useState(0)
  const answer = useAnswer<ReconciliationReport>(`personal/account/${accountId}/reconciliation`, () => getReconciliation(accountId))
  const { data: report, loading, reload: load } = answer
  const usable = report !== undefined && unchanged(answer)
  const confirmable = report ? openDifferences(report).filter((cp) => cp.can_confirm) : []
  const [previewFor, setPreviewFor] = useState(report)
  if (report !== previewFor) {
    setPreviewFor(report)
    if (previewTarget(preview, confirmable) == null) setPreview(null)
  }
  const shownPreview = usable ? previewTarget(preview, confirmable) : null
  const openPreview = (target: number | 'all' | null) => {
    if (target == null) {
      setPreview(null)
    } else if (target === 'all') {
      setPreview({ kind: 'all', figures: confirmable.map(adjustmentFigures) })
    } else {
      const cp = confirmable.find((c) => c.observation_id === target)
      if (cp) setPreview({ kind: 'one', observationId: cp.observation_id, figures: adjustmentFigures(cp) })
    }
  }
  const [refused, setRefused] = useState<string | null>(null)
  const error = refused ?? (answer.error == null || report ? null
    : answer.error instanceof Error ? answer.error.message : 'Failed to load reconciliation data.')

  const acknowledge = async (transactionId: number, note: string | undefined) => {
    setRefused(null)
    try {
      await acknowledgeAdjustment(transactionId, note)
    } catch (err) {
      setRefused(err instanceof Error ? err.message : 'Failed to acknowledge adjustment.')
      throw err
    }
    await load()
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
      setNotice(done === 1 ? `${cps[0].split ? 'Stock split' : 'Adjustment'} recorded. The ledger has been updated.` : `${done} adjustments recorded. The ledger has been updated.`)
    } catch {
      setNotice(done === 0
        ? 'Could not confirm this difference. Check the updated report before trying again.'
        : `${done} of ${cps.length} adjustments recorded. Check the updated report before confirming the rest.`)
    } finally {
      setPreview(null)
      await load()
      refreshAccount()
      setPosting(false)
    }
  }
  const refresh = () => {
    setPreview(null)
    void load()
    refreshAccount()
  }
  const imported = () => {
    setImports((n) => n + 1)
    refresh()
  }

  const unverified = report?.statement_status === 'unverified'
  const brokerage = isBrokerage(account)
  const fixedAsset = account.account_type === 'fixed_asset'
  const different = report && brokerage ? countDifferences(report, asset) : 0
  const settling: Settling = { accountId, preview: shownPreview, posting, blocked: !usable, onPreview: openPreview, onConfirm: (cps) => void confirm(cps) }

  return (
    <div className="space-y-4">
      <StaleNote answers={[answer]} retry={() => void load()} />
      <section className="card overflow-clip" aria-labelledby="reconciliation-title">
        <div className="flex items-center justify-between gap-2 px-3.5 py-3 md:px-5">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
            <h2 id="reconciliation-title" className="card-title">Ledger and reports</h2>
            {different > 0 && <span className="badge badge-warn">{different === 1 ? '1 difference' : `${different} differences`}</span>}
          </div>
          {!fixedAsset && <button type="button" className="btn btn-sm shrink-0" onClick={() => setImporting(true)}><Upload size={15} /> Import statement</button>}
        </div>
        {confirmable.length > 1 && <SettleAll checkpoints={confirmable} asset={asset} settling={settling} />}
        {report && (brokerage
          ? <HoldingReports report={report} asset={asset} settling={settling} />
          : <CashReports report={report} asset={asset} primary={account.primary_quote_asset_id} settling={settling} />)}
        {loading && !report && <p role="status" className="empty border-t border-line">Loading…</p>}
        {report?.ledger_as_of && (
          <p className="border-t border-line px-3.5 py-3 text-xs text-sub md:px-5">
            Checked {formatReportedAt(report.ledger_as_of)}
          </p>
        )}
      </section>
      {!!report?.statement_differences?.length && (
        <section aria-label="Statement differences" className="note note-warn space-y-1">
          <p className="font-medium">Statement balance differs from your ledger</p>
          <ul className="list-disc space-y-0.5 pl-5 text-xs text-warn">
            {report.statement_differences.map((d, i) => (
              <li key={`${d.day}-${d.kind}-${i}`}><StatementDifferenceLine d={d} currency={account.currency} /></li>
            ))}
          </ul>
        </section>
      )}
      {importing && !fixedAsset && <ImportTransactionsModal initialAccountID={accountId} accounts={[account]} onClose={() => setImporting(false)} onImported={imported} onUndone={imported} />}

      {error && <p role="alert" className="note note-error">{error}</p>}
      {notice && <p role="status" className="note">{notice}</p>}
      {!unverified && account.balance_unconfirmed && (
        <p className="note note-warn">
          {brokerage
            ? 'Some holdings have no reported quantity. Their ledger values are unverified.'
            : 'Opening balance unconfirmed. This total shows recorded transactions only. Import a statement, or a CSV that shows balances, to settle it.'}
        </p>
      )}

      {unverified && (
        <CardStatement account={account} checkpoints={report.checkpoints} onSaved={() => {
          setNotice('Statement confirmed.')
          void load()
          refreshAccount()
        }} />
      )}

      <ActivityEvidence accountId={accountId} imports={imports} currency={account.currency} unit={symbol} changed={refresh} />

      {report && report.checkpoints.length > 0 && (
        <BalanceHistory checkpoints={report.checkpoints} asset={asset} unverified={unverified} onAcknowledge={acknowledge} />
      )}
    </div>
  )
}
