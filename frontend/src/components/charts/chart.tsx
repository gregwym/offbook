import type { ReactNode } from 'react'

// ChartTip is the box next to the point being read.
export function ChartTip({ title, value, note }: { title: string; value: ReactNode; note?: string }) {
  return (
    <div className="whitespace-nowrap rounded-[0.6875rem] bg-[#1a1c33] px-3 py-2 shadow-float dark:border dark:border-stroke">
      <div className="text-[0.6875rem] text-[#bbbfd5]">{title}</div>
      <div className="mt-0.5 text-[0.8125rem] font-semibold text-white">{value}</div>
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
