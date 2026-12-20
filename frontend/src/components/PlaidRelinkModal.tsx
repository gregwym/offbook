import { useEffect, useState } from 'react'
import { confirmRelink, getRelinkReview, needsPlaidRelinkReview, syncItem } from '../api/plaid'
import type { PlaidItem, PlaidRelinkReview } from '../types/plaid'
import { ModalShell } from './ModalShell'

export function PlaidRelinkModal({ item, onClose }: { item: PlaidItem; onClose: () => void }) {
  const itemID = item.plaid_item_id
  const [review, setReview] = useState<PlaidRelinkReview | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [selection, setSelection] = useState('')

  useEffect(() => {
    let mounted = true
    void getRelinkReview(itemID)
      .then((entry) => { if (mounted) setReview(entry) })
      .catch(() => { if (mounted) setError('Could not load the pending match.') })
      .finally(() => { if (mounted) setLoading(false) })
    return () => { mounted = false }
  }, [itemID])

  const save = async () => {
    if (!review || !selection) return
    setLoading(true)
    setError('')
    try {
      const reviewID = review.kind === 'account' ? review.account.id : review.transaction.id
      await confirmRelink(itemID, {
        kind: review.kind,
        review_id: reviewID,
        ...(selection === 'new' ? { new: true } : { match_id: Number(selection) }),
      })
      setSelection('')
      const next = await getRelinkReview(itemID)
      if (next) {
        setReview(next)
      } else {
        try {
          await syncItem(itemID)
          onClose()
        } catch (err) {
          if (!needsPlaidRelinkReview(err)) throw err
          setReview(await getRelinkReview(itemID))
        }
      }
    } catch {
      setError('Could not finish the review. Close this window and try the connection again.')
    } finally {
      setLoading(false)
    }
  }

  return (
    <ModalShell aria-label="Review Plaid connection" sheet>
      <div className="space-y-4 p-5">
        <header>
          <h3 className="text-lg font-medium text-gray-900">Review connection</h3>
          <p className="text-sm text-gray-500">{item.institution_name}</p>
        </header>
        {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
        {review ? (
          <>
            <p className="text-sm text-gray-700">
              {review.account.name}{review.account.mask ? ` ····${review.account.mask}` : ''}
            </p>
            {review.kind === 'transaction' && (
              <p className="text-sm text-gray-700">
                {review.transaction.date.slice(0, 10)} · {review.transaction.description} · {review.transaction.amount} {review.account.currency}
              </p>
            )}
            <label className="block text-sm font-medium text-gray-800">
              {review.kind === 'account' ? 'Which existing account matches?' : 'Which existing transaction matches?'}
              <select
                value={selection}
                onChange={(event) => setSelection(event.target.value)}
                disabled={loading}
                className="mt-1 block min-h-[44px] w-full rounded-md border border-gray-300 px-2"
              >
                <option value="">Choose a match</option>
                <option value="new">{review.kind === 'account' ? 'This is a separate account' : 'This is a separate transaction'}</option>
                {review.kind === 'account'
                  ? review.accounts?.map((row) => (
                    <option key={row.id} value={row.id}>{row.name}{row.last_four ? ` ····${row.last_four}` : ''}</option>
                  ))
                  : review.transactions?.map((row) => (
                    <option key={row.id} value={row.id}>
                      {row.transaction_date.slice(0, 10)} · {row.description} · {row.amount}{row.notes ? ` · ${row.notes}` : ''}
                    </option>
                  ))}
              </select>
            </label>
          </>
        ) : (
          <p className="text-sm text-gray-700">{loading ? 'Loading…' : 'No pending matches. You can sync the connection from Settings.'}</p>
        )}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} disabled={loading} className="min-h-[44px] rounded-md border border-gray-300 px-3 text-sm">
            Close
          </button>
          {review && (
            <button type="button" onClick={() => void save()} disabled={loading || !selection} className="min-h-[44px] rounded-md bg-indigo-600 px-3 text-sm text-white hover:bg-indigo-700 disabled:opacity-50">
              Confirm
            </button>
          )}
        </div>
      </div>
    </ModalShell>
  )
}
