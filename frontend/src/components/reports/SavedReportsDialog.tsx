import { useRef, useState } from 'react'
import { ChevronRight, X } from 'lucide-react'
import { LoadFailed } from '../LoadFailed'
import { ModalShell } from '../ModalShell'
import type { PeriodChoice } from '../../lib/period'
import type { ReportViewState } from '../../lib/reports'
import {
  defaultSavedViewName,
  readSavedReports,
  reportQueryFromState,
  reportStateFromQuery,
  savedViewPermitted,
  savedViewSummary,
  writeSavedReports,
  type SavedReport,
} from '../../lib/reportSavedViews'
import type { ReportOptions } from '../../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../../types/scope'

type Ask =
  | { kind: 'update'; name: string }
  | { kind: 'rename'; index: number; value: string; error: string }
  | { kind: 'remove'; index: number }
  | { kind: 'unavailable' }

const SAVED_NOTE = 'Saved in this browser.'
const SESSION_NOTE = 'Saved for this session only.'
const INITIAL_NOTE = 'Settings only · Saved in this browser.'

// SavedReportsDialog lists this browser's saved views for one user and book.
// It saves, opens, renames, updates and removes settings only; every amount
// is recomputed by the page after a view is opened.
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
  const [saved, setSaved] = useState<SavedReport[]>(() => readSavedReports(userId, scope))
  const [note, setNote] = useState(INITIAL_NOTE)
  const [name, setName] = useState(() => defaultSavedViewName(choice, view))
  const [ask, setAsk] = useState<Ask | null>(null)
  const nameRef = useRef<HTMLInputElement>(null)
  const bookName = scope === SCOPE_HOUSEHOLD ? 'Household' : 'Personal'

  // Every write starts from the latest stored list so a save, rename or
  // remove here never overwrites another tab's saved view.
  const store = (viewName: string) => {
    const report: SavedReport = { name: viewName, query: reportQueryFromState(choice, view, scope) }
    const latest = readSavedReports(userId, scope)
    const next = [report, ...latest.filter((item) => item.name !== viewName)]
    const ok = writeSavedReports(userId, scope, next)
    setSaved(next)
    setNote(ok ? SAVED_NOTE : SESSION_NOTE)
    setName(defaultSavedViewName(choice, view))
    setAsk(null)
  }

  const saveCurrent = () => {
    const trimmed = name.trim()
    if (!trimmed) {
      nameRef.current?.focus()
      return
    }
    if (saved.some((item) => item.name === trimmed)) {
      setAsk({ kind: 'update', name: trimmed })
      return
    }
    store(trimmed)
  }

  const confirmRename = () => {
    if (!ask || ask.kind !== 'rename') return
    const target = saved[ask.index]
    const trimmed = ask.value.trim()
    const latest = readSavedReports(userId, scope)
    if (
      !target
      || !trimmed
      || latest.some((item) => item.name === trimmed && item.name !== target.name)
    ) {
      setAsk({ ...ask, error: 'Choose a unique name.' })
      return
    }
    const next = latest.map((item) => item.name === target.name ? { ...item, name: trimmed } : item)
    const ok = writeSavedReports(userId, scope, next)
    setSaved(next)
    setNote(ok ? SAVED_NOTE : SESSION_NOTE)
    setAsk(null)
  }

  const confirmRemove = () => {
    if (!ask || ask.kind !== 'remove') return
    const target = saved[ask.index]
    if (!target) return
    const next = readSavedReports(userId, scope).filter((item) => item.name !== target.name)
    const ok = writeSavedReports(userId, scope, next)
    setSaved(next)
    setNote(ok ? SAVED_NOTE : SESSION_NOTE)
    setAsk(null)
  }

  const load = (index: number) => {
    const report = saved[index]
    if (!report) return
    const state = reportStateFromQuery(report.query, scope)
    if (!options || !savedViewPermitted(state, scope, options)) {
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
        </div>
        <div className="sheet-foot">
          <button type="button" className="btn" onClick={() => setAsk(null)}>Cancel</button>
          <button type="button" className="btn btn-primary" onClick={() => store(ask.name)}>Update</button>
        </div>
      </ModalShell>
    )
  }

  if (ask?.kind === 'rename') {
    return (
      <ModalShell look="dialog" title="Rename report" onClose={() => setAsk(null)} dismissable>
        <form onSubmit={(event) => { event.preventDefault(); confirmRename() }}>
          <div className="sheet-body space-y-2">
            <label className="block text-sm">
              Name
              <input
                autoFocus
                aria-label="Name"
                className="input mt-1 w-full"
                value={ask.value}
                onChange={(event) => setAsk({ ...ask, value: event.target.value, error: '' })}
              />
            </label>
            {ask.error && <p role="alert" className="text-xs text-loss">{ask.error}</p>}
          </div>
          <div className="sheet-foot">
            <button type="button" className="btn" onClick={() => setAsk(null)}>Cancel</button>
            <button type="submit" className="btn btn-primary">Rename</button>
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
        </div>
        <div className="sheet-foot">
          <button type="button" className="btn" onClick={() => setAsk(null)}>Cancel</button>
          <button type="button" className="btn btn-danger" onClick={confirmRemove}>Remove</button>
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

  return (
    <ModalShell title="Saved reports" sub={`${bookName} · ${note}`} onClose={onClose} dismissable>
      <div className="sheet-body space-y-4">
        {optionsFailed ? (
          <LoadFailed what="report filters" retry={onRetryOptions ?? (() => {})} />
        ) : options == null ? (
          <p role="status" className="empty">Loading…</p>
        ) : saved.length > 0 ? (
          <ul aria-label="Saved reports" className="divide-y divide-line">
            {saved.map((report, index) => {
              const state = reportStateFromQuery(report.query, scope)
              const permitted = savedViewPermitted(state, scope, options)
              return (
                <li key={index} className="flex items-center gap-1 py-1">
                  {permitted ? (
                    <>
                      <button
                        type="button"
                        className="flex min-h-14 min-w-0 flex-1 items-center gap-2 py-2 text-left"
                        onClick={() => load(index)}
                      >
                        <span className="min-w-0 flex-1">
                          <b className="block text-sm font-semibold text-ink">{report.name}</b>
                          <small className="block text-xs text-sub">{savedViewSummary(state, scope, options)}</small>
                        </span>
                        <ChevronRight size={16} aria-hidden="true" className="shrink-0 text-soft" />
                      </button>
                      <button
                        type="button"
                        className="link shrink-0 px-2 py-2 text-xs"
                        onClick={() => setAsk({ kind: 'rename', index, value: report.name, error: '' })}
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
                    onClick={() => setAsk({ kind: 'remove', index })}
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
          <button type="submit" className="btn btn-primary w-full">Save current report</button>
        </form>
      </div>
    </ModalShell>
  )
}
