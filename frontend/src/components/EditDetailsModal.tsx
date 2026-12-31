import { useState } from 'react'
import { updateTransaction } from '../api/transactions'
import { AmountDisplay } from './AmountDisplay'
import { DateDisplay } from './DateDisplay'
import { mergeTags } from '../lib/tags'
import type { TagCount, Transaction, UpdateTransactionInput } from '../types/transaction'
import { ModalShell } from './ModalShell'
import { TagsField } from './transactions/TagsField'

type Props = {
  tx: Transaction
  currency: string
  // The user's tags, to pick from.
  suggestions: TagCount[]
  // showsTotalCost offers "Total cost" for a single-sided inflow of units whose
  // cost is unknown or already filled (#1261).
  showTotalCost?: boolean
  onClose: () => void
  onSaved: () => void
}

const MAX_MERCHANT_LENGTH = 200
const MAX_NOTES_LENGTH = 1000

// EditDetailsModal edits what the user adds to a transaction: its merchant
// name, a note (#569) and tags (#544). A
// merchant the user types is kept when the bank syncs again or a rule renames
// (the backend pins it); a blank merchant hands the name back to the bank.
// Amount, date and category are not edited here — money never changes.
export function EditDetailsModal({ tx, currency, suggestions, showTotalCost = false, onClose, onSaved }: Props) {
  const [merchant, setMerchant] = useState(tx.merchant_name ?? '')
  const [notes, setNotes] = useState(tx.notes ?? '')
  const [totalCost, setTotalCost] = useState(tx.total_cost ?? '')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [tags, setTags] = useState(tx.tags ?? [])
  const [draft, setDraft] = useState('')
  const fromBank = tx.source === 'plaid' || tx.source === 'csv' || tx.source === 'pdf'

  // addTags takes one or more comma-separated tags. It returns the new list, or
  // null when one can't be added.
  const addTags = (text: string): string[] | null => {
    const { next, error: problem } = mergeTags(tags, text, suggestions)
    setError(problem)
    if (!next) return null
    setTags(next)
    setDraft('')
    return next
  }

  const save = async () => {
    // A tag that was typed but not added counts, so "type, then Save" works.
    const nextTags = draft.trim() === '' ? tags : addTags(draft)
    if (!nextTags) return
    // Send only what changed: re-sending an untouched bank merchant would pin
    // it. Blank (not null — null means "leave alone") clears a field.
    const patch: UpdateTransactionInput = {}
    if (merchant.trim() !== (tx.merchant_name ?? '').trim()) patch.merchant_name = merchant.trim()
    if (notes.trim() !== (tx.notes ?? '').trim()) patch.notes = notes.trim()
    if (nextTags.join('\n') !== (tx.tags ?? []).join('\n')) patch.tags = nextTags
    if (showTotalCost) {
      const cost = totalCost.trim()
      if (cost !== (tx.total_cost ?? '')) {
        if (cost === '') {
          if (tx.total_cost != null) patch.clear_total_cost = true
        } else {
          if (!/^\d+(\.\d+)?$/.test(cost)) {
            setError('Total cost must be a number zero or more.')
            return
          }
          patch.total_cost = cost
        }
      }
    }
    if (Object.keys(patch).length === 0) {
      onClose()
      return
    }
    setSaving(true)
    setError(null)
    try {
      await updateTransaction(tx.id, patch)
      onSaved()
      onClose()
    } catch (err) {
      const r = (err as { response?: { data?: { error?: string } } }).response
      setError(r?.data?.error ?? 'Could not save. Check your connection and try again.')
    } finally {
      setSaving(false)
    }
  }

  return (
    <ModalShell
      title="Edit details"
      sub={<><DateDisplay value={tx.transaction_date} /> · <AmountDisplay amount={tx.amount} currency={currency} inflow /></>}
      onClose={onClose}
      closeDisabled={saving}
    >
      <form className="contents" onSubmit={(e) => { e.preventDefault(); void save() }}>
        <div className="sheet-body space-y-5">
          {tx.description && (
            <div>
              <div className="field-label">{fromBank ? 'Bank description' : 'Description'}</div>
              <div className="mt-0.5 wrap-anywhere text-sub">{tx.description}</div>
            </div>
          )}
          <div>
            <label htmlFor="edit-details-merchant" className="field-label">Merchant</label>
            <input
              id="edit-details-merchant"
              aria-describedby="edit-details-merchant-hint"
              value={merchant}
              onChange={(e) => setMerchant(e.target.value)}
              maxLength={MAX_MERCHANT_LENGTH}
              placeholder={fromBank ? 'Use the bank’s name' : 'e.g. Blue Bottle Coffee'}
              className="input mt-1 block w-full"
            />
            <p id="edit-details-merchant-hint" className="mt-1 text-xs text-sub">
              {fromBank
                ? 'Your name stays when the bank syncs again and isn’t changed by rules. Clear it to go back to the bank’s name.'
                : 'Shown in the list and in Top merchants. Rules won’t rename it.'}
            </p>
          </div>
          {showTotalCost && (
            <div>
              <label htmlFor="edit-details-total-cost" className="field-label">Total cost</label>
              <input
                id="edit-details-total-cost"
                aria-describedby="edit-details-total-cost-hint"
                inputMode="decimal"
                value={totalCost}
                onChange={(e) => setTotalCost(e.target.value)}
                placeholder="What this batch cost in total"
                className="input mt-1 block w-full"
              />
              <p id="edit-details-total-cost-hint" className="mt-1 text-xs text-sub">
                What these shares cost in total, in your primary currency. Used for cost basis and after-tax net worth.
              </p>
            </div>
          )}
          <div>
            <label htmlFor="edit-details-notes" className="field-label">Notes</label>
            <textarea
              id="edit-details-notes"
              value={notes}
              onChange={(e) => setNotes(e.target.value)}
              maxLength={MAX_NOTES_LENGTH}
              rows={3}
              placeholder="Add a note for yourself"
              className="input mt-1 block w-full"
            />
          </div>
          {tx.kind !== 'trade_leg' && (
            <TagsField
              tags={tags}
              draft={draft}
              suggestions={suggestions}
              onRemove={(tag) => setTags((all) => all.filter((t) => t !== tag))}
              onDraft={setDraft}
              onAdd={addTags}
            />
          )}
          {error && <div role="alert" className="note note-error">{error}</div>}
        </div>
        <div className="sheet-foot">
          <button type="button" onClick={onClose} className="btn">Cancel</button>
          <button
            type="submit"
            disabled={saving}
            className="btn btn-primary"
          >
            {saving ? 'Saving…' : 'Save'}
          </button>
        </div>
      </form>
    </ModalShell>
  )
}
