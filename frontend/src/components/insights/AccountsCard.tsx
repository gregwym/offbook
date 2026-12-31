import { TriangleAlert } from 'lucide-react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import { accountTypeLabel } from '../../types/account'
import { AccountBalance } from '../AccountBalance'
import { CardHeader } from '../CardHeader'
import { DateDisplay } from '../DateDisplay'
import { DetailLink } from '../DetailLink'
import { PartialBadge } from '../PartialBadge'
import { PriceDate } from '../PriceDate'
import { RowLink } from '../RowLink'

export function AccountsCard({ data }: { data: InsightsData }) {
  const personal = data.scope === 'personal'
  return (
    <section aria-label="Accounts" className="card card-pad min-w-0">
      <CardHeader title="Accounts" detail={personal ? { label: 'All accounts', to: '/accounts' } : undefined} />
      {data.accounts.length === 0 ? (
        <p className="empty">
          {personal ? 'No accounts yet — add your first account to start.' : 'No shared accounts yet. Open one of your own accounts to share it.'}
        </p>
      ) : (
        <ul className="mt-2 gap-x-10 md:grid md:grid-cols-2">
          {data.accounts.map((a) => (
            <li key={a.id} className="flex items-start gap-2 border-t border-line py-3 text-[0.8125rem] max-md:first:border-t-0 md:[&:nth-child(-n+2)]:border-t-0">
              <div className="min-w-0 flex-1">
                <div className="font-medium text-ink wrap-anywhere">{a.name}</div>
                <div className="mt-0.5 text-xs text-sub wrap-anywhere">{[a.institution, accountTypeLabel(a.account_type)].filter(Boolean).join(' · ')}</div>
                {a.needs_attention && (
                  <DetailLink to={`/accounts/${a.id}/reconciliation`} title="The report differs from the ledger. Review the difference." className="badge badge-warn mt-1.5 min-h-8 md:min-h-6">
                    <TriangleAlert size={12} className="shrink-0" /> needs attention
                  </DetailLink>
                )}
              </div>
              <div className="shrink-0 text-right font-medium text-ink">
                <AccountBalance accountType={a.account_type} balance={a.balance} currency={a.currency || 'USD'} />
                {!a.balance_complete && <PartialBadge />}
                <PriceDate value={a.prices_from} label="Oldest price" />
                {a.balance_checked_on && (
                  <div className="text-xs font-normal text-sub">Balance checked <DateDisplay value={a.balance_checked_on} hideYearWhenCurrent={false} /></div>
                )}
              </div>
              {personal && <RowLink to={`/accounts/${a.id}`} label={a.account_type === 'loan' ? `${a.name} overview` : `${a.name} transactions`} />}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
