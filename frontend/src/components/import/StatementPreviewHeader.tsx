import type { Account } from '../../types/account'
import type { ImportResult } from '../../types/transaction'

export function StatementPreviewHeader({ result, account }: { result: ImportResult; account?: Account }) {
  const s = result.statement
  if (!s) return null
  const cc = s.credit_card
  return (
    <section aria-label="Statement summary" className="rounded-md border border-gray-200 bg-gray-50 p-3 text-sm">
      <h3 className="text-xs font-semibold uppercase tracking-wide text-gray-500">Statement preview</h3>
      <dl className="mt-2 grid grid-cols-2 gap-x-4 gap-y-1.5 sm:grid-cols-4">
        <div><dt className="text-xs text-gray-500">Destination account</dt><dd className="font-medium text-gray-900">{account?.name ?? 'Selected account'}</dd></div>
        <div><dt className="text-xs text-gray-500">Institution</dt><dd className="font-medium text-gray-900">{s.institution || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-gray-500">Account suffix</dt><dd className="font-medium text-gray-900">{s.account_last4 || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-gray-500">Currency</dt><dd className="font-medium text-gray-900">{s.currency || account?.currency || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-gray-500">Statement period</dt><dd className="text-gray-800">{s.period_start || '?'} → {s.period_end || '?'}</dd></div>
        <div><dt className="text-xs text-gray-500">Pages processed</dt><dd className="text-gray-800">{s.processed_pages} / {s.page_count}</dd></div>
        <div><dt className="text-xs text-gray-500">Sent to</dt><dd className="break-all text-gray-800">{s.target_host || 'Configured host'}</dd></div>
        <div><dt className="text-xs text-gray-500">Model · effort</dt><dd className="break-all text-gray-800">{s.model || 'Model default'} · {s.effort ? (s.effort === 'none' ? 'None' : s.effort) : 'Model default'}</dd></div>
      </dl>
      {(s.summary?.opening || s.summary?.closing || s.summary?.debits || s.summary?.credits) && (
        <p className="mt-2 text-xs text-gray-700">
          Statement figures:
          {s.summary.opening && <> opening {s.summary.opening}</>}
          {s.summary.debits && <> · debits {s.summary.debits}</>}
          {s.summary.credits && <> · credits {s.summary.credits}</>}
          {s.summary.net && <> · net {s.summary.net}</>}
          {s.summary.closing && <> · closing {s.summary.closing}</>}
        </p>
      )}
      {cc && (cc.statement_balance || cc.minimum_payment || cc.due_date) && (
        <p className="mt-1 text-xs text-gray-700">
          Credit card details from the statement (not saved to the account):
          {cc.statement_balance && <> balance due {cc.statement_balance}</>}
          {cc.minimum_payment && <> · minimum {cc.minimum_payment}</>}
          {cc.due_date && <> · due {cc.due_date}</>}
        </p>
      )}
      {s.image_only_pages && s.image_only_pages.length > 0 && (
        <p className="mt-1 text-xs text-amber-800">Image-only pages (not independently text-verified): {s.image_only_pages.join(', ')}</p>
      )}
    </section>
  )
}
