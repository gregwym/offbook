import { useState } from 'react'
import { useAuthStore } from '../store/authStore'
import { OffbookMark } from './OffbookMark'

// ServerUnreachable stands in for every page while the server gives no answer,
// for example during a restart. The address stays, so the page that was asked
// for opens once the server is back.
export function ServerUnreachable() {
  const hydrate = useAuthStore((s) => s.hydrate)
  const [busy, setBusy] = useState(false)
  const retry = async () => {
    setBusy(true)
    await hydrate()
    setBusy(false)
  }
  return (
    <main className="flex min-h-dvh flex-col items-center justify-center bg-canvas px-4 py-10 text-center">
      <OffbookMark size={52} />
      <div role="alert" className="mt-6">
        <h1 className="text-[1.375rem] font-semibold leading-tight tracking-[-0.035em]">Can’t reach Offbook</h1>
        <p className="mt-1.5 text-sub">The server may be restarting.</p>
      </div>
      <button type="button" onClick={() => void retry()} disabled={busy} className="btn btn-primary mt-5">{busy ? 'Trying…' : 'Try again'}</button>
    </main>
  )
}
