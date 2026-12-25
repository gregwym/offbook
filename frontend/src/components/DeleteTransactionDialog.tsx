import { useState } from 'react'
import type { Transaction } from '../types/transaction'
import { ModalShell } from './ModalShell'

type Props = {
  tx: Transaction
  // canHide: offer "Hide instead" (a flow row not already hidden or out of
  // spending as a transfer).
  canHide: boolean
  onClose: () => void
  onDelete: () => Promise<void>
  onHide: () => Promise<void>
}

// DeleteTransactionDialog confirms a transaction delete (#696). A row your
// bank synced can be sent again (a pending charge posting, a re-sync), and
// then Organize asks about it, so the dialog says that up front and
// offers Hide, which keeps the row in the balance but out of spending and
// budgets. Manual and imported rows get a plain confirm.
export function DeleteTransactionDialog({ tx, canHide, onClose, onDelete, onHide }: Props) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const synced = tx.source === 'plaid'
  const label = tx.merchant_name || tx.description || 'this transaction'

  const run = async (action: () => Promise<void>, failure: string) => {
    setBusy(true)
    setError(null)
    try {
      await action()
      onClose()
    } catch {
      setError(failure)
      setBusy(false)
    }
  }

  return (
    <ModalShell
      look="dialog"
      title={synced ? 'Delete this bank transaction?' : 'Delete this transaction?'}
      sub={label}
      onClose={onClose}
      closeDisabled={busy}
    >
      <div className="sheet-body space-y-2">
        {synced ? (
          <>
            <p>
              Your bank may send it again{tx.pending ? ' when this pending charge posts' : ', for example on a later sync'}.
              If it does, it comes back so your balance stays right, and <strong>Organize transactions</strong> asks you about it.
            </p>
            {canHide && (
              <p>
                To keep it out of spending and budgets for good, hide it instead.
                Hidden rows still count toward the account balance.
              </p>
            )}
          </>
        ) : (
          <p>It is removed from the account and its balance.</p>
        )}
        {tx.kind === 'trade_leg' && <p>Both sides of the trade are deleted: the asset and the cash.</p>}
        {error && (
          <p role="alert" className="note note-error">{error}</p>
        )}
      </div>
      <div className="sheet-foot">
        <button
          autoFocus
          type="button"
          onClick={onClose}
          disabled={busy}
          className="btn"
        >
          Cancel
        </button>
        {synced && canHide && (
          <button
            type="button"
            onClick={() => void run(onHide, 'Could not hide the transaction. Try again.')}
            disabled={busy}
            className="btn btn-tint"
          >
            Hide instead
          </button>
        )}
        <button
          type="button"
          onClick={() => void run(onDelete, 'Could not delete the transaction. Try again.')}
          disabled={busy}
          className="btn btn-danger"
        >
          Delete
        </button>
      </div>
    </ModalShell>
  )
}
