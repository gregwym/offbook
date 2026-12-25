import { useState, type ReactNode } from 'react'
import { describeError } from '../lib/errors'
import { ModalShell } from './ModalShell'

// ConfirmDialog asks once before something that can't be undone. It stays
// open and says why when the action fails.
export function ConfirmDialog({ title, sub, children, action = 'Delete', onConfirm, onClose }: {
  title: string
  sub?: ReactNode
  // What happens, in a sentence.
  children: ReactNode
  action?: string
  onConfirm: () => Promise<unknown>
  onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const confirm = async () => {
    setBusy(true)
    setError(null)
    try {
      await onConfirm()
      onClose()
    } catch (err) {
      setError(describeError(err).message)
      setBusy(false)
    }
  }

  return (
    <ModalShell look="dialog" title={title} sub={sub} onClose={onClose} closeDisabled={busy}>
      <div className="sheet-body space-y-3">
        <div>{children}</div>
        {error && <p role="alert" className="note note-error whitespace-pre-line">{error}</p>}
      </div>
      <div className="sheet-foot">
        <button autoFocus type="button" onClick={onClose} disabled={busy} className="btn">Cancel</button>
        <button type="button" onClick={() => void confirm()} disabled={busy} className="btn btn-danger">{action}</button>
      </div>
    </ModalShell>
  )
}
