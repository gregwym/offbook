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
      await confirmRelink(itemID, {
        review_id: review.account.id,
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
    <ModalShell title="Review connection" aria-label="Review Plaid connection" sub={item.institution_name} onClose={onClose} closeDisabled={loading}>
      <div className="sheet-body space-y-4">
        {error && <p role="alert" className="text-sm text-loss">{error}</p>}
        {review ? (
          <>
            <p className="text-sm text-body">
              {review.account.name}{review.account.mask ? ` ····${review.account.mask}` : ''}
            </p>
            <label className="block text-sm font-medium text-ink">
              Which existing account matches?
              <select
                value={selection}
                onChange={(event) => setSelection(event.target.value)}
                disabled={loading}
                className="input mt-1 block w-full"
              >
                <option value="">Choose a match</option>
                <option value="new">This is a separate account</option>
                {review.accounts.map((row) => (
                  <option key={row.id} value={row.id}>{row.name}{row.last_four ? ` ····${row.last_four}` : ''}</option>
                ))}
              </select>
            </label>
          </>
        ) : (
          <p className="text-sm text-body">{loading ? 'Loading…' : 'No pending matches. You can sync the connection from Settings.'}</p>
        )}
      </div>
      <div className="sheet-foot">
        <button type="button" onClick={onClose} disabled={loading} className="btn">
          Close
        </button>
        {review && (
          <button type="button" onClick={() => void save()} disabled={loading || !selection} className="btn btn-primary">
            Confirm
          </button>
        )}
      </div>
    </ModalShell>
  )
}
