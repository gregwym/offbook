import type { ReactNode, ToggleEvent } from 'react'
import { ChevronDown } from 'lucide-react'

// Disclosure is a card that starts closed, for what is only needed now and then.
export function Disclosure({ title, onOpen, children }: { title: ReactNode; onOpen?: () => void; children: ReactNode }) {
  return (
    <details className="card group overflow-clip" onToggle={(e: ToggleEvent<HTMLDetailsElement>) => { if (e.currentTarget.open) onOpen?.() }}>
      <Summary>{title}</Summary>
      {children}
    </details>
  )
}

export function Summary({ children }: { children: ReactNode }) {
  return (
    <summary className="flex min-h-13 cursor-pointer list-none items-center justify-between gap-3 px-3.5 py-3 font-semibold text-ink hover:bg-canvas md:px-5 [&::-webkit-details-marker]:hidden">
      {children}
      <ChevronDown size={16} aria-hidden="true" className="shrink-0 text-sub transition-transform group-open:rotate-180" />
    </summary>
  )
}
