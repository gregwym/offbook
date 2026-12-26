import { Banknote, Bitcoin, Building2, ChartNoAxesCombined, Coins, Gem, Layers, Shapes, type LucideIcon } from 'lucide-react'
import type { PortfolioHolding } from '../../types/portfolio'
import { IconTile } from '../CategoryIcon'
import { kindColor } from './view'

const ICONS: Record<string, LucideIcon> = { fund: ChartNoAxesCombined, equity: Building2, crypto: Coins, bond: Layers, commodity: Gem, fiat: Banknote }

// HoldingIcon shows the asset class, in the color it has in the allocation.
export function HoldingIcon({ holding: { kind, symbol }, size = 38 }: { holding: Pick<PortfolioHolding, 'kind' | 'symbol'>; size?: number }) {
  return <IconTile icon={symbol === 'BTC' ? Bitcoin : ICONS[kind] ?? Shapes} color={kindColor(kind)} size={size} />
}
