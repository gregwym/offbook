import { useCallback, useState } from 'react'
import { useStore } from 'zustand'
import { transactionCount } from '../lib/transactionRows'
import type { TransactionsStore } from '../store/transactionsStore'
import type { BulkEditAction } from '../types/transaction'

export type TransactionActions = ReturnType<typeof useTransactionActions>

type Outcome = { message: string; undo?: () => Promise<void> }

// useTransactionActions edits the selected rows of the list together. It keeps
// the selection and the last outcome with its undo. A successful edit leaves
// selection mode through `onEditDone`. A failure is shown by the store, and an
// undo that failed can be tried again.
export function useTransactionActions(store: TransactionsStore, onEditDone?: () => void) {
  const { bulkEdit, undo } = useStore(store)
  const [selected, setSelected] = useState<Set<number>>(new Set())
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const [busy, setBusy] = useState(false)

  const run = async (action: () => Promise<Outcome | null>) => {
    setBusy(true)
    try {
      setOutcome(await action())
    } catch {
      // The store says what went wrong.
    } finally {
      setBusy(false)
    }
  }

  const undoEdit = (receiptID: number) => run(async () => {
    const { restored, kept } = await undo(receiptID)
    const note = kept > 0 ? ` ${kept} you changed since ${kept === 1 ? 'was kept as it is' : 'were kept as they are'}.` : ''
    return { message: `Undone: ${transactionCount(restored)} restored.${note}` }
  })

  // edit changes the category or visibility of rows. Its undo restores exactly
  // the rows that changed.
  const edit = async (ids: number[], action: BulkEditAction, done: (count: string) => string) => {
    if (ids.length === 0) return
    setOutcome(null)
    await run(async () => {
      const { updated, skipped_split: split, receipt_id: receiptID } = await bulkEdit(ids, action)
      setSelected(new Set())
      onEditDone?.()
      const note = split > 0 ? ` ${split} split transaction${split === 1 ? '' : 's'} skipped: set ${split === 1 ? 'its' : 'their'} category on the split lines.` : ''
      return !receiptID
        ? { message: `Nothing to change: the selection already matches.${note}` }
        : { message: `${done(transactionCount(updated))}${note}`, undo: () => undoEdit(receiptID) }
    })
  }

  const select = useCallback((ids: number[]) => setSelected(new Set(ids)), [])
  const toggle = useCallback((id: number) => setSelected((prev) => {
    const next = new Set(prev)
    if (!next.delete(id)) next.add(id)
    return next
  }), [])

  return {
    selected, select, toggle,
    busy, edit,
    outcome, dismiss: () => setOutcome(null),
  }
}
