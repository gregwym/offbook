import { DetailLink } from '../DetailLink'
import { investmentLink } from '../../lib/investmentLink'
import { type Trade, tradeTitle } from '../../lib/transactionRows'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { DateDisplay } from '../DateDisplay'
import { DetailLine } from '../DetailLine'
import { ModalShell } from '../ModalShell'
import { RowLink } from '../RowLink'
import { transactionView } from './transactionView'

// TradeDrawer shows the two sides of a trade. Each side opens on its own.
export function TradeDrawer({ trade, account, assetByID, categoryByID, showInvestmentsLink = true, onOpen, onClose }: {
  trade: Trade
  account?: Account
  assetByID: Map<number, Asset>
  categoryByID: Map<number, Category>
  // Another member's trade belongs to their book, not the reader's personal
  // Investments page.
  showInvestmentsLink?: boolean
  onOpen: (leg: Transaction) => void
  onClose: () => void
}) {
  const { security, cash } = trade
  return (
    <ModalShell title={tradeTitle(trade, assetByID.get(security.asset_id))} sub={<DateDisplay value={security.transaction_date} />} dismissable onClose={onClose}>
      <div className="sheet-body">
        <ul aria-label="Trade legs" className="divide-y divide-line">
          {[security, cash].map((leg) => {
            const category = categoryByID.get(leg.category_id ?? 0)
            const view = transactionView({ tx: leg, account, asset: assetByID.get(leg.asset_id), category })
            return (
              <li key={leg.id} className="flex items-center gap-3 py-3">
                <div className="min-w-0 flex-1">
                  <div className="font-semibold text-ink">{view.name}</div>
                  <div className="text-xs text-sub">{category?.name ?? 'Uncategorized'}</div>
                </div>
                <span className="font-semibold">{view.amount}</span>
                <RowLink onOpen={() => onOpen(leg)} label={`Open ${view.name}`} />
              </li>
            )
          })}
        </ul>
        <dl className="mt-4 divide-y divide-line border-t border-line">
          <DetailLine label="Account">{account?.name ?? `#${security.account_id}`}</DetailLine>
        </dl>
        {/* The records of its own account always reach the trade. All accounts
            together are compared only from where the last of them starts. */}
        {showInvestmentsLink && (
          <DetailLink className="link mt-3 inline-flex" to={investmentLink({ account: security.account_id, asset: security.asset_id })}>View {assetByID.get(security.asset_id)?.symbol} in Investments</DetailLink>
        )}
      </div>
    </ModalShell>
  )
}
