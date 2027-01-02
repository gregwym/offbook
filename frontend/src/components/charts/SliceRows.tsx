import type { ReactNode } from 'react'
import { share } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'
import { RowLink } from '../RowLink'

// One part of a whole. `to` or `onOpen` leads to what is behind it.
// `unshared` keeps a part in the list and selectable while leaving it out of
// the bar and the share denominator, such as Debt in asset allocation (#1357).
export type Slice = { key: string; name: string; amount: string; color?: string; note?: ReactNode; to?: string; onOpen?: () => void; unshared?: boolean }
export type Part = Slice & { value: number; color: string }

// SliceRows lists the parts of a chart. A row reads its part in the chart; the
// arrow at its end opens it.
export function SliceRows({ parts, sum, on, currency, pick, rowLabel }: { parts: Part[]; sum: number; on?: Part; currency?: string; pick: Pick; rowLabel?: (part: Part, sum: number) => string }) {
  const linked = parts.some((p) => p.to || p.onOpen)
  return (
    <ul className="min-w-0">
      {parts.map((p) => (
        <li key={p.key} className="flex items-center">
          <button
            type="button"
            aria-label={rowLabel?.(p, sum)}
            aria-pressed={pick.pinned === p.key}
            onClick={() => pick.toggle(p.key)}
            onMouseEnter={() => pick.hover(p.key)}
            onMouseLeave={() => pick.hover(null)}
            className={`-ml-2 flex min-h-9 min-w-0 flex-1 items-center gap-2.5 rounded-lg px-2 py-1 text-left text-[0.8125rem] pointer-coarse:min-h-11 ${on === p ? 'bg-tint' : ''}`}
          >
            <span className="dot" style={{ background: p.color }} />
            <span className="min-w-0 flex-1 truncate text-body">{p.name}</span>
            <span className="text-right font-medium text-ink">
              <AmountDisplay amount={p.amount} currency={currency} />
              {p.note}
            </span>
            {p.unshared
              ? <span className="w-9 md:@max-md:hidden" aria-hidden="true" />
              : <span className="w-9 text-right text-xs text-sub md:@max-md:hidden">{share(p.value, sum)}</span>}
          </button>
          {p.to ? <RowLink to={p.to} label={`${p.name} transactions`} /> : p.onOpen ? <RowLink onOpen={p.onOpen} label={p.name} /> : linked && <span className="-mr-1.5 w-8.5 shrink-0" />}
        </li>
      ))}
    </ul>
  )
}

export type Pick = { pinned: string | null; hover: (key: string | null) => void; toggle: (key: string) => void }
