import { useEffect } from 'react'
import { ModalShell } from '../ModalShell'
import { PlaidSourceList } from '../PlaidSourceList'

export function PlaidSourcesModal({ accountID, onClose }: { accountID: number; onClose: () => void }) {
  useEffect(() => {
    const closeOnEscape = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    window.addEventListener('keydown', closeOnEscape)
    return () => window.removeEventListener('keydown', closeOnEscape)
  }, [onClose])
  return (
    <ModalShell sheet aria-labelledby="plaid-sources-title">
      <div className="flex items-center justify-between gap-2 border-b border-gray-200 px-5 py-3">
        <h2 id="plaid-sources-title" className="font-semibold">Plaid sources</h2>
        <button type="button" onClick={onClose} className="min-h-10 px-2 text-sm text-indigo-700">Close</button>
      </div>
      <div className="p-5"><PlaidSourceList accountID={accountID} /></div>
    </ModalShell>
  )
}
