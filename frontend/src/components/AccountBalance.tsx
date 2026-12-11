import { AmountDisplay } from './AmountDisplay'
import { isLiabilityType } from '../types/account'
import { subDecimal } from '../lib/decimal'

export function AccountBalance({ accountType, liability, balance, currency }: {
  // Either the account's type, or liability=true for a liabilities-only
  // subtotal (Credit cards / Loans groups).
  accountType?: string
  liability?: boolean
  balance: string
  currency: string
}) {
  const isLiability = liability ?? isLiabilityType(accountType ?? '')
  const amount = isLiability ? subDecimal(balance, '0') : balance
  const formatted = <AmountDisplay amount={amount} currency={currency} />
  if (isLiability && amount !== '0' && !amount.startsWith('-')) {
    return (
      <span title="In credit: the lender owes you">
        {formatted}{' '}
        <span className="text-xs font-normal text-gray-500">credit</span>
      </span>
    )
  }
  return formatted
}
