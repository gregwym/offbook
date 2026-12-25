import type { ReactNode } from 'react'
import { OffbookMark } from './OffbookMark'

// AuthShell frames the pages outside the app: sign-in, sign-up and invites.
export function AuthShell({ title, sub, error, footer, children, onSubmit }: {
  title: string
  sub?: ReactNode
  error?: string | null
  footer?: ReactNode
  children: ReactNode
  onSubmit?: () => Promise<void>
}) {
  return (
    <main className="flex min-h-dvh flex-col items-center justify-center bg-canvas px-4 py-10">
      <OffbookMark size={52} />
      <div className="card mt-6 w-full max-w-md p-5 md:p-8">
        <h1 className="text-[1.375rem] font-semibold leading-tight tracking-[-0.035em]">{title}</h1>
        {sub && <p className="mt-1.5 text-sub">{sub}</p>}
        <form onSubmit={(e) => { e.preventDefault(); void onSubmit?.() }} className="mt-5 space-y-4">
          {children}
          {error && <p role="alert" className="note note-error">{error}</p>}
        </form>
      </div>
      {footer && <p className="mt-5 text-sub">{footer}</p>}
    </main>
  )
}
