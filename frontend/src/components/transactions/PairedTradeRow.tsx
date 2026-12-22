import { useState } from 'react'
import { ChevronDown, ChevronRight } from 'lucide-react'
import { DateDisplay } from '../DateDisplay'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { TradeLegAmount } from './TradeLegAmount'
import { TransactionRow } from './TransactionRow'

type PairedTradeRowProps = {
  legA: Transaction
  legB: Transaction
  account?: Account
  showAccount?: boolean
  assetByID: Map<number, Asset>
  categories: Category[]
  categoryByID: Map<number, Category>
  onCategoryChange: (legID: number, catID: number | null) => void
  onCreateRule: (tx: Transaction) => void
  onEditDetails: (tx: Transaction) => void
  onDelete: (tx: Transaction) => void
}

// PairedTradeRow renders two paired transaction rows (a trade) as a
// single collapsed line: "Bought N AAPL @ $P · -$cash". Expanding shows
// both legs as full standalone rows. The collapsed view is read-only
// (no per-leg category edits) — for those, expand.
export function PairedTradeRow({
  legA,
  legB,
  account,
  showAccount = true,
  assetByID,
  categories,
  categoryByID,
  onCategoryChange,
  onCreateRule,
  onEditDetails,
  onDelete,
}: PairedTradeRowProps) {
  const [expanded, setExpanded] = useState(false)

  const cashAssetID = account?.primary_quote_asset_id
  const aIsCash = legA.asset_id === cashAssetID
  const bIsCash = legB.asset_id === cashAssetID
  const [securityLeg, cashLeg] = aIsCash && !bIsCash ? [legB, legA] : [legA, legB]

  const securityAsset = assetByID.get(securityLeg.asset_id)
  const cashAsset = assetByID.get(cashLeg.asset_id)
  const securityAmount = <TradeLegAmount leg={securityLeg} asset={securityAsset} account={account} />
  const cashAmount = <TradeLegAmount leg={cashLeg} asset={cashAsset} account={account} />
  const quantity = securityLeg.amount
  const direction = quantity.startsWith('-') ? 'Sell' : 'Buy'
  const title = aIsCash !== bIsCash && securityAsset && /[1-9]/.test(quantity)
    ? `${direction} ${securityAsset.symbol}`
    : 'Trade'

  return (
    <>
      <tr className="hover:bg-gray-50">
        <td className="px-2 py-2 md:px-3"></td>
        <td className="hidden px-3 py-2 text-gray-700 md:table-cell">
          <DateDisplay value={securityLeg.transaction_date} />
        </td>
        <td className="px-2 py-2 text-gray-900 md:px-3">
          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className="mr-1 inline-flex items-center text-gray-400 hover:text-gray-700"
            aria-label={expanded ? 'Collapse trade' : 'Expand trade'}
            title={expanded ? 'Collapse legs' : 'Show both legs'}
          >
            {expanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
          </button>
          <span className="font-medium">{title}</span>
          <div className="mt-1 text-xs text-gray-500 md:hidden">
            <DateDisplay value={securityLeg.transaction_date} />
            {showAccount && ` · ${account?.name ?? `#${securityLeg.account_id}`}`}
          </div>
          {/* No Amount column on a phone (#590): both legs under the name. */}
          <div className="mt-1 flex flex-wrap gap-2 text-xs tabular-nums md:hidden">
            {securityAmount}
            <span className="text-gray-500">
              {cashAmount}
            </span>
          </div>
        </td>
        <td className="hidden px-3 py-2 text-gray-400 md:table-cell">—</td>
        <td className="hidden px-3 py-2 text-right md:table-cell">
          <div className="tabular-nums">
            {securityAmount}
          </div>
          <div className="tabular-nums text-xs text-gray-500">
            {cashAmount}
          </div>
        </td>
        {showAccount && <td className="hidden px-3 py-2 text-gray-700 md:table-cell">{account?.name ?? `#${securityLeg.account_id}`}</td>}
        <td className="hidden px-3 py-2 text-gray-400 italic text-xs md:table-cell">expand to edit</td>
        <td className="hidden px-3 py-2 md:table-cell"></td>
      </tr>
      {expanded && (
        <>
          <TransactionRow
            tx={securityLeg}
            account={account}
            showAccount={showAccount}
            asset={securityAsset}
            categories={categories}
            currentCategory={securityLeg.category_id ? categoryByID.get(securityLeg.category_id) : undefined}
            onCategoryChange={(catID) => onCategoryChange(securityLeg.id, catID)}
            onCreateRule={() => onCreateRule(securityLeg)}
            onEditDetails={() => onEditDetails(securityLeg)}
            onDelete={() => onDelete(securityLeg)}
            indented
          />
          <TransactionRow
            tx={cashLeg}
            account={account}
            showAccount={showAccount}
            asset={cashAsset}
            categories={categories}
            currentCategory={cashLeg.category_id ? categoryByID.get(cashLeg.category_id) : undefined}
            onCategoryChange={(catID) => onCategoryChange(cashLeg.id, catID)}
            onCreateRule={() => onCreateRule(cashLeg)}
            onEditDetails={() => onEditDetails(cashLeg)}
            onDelete={() => onDelete(cashLeg)}
            indented
          />
        </>
      )}
    </>
  )
}
