import { ArrowLeftRight } from 'lucide-react'
import { useSearchTitle } from '../../hooks/useSearchTitle'
import { categoryStripStyle } from '../../lib/categoryColor'
import { type Trade, tradeTitle } from '../../lib/transactionRows'
import { txMatchSnippets } from '../../lib/txName'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { DateDisplay } from '../DateDisplay'
import { RowLink } from '../RowLink'
import { TradeLegAmount } from './TradeLegAmount'
import { PLACE, ROW } from './rowLayout'

// PairedTradeRow is a trade on one line. Its drawer holds the two sides.
export function PairedTradeRow({ trade, account, showAccount, selecting, search, searchLegs, assetByID, categoryByID, onOpen, owner }: {
  trade: Trade
  account?: Account
  showAccount: boolean
  selecting: boolean
  // The search already applied to the results this row belongs to.
  search?: string
  // Legs returned by the current query. An attached partner on a one-asset list
  // stays in the row for display, but cannot be the reason this row matched.
  searchLegs: Transaction[]
  assetByID: Map<number, Asset>
  categoryByID: Map<number, Category>
  onOpen: () => void
  owner?: string
}) {
  const { security, cash } = trade
  const asset = assetByID.get(security.asset_id)
  const title = tradeTitle(trade, asset)
  const accountName = account?.name ?? `#${security.account_id}`
  const category = categoryByID.get(security.category_id ?? 0)
  const { titleRef, shownTitle } = useSearchTitle(title, search)
  const snippets = [...new Set(searchLegs.flatMap((leg) => txMatchSnippets(leg, search, shownTitle)))]
  const place = selecting ? 1 : 0
  return (
    <div role="row" className={`relative border-b border-line py-2.5 last:border-b-0 hover:bg-canvas ${ROW}`}>
      <span aria-hidden="true" className="category-strip" style={categoryStripStyle(category?.color)} />
      {selecting && <span role="cell" className="flex w-4 @max-2xl:col-start-1 @max-2xl:row-start-1" />}
      <div role="cell" className={`flex min-w-0 items-center gap-3 ${PLACE.name[place]}`}>
        <span className="grid size-9 shrink-0 @max-2xl:hidden place-items-center rounded-md bg-tint text-accent"><ArrowLeftRight size={17} /></span>
        <div className="min-w-0 flex-1">
          <div ref={titleRef} className="truncate font-semibold text-ink">{title}</div>
          {snippets.map((snippet) => (
            <div key={snippet} data-search-match className="mt-0.5 truncate text-xs font-medium text-accent" title={snippet}>{snippet}</div>
          ))}
          <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs text-sub">
            <DateDisplay value={security.transaction_date} />
            {showAccount && <span className="inline min-w-0 wrap-anywhere @4xl:hidden" title={accountName}>· {accountName}</span>}
            {owner && <span className="inline min-w-0 wrap-anywhere">· {owner}</span>}
          </div>
        </div>
      </div>
      <span role="cell" className={`min-w-0 truncate text-sub @max-2xl:mt-1 @max-2xl:text-[0.8125rem] ${PLACE.category[place]}`}>{category?.name ?? 'Trade'}</span>
      {showAccount && <span role="cell" title={accountName} className="hidden truncate text-sub @4xl:block">{accountName}</span>}
      <span role="cell" className={`text-right ${PLACE.amount[place]}`}>
        <span className="block font-semibold"><TradeLegAmount leg={security} asset={asset} account={account} /></span>
        <span className="block text-xs text-sub"><TradeLegAmount leg={cash} asset={assetByID.get(cash.asset_id)} account={account} /></span>
      </span>
      <span role="cell" className={`flex justify-end @max-2xl:-ml-2 @max-2xl:-mr-1.5 @max-2xl:w-6 ${PLACE.details[place]}`}>
        <RowLink wide onOpen={onOpen} label={`Open ${title}`} />
      </span>
    </div>
  )
}
