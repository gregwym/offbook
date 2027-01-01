import { share } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'
import { type Slice, SliceRows } from './SliceRows'
import { useParts } from './useParts'

// ShareBar shows parts of a whole as one divided bar over their list. The
// headline is the total, or the part being read.
export function ShareBar({ slices, total, totalLabel, currency, rowLabel }: { slices: Slice[]; total: string; totalLabel: string; currency?: string; rowLabel?: (part: { key: string; name: string; amount: string; value: number }, sum: number) => string }) {
  const { parts, sum, on, pick, area } = useParts(slices)
  return (
    <div {...area} className="mt-3">
      <div className="text-xs text-sub">{on ? `${on.name} · ${share(on.value, sum)}` : totalLabel}</div>
      <div className="text-[1.375rem] font-semibold leading-tight tracking-[-0.035em] text-ink"><AmountDisplay amount={on ? on.amount : total} currency={currency} headline /></div>
      <div aria-hidden="true" className="my-4 flex h-2.5 gap-0.5">
        {parts.filter((p) => p.value > 0).map((p) => (
          <span
            key={p.key}
            onMouseEnter={() => pick.hover(p.key)}
            onMouseLeave={() => pick.hover(null)}
            onClick={() => pick.toggle(p.key)}
            // The pressed area is taller than the bar.
            className="relative min-w-1 rounded-[3px] transition-opacity after:absolute after:-inset-y-3 after:inset-x-0"
            style={{ flexGrow: p.value, flexBasis: 0, background: p.color, opacity: on && on !== p ? 0.35 : 1 }}
          />
        ))}
      </div>
      <SliceRows parts={parts} sum={sum} on={on} currency={currency} pick={pick} rowLabel={rowLabel} />
    </div>
  )
}
