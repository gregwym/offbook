import type { InsightsData } from '../../hooks/useScopedInsights'
import { addDecimal } from '../../lib/decimal'
import { moneyText, num, share } from '../../lib/money'
import { assetKindLabel } from '../../types/asset'
import { AccountBalance } from '../AccountBalance'
import { AmountDisplay } from '../AmountDisplay'
import { CardHeader } from '../CardHeader'
import { ShareBar } from '../charts/ShareBar'
import { PartialBadge } from '../PartialBadge'
import { RowLink } from '../RowLink'
import { DetailSheet } from './DetailSheet'
import { KindTable } from './NetWorthCard'
import type { PeriodView } from './view'

export function AllocationCard({ data, onOpen }: { data: InsightsData; onOpen: () => void }) {
  return (
    <section aria-label="Asset allocation" className="card card-pad min-w-0">
      <CardHeader title="Asset allocation" detail={data.allocation.length > 0 ? { label: 'Asset allocation details', onOpen } : undefined} />
      <Allocation data={data} />
    </section>
  )
}

function Allocation({ data }: { data: InsightsData }) {
  const rows = [...data.allocation].sort((a, b) => {
    const debt = Number(a.kind === 'debt') - Number(b.kind === 'debt')
    return debt !== 0 ? debt : num(b.value) - num(a.value)
  })
  if (rows.length === 0) return <p className="empty">No investments yet — add a brokerage or crypto account to see allocation.</p>
  // One asset class is a 100% ring that says nothing (#629). Debt has no share.
  if (rows.length === 1) {
    const only = rows[0]
    return (
      <p className="mt-3 text-sm text-body">
        {assetKindLabel(only.kind)} · <AmountDisplay amount={only.value} currency={data.net_worth_currency} />
        {only.kind !== 'debt' && ` · ${share(Math.max(num(only.value), 0), Math.max(num(only.value), 0))}`}
        {!only.complete && <PartialBadge />}
      </p>
    )
  }
  return (
    <>
      <ShareBar
        totalLabel="Total"
        total={rows.reduce((sum, r) => addDecimal(sum, r.value), '0')}
        currency={data.net_worth_currency}
        slices={rows.map((r) => ({ key: r.kind, name: assetKindLabel(r.kind), amount: r.value, note: !r.complete && <PartialBadge />, unshared: r.kind === 'debt' }))}
        rowLabel={(p, sum) => `${p.name} ${moneyText(p.amount, data.net_worth_currency)}${p.unshared ? '' : ` ${share(p.value, sum)}`}`}
      />
      {rows.some((r) => !r.complete) && (
        <p className="mt-3 text-xs text-warn">Classes marked “partial” hold assets without prices. The bar and shares count the priced part only.</p>
      )}
    </>
  )
}

export function AllocationDetail({ data, view, onClose }: { data: InsightsData; view: PeriodView; onClose: () => void }) {
  const invested = data.accounts.filter((a) => a.account_type === 'investment' || a.account_type === 'crypto')
  return (
    <DetailSheet title="Asset allocation" onClose={onClose}>
      <div className="sheet-body">
        <h3 className="mb-2 text-sm font-semibold">Today</h3>
        <Allocation data={data} />
        {data.scope === 'personal' && invested.length > 0 && (
          <>
            <h3 className="mt-6 text-sm font-semibold">Holdings by account today</h3>
            <ul className="mt-1 divide-y divide-line text-[0.8125rem]">
              {invested.map((a) => (
                <li key={a.id} className="flex items-center gap-3 py-1.5">
                  <span className="min-w-0 flex-1 truncate">{a.name}</span>
                  <span className="text-ink"><AccountBalance accountType={a.account_type} balance={a.balance} currency={a.currency || 'USD'} /></span>
                  <RowLink to={`/accounts/${a.id}/holdings`} label={`${a.name} holdings`} />
                </li>
              ))}
            </ul>
          </>
        )}
        <KindTable data={data} view={view} caption={view.report && `Change by asset class, ${view.report.period.label}`} />
      </div>
    </DetailSheet>
  )
}
