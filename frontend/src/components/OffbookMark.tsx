import { useId } from 'react'

// OffbookMark is the open book. `bare` leaves out the icon's background, for
// the dark rail and anything else that brings its own.
export function OffbookMark({ size, bare = false }: { size: number; bare?: boolean }) {
  // Each copy needs its own ids: a hidden one's shapes don't draw.
  const id = useId()
  if (!bare) return <img src="/favicon.svg" alt="" width={size} height={size} className="shrink-0 rounded-[23%]" />
  return (
    <svg width={size} height={(size * 74) / 92} viewBox="18 25 92 74" aria-hidden="true" className="shrink-0">
      <defs>
        <linearGradient id={`${id}-page`} x1=".12" y1="1" x2=".85" y2="0">
          <stop stopColor="#59DFC2" />
          <stop offset="1" stopColor="#A1FFDF" />
        </linearGradient>
        <clipPath id={`${id}-spread`}>
          <path d="M64 39C53 30 39 26 24 26Q19 26 19 31V84Q19 89 24 89C36 89 47 92 57 98L60 71A11 11 0 1 1 68 71L71 98C81 92 92 89 104 89Q109 89 109 84V31Q109 26 104 26C89 26 75 30 64 39Z" />
        </clipPath>
      </defs>
      <g clipPath={`url(#${id}-spread)`}>
        <path fill="#FFFEF8" d="M16 24H65V102H16Z" />
        <path fill={`url(#${id}-page)`} d="M64 24H112V102H64Z" />
      </g>
    </svg>
  )
}
