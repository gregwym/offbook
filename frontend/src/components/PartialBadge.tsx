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
      className="ml-1.5 inline-flex cursor-help items-center rounded border border-amber-200 bg-amber-50 px-1 py-px align-middle text-[10px] font-medium leading-4 text-amber-700"
    >
      {label ?? 'partial'}
    </span>
  )
}
