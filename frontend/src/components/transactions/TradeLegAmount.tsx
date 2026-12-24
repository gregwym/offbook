import { AmountDisplay } from '../AmountDisplay'
import { tradeLeg } from '../../lib/transactionRows'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Transaction } from '../../types/transaction'

export function TradeLegAmount({ leg, asset, account }: { leg: Transaction; asset?: Asset; account?: Account }) {
  const { symbol, digits } = tradeLeg(leg, asset, account)
  return <AmountDisplay amount={leg.amount} currency={symbol} fractionDigits={digits} inflow showPlus />
}
