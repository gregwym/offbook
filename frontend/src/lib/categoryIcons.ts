import {
  ArrowDownToLine, ArrowLeftRight, ArrowUpFromLine, Building, Car, Coins, DollarSign, Film, Fuel, Gift, GraduationCap, HeartPulse, House, Landmark, Percent, Plane, Receipt,
  Repeat, Scale, Shield, Shirt, ShoppingBag, ShoppingCart, Sparkles, Split, Tag, TrendingUp, Utensils, Zap, type LucideIcon,
} from 'lucide-react'

// The local icon set a category may store, with the readable names shown in
// the Settings editor. The backend keeps the same allowlist.
export const CATEGORY_ICON_OPTIONS: { id: string; label: string; Icon: LucideIcon }[] = [
  { id: 'utensils', label: 'Dining', Icon: Utensils },
  { id: 'shopping-cart', label: 'Groceries', Icon: ShoppingCart },
  { id: 'car', label: 'Car', Icon: Car },
  { id: 'fuel', label: 'Fuel', Icon: Fuel },
  { id: 'home', label: 'Home', Icon: House },
  { id: 'building', label: 'Building', Icon: Building },
  { id: 'landmark', label: 'Landmark', Icon: Landmark },
  { id: 'zap', label: 'Utilities', Icon: Zap },
  { id: 'heart-pulse', label: 'Health', Icon: HeartPulse },
  { id: 'shield', label: 'Insurance', Icon: Shield },
  { id: 'film', label: 'Entertainment', Icon: Film },
  { id: 'shopping-bag', label: 'Shopping', Icon: ShoppingBag },
  { id: 'shirt', label: 'Clothing', Icon: Shirt },
  { id: 'graduation-cap', label: 'Education', Icon: GraduationCap },
  { id: 'sparkles', label: 'Personal care', Icon: Sparkles },
  { id: 'gift', label: 'Gifts', Icon: Gift },
  { id: 'plane', label: 'Plane', Icon: Plane },
  { id: 'repeat', label: 'Subscriptions', Icon: Repeat },
  { id: 'receipt', label: 'Receipts', Icon: Receipt },
  { id: 'dollar-sign', label: 'Income', Icon: DollarSign },
  { id: 'arrow-left-right', label: 'Transfer', Icon: ArrowLeftRight },
  { id: 'trending-up', label: 'Investments', Icon: TrendingUp },
  { id: 'arrow-down-to-line', label: 'Investment buys', Icon: ArrowDownToLine },
  { id: 'arrow-up-from-line', label: 'Investment sells', Icon: ArrowUpFromLine },
  { id: 'split', label: 'Stock splits', Icon: Split },
  { id: 'coins', label: 'Coins', Icon: Coins },
  { id: 'percent', label: 'Percent', Icon: Percent },
  { id: 'scale', label: 'Scale', Icon: Scale },
]

export const CATEGORY_ICONS: Record<string, LucideIcon> = Object.fromEntries(
  CATEGORY_ICON_OPTIONS.map((option) => [option.id, option.Icon]),
)

export const CATEGORY_FALLBACK_ICON = Tag
