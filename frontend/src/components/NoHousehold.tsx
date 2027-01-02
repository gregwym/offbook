import { House } from 'lucide-react'

// NoHousehold stands in for a household page while there is no household.
export function NoHousehold() {
  return (
    <div className="card empty">
      <House size={26} className="mx-auto mb-2 text-soft" aria-hidden="true" />
      <h1 className="font-semibold text-ink">No household yet</h1>
      <p className="mt-1">Create one in Settings under Your household, or open the invite link you were sent.</p>
    </div>
  )
}
