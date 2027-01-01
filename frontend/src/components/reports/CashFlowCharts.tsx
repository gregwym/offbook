import { ChevronDown, ChevronRight } from 'lucide-react'
import { useMinWidth } from '../../hooks/useMinWidth'
import { moneyScale, moneyText } from '../../lib/money'
import { INTERVALS } from '../../lib/period'
import type { CashFlowSankey, CashFlowSelection, CashFlowTrend, SankeyNode } from '../../lib/reportsCashFlow'
import type { ReportSummary } from '../../types/reports'

const BAR = 1.15

// Where the columns stand, in percent of the width: the ends of the two sides,
// the middle, and the column of parents on a side that has branches open.
function sankeyColumns(narrow: boolean, leftOpen: boolean, rightOpen: boolean) {
  if (leftOpen && rightOpen) {
    return narrow
      ? { L: 22, LP: 42, M: 50, RP: 58, R: 78 }
      : { L: 16, LP: 33, M: 50, RP: 67, R: 84 }
  }
  if (!leftOpen && !rightOpen) return narrow ? { L: 28, LP: 28, M: 47, RP: 72, R: 72 } : { L: 20, LP: 20, M: 47, RP: 80, R: 80 }
  const open = narrow ? { end: 24, middle: 33, parent: 42, tip: 75 } : { end: 19, middle: 37, parent: 53, tip: 82 }
  return rightOpen
    ? { L: open.end, LP: open.end, M: open.middle, RP: open.parent, R: open.tip }
    : { L: 100 - open.tip, LP: 100 - open.parent, M: 100 - open.middle, RP: 100 - open.end, R: 100 - open.end }
}

// CashFlowSankeyChart draws income and refunds flowing into the middle and
// spending, other outflows and Net left flowing out. Every node has a button
// label for touch and keyboard; the SVG paths are the same choice for a
// mouse. An expanded parent stays where it is and its subcategories branch
// off behind it.
export function CashFlowSankeyChart({ sankey, selectedKey, onSelect, currency }: {
  sankey: CashFlowSankey
  selectedKey: string | null
  onSelect: (node: SankeyNode) => void
  currency: string
}) {
  const wide = useMinWidth(590)
  const narrow = !wide
  const { left, right, total, empty } = sankey
  if (empty) {
    return <p className="note note-info mt-3">Money in and out cancel out. See the amounts below.</p>
  }
  // Every branch tip gets its own line of text. A parent is as wide as its
  // branches together, so it always fits beside them.
  const tipsOf = (list: SankeyNode[]) => list.flatMap((node) => node.children ?? [node])
  const leftTips = tipsOf(left)
  const rightTips = tipsOf(right)
  const H = Math.max(narrow ? 255 : 302, Math.max(leftTips.length, rightTips.length) * (narrow ? 39 : 46))
  const gap = (a: SankeyNode, b: SankeyNode, k: number) =>
    Math.max(narrow ? 6 : 9, (narrow ? 36 : 43) - (a.value + b.value) * k / 2)
  const height = (tips: SankeyNode[], k: number) =>
    total * k
    + tips.slice(1).reduce((sum, node, i) => sum + gap(tips[i], node, k), 0)
    + Math.max(0, 36 - tips[0].value * k) / 2
    + Math.max(0, 36 - tips[tips.length - 1].value * k) / 2
  let lo = 0
  let hi = H / total
  for (let i = 0; i < 20; i++) {
    const k = (lo + hi) / 2
    if (Math.max(height(leftTips, k), height(rightTips, k)) > H - 4) hi = k
    else lo = k
  }
  const scale = lo
  const columns = sankeyColumns(narrow, left.some((node) => node.children), right.some((node) => node.children))
  const space = narrow ? 1.85 : 1.35

  type Placed = { node: SankeyNode; path: string; x: number; y: number; h: number; isRight: boolean }
  const ribbon = (a: number, u: number, b: number, v: number, h: number) => {
    const c = (a + b) / 2
    return `M${a} ${u} C${c} ${u} ${c} ${v} ${b} ${v} v${h} C${c} ${v + h} ${c} ${u + h} ${a} ${u + h}Z`
  }
  const place = (list: SankeyNode[], tips: SankeyNode[], isRight: boolean): Placed[] => {
    const tipY = new Map<SankeyNode, number>()
    let y = (H - height(tips, scale)) / 2 + Math.max(0, 36 - tips[0].value * scale) / 2
    tips.forEach((tip, index) => {
      tipY.set(tip, y)
      y += tip.value * scale + (tips[index + 1] ? gap(tip, tips[index + 1], scale) : 0)
    })
    const parentX = isRight ? columns.RP : columns.LP
    const tipX = isRight ? columns.R : columns.L
    let mid = (H - total * scale) / 2
    return list.flatMap((node) => {
      const h = node.value * scale
      const children = node.children ?? []
      const first = children[0]
      const last = children[children.length - 1]
      const top = first ? (tipY.get(first)! + tipY.get(last)! + last.value * scale - h) / 2 : tipY.get(node)!
      const out: Placed[] = [{ node, path: ribbon(columns.M, mid, parentX, top, h), x: parentX, y: top, h, isRight }]
      mid += h
      let from = top
      for (const child of children) {
        const childH = child.value * scale
        const childY = tipY.get(child)!
        out.push({ node: child, path: ribbon(parentX + (isRight ? BAR : -BAR), from, tipX, childY, childH), x: tipX, y: childY, h: childH, isRight })
        from += childH
      }
      return out
    })
  }
  const placed = [...place(left, leftTips, false), ...place(right, rightTips, true)]
  const isSelected = (node: SankeyNode) => selectedKey != null && (selectedKey === node.key || selectedKey === node.rowKey)
  const chosen = placed.find((item) => isSelected(item.node))?.node
  // Selecting an open parent keeps the whole chart readable and only lifts
  // its branches; selecting one branch also lifts the parent it comes from.
  const parentOpen = selectedKey != null && placed.some((item) => item.node.parentRowKey === selectedKey)
  const isLifted = (node: SankeyNode) => isSelected(node)
    || (selectedKey != null && node.parentRowKey === selectedKey)
    || (chosen?.parentRowKey != null && node.rowKey === chosen.parentRowKey)

  return (
    <div className="relative mt-3" style={{ height: H }}>
      <svg viewBox={`0 0 100 ${H}`} preserveAspectRatio="none" aria-hidden="true" className="h-full w-full overflow-visible">
        {placed.map(({ node, path, x, y, h, isRight }) => {
          const lifted = isLifted(node)
          const dim = selectedKey != null && !parentOpen && !lifted
          const opacity = lifted ? 1 : dim ? 0.25 : 0.56
          return (
            <g key={node.key} data-node-key={node.key} className="cursor-pointer" onClick={() => onSelect(node)}>
              <path d={path} fill={node.color} opacity={opacity} className="transition-opacity" />
              <rect x={isRight ? x : x - BAR} y={y} width={BAR} height={h} fill={node.color} opacity={dim ? 0.45 : 1} />
            </g>
          )
        })}
        <rect x={columns.M - 0.5} y={(H - total * scale) / 2} width={1} height={total * scale} fill="#475478" pointerEvents="none" />
      </svg>
      {placed.map(({ node, x, y, h, isRight }) => {
        const selected = isSelected(node)
        const dim = selectedKey != null && !parentOpen && !isLifted(node)
        // Name the transaction direction, not the side of the diagram:
        // refunds and net-refund parents are spending even when drawn left.
        const label = `${node.name} ${moneyText(node.amount, currency)}, ${node.selection.direction ?? 'net'}`
        const edge = BAR + space
        // An open parent's label lies over its own branches and leaves the rest of their way to the tips clear.
        const open = node.children != null
        const room = open
          ? `min(${Math.abs((isRight ? columns.R : columns.L) - x) * 0.95}%, ${narrow ? 5 : 9}rem)`
          : `${(isRight ? 100 - x : x) - edge}%`
        const Chevron = node.expanded ? ChevronDown : ChevronRight
        return (
          <button
            key={node.key}
            data-node-key={node.key}
            type="button"
            aria-pressed={selected}
            aria-expanded={node.toggleKey ? node.expanded === true : undefined}
            aria-label={label}
            title={label}
            onClick={() => onSelect(node)}
            className={`absolute flex min-h-6 -translate-y-1/2 flex-col justify-center gap-0.5 rounded-md px-1 text-[11px] leading-tight transition-opacity md:text-xs ${
              isRight ? 'items-start text-left' : 'items-end text-right'
            } ${selected ? 'bg-tint text-accent' : open ? 'bg-surface/80 text-body' : 'text-sub'}`}
            style={{
              top: y + h / 2,
              left: isRight ? `${x + edge}%` : undefined,
              right: isRight ? undefined : `${100 - x + edge}%`,
              [open ? 'maxWidth' : 'width']: room,
              opacity: dim ? 0.55 : 1,
            }}
          >
            <span className="flex max-w-full min-w-0 items-center gap-0.5">
              <span className="min-w-0 truncate">{node.name}</span>
              {node.toggleKey && <Chevron size={12} aria-hidden="true" className="shrink-0" />}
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
// buckets) or below the zero line (many buckets), with the other outflows
// stacked on the spending bar. Each bar and each date is a
// button, so small bars remain selectable from the date list as well.
export function CashFlowTrendChart({ trend, every, selectedKey, onSelect, currency }: {
  trend: CashFlowTrend
  every: ReportSummary['every']
  selectedKey: string | null
  onSelect: (selection: CashFlowSelection) => void
  currency: string
}) {
  const wide = useMinWidth(736)
  const { buckets, dense, partial, out } = trend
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
  const caption = `${intervalName} · ${dense ? `Income ↑ / ${out.join(', ')} ↓` : 'Select a bar or date'}${partial ? ' · * partial' : ''}`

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
                    ) : [true, false].map((income) => (
                      <div key={String(income)} className="relative h-full min-w-0 max-w-8 flex-1">
                        {bucket.parts.filter((part) => part.plot !== 0 && part.income === income).map((part) => (
                          <PartButton key={part.key} part={part} bucketLabel={bucket.label} top={top} k={k} selectedKey={selectedKey} currency={currency} onSelect={onSelect} />
                        ))}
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
