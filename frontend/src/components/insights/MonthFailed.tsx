import type { MonthView } from './useMonthView'

export function MonthFailed({ view, what }: { view: MonthView; what: string }) {
  return (
    <div className="note note-warn mt-4 flex flex-wrap items-center justify-between gap-3" role="alert">
      <span>Couldn’t load {what} for {view.label}.</span>
      <button type="button" onClick={view.retry} className="btn btn-sm">Retry</button>
    </div>
  )
}
