import type { StatementIssue } from '../../types/transaction'

// StatementChecks lists what the reading could not confirm. It never decides
// whether the owner may import.
export function StatementChecks({ issues }: { issues: StatementIssue[] }) {
  if (issues.length === 0) return null
  return (
    <section aria-label="Statement checks" className="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-950">
      <p className="font-medium">Check these before importing</p>
      <ul className="mt-1 list-disc space-y-0.5 pl-5 text-xs text-amber-900">
        {issues.map((issue, index) => (
          <li key={`${issue.code}-${issue.page ?? 0}-${index}`}>
            {issue.page ? `Page ${issue.page}: ` : ''}{issue.message}
          </li>
        ))}
      </ul>
    </section>
  )
}
