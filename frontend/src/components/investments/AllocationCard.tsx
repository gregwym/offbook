import { num, percentText } from '../../lib/money'
import { addDecimal } from '../../lib/decimal'
import { CardHeader } from '../CardHeader'
import { Ring } from '../charts/Donut'
import type { Part } from '../charts/SliceRows'
import { useParts } from '../charts/useParts'
import { RowLink } from '../RowLink'
import { Segmented } from '../Segmented'
import { Whole } from './Change'
import { type Group, type GroupBy, GROUPS, groupsOf, type PortfolioView } from './view'

// More parts than this are told together; the details list them all.
const MOST = 6

export function AllocationCard({ view, by, onBy }: { view: PortfolioView; by: GroupBy; onBy: (by: GroupBy) => void }) {
  const { report, panels } = view
  const groups = groupsOf(report, by)
  return (
    <section aria-label="Allocation" className="card card-pad flex flex-col">
      <CardHeader title="Allocation" detail={{ label: 'Allocation details', onOpen: () => panels.open({ panel: 'allocation' }) }} />
      <Segmented label="Allocation by" value={by} options={GROUPS} onChange={onBy} className="mt-2.5 *:flex-1" />
      <Parts
        key={by}
        by={by}
        groups={groups}
        currency={report.currency}
        onOpen={(g) => panels.open(g == null ? { panel: 'allocation' } : by === 'holding' ? { panel: 'holding', asset: Number(g.id) } : { panel: 'group', group: `${by}:${g.id}` })}
      />
    </section>
  )
}

function Parts({ by, groups, currency, onOpen }: { by: GroupBy; groups: Group[]; currency: string; onOpen: (group: Group | null) => void }) {
  const shown = groups.length > MOST ? groups.slice(0, MOST - 1) : groups
  const rest = groups.slice(shown.length)
  const slices = shown.map((g) => ({ key: g.id, name: g.name, amount: g.value, color: g.color }))
  const { parts, on, pick, area } = useParts(rest.length === 0 ? slices : [...slices, {
    key: 'rest', name: `${rest.length} more`, amount: rest.reduce((sum, g) => addDecimal(sum, g.value), '0'), color: 'var(--color-stroke)',
  }])
  // What is owed counts against the whole, though a ring can't draw it.
  const total = groups.reduce((sum, g) => sum + num(g.value), 0)
  const weight = (p: Part) => (total > 0 ? percentText(num(p.amount) / total) : '—')
  const { caption, one } = GROUPS.find((g) => g.value === by)!
  if (parts.length === 0) return <p className="empty">Nothing with a price in these days.</p>
  return (
    <div {...area} className="flex flex-1 flex-col">
      <div className="grid flex-1 place-items-center py-4">
        <Ring parts={parts} on={on} pick={pick} height={184} className="max-w-46">
          {on ? (
            <>
              <span className="line-clamp-2 text-xs text-sub">{on.name}</span>
              <span className="text-[1.0625rem] font-semibold tracking-tight text-ink"><Whole amount={on.amount} currency={currency} /></span>
              <span className="text-xs text-sub">{weight(on)}</span>
            </>
          ) : (
            <>
              <span className="text-[1.875rem] font-semibold leading-tight tracking-[-0.045em] text-ink">{groups.length}</span>
              <span className="text-xs text-sub">{groups.length === 1 ? one : caption}</span>
            </>
          )}
        </Ring>
      </div>
      <ul>
        {parts.map((p) => (
          <li key={p.key} className="flex items-center">
            <button
              type="button"
              aria-pressed={pick.pinned === p.key}
              onClick={() => pick.toggle(p.key)}
              onMouseEnter={() => pick.hover(p.key)}
              onMouseLeave={() => pick.hover(null)}
              className={`-ml-2 flex min-h-9 min-w-0 flex-1 items-center gap-2.5 rounded-lg px-2 py-1 text-left text-[0.8125rem] pointer-coarse:min-h-11 ${on === p ? 'bg-tint' : ''}`}
            >
              <span className="dot" style={{ background: p.color }} />
              <span className="min-w-0 flex-1 text-body wrap-anywhere">{p.name}</span>
              <span className="text-sub"><Whole amount={p.amount} currency={currency} /></span>
              <span className="w-12 text-right font-semibold text-ink">{weight(p)}</span>
            </button>
            <RowLink onOpen={() => onOpen(shown.find((g) => g.id === p.key) ?? null)} label={p.key === 'rest' ? 'All parts' : `${p.name} details`} />
          </li>
        ))}
      </ul>
    </div>
  )
}
