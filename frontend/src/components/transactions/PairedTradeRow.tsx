import { ArrowLeftRight } from 'lucide-react'
import { type Trade, tradeTitle } from '../../lib/transactionRows'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Category } from '../../types/category'
import { DateDisplay } from '../DateDisplay'
import { RowLink } from '../RowLink'
import { TradeLegAmount } from './TradeLegAmount'
import { ROW, UNDER_NAME } from './TransactionTable'

// PairedTradeRow is a trade on one line. Its drawer holds the two sides.
export function PairedTradeRow({ trade, account, showAccount, assetByID, categoryByID, onOpen }: {
  trade: Trade
  account?: Account
  showAccount: boolean
  assetByID: Map<number, Asset>
  categoryByID: Map<number, Category>
  onOpen: () => void
}) {
  const { security, cash } = trade
  const asset = assetByID.get(security.asset_id)
  const title = tradeTitle(trade, asset)
  const accountName = account?.name ?? `#${security.account_id}`
  const category = categoryByID.get(security.category_id ?? 0)?.name
  return (
    <div role="row" className={`relative border-b border-line py-2.5 last:border-b-0 hover:bg-canvas ${ROW}`}>
      <span role="cell" className="w-4" />
      <div role="cell" className="flex min-w-0 items-center gap-3">
        <span className="grid size-9 shrink-0 @max-2xl:hidden place-items-center rounded-md bg-tint text-accent"><ArrowLeftRight size={17} /></span>
        <div className="min-w-0 flex-1">
          <div className="truncate font-semibold text-ink">{title}</div>
          <div className="text-xs text-sub">
            <DateDisplay value={security.transaction_date} />
            {showAccount && <span className="hidden @2xl:inline @4xl:hidden"> · {accountName}</span>}
          </div>
        </div>
      </div>
      <span role="cell" className={`truncate text-sub @max-2xl:mt-1 @max-2xl:text-[0.8125rem] ${UNDER_NAME}`}>{category ?? 'Trade'}</span>
      {showAccount && <span role="cell" className="hidden truncate text-sub @4xl:block">{accountName}</span>}
      <span role="cell" className="text-right">
        <span className="block font-semibold"><TradeLegAmount leg={security} asset={asset} account={account} /></span>
        <span className="block text-xs text-sub"><TradeLegAmount leg={cash} asset={assetByID.get(cash.asset_id)} account={account} /></span>
      </span>
      <span role="cell" className="flex justify-end @max-2xl:-ml-2 @max-2xl:-mr-1.5 @max-2xl:w-6">
        <RowLink wide onOpen={onOpen} label={`Open ${title}`} />
      </span>
    </div>
  )
}
