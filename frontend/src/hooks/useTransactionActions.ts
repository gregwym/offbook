import { useCallback, useEffect, useRef, useState } from 'react'
import { useStore } from 'zustand'
import { listTransactions } from '../api/transactions'
import { transactionCount } from '../lib/transactionRows'
import type { TransactionsStore } from '../store/transactionsStore'
import type { BulkEditAction, BulkEditPrior } from '../types/transaction'

export type TransactionActions = ReturnType<typeof useTransactionActions>

type Outcome = { message: string; undo?: () => Promise<void> }

// useTransactionActions reviews and edits rows of the list, one or many at a
// time. It keeps the selection, how many rows still need review, and the last
// outcome with its undo. A failure is shown by the store.
export function useTransactionActions(store: TransactionsStore, needsReview: boolean, syncedAt: string | null) {
  const { filter, fetch, markReviewed, bulkEdit, undoBulkEdit } = useStore(store)
  const [selected, setSelected] = useState<Set<number>>(new Set())
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const [busy, setBusy] = useState(false)
  const [reviewCount, setReviewCount] = useState<number | null>(null)

  // The count follows every filter on screen, so it is exactly what "Needs
  // review" shows. It reads the store when the request is sent, because an
  // action can end after the user has moved to another account, and only the
  // latest request may set it.
  const latest = useRef(0)
  const refreshCount = useCallback(() => {
    const request = ++latest.current
    return listTransactions({ ...store.getState().filter, reviewed: false, limit: 1, offset: 0 })
      .then(({ total }) => { if (request === latest.current) setReviewCount(total) })
      .catch(() => { /* the count stays as it was */ })
  }, [store])
  useEffect(() => { void refreshCount() }, [syncedAt, filter, refreshCount])

  const run = async (action: () => Promise<Outcome | null>) => {
    const startedWith = store.getState().filter
    setBusy(true)
    try {
      setOutcome(await action())
    } catch {
      setOutcome(null)
    } finally {
      setBusy(false)
      void refreshCount()
      // A list loaded for a new filter meanwhile still has the rows as they
      // were before this action.
      if (store.getState().filter !== startedWith) void fetch()
    }
  }

  const review = async (ids: number[], reviewed: boolean, undoing = false): Promise<void> => {
    if (ids.length === 0) return
    await run(async () => {
      await markReviewed(ids, reviewed)
      setSelected(new Set())
      // Rows that go back to review left the open inbox, so load them again.
      if (!reviewed && needsReview) await fetch()
      return undoing ? null : {
        message: `${transactionCount(ids.length)} ${reviewed ? 'marked reviewed' : 'moved back to review'}.`,
        undo: () => review(ids, !reviewed, true),
      }
    })
  }

  const undoEdit = (undo: BulkEditPrior[]) => run(async () => {
    const { restored, kept } = await undoBulkEdit(undo)
    const note = kept > 0 ? ` ${kept} you changed since ${kept === 1 ? 'was kept as it is' : 'were kept as they are'}.` : ''
    return { message: `Undone: ${transactionCount(restored)} restored.${note}` }
  })

  // edit changes the category or visibility of rows. Its undo restores exactly
  // the rows that changed.
  const edit = async (ids: number[], action: BulkEditAction, done: (count: string) => string) => {
    if (ids.length === 0) return
    await run(async () => {
      const { updated, skipped_split: split, undo } = await bulkEdit(ids, action)
      setSelected(new Set())
      const note = split > 0 ? ` ${split} split transaction${split === 1 ? '' : 's'} skipped: set ${split === 1 ? 'its' : 'their'} category on the split lines.` : ''
      return updated === 0
        ? { message: `Nothing to change: the selection already matches.${note}` }
        : { message: `${done(transactionCount(updated))}${note}`, undo: () => undoEdit(undo) }
    })
  }

  return {
    selected, select: (ids: number[]) => setSelected(new Set(ids)),
    toggle: (id: number) => setSelected((prev) => {
      const next = new Set(prev)
      if (!next.delete(id)) next.add(id)
      return next
    }),
    reviewCount, refreshCount,
    busy, review, edit,
    outcome, dismiss: () => setOutcome(null),
  }
}
