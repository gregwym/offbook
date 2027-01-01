import { useCallback, useEffect, useState } from 'react'
import { Upload } from 'lucide-react'
import { acknowledgeAdjustment, confirmDifference, getReconciliation } from '../api/reconciliation'
import { ActivityEvidence } from '../components/ActivityEvidence'
import { CardStatement } from '../components/CardStatement'
import { ImportTransactionsModal } from '../components/ImportTransactionsModal'
import { BalanceHistory } from '../components/reconciliation/BalanceHistory'
import { countDifferences, openDifferences } from '../components/reconciliation/holdings'
import { CashReports, HoldingReports, SettleAll, type Settling } from '../components/reconciliation/LedgerReports'
import type { QuantityAsset } from '../components/reconciliation/Quantity'
import { StatementDifferenceLine } from '../components/import/BalancePlan'
import { isBrokerage } from '../lib/accountActions'
import { formatReportedAt } from '../lib/reportedBalance'
import type { ReconciliationCheckpoint, ReconciliationReport } from '../types/reconciliation'
import type { Account } from '../types/account'
import { useAssetsStore } from '../store/assetsStore'

export function ReconciliationPage({ account, refreshAccount }: { account: Account; refreshAccount: () => void }) {
  const accountId = account.id
  const { assets, loaded, fetch } = useAssetsStore()
  useEffect(() => { if (!loaded) void fetch() }, [fetch, loaded])
  const asset = (id: number): QuantityAsset => id === account.primary_quote_asset_id ? { symbol: account.currency, kind: 'fiat' }
    : account.positions?.find((p) => p.asset_id === id) ?? assets.find((a) => a.id === id) ?? { symbol: `Asset #${id}`, kind: '' }
  const symbol = (id: number) => asset(id).symbol
  const [importing, setImporting] = useState(false)
  const [preview, setPreview] = useState<Settling['preview']>(null)
  const [posting, setPosting] = useState(false)
  const [notice, setNotice] = useState('')
  const [imports, setImports] = useState(0)
  const [report, setReport] = useState<ReconciliationReport | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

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

  const acknowledge = async (transactionId: number, note: string | undefined) => {
    try {
      await acknowledgeAdjustment(transactionId, note)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to acknowledge adjustment.')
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
      setReport(null)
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
  const confirmable = report ? openDifferences(report).filter((cp) => cp.can_confirm) : []
  const different = report && brokerage ? countDifferences(report, asset) : 0
  const settling: Settling = { accountId, preview, posting, onPreview: setPreview, onConfirm: (cps) => void confirm(cps) }

  return (
    <div className="space-y-4">
      <section className="card overflow-clip" aria-labelledby="reconciliation-title">
        <div className="flex items-center justify-between gap-2 px-3.5 py-3 md:px-5">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
            <h2 id="reconciliation-title" className="card-title">Ledger and reports</h2>
            {different > 0 && <span className="badge badge-warn">{different === 1 ? '1 difference' : `${different} differences`}</span>}
          </div>
          <button type="button" className="btn btn-sm shrink-0" onClick={() => setImporting(true)}><Upload size={15} /> Import statement</button>
        </div>
        {confirmable.length > 1 && <SettleAll checkpoints={confirmable} asset={asset} settling={settling} />}
        {report && (brokerage
          ? <HoldingReports report={report} asset={asset} settling={settling} />
          : <CashReports report={report} asset={asset} primary={account.primary_quote_asset_id} settling={settling} />)}
        {loading && <p role="status" className="empty border-t border-line">Loading…</p>}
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
      {importing && <ImportTransactionsModal initialAccountID={accountId} accounts={[account]} onClose={() => setImporting(false)} onImported={imported} onUndone={imported} />}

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
        <CardStatement key={account.id} account={account} checkpoints={report.checkpoints} onSaved={() => {
          setNotice('Statement confirmed.')
          void load()
          refreshAccount()
        }} />
      )}

      <ActivityEvidence key={accountId} accountId={accountId} imports={imports} currency={account.currency} unit={symbol} changed={refresh} />

      {report && report.checkpoints.length > 0 && (
        <BalanceHistory checkpoints={report.checkpoints} asset={asset} unverified={unverified} onAcknowledge={acknowledge} />
      )}
    </div>
  )
}
