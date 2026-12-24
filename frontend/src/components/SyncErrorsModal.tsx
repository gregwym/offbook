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
        {err && (
          <div className="note note-error mx-5 mt-3">
            {err}
          </div>
        )}
        <div className="sheet-body p-0!">
          {loading && (
            <div className="px-5 py-6 text-center text-sm text-soft">Loading…</div>
          )}
          {!loading && errors.length === 0 && (
            <div className="px-5 py-6 text-center text-sm text-soft">
              All errors resolved.
            </div>
          )}
          {errors.map((row) => (
            <div key={row.id} className="border-b border-line px-5 py-4 last:border-b-0">
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-body">
                      {row.error_code}
                    </span>
                    <span className="text-xs text-sub">
                      <TimeAgo when={row.occurred_at} />
                    </span>
                  </div>
                  <p className="mt-1 text-sm text-ink">{row.error_message}</p>
                  {row.plaid_transaction_id && (
                    <p className="mt-0.5 font-mono text-xs text-sub">
                      txn_id: {row.plaid_transaction_id}
                    </p>
                  )}
                </div>
                <div className="flex shrink-0 gap-2">
                  <button
                    type="button"
                    onClick={() => onRetry(row)}
                    disabled={busyID === row.id}
                    className="btn btn-sm"
                  >
                    {busyID === row.id ? '…' : 'Retry'}
                  </button>
                  <button
                    type="button"
                    onClick={() => onDismiss(row)}
                    disabled={busyID === row.id}
                    className="btn btn-sm"
                  >
                    Dismiss
                  </button>
                </div>
              </div>
              <pre className="mt-2 max-h-48 overflow-auto rounded bg-muted p-2 font-mono text-xs text-ink">
                {JSON.stringify(row.raw_payload, null, 2)}
              </pre>
            </div>
          ))}
        </div>
    </ModalShell>
  )
}
