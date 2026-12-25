// PartialBadge marks a monetary figure whose valuation is incomplete —
// some balances or prices are unavailable. Always render it
// next to the affected amount; never silently show a partial total.
//
// `label` lets other "something here is incomplete/stale" call sites reuse
// the same amber visual language (e.g. the #365 sync-staleness flag) without
// duplicating the className string.
export function PartialBadge({ title, label }: { title?: string; label?: string }) {
  return (
    <span
      title={
        title ??
        'Partial value. Some balances or prices are unavailable.'
      }
      className="badge badge-warn ml-1.5 cursor-help"
    >
      {label ?? 'partial'}
    </span>
  )
}
