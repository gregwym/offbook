import { ArrowDownLeft, ArrowLeftRight, ArrowUpRight, CircleDashed, Coins, Gift, Landmark, Receipt, Scale, Split, type LucideIcon } from 'lucide-react'
import type { Portfolio, PortfolioActivity, PortfolioActivityKind } from '../../types/portfolio'
import { num, quantityText } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'
import { IconTile } from '../CategoryIcon'
import { DateDisplay } from '../DateDisplay'
import { PanelRow } from './PanelRow'
import { accountName, entryTitle, isIncome } from './view'

const ICONS: Record<PortfolioActivityKind, LucideIcon> = {
  buy: ArrowDownLeft, sell: ArrowUpRight, deposit: ArrowLeftRight, withdrawal: ArrowLeftRight, dividend: Coins, interest: Landmark,
  reward: Gift, fee: Receipt, added: CircleDashed, priced: CircleDashed, adjustment: Scale, split: Split,
}

export function EntryRow({ entry, report, onOpen }: { entry: PortfolioActivity; report: Portfolio; onOpen: () => void }) {
  const color = isIncome(entry) ? 'var(--color-gain)' : entry.kind === 'buy' || entry.kind === 'sell' ? 'var(--color-accent)' : 'var(--color-sub)'
  return (
    <PanelRow
      icon={<IconTile icon={ICONS[entry.kind]} color={color} size={36} />}
      title={entryTitle(entry, report.currency)}
      sub={<><DateDisplay value={entry.date} /> · {accountName(report, entry.account_id)}
        {entry.value_estimated && entry.value != null && <> · Estimated value (not a payment)</>}</>}
      value={<EntryValue entry={entry} currency={report.currency} />}
      onOpen={onOpen}
    />
  )
}

export function EntryValue({ entry, currency }: { entry: PortfolioActivity; currency: string }) {
  if (entry.kind === 'split') return <>{num(entry.quantity) > 0 && '+'}{quantityText(entry.quantity)} {entry.symbol}</>
  if (entry.value == null) return <span className="badge badge-warn">No price</span>
  return <AmountDisplay amount={entry.value} currency={currency} signed={isIncome(entry)} showPlus={isIncome(entry)} />
}
