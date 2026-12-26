import type { ReactNode } from 'react'

// ChartTip is the box next to the point being read.
export function ChartTip({ title, value, detail, note }: { title: ReactNode; value: ReactNode; detail?: string; note?: string }) {
  return (
    <div className="whitespace-nowrap rounded-[0.6875rem] bg-[#1a1c33] px-3 py-2 shadow-float dark:border dark:border-stroke">
      <div className="text-[0.6875rem] text-[#bbbfd5]">{title}</div>
      <div className="mt-0.5 text-[0.8125rem] font-semibold text-white">{value}</div>
      {detail && <div className="mt-0.5 text-[0.6875rem] text-[#d5d8ea]">{detail}</div>}
      {note && <div className="mt-0.5 text-[0.6875rem] text-[#ffc77e]">{note}</div>}
    </div>
  )
}

// ChartBox sizes a chart: a height, or the room its card has left and at least
// as much as `least` says. The drawing is hidden from screen readers; the
// Reader over it says the values.
export function ChartBox({ height, least = 'min-h-45', children }: { height?: number; least?: string; children: ReactNode }) {
  const box = 'w-full select-none [&_.recharts-surface]:outline-none'
  if (height) return <div aria-hidden="true" className={box} style={{ height }}>{children}</div>
  return <div aria-hidden="true" className={`relative ${least} flex-1 ${box}`}><div className="absolute inset-0">{children}</div></div>
}

// StepName is the name under one bar of a chart over time. There is room for a
// few, counted back from the latest so that one always shows. It fills recharts'
// `tick`, which hands it the place and the step's key.
export function StepName({ x, y, payload, steps, on, dense }: {
  x?: number | string
  y?: number | string
  payload?: { value?: unknown }
  steps: { key: string; tick: string }[]
  // The key of the step being read.
  on?: string
  dense: boolean
}) {
  const last = steps.length - 1
  const at = steps.findIndex((s) => s.key === payload?.value)
  if (at < 0 || (last - at) % Math.ceil(steps.length / (dense ? 4 : 6)) !== 0) return <g />
  const bold = steps[at].key === on
  return (
    <text x={Number(x)} y={Number(y) + 9} textAnchor={dense && at === last ? 'end' : 'middle'} fontSize={11} fontWeight={bold ? 650 : 400} fill={bold ? 'var(--color-ink)' : 'var(--color-sub)'}>
      {steps[at].tick}
    </text>
  )
}
