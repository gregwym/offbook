import { Link } from 'react-router-dom'
import { AlertTriangle, LineChart as LineChartIcon } from 'lucide-react'
import { AccountBalance } from '../AccountBalance'
import { DateDisplay } from '../DateDisplay'
import { accountTypeLabel } from '../../types/account'
import { PartialBadge } from '../PartialBadge'
import { PriceDate } from '../PriceDate'
import type { InsightsData } from '../../hooks/useScopedInsights'

// ───── Band 5: account list summary ─────
export function AccountsBand({ data }: { data: InsightsData }) {
  return (
    <section className="rounded-lg border border-gray-200 bg-surface">
      <header className="flex items-center gap-2 border-b border-gray-200 px-5 py-3">
        <LineChartIcon size={16} className="text-gray-500" />
        <h2 className="text-sm font-medium uppercase tracking-wider text-gray-500">
          Accounts feeding this
        </h2>
      </header>
      {data.accounts.length === 0 ? (
        <div className="px-5 py-6 text-center text-sm text-gray-400">
          {data.scope === 'household'
            ? 'No shared accounts — visit Accounts (personal) and set visibility to feed this household.'
            : 'No accounts yet — add your first account to start.'}
        </div>
      ) : (
        <ul className="divide-y divide-gray-100">
          {data.accounts.map((a) => (
            <li
              key={a.id}
              className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-x-3 px-5 py-2 text-sm"
            >
              <div>
                <div className="text-gray-900 [overflow-wrap:anywhere]">{a.name}</div>
                <div className="flex flex-wrap gap-x-3 text-xs text-gray-400 [overflow-wrap:anywhere]">
                  <span>{accountTypeLabel(a.account_type)}</span>
                  {a.institution && <span>{a.institution}</span>}
                </div>
                {a.needs_attention && (
                  <Link
                    to={`/accounts/${a.id}/reconciliation`}
                    title="The report differs from the ledger. Review the difference."
                    className="mt-1 inline-flex min-h-10 items-center gap-1 rounded border border-amber-200 bg-amber-50 px-2 text-xs font-medium text-amber-700 hover:bg-amber-100 md:min-h-6"
                  >
                    <AlertTriangle size={12} className="shrink-0" /> needs attention
                  </Link>
                )}
              </div>
              <span className="text-right">
                <AccountBalance accountType={a.account_type} balance={a.balance} currency={a.currency || 'USD'} />
                {!a.balance_complete && <PartialBadge />}
                <PriceDate value={a.prices_from} label="Oldest price" />
              </span>
              {a.balance_checked_on && (
                <span className="col-span-full text-right text-xs text-gray-500">
                  Balance checked <DateDisplay value={a.balance_checked_on} hideYearWhenCurrent={false} />
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
