import { isAxiosError } from 'axios'
import { useCallback, useEffect, useState } from 'react'
import { undoChange } from '../../api/changes'
import { updateUserSettings } from '../../api/userSettings'
import {
  applyImprovement, applyOrganize, discardOrganizeRun, dismissImprovement, estimateOrganizeRun, getOrganize, getOrganizeRun, pauseOrganizeRun,
  startOrganizeRun,
} from '../../api/organize'
import { decisions, emptyDraft, forget, hasDecisions, leftText, mergeCategory, transactions, type OrganizeDraft, type OrganizeRow } from '../../lib/organize'
import { clearOrganizeDraft, loadOrganizeDraft, saveOrganizeDraft } from '../../lib/organizeDraft'
import { improvementTitle } from '../../lib/improvements'
import { formatUndone } from '../../lib/ruleChanges'
import type { Improvement, OrganizeEstimate, OrganizeRun, OrganizeView } from '../../types/organize'

export const analysisErrors: Record<string, string> = {
  ANALYSIS_SETTINGS: 'Choose a model and turn on categorization in Settings.',
  ANALYSIS_DENIED: 'The AI provider denied access. Check the API key in Settings.',
  ANALYSIS_REJECTED: 'The AI provider rejected the request. Check the model in Settings.',
  ANALYSIS_LIMITED: 'The AI provider is limiting requests. Wait a minute and try again.',
  ANALYSIS_QUOTA: 'The AI provider account is out of quota.',
  ANALYSIS_TIMEOUT: 'The AI provider timed out.',
  ANALYSIS_TRUNCATED: 'The model hit its output limit. Try another model in Settings.',
  ANALYSIS_INVALID: 'The model returned unusable suggestions.',
  ANALYSIS_UNAVAILABLE: 'Could not reach the AI provider.',
}

function explain(err: unknown, task: string): string {
  const data = isAxiosError<{ code?: string, error?: string }>(err) ? err.response?.data : undefined
  if (analysisErrors[data?.code ?? '']) return analysisErrors[data!.code!]
  if (!isAxiosError(err) || !err.response) return `Could not reach the server to ${task}. Check your connection and try again.`
  return `The server could not ${task}. ${data?.error?.trim().slice(0, 200) || 'Try again.'}`
}

export const active = (run?: OrganizeRun | null) => run?.state === 'running' || run?.state === 'paused'

export type Saved = { receiptId?: number, count: number, skipped: number, refused: { merchant: string, reason: string }[] }

// useOrganize holds everything behind the Organize dialog: what the server
// suggests, what the owner decided so far and the analysis in progress.
export function useOrganize(userId: number, onChange: () => void) {
  const [open, setOpen] = useState(false)
  const [view, setView] = useState<OrganizeView>()
  const [draft, setDraft] = useState<OrganizeDraft>(emptyDraft)
  const [busy, setBusy] = useState('')
  const [message, setMessage] = useState('')
  const [failure, setFailure] = useState<{ text: string, retry: () => void }>()
  const [saved, setSaved] = useState<Saved>()
  // The improvement applied last, which can be undone right here.
  const [improved, setImproved] = useState<{ text: string, receiptId?: number }>()
  const [estimate, setEstimate] = useState<OrganizeEstimate>()
  const [editing, setEditing] = useState(false)
  const run = view?.run

  // attempt runs one request at a time. A failure says what did not work and
  // offers the same step again; nothing the owner chose is lost.
  async function attempt(working: string, task: string, step: () => Promise<void>) {
    setBusy(working)
    setFailure(undefined)
    setMessage('')
    try {
      await step()
      return true
    } catch (err) {
      setFailure({ text: explain(err, task), retry: () => void attempt(working, task, step) })
      return false
    } finally {
      setBusy('')
    }
  }

  const change = useCallback((next: OrganizeDraft) => {
    setDraft(next)
    // Choices outlive this dialog: closing, reloading or a failed request
    // never drops them. Only applying or discarding does.
    saveOrganizeDraft(userId, next)
  }, [userId])

  const load = useCallback(async () => {
    const next = await getOrganize()
    setView(next)
    setDraft(loadOrganizeDraft(userId))
  }, [userId])

  function start() {
    setOpen(true)
    setSaved(undefined)
    setImproved(undefined)
    void attempt('Checking transactions and building choices…', 'load your transactions', load)
  }

  function closePanel() {
    setEstimate(undefined)
    setEditing(false)
  }

  function close() {
    setOpen(false)
    setView(undefined)
    setSaved(undefined)
    closePanel()
    setFailure(undefined)
    setMessage('')
  }

  // Follow an analysis until it stops, then show what it found.
  const following = active(run)
  const paused = run?.state === 'paused'
  useEffect(() => {
    if (!open || !following) return
    let live = true
    let timer: number
    const later = (delay: number) => { timer = window.setTimeout(() => void poll(), delay) }
    async function poll() {
      try {
        const next = await getOrganizeRun()
        if (!live) return
        if (active(next)) {
          setView(v => v && { ...v, run: next })
          later(paused ? 3000 : 1000)
        } else await load()
      } catch {
        if (live) later(3000)
      }
    }
    later(paused ? 3000 : 500)
    return () => {
      live = false
      window.clearTimeout(timer)
    }
  }, [open, following, paused, load])

  const analyze = (everything = false) =>
    attempt('Starting the analysis…', 'start the analysis', async () => {
      const next = await startOrganizeRun(everything)
      closePanel()
      setView(v => v && { ...v, run: next })
      if (!active(next)) await load()
    })

  const offer = () => attempt('Estimating the size of the analysis. This won’t call the model.', 'prepare the analysis', async () => {
    setEstimate(await estimateOrganizeRun())
  })

  // Preferences come first: an analysis started with them follows them.
  const savePreferences = (text: string) => attempt('Saving…', 'save your preferences', async () => {
    if (text !== view!.preferences) await updateUserSettings({ classification_preferences: text })
    if (estimate) {
      setView(v => v && { ...v, preferences: text })
      await analyze(true)
      return
    }
    await load()
    closePanel()
  })

  const pause = () => attempt('', 'pause the analysis', async () => {
    const next = await pauseOrganizeRun()
    if (active(next)) setView(v => v && { ...v, run: next })
    else await load()
  })

  const discard = () => attempt('', 'discard the analysis', async () => {
    await discardOrganizeRun()
    clearOrganizeDraft(userId)
    await load()
  })

  const apply = (rows: OrganizeRow[]) => attempt('Applying…', 'save your choices', async () => {
    const sent = decisions(rows)
    const result = await applyOrganize(sent)
    const refused = new Map((result.refused ?? []).map(r => [r.key, r.reason]))
    const done = rows.filter(r => !refused.has(r.key)).flatMap(r => r.selected)
    const skipped = new Set(result.skipped)
    const rest = forget(draft, done)
    change(rest)
    onChange()
    setView(undefined)
    setImproved(undefined)
    setSaved({
      receiptId: result.receipt_id, count: done.filter(t => !skipped.has(t.id)).length, skipped: skipped.size,
      refused: rows.filter(r => refused.has(r.key)).map(r => ({ merchant: r.group.merchant, reason: refused.get(r.key)! })),
    })
    // Transactions may have changed meanwhile, so the server says what is left.
    // Trying this again does not save again.
    await attempt('Checking what is left…', 'load your transactions', load)
  })

  const undo = (receiptId: number) => attempt('', 'undo the last run', async () => {
    const result = await undoChange(receiptId)
    setSaved(undefined)
    setImproved(undefined)
    onChange()
    await load()
    setMessage(formatUndone(result))
  })

  // answer returns what went wrong, if anything. Someone may have changed the
  // ledger since this list was read; then the list is read again.
  async function answer(task: string, step: () => Promise<void>): Promise<string> {
    try {
      await step()
    } catch (err) {
      const code = isAxiosError<{ code?: string }>(err) ? err.response?.data?.code : undefined
      if (code !== 'SUGGESTION_GONE' && code !== 'SUGGESTION_CHANGED') return explain(err, task)
      setImproved(undefined)
      if (await attempt('Refreshing…', 'load your transactions', load)) {
        setMessage(code === 'SUGGESTION_CHANGED'
          ? 'That suggestion changed, so nothing was applied. Check it and try again.'
          : 'That suggestion no longer applies, so nothing changed.')
      }
    }
    return ''
  }

  const accept = (v: Improvement) => answer('apply this suggestion', async () => {
    const result = await applyImprovement(v.key, v.version)
    if (v.kind === 'merge') change(mergeCategory(draft, v.category_id!, v.target_id!))
    onChange()
    setImproved({ text: `Done: ${improvementTitle(v)}.`, receiptId: result.receipt_id })
    await attempt('Refreshing…', 'load your transactions', load)
  })

  const dismiss = (v: Improvement) => answer('dismiss this suggestion', async () => {
    await dismissImprovement(v.key)
    onChange()
    // Another one may have waited for this answer.
    await attempt('', 'load your transactions', load)
  })

  return {
    open, view, run, draft, change, busy, message, failure, saved, improved, estimate, editing,
    start, close, analyze, offer, edit: () => setEditing(true), closePanel, savePreferences, pause, discard, decided: hasDecisions(draft), apply, undo, accept, dismiss,
    reviewRest: () => setSaved(undefined),
  }
}

// left is how many transactions are still unsettled, once known.
export const savedText = ({ count, skipped }: Saved, left?: number) =>
  (count ? `Saved ${transactions(count)}.` : 'Nothing was saved.') +
  (skipped ? ` ${transactions(skipped)} ${skipped === 1 ? 'was' : 'were'} removed or split in the meantime, so the category was not changed.` : '') +
  (left === undefined ? '' : ` ${leftText(left)}.`)
