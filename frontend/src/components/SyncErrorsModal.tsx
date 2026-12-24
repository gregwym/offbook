import { useCallback, useEffect, useState } from 'react'
import { dismissSyncError, listSyncErrors, retrySyncError } from '../api/plaid'
import { errMsg } from '../lib/errors'
import type { PlaidItem, PlaidSyncError } from '../types/plaid'
import { ModalShell } from './ModalShell'
import { TimeAgo } from './TimeAgo'

export function SyncErrorsModal({ item, onClose }: { item: PlaidItem; onClose: () => void }) {
  const [errors, setErrors] = useState<PlaidSyncError[]>([])
  const [loading, setLoading] = useState(true)
  const [busyID, setBusyID] = useState<number | null>(null)
  const [err, setErr] = useState<string | null>(null)

  const load = useCallback(() => {
    return listSyncErrors(item.plaid_item_id, 'unresolved')
      .then((r) => {
        setErrors(r.errors)
        setErr(null)
      })
      .catch((e: unknown) => setErr(errMsg(e)))
      .finally(() => setLoading(false))
  }, [item.plaid_item_id])

  useEffect(() => {
    // setState only fires inside then/catch/finally — effect body is sync-pure.
    void load()
  }, [load])

  const reload = useCallback(async () => {
    setLoading(true)
    await load()
  }, [load])

  const onRetry = async (row: PlaidSyncError) => {
    setBusyID(row.id)
    try {
      await retrySyncError(row.id)
      await reload()
    } catch (e) {
      setErr(errMsg(e))
    } finally {
      setBusyID(null)
    }
  }

  const onDismiss = async (row: PlaidSyncError) => {
    setBusyID(row.id)
    try {
      await dismissSyncError(row.id)
      await reload()
    } catch (e) {
      setErr(errMsg(e))
    } finally {
      setBusyID(null)
    }
  }

  return (
    <ModalShell
      size="lg"
      dismissable
      title="Sync errors"
      sub={item.institution_name ?? item.plaid_item_id}
      onClose={onClose}
    >
      {err && <p role="alert" className="note note-error mx-5 mt-4">{err}</p>}
      <div className="sheet-body p-0!">
        {errors.length === 0 && <p className="empty">{loading ? 'Loading…' : 'All errors resolved.'}</p>}
        {errors.map((row) => (
          <div key={row.id} className="space-y-3 border-b border-line px-5 py-4 last:border-b-0">
            <div>
              <p className="font-medium text-ink">{row.error_message}</p>
              <p className="mt-0.5 text-xs text-sub">
                {row.error_code} · <TimeAgo when={row.occurred_at} />
                {row.plaid_transaction_id && <> · txn_id: {row.plaid_transaction_id}</>}
              </p>
            </div>
            <details>
              <summary className="cursor-pointer text-[0.8125rem] text-sub">Original record</summary>
              <pre className="inset mt-2 max-h-48 overflow-auto font-mono text-xs text-ink">{JSON.stringify(row.raw_payload, null, 2)}</pre>
            </details>
            <div className="flex gap-2">
              <button type="button" onClick={() => onRetry(row)} disabled={busyID === row.id} className="btn btn-sm">{busyID === row.id ? '…' : 'Retry'}</button>
              <button type="button" onClick={() => onDismiss(row)} disabled={busyID === row.id} className="btn btn-sm btn-ghost">Dismiss</button>
            </div>
          </div>
        ))}
      </div>
    </ModalShell>
  )
}
