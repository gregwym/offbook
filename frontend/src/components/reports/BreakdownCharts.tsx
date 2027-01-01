import { useState } from 'react'
import { AmountDisplay } from '../AmountDisplay'
import { CategoryExpandButton, CategoryExpandSpacer } from '../CategoryExpandButton'
import { useMinWidth } from '../../hooks/useMinWidth'
import { moneyScale, moneyText } from '../../lib/money'
import { INTERVALS } from '../../lib/period'
import type { ReportBarLayout } from '../../lib/reports'
import type {
  BreakdownGroupRow,
  BreakdownSelection,
  BreakdownTrend,
  BreakdownTrendPart,
  DonutModel,
  TreemapTile,
} from '../../lib/reportsBreakdown'
import type { ReportSummary } from '../../types/reports'

const titleFor = (side: 'income' | 'spending'): string => side === 'income' ? 'Income' : 'Spending'
const PLOT_HEIGHT = 228

// BreakdownRankList is the ranked list shared by Rank, the side of Donut and
// the card below Treemap and Trend. Net refunds stay in their signed row.
export function BreakdownRankList({ rows, side, currency, selectedKey, onSelect, onToggle, showLead }: {
  rows: BreakdownGroupRow[]
  side: 'income' | 'spending'
  currency: string
  selectedKey: string | null
  onSelect: (selection: BreakdownSelection) => void
  onToggle?: (groupKey: string) => void
  showLead?: boolean
}) {
  const max = Math.max(1, ...rows.map((row) => Math.abs(row.value)))
  return (
    <ul aria-label={`${titleFor(side)} ranking`} className="mt-2">
      {rows.map((row) => {
        const active = selectedKey === row.selection.key
        const heading = row.expandable === true
        return (
          <li key={row.key} className={`border-t border-line first:border-t-0 ${row.depth === 1 ? 'pl-4' : ''}`}>
            <div className="flex items-center gap-0.5">
              {heading
                ? <CategoryExpandButton expanded={row.expanded === true} name={row.name} onToggle={() => onToggle?.(row.groupKey)} />
                : row.depth === 1 || showLead ? <CategoryExpandSpacer /> : null}
              <button
                type="button"
                aria-pressed={active}
                aria-label={`${row.name} ${moneyText(row.amount, currency)} in ${side}`}
                onClick={() => onSelect(row.selection)}
                className={`flex min-h-11 min-w-0 flex-1 items-center gap-2.5 rounded-lg px-1.5 py-1.5 text-left text-[0.8125rem] ${
                  active ? 'bg-tint' : ''
                }`}
              >
                <span className="dot shrink-0" style={{ background: row.color }} aria-hidden="true" />
                <span className="min-w-0 flex-1 break-words text-body">{row.name}</span>
                <span className="hidden h-2 w-[19%] shrink-0 overflow-hidden rounded-full bg-muted sm:block sm:w-[23%]" aria-hidden="true">
                  <span
                    className="block h-full rounded-full"
                    style={{ background: row.negative ? 'var(--color-loss)' : row.color, width: `${100 * Math.min(1, Math.abs(row.value) / max)}%` }}
                  />
                </span>
                <span className="hidden w-10 shrink-0 text-right text-xs text-sub sm:block">{row.share ?? ''}</span>
                <AmountDisplay amount={row.amount} currency={currency} className="min-w-16 shrink-0 text-right font-medium text-ink" />
              </button>
            </div>
          </li>
        )
      })}
    </ul>
  )
}

// BreakdownDonut draws only positive groups as ring slices. The ranking
// beside it keeps net refunds separate and both share one selection.
export function BreakdownDonut({ model, rows, side, currency, selectedKey, onSelect, onToggle, showLead }: {
  model: DonutModel
  rows: BreakdownGroupRow[]
  side: 'income' | 'spending'
  currency: string
  selectedKey: string | null
  onSelect: (selection: BreakdownSelection) => void
  onToggle?: (groupKey: string) => void
  showLead?: boolean
}) {
  const [focusedKey, setFocusedKey] = useState<string | null>(null)
  return (
    <div className="mt-3 grid items-center gap-4 md:grid-cols-[minmax(0,42%)_minmax(0,1fr)]">
      <div role="group" aria-label={`${titleFor(side)} donut`} className="mx-auto w-full max-w-[230px] md:max-w-[310px]">
        <svg viewBox="0 0 300 300" className="block h-auto w-full">
          {model.slices.map(({ row, fraction, offset }) => {
            const selected = selectedKey === row.selection.key
            const focused = focusedKey === row.key
            const dim = selectedKey != null && !selected
            const dash = `${fraction * 100} ${100 - fraction * 100}`
            return (
              <g key={row.key}>
                {focused && (
                  <circle
                    data-donut-focus-ring=""
                    aria-hidden="true"
                    cx="150"
                    cy="150"
                    r="117"
                    pathLength="100"
                    fill="none"
                    stroke="var(--color-ink)"
                    strokeWidth={selected ? 49 : 47}
                    strokeDasharray={dash}
                    strokeDashoffset={-offset * 100}
                    transform="rotate(-90 150 150)"
                    pointerEvents="none"
                  />
                )}
                <circle
                  cx="150"
                  cy="150"
                  r="117"
                  pathLength="100"
                  fill="none"
                  stroke={row.color}
                  strokeWidth={selected ? 43 : focused ? 41 : 39}
                  strokeDasharray={dash}
                  strokeDashoffset={-offset * 100}
                  transform="rotate(-90 150 150)"
                  role="button"
                  tabIndex={0}
                  aria-label={`${row.name} ${moneyText(row.amount, currency)}`}
                  aria-pressed={selected}
                  data-focused={focused ? 'true' : undefined}
                  onClick={() => onSelect(row.selection)}
                  onFocus={() => setFocusedKey(row.key)}
                  onBlur={() => setFocusedKey((key) => (key === row.key ? null : key))}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter' || event.key === ' ') {
                      event.preventDefault()
                      onSelect(row.selection)
                    }
                  }}
                  className="cursor-pointer transition-opacity focus:outline-none"
                  style={{ opacity: dim && !focused ? 0.35 : 1 }}
                />
              </g>
            )
          })}
          <text x="150" y="140" textAnchor="middle" fontSize="15" style={{ fill: 'var(--color-sub)' }}>{model.centerLabel}</text>
          <text x="150" y="176" textAnchor="middle" fontWeight="650" fontSize="27" letterSpacing="-1" style={{ fill: 'var(--color-ink)' }}>
            {moneyText(model.centerAmount, currency)}
          </text>
        </svg>
      </div>
      <div className="min-w-0">
        <BreakdownRankList rows={rows} side={side} currency={currency} selectedKey={selectedKey} onSelect={onSelect} onToggle={onToggle} showLead={showLead} />
      </div>
    </div>
  )
}

// BreakdownTreemap gives area only to positive groups. Small tiles stay
// buttons with an accessible name even when their visible text is hidden.
export function BreakdownTreemap({ tiles, side, currency, selectedKey, onSelect }: {
  tiles: TreemapTile[]
  side: 'income' | 'spending'
  currency: string
  selectedKey: string | null
  onSelect: (selection: BreakdownSelection) => void
}) {
  return (
    <div role="group" aria-label={`${titleFor(side)} treemap`} className="relative my-3 h-[330px] md:h-[345px]">
      {tiles.map(({ row, x, y, w, h, showLabel }) => {
        const selected = selectedKey === row.selection.key
        return (
          <button
            key={row.key}
            type="button"
            aria-pressed={selected}
            aria-label={`${row.name} ${moneyText(row.amount, currency)}`}
            onClick={() => onSelect(row.selection)}
            className={`absolute flex min-h-0 flex-col items-center justify-center gap-0.5 overflow-hidden rounded-[10px] border-2 border-white p-0 text-center leading-tight text-ink transition-[filter] hover:brightness-95 ${
              selected ? 'z-10 outline outline-2 -outline-offset-2 outline-accent' : ''
            }`}
            style={{
              left: `${x}%`,
              top: `${y}%`,
              width: `${w}%`,
              height: `${h}%`,
              background: `color-mix(in srgb, ${row.color} 38%, white)`,
            }}
          >
            {showLabel && (
              <>
                <span className="max-w-[95%] truncate text-[11px] md:text-[13px]">{row.name}</span>
                <b className="text-sm font-semibold md:text-lg">{moneyText(row.amount, currency)}</b>
              </>
            )}
          </button>
        )
      })}
    </div>
  )
}

// BreakdownTrendChart draws one bucket per returned trend step. Stacked bars
// stack positive groups up and refunds down; grouped bars stand side by side
// until there are too many of them, then the chart stacks and says so.
export function BreakdownTrendChart({ trend, every, currency, selectedKey, onSelect, layout, onLayoutChange }: {
  trend: BreakdownTrend
  every: ReportSummary['every']
  currency: string
  selectedKey: string | null
  onSelect: (selection: BreakdownSelection) => void
  layout: ReportBarLayout
  onLayoutChange: (layout: ReportBarLayout) => void
}) {
  const wide = useMinWidth(736)
  const { buckets, stacked, compact, partial, groups, side } = trend
  const sideName = titleFor(side)
  const intervalName = every === 'total' ? 'Whole range' : INTERVALS[every].name
  if (buckets.length === 0) return <p className="note note-info mt-3">No trend steps in these dates.</p>
  let high = 0
  let low = 0
  for (const bucket of buckets) {
    for (const part of bucket.parts) {
      high = Math.max(high, part.offset + part.plot)
      low = Math.min(low, part.offset + part.plot)
    }
  }
  const scale = moneyScale(low, high, currency, 4)
  const top = scale.ticks[scale.ticks.length - 1]
  const bottom = scale.ticks[0]
  const k = PLOT_HEIGHT / (top - bottom || 1)
  const spacing = Math.max(1, Math.ceil(buckets.length / (wide ? 11 : 5)))
  const caption = `${intervalName} · Select a bar or date${partial ? ' · * partial' : ''}`
  const chosenPart = selectedKey ? buckets.flatMap((bucket) => bucket.parts).find((part) => part.key === selectedKey) : undefined
  const activeRowKey = selectedKey
    ? chosenPart?.rowKey ?? groups.find((row) => selectedKey === row.selection.key)?.key
    : undefined

  return (
    <div className="mt-3">
      <div role="group" aria-label={`${sideName} legend`} className="flex flex-wrap gap-x-3 gap-y-1">
        {groups.map((row) => {
          const active = activeRowKey === row.key
          return (
            <button
              key={row.key}
              type="button"
              aria-pressed={active}
              aria-label={`${row.name} ${moneyText(row.amount, currency)}`}
              onClick={() => onSelect(row.selection)}
              className={`flex min-h-8 items-center gap-1.5 rounded-md px-1.5 text-xs ${
                active ? 'bg-tint font-semibold text-accent' : 'text-sub'
              }`}
            >
              <span className="dot shrink-0" style={{ background: row.color }} aria-hidden="true" />
              {row.name}
            </button>
          )
        })}
      </div>
      <div className="mt-2 flex">
        <div className="relative w-10 shrink-0 md:w-14" style={{ height: PLOT_HEIGHT }} aria-hidden="true">
          {scale.ticks.map((tick) => (
            <span
              key={tick}
              className="absolute right-1.5 -translate-y-1/2 whitespace-nowrap text-[10px] text-sub md:text-[11px]"
              style={{ top: (top - tick) * k }}
            >
              {scale.label(tick)}
            </span>
          ))}
        </div>
        <div className="min-w-0 flex-1">
          <div className="relative" style={{ height: PLOT_HEIGHT }}>
            <div aria-hidden="true" className="pointer-events-none absolute inset-0">
              {scale.ticks.map((tick) => (
                <div
                  key={tick}
                  className={`absolute inset-x-0 border-t ${tick === 0 ? 'border-stroke' : 'border-dashed border-line'}`}
                  style={{ top: (top - tick) * k }}
                />
              ))}
            </div>
            <div role="group" aria-label={`${sideName} over time`} data-layout={stacked ? 'stacked' : 'grouped'} className="relative flex h-full">
              {buckets.map((bucket) => {
                const bucketSelected = selectedKey === bucket.selection.key
                return (
                  <div
                    key={bucket.key}
                    className={`relative flex h-full min-w-0 flex-1 justify-center gap-[2px] ${bucketSelected ? 'bg-tint/50' : ''}`}
                    onClick={(event) => {
                      if (bucket.hasData && event.target === event.currentTarget) onSelect(bucket.selection)
                    }}
                  >
                    {stacked ? (
                      <div className="relative h-full w-full max-w-16">
                        {bucket.parts.map((part) => (
                          <BreakdownPartButton
                            key={part.key}
                            part={part}
                            bucketLabel={bucket.label}
                            top={top}
                            k={k}
                            selected={selectedKey === part.key}
                            groupSelected={partGroupSelected(part, selectedKey, side)}
                            faded={partFaded(part, selectedKey, side)}
                            currency={currency}
                            onSelect={onSelect}
                          />
                        ))}
                      </div>
                    ) : bucket.parts.map((part) => (
                      <div key={part.key} className="relative h-full min-w-0 max-w-16 flex-1">
                        <BreakdownPartButton
                          part={part}
                          bucketLabel={bucket.label}
                          top={top}
                          k={k}
                          selected={selectedKey === part.key}
                          groupSelected={partGroupSelected(part, selectedKey, side)}
                          faded={partFaded(part, selectedKey, side)}
                          currency={currency}
                          onSelect={onSelect}
                        />
                      </div>
                    ))}
                  </div>
                )
              })}
            </div>
          </div>
          <div className="flex" style={{ height: 32 }}>
            {buckets.map((bucket, index) => {
              const show = index === buckets.length - 1 || index === 0 || (index % spacing === 0 && index < buckets.length - spacing + 1)
              const selected = selectedKey === bucket.selection.key
              const align = index === 0 ? 'justify-start' : index === buckets.length - 1 ? 'justify-end' : 'justify-center'
              const label = show ? `${bucket.tick}${bucket.partial ? '*' : ''}` : ''
              if (!bucket.hasData) {
                return (
                  <span key={bucket.key} aria-hidden="true" className={`flex min-h-8 min-w-0 flex-1 items-start whitespace-nowrap px-0 pt-1.5 text-[10px] leading-none text-soft ${align}`}>
                    {label}
                  </span>
                )
              }
              return (
                <button
                  key={bucket.key}
                  type="button"
                  aria-label={bucket.label}
                  aria-pressed={selected}
                  onClick={() => onSelect(bucket.selection)}
                  className={`flex min-h-8 min-w-0 flex-1 items-start whitespace-nowrap rounded-sm px-0 pt-1.5 text-[10px] leading-none text-sub ${align} ${
                    selected ? 'bg-tint font-semibold text-accent' : ''
                  }`}
                >
                  {label}
                </button>
              )
            })}
          </div>
        </div>
      </div>
      <div className="mt-1.5 flex flex-wrap items-center justify-between gap-2 text-xs text-sub">
        <p>{caption}</p>
        <label className="flex items-center gap-1.5">
          Bar layout
          <select
            aria-label="Bar layout"
            className="input input-sm"
            value={layout === 'grouped' ? 'Grouped' : 'Stacked'}
            onChange={(event) => onLayoutChange(event.target.value === 'Grouped' ? 'grouped' : 'stacked')}
          >
            <option value="Stacked">Stacked</option>
            <option value="Grouped">Grouped</option>
          </select>
        </label>
      </div>
      {compact && (
        <p className="note note-info mt-2">Too many groups to fit side by side. Showing stacks. Choose a longer interval or fewer categories.</p>
      )}
    </div>
  )
}

function partGroupSelected(part: BreakdownTrendPart, selectedKey: string | null, side: 'income' | 'spending'): boolean {
  if (selectedKey == null) return false
  if (selectedKey === part.rowSelectionKey) return true
  return part.selection.parentKey != null && selectedKey === `group:${side}:${part.selection.parentKey}`
}

function partFaded(part: BreakdownTrendPart, selectedKey: string | null, side: 'income' | 'spending'): boolean {
  if (selectedKey == null) return false
  if (selectedKey.startsWith('part:')) return selectedKey !== part.key
  if (selectedKey.startsWith('group:')) return !partGroupSelected(part, selectedKey, side)
  return false
}

function BreakdownPartButton({ part, bucketLabel, top, k, selected, groupSelected, faded, currency, onSelect }: {
  part: BreakdownTrendPart
  bucketLabel: string
  top: number
  k: number
  selected: boolean
  groupSelected: boolean
  faded: boolean
  currency: string
  onSelect: (selection: BreakdownSelection) => void
}) {
  const label = `${part.name} ${bucketLabel} ${moneyText(part.amount, currency)}`
  return (
    <button
      type="button"
      aria-pressed={selected}
      aria-label={label}
      title={label}
      onClick={(event) => {
        event.stopPropagation()
        onSelect(part.selection)
      }}
      className={`absolute inset-x-0 min-w-0 cursor-pointer rounded-[2px] p-0 transition-opacity ${
        selected
          ? 'z-10 outline outline-2 -outline-offset-1 outline-accent'
          : groupSelected ? 'outline outline-1 -outline-offset-1 outline-accent' : ''
      } ${faded ? 'opacity-35' : 'opacity-100'}`}
      style={{
        height: Math.abs(part.plot * k),
        top: (top - part.offset - Math.max(0, part.plot)) * k,
        background: part.color,
      }}
    />
  )
}
