import type { ReactNode } from 'react'

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <div className="block text-sm">
      <label className="block">
        <span className="mb-1 block font-medium text-body">{label}</span>
        {children}
      </label>
      {hint && <p className="mt-1 text-xs text-sub">{hint}</p>}
    </div>
  )
}
