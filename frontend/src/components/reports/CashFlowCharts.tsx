import { useEffect, useRef } from 'react'
import { ChevronRight } from 'lucide-react'
import { useMinWidth } from '../../hooks/useMinWidth'
import { moneyScale, moneyText } from '../../lib/money'
import { INTERVALS } from '../../lib/period'
import type { CashFlowSankey, CashFlowSelection, CashFlowTrend, SankeyNode } from '../../lib/reportsCashFlow'
import type { ReportSummary } from '../../types/reports'

// A category parent and its components share one group key; the direction
// stays in the selection prefix so income and spending never collide.
function groupSelectionKey(node: SankeyNode): string | undefined {
  if (node.component || !node.categoryGroupKey) return undefined
  const direction = node.selection.direction
  return direction === 'income' || direction === 'spending' ? `${direction}:${node.categoryGroupKey}` : undefined
}

function parentSelectionKey(node: SankeyNode): string | undefined {
  if (!node.component || !node.categoryGroupKey) return undefined
  const direction = node.selection.direction
  return direction === 'income' || direction === 'spending' ? `${direction}:${node.categoryGroupKey}` : undefined
}

// CashFlowSankeyChart draws income and refunds flowing into the middle and
// spending, Net left or Shortfall flowing out. Every node has a button label
// for touch and keyboard; the SVG paths are the same choice for a mouse.
// Activating a collapsed parent with children selects that direction's parent
// and opens the group; components fill its place until the selection bar
// collapses the group again.
export function CashFlowSankeyChart({ sankey, selectedKey, onSelect, currency, focusKey, onFocusHandled }: {
  sankey: CashFlowSankey
  selectedKey: string | null
  onSelect: (node: SankeyNode) => void
  currency: string
  focusKey?: string | null
  onFocusHandled?: () => void
}) {
  const wide = useMinWidth(590)
  const narrow = !wide
  const { left, right, total, empty } = sankey
  const buttonRefs = useRef(new Map<string, HTMLButtonElement>())
  useEffect(() => {
    if (!focusKey) return
    const match = [...left, ...right].find((node) => node.key === focusKey || groupSelectionKey(node) === focusKey)
    const target = match ? buttonRefs.current.get(match.key) : undefined
    if (target) target.focus()
    onFocusHandled?.()
  }, [focusKey, left, right, onFocusHandled])
  if (empty) {
    return <p className="note note-info mt-3">Purchases and refunds cancel out. See the amounts below.</p>
  }
  const rows = Math.max(left.length, right.length)
  const H = Math.max(narrow ? 255 : 302, rows * (narrow ? 39 : 46))
  const size = (node: SankeyNode) => node.value
  const gap = (a: SankeyNode, b: SankeyNode, k: number) =>
    Math.max(narrow ? 6 : 9, (narrow ? 36 : 43) - (size(a) + size(b)) * k / 2)
  const height = (list: SankeyNode[], k: number) =>
    total * k
    + list.slice(1).reduce((sum, node, i) => sum + gap(list[i], node, k), 0)
    + Math.max(0, 36 - size(list[0]) * k) / 2
    + Math.max(0, 36 - size(list[list.length - 1]) * k) / 2
  let lo = 0
  let hi = H / total
  for (let i = 0; i < 20; i++) {
    const k = (lo + hi) / 2
    if (Math.max(height(left, k), height(right, k)) > H - 4) hi = k
    else lo = k
  }
  const scale = lo
  const P = narrow ? 27 : 19
  const L = P + 1
  const R = 100 - L
  const M = 47
  const textWidth = narrow ? P - 2 : P - 1.5

  type Placed = { node: SankeyNode; path: string; rectX: number; y: number; h: number; labelTop: number; isRight: boolean }
  const place = (list: SankeyNode[], isRight: boolean): Placed[] => {
    let y = (H - height(list, scale)) / 2 + Math.max(0, 36 - size(list[0]) * scale) / 2
    let mid = (H - total * scale) / 2
    return list.map((node, index) => {
      const h = size(node) * scale
      const a = isRight ? M : L
      const b = isRight ? R : M
      const c = (a + b) / 2
      const u = isRight ? mid : y
      const v = isRight ? y : mid
      const path = `M${a} ${u} C${c} ${u} ${c} ${v} ${b} ${v} v${h} C${c} ${v + h} ${c} ${u + h} ${a} ${u + h}Z`
      const placed: Placed = { node, path, rectX: isRight ? R : L - 1.15, y, h, labelTop: y + h / 2, isRight }
      y += h + (list[index + 1] ? gap(node, list[index + 1], scale) : 0)
      mid += h
      return placed
    })
  }
  const placed = [...place(left, false), ...place(right, true)]
  const placedNodes = placed.map((item) => item.node)
  const selectedParentExpanded = selectedKey != null
    && placedNodes.some((node) => parentSelectionKey(node) === selectedKey)
  const selectedNode = (node: SankeyNode) => selectedKey != null
    && (selectedKey === node.key || selectedKey === groupSelectionKey(node))

  return (
    <div className="relative mt-3" style={{ height: H }}>
      <svg viewBox={`0 0 100 ${H}`} preserveAspectRatio="none" aria-hidden="true" className="h-full w-full overflow-visible">
        {placed.map(({ node, path, rectX, y, h }) => {
          const selected = selectedNode(node)
          const member = selectedParentExpanded && parentSelectionKey(node) === selectedKey
          const emphasized = selected || member
          const dim = selectedKey != null && !selectedParentExpanded && !emphasized
          const opacity = emphasized ? 1 : dim ? 0.25 : 0.56
          return (
            <g key={node.key} data-node-key={node.key} className="cursor-pointer" onClick={() => onSelect(node)}>
              <path d={path} fill={node.color} opacity={opacity} className="transition-opacity" />
              <rect x={rectX} y={y} width={1.15} height={h} fill={node.color} opacity={dim ? 0.45 : 1} />
            </g>
          )
        })}
        <rect x={M - 0.5} y={(H - total * scale) / 2} width={1} height={total * scale} fill="#475478" pointerEvents="none" />
      </svg>
      {placed.map(({ node, labelTop, isRight }) => {
        const selected = selectedNode(node)
        const member = selectedParentExpanded && parentSelectionKey(node) === selectedKey
        const emphasized = selected || member
        const dim = selectedKey != null && !selectedParentExpanded && !emphasized
        // Name the transaction direction, not the side of the diagram:
        // refunds and net-refund parents are spending even when drawn left.
        const label = `${node.name} ${moneyText(node.amount, currency)}, ${node.selection.direction ?? 'net'}`
        return (
          <button
            key={node.key}
            ref={(element) => {
              if (element) buttonRefs.current.set(node.key, element)
              else buttonRefs.current.delete(node.key)
            }}
            data-node-key={node.key}
            type="button"
            aria-pressed={emphasized}
            aria-expanded={node.expandable ? false : undefined}
            aria-label={label}
            title={label}
            onClick={() => onSelect(node)}
            className={`absolute flex min-h-6 -translate-y-1/2 flex-col justify-center gap-0.5 rounded-md px-1 text-[11px] leading-tight text-sub transition-opacity md:text-xs ${
              isRight ? 'items-start text-left' : 'items-end text-right'
            } ${emphasized ? 'bg-tint text-accent' : ''}`}
            style={{
              top: labelTop,
              left: isRight ? undefined : 0,
              right: isRight ? 0 : undefined,
              width: `${textWidth}%`,
              opacity: emphasized ? 1 : dim ? 0.55 : 1,
            }}
          >
            <span className="flex max-w-full min-w-0 items-center gap-0.5">
              <span className="min-w-0 truncate">{node.name}</span>
              {node.expandable && <ChevronRight size={12} aria-hidden="true" className="shrink-0" />}
            </span>
            <b className={`text-xs font-semibold md:text-[0.8125rem] ${
              node.key === 'shortfall' ? 'text-loss' : node.key === 'net-left' ? 'text-gain' : 'text-ink'
            }`}>{moneyText(node.amount, currency)}</b>
          </button>
        )
      })}
    </div>
  )
}

const PLOT_HEIGHT = 228

// CashFlowTrendChart draws income up and spending either beside it (few
// buckets) or below the zero line (many buckets). Each bar and each date is a
// button, so small bars remain selectable from the date list as well.
export function CashFlowTrendChart({ trend, every, selectedKey, onSelect, currency }: {
  trend: CashFlowTrend
  every: ReportSummary['every']
  selectedKey: string | null
  onSelect: (selection: CashFlowSelection) => void
  currency: string
}) {
  const wide = useMinWidth(736)
  const { buckets, dense, partial } = trend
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
  const labelFor = (tick: number) => dense ? scale.label(Math.abs(tick)) : scale.label(tick)
  const spacing = Math.max(1, Math.ceil(buckets.length / (wide ? 11 : 5)))
  const caption = `${intervalName} · ${dense ? 'Income ↑ / Spending ↓' : 'Select a bar or date'}${partial ? ' · * partial' : ''}`

  return (
    <div className="mt-4">
      <div className="flex">
        <div className="relative w-10 shrink-0 md:w-14" style={{ height: PLOT_HEIGHT }} aria-hidden="true">
          {scale.ticks.map((tick) => (
            <span
              key={tick}
              className="absolute right-1.5 -translate-y-1/2 whitespace-nowrap text-[10px] text-sub md:text-[11px]"
              style={{ top: (top - tick) * k }}
            >
              {labelFor(tick)}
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
            <div role="group" aria-label="Income and spending over time" className="relative flex h-full">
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
                    {dense ? (
                      <div className="relative h-full w-full max-w-16">
                        {bucket.parts.map((part) => part.plot === 0 ? null : (
                          <PartButton key={part.key} part={part} bucketLabel={bucket.label} top={top} k={k} selectedKey={selectedKey} currency={currency} onSelect={onSelect} />
                        ))}
                      </div>
                    ) : bucket.parts.map((part) => (
                      <div key={part.key} className="relative h-full min-w-0 max-w-8 flex-1">
                        {part.plot === 0 ? null : (
                          <PartButton part={part} bucketLabel={bucket.label} top={top} k={k} selectedKey={selectedKey} currency={currency} onSelect={onSelect} />
                        )}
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
              // A bucket without amounts stays a plain label; only dates with
              // something to read are controls.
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
      <p className="mt-1.5 text-xs text-sub">{caption}</p>
    </div>
  )
}

function PartButton({ part, bucketLabel, top, k, selectedKey, currency, onSelect }: {
  part: CashFlowTrend['buckets'][number]['parts'][number]
  bucketLabel: string
  top: number
  k: number
  selectedKey: string | null
  currency: string
  onSelect: (selection: CashFlowSelection) => void
}) {
  const selected = selectedKey === part.key
  const faded = selectedKey != null && !selected
  return (
    <button
      type="button"
      aria-pressed={selected}
      aria-label={`${part.name} ${bucketLabel} ${moneyText(part.amount, currency)}`}
      title={`${part.name} ${bucketLabel} ${moneyText(part.amount, currency)}`}
      onClick={(event) => {
        event.stopPropagation()
        onSelect(part.selection)
      }}
      className={`absolute inset-x-0 min-w-0 cursor-pointer rounded-[2px] p-0 transition-opacity ${
        selected ? 'z-10 outline outline-2 -outline-offset-1 outline-accent' : ''
      } ${faded ? 'opacity-35' : 'opacity-100'}`}
      style={{
        height: Math.abs(part.plot * k),
        top: (top - part.offset - Math.max(0, part.plot)) * k,
        background: part.color,
      }}
    />
  )
}
