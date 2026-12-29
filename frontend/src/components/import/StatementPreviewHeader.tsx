import { moneyText } from '../../lib/money'
import type { Account } from '../../types/account'
import type { ImportResult } from '../../types/transaction'

export function StatementPreviewHeader({ result, account }: { result: ImportResult; account?: Account }) {
  const s = result.statement
  if (!s) return null
  const cc = s.credit_card
  // The figures come as the statement prints them. What is not a plain number stays as it is.
  const money = (printed: string) => {
    const amount = printed.replace(/,/g, '')
    return /^-?\d+(\.\d+)?$/.test(amount) ? moneyText(amount, s.currency || account?.currency) : printed
  }
  return (
    <section aria-label="Statement summary" className="note">
      <h3 className="eyebrow">Statement preview</h3>
      <dl className="mt-2 grid grid-cols-2 gap-x-4 gap-y-1.5 sm:grid-cols-4">
        <div><dt className="text-xs text-sub">Destination account</dt><dd className="font-medium text-ink">{account?.name ?? 'Selected account'}</dd></div>
        <div><dt className="text-xs text-sub">Institution</dt><dd className="font-medium text-ink">{s.institution || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-sub">Account suffix</dt><dd className="font-medium text-ink">{s.account_last4 || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-sub">Currency</dt><dd className="font-medium text-ink">{s.currency || account?.currency || 'Not stated'}</dd></div>
        <div><dt className="text-xs text-sub">Statement period</dt><dd className="text-ink">{s.period_start || '?'} → {s.period_end || '?'}</dd></div>
        <div><dt className="text-xs text-sub">Pages processed</dt><dd className="text-ink">{s.processed_pages} / {s.page_count}</dd></div>
        <div><dt className="text-xs text-sub">Sent to</dt><dd className="break-all text-ink">{s.target_host || 'Configured host'}</dd></div>
        <div><dt className="text-xs text-sub">Model · effort</dt><dd className="break-all text-ink">{s.model || 'Model default'} · {s.effort ? (s.effort === 'none' ? 'None' : s.effort) : 'Model default'}</dd></div>
      </dl>
      {(s.summary?.opening || s.summary?.closing || s.summary?.debits || s.summary?.credits) && (
        <p className="mt-2 text-xs text-body">
          Statement figures:
          {s.summary.opening && <> opening {money(s.summary.opening)}</>}
          {s.summary.debits && <> · debits {money(s.summary.debits)}</>}
          {s.summary.credits && <> · credits {money(s.summary.credits)}</>}
          {s.summary.net && <> · net {money(s.summary.net)}</>}
          {s.summary.closing && <> · closing {money(s.summary.closing)}</>}
        </p>
      )}
      {cc && (cc.statement_balance || cc.minimum_payment || cc.due_date) && (
        <p className="mt-1 text-xs text-body">
          Credit card details from the statement (not saved to the account):
          {cc.statement_balance && <> balance due {money(cc.statement_balance)}</>}
          {cc.minimum_payment && <> · minimum {money(cc.minimum_payment)}</>}
          {cc.due_date && <> · due {cc.due_date}</>}
        </p>
      )}
      {s.image_only_pages && s.image_only_pages.length > 0 && (
        <p className="mt-1 text-xs text-warn">Image-only pages (not independently text-verified): {s.image_only_pages.join(', ')}</p>
      )}
    </section>
  )
}
