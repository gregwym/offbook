import { useRef, useState } from 'react'
import { ChevronRight, X } from 'lucide-react'
import { LoadFailed } from '../LoadFailed'
import { ModalShell } from '../ModalShell'
import { errMsg } from '../../lib/errors'
import type { PeriodChoice } from '../../lib/period'
import type { ReportViewState } from '../../lib/reports'
import {
  defaultSavedViewName,
  reportQueryFromState,
  reportStateFromQuery,
  savedViewPermitted,
  savedViewSummary,
} from '../../lib/reportSavedViews'
import { useAccountViews, useAccountViewsStore } from '../../store/accountViewsStore'
import type { ReportOptions } from '../../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../../types/scope'

type Ask =
  | { kind: 'update'; name: string }
  | { kind: 'rename'; id: number; value: string; error: string }
  | { kind: 'remove'; id: number }
  | { kind: 'unavailable' }

const SAVED_NOTE = 'Saved to your account.'
const INITIAL_NOTE = 'Settings only · Saved to your account.'

// SavedReportsDialog lists the account's saved views for one user and book.
// It saves, opens, renames, updates and removes settings only; every amount
// is recomputed by the page after a view is opened. Each change touches one
// row on the server, so two devices adding views both keep theirs.
export function SavedReportsDialog({ userId, scope, options, optionsFailed = false, onRetryOptions, choice, view, onApply, onClose }: {
  userId: number
  scope: Scope
  // Current options verified by the page when this dialog opened. Null means
  // they are still loading or failed, so no saved view may be shown yet.
  options: ReportOptions | null
  optionsFailed?: boolean
  onRetryOptions?: () => void
  choice: PeriodChoice
  view: ReportViewState
  onApply: (choice: PeriodChoice, view: ReportViewState) => void
  onClose: () => void
}) {
  const views = useAccountViews(userId)
  const allSaved = useAccountViewsStore((s) => s.savedReports)
  const saved = allSaved.filter((item) => item.scope === scope)
  const [note, setNote] = useState(INITIAL_NOTE)
  const [name, setName] = useState(() => defaultSavedViewName(choice, view))
  const [ask, setAsk] = useState<Ask | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const nameRef = useRef<HTMLInputElement>(null)
  const bookName = scope === SCOPE_HOUSEHOLD ? 'Household' : 'Personal'
  const ready = views.ready && views.reportsStatus === 'ready'
  const failed = views.status === 'error' || (views.ready && views.reportsStatus === 'error')

  const mutate = async (action: () => Promise<void>): Promise<boolean> => {
    if (busy) return false
    setBusy(true)
    setError(null)
    try {
      await action()
      return true
    } catch (e) {
      setError(errMsg(e))
      return false
    } finally {
      setBusy(false)
    }
  }

  const store = async (viewName: string, confirmed = false) => {
    const existing = saved.find((item) => item.name === viewName)
    if (!confirmed && existing) {
      setError(null)
      setAsk({ kind: 'update', name: viewName })
      return
    }
    const query = reportQueryFromState(choice, view)
    const ok = await mutate(async () => {
      const state = useAccountViewsStore.getState()
      if (existing) await state.updateReport(userId, existing.id, { query })
      else await state.createReport(userId, { scope, name: viewName, query })
    })
    if (!ok) return
    setNote(SAVED_NOTE)
    setName(defaultSavedViewName(choice, view))
    setAsk(null)
  }

  const saveCurrent = () => {
    const trimmed = name.trim()
    if (!trimmed) {
      nameRef.current?.focus()
      return
    }
    void store(trimmed)
  }

  const confirmRename = async () => {
    if (!ask || ask.kind !== 'rename') return
    const target = saved.find((item) => item.id === ask.id)
    const trimmed = ask.value.trim()
    if (!target || !trimmed || saved.some((item) => item.id !== target.id && item.name === trimmed)) {
      setAsk({ ...ask, error: 'Choose a unique name.' })
      return
    }
    const ok = await mutate(async () => {
      await useAccountViewsStore.getState().updateReport(userId, target.id, { name: trimmed })
    })
    if (!ok) {
      setAsk({ ...ask, value: trimmed, error: '' })
      return
    }
    setNote(SAVED_NOTE)
    setAsk(null)
  }

  const confirmRemove = async () => {
    if (!ask || ask.kind !== 'remove') return
    const target = saved.find((item) => item.id === ask.id)
    if (!target) {
      setAsk(null)
      return
    }
    const ok = await mutate(async () => {
      await useAccountViewsStore.getState().deleteReport(userId, target.id)
    })
    if (!ok) return
    setNote(SAVED_NOTE)
    setAsk(null)
  }

  const load = (id: number) => {
    const report = saved.find((item) => item.id === id)
    if (!report) return
    const state = reportStateFromQuery(report.query)
    if (!options || !savedViewPermitted(state, options)) {
      setAsk({ kind: 'unavailable' })
      return
    }
    onApply(state.choice, state.view)
  }

  if (ask?.kind === 'update') {
    return (
      <ModalShell look="dialog" title="Update saved report?" onClose={() => setAsk(null)} dismissable>
        <div className="sheet-body space-y-2">
          <p className="font-semibold text-ink">{ask.name}</p>
          <p>Replace its settings with the current view?</p>
          {error && <p role="alert" className="note note-error">{error}</p>}
        </div>
        <div className="sheet-foot">
          <button type="button" className="btn" disabled={busy} onClick={() => setAsk(null)}>Cancel</button>
          <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void store(ask.name, true)}>Update</button>
        </div>
      </ModalShell>
    )
  }

  if (ask?.kind === 'rename') {
    return (
      <ModalShell look="dialog" title="Rename report" onClose={() => setAsk(null)} dismissable>
        <form onSubmit={(event) => { event.preventDefault(); void confirmRename() }}>
          <div className="sheet-body space-y-2">
            <label className="block text-sm">
              Name
              <input
                autoFocus
                aria-label="Name"
                className="input mt-1 w-full"
                value={ask.value}
                onChange={(event) => { setError(null); setAsk({ ...ask, value: event.target.value, error: '' }) }}
              />
            </label>
            {ask.error && <p role="alert" className="text-xs text-loss">{ask.error}</p>}
            {error && <p role="alert" className="note note-error">{error}</p>}
          </div>
          <div className="sheet-foot">
            <button type="button" className="btn" disabled={busy} onClick={() => setAsk(null)}>Cancel</button>
            <button type="submit" className="btn btn-primary" disabled={busy}>Rename</button>
          </div>
        </form>
      </ModalShell>
    )
  }

  if (ask?.kind === 'remove') {
    return (
      <ModalShell look="dialog" title="Remove saved report?" onClose={() => setAsk(null)} dismissable>
        <div className="sheet-body">
          <p>Only these view settings will be removed.</p>
          {error && <p role="alert" className="note note-error mt-3">{error}</p>}
        </div>
        <div className="sheet-foot">
          <button type="button" className="btn" disabled={busy} onClick={() => setAsk(null)}>Cancel</button>
          <button type="button" className="btn btn-danger" disabled={busy} onClick={() => void confirmRemove()}>Remove</button>
        </div>
      </ModalShell>
    )
  }

  if (ask?.kind === 'unavailable') {
    return (
      <ModalShell look="dialog" title="Report unavailable" onClose={onClose} dismissable>
        <div className="sheet-body">
          <p>The saved filters are no longer available in this book.</p>
        </div>
      </ModalShell>
    )
  }

  if (failed) {
    return (
      <ModalShell title="Saved reports" sub={`${bookName} · ${note}`} onClose={onClose} dismissable>
        <div className="sheet-body space-y-4">
          <LoadFailed what="saved reports" retry={views.retryReports} />
        </div>
      </ModalShell>
    )
  }
  return (
    <ModalShell title="Saved reports" sub={`${bookName} · ${note}`} onClose={onClose} dismissable>
      <div className="sheet-body space-y-4">
        {!ready ? (
          <p role="status" className="empty">Loading…</p>
        ) : (
          <>
        {error && <p role="alert" className="note note-error">{error}</p>}
        {optionsFailed ? (
          <LoadFailed what="report filters" retry={onRetryOptions ?? (() => {})} />
        ) : options == null ? (
          <p role="status" className="empty">Loading…</p>
        ) : saved.length > 0 ? (
          <ul aria-label="Saved reports" className="divide-y divide-line">
            {saved.map((report) => {
              const state = reportStateFromQuery(report.query)
              const permitted = savedViewPermitted(state, options)
              return (
                <li key={report.id} className="flex items-center gap-1 py-1">
                  {permitted ? (
                    <>
                      <button
                        type="button"
                        className="flex min-h-14 min-w-0 flex-1 items-center gap-2 py-2 text-left"
                        onClick={() => load(report.id)}
                      >
                        <span className="min-w-0 flex-1">
                          <b className="block text-sm font-semibold text-ink">{report.name}</b>
                          <small className="block text-xs text-sub">{savedViewSummary(state, options)}</small>
                        </span>
                        <ChevronRight size={16} aria-hidden="true" className="shrink-0 text-soft" />
                      </button>
                      <button
                        type="button"
                        className="link shrink-0 px-2 py-2 text-xs"
                        onClick={() => { setError(null); setAsk({ kind: 'rename', id: report.id, value: report.name, error: '' }) }}
                      >
                        Rename
                      </button>
                    </>
                  ) : (
                    <span className="min-w-0 flex-1 text-sm text-sub">Unavailable</span>
                  )}
                  <button
                    type="button"
                    aria-label="Remove saved view"
                    className="icon-btn shrink-0"
                    onClick={() => { setError(null); setAsk({ kind: 'remove', id: report.id }) }}
                  >
                    <X size={16} aria-hidden="true" />
                  </button>
                </li>
              )
            })}
          </ul>
        ) : null}

        <hr className="border-t border-line" />
        <form
          className="space-y-3"
          onSubmit={(event) => { event.preventDefault(); saveCurrent() }}
        >
          <label className="block text-sm">
            Name this view
            <input
              ref={nameRef}
              aria-label="Name this view"
              className="input mt-1 w-full"
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
          </label>
          <button type="submit" className="btn btn-primary w-full" disabled={busy}>Save current report</button>
        </form>
          </>
        )}
      </div>
    </ModalShell>
  )
}
