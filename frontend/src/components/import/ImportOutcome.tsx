import { isUnread } from './importFile'
import type { ImportResult } from '../../types/transaction'

// ImportOutcome stays after an import that left something out, so the owner can
// see what is missing instead of finding out later.
export function ImportOutcome({ result }: { result: ImportResult }) {
  const rows = result.rows.filter(isUnread)
  const positions = (result.positions ?? []).filter(isUnread)
  const count = result.inserted_count
  const saved = count > 0 ? `Imported ${count} transaction${count === 1 ? '' : 's'}.` : 'Statement saved.'
  return (
    <section aria-label="Import result" className="space-y-2 text-sm">
      <p role="status" className="rounded-md border border-emerald-200 bg-emerald-50 px-3 py-2 text-emerald-900">
        {saved}
      </p>
      <div role="region" aria-labelledby="not-imported" className="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-amber-950">
        <p id="not-imported" className="font-medium">Not imported</p>
        <ul className="mt-1 list-disc space-y-0.5 pl-5 [overflow-wrap:anywhere]">
          {rows.map((row) => <li key={`row-${row.line}`}>{row.page ? `Page ${row.page}, line` : 'Line'} {row.line}{row.description && ` · ${row.description}`} · {row.error}</li>)}
          {positions.map((p) => <li key={`holding-${p.line}`}>{p.symbol || `Holding ${p.line}`} · {p.error}</li>)}
        </ul>
        <p className="mt-2 text-xs">Fix the file and import it again, or add these by hand. Rows already imported won’t be duplicated.</p>
      </div>
    </section>
  )
}
