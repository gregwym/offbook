import {
  ArrowDownToLine, ArrowLeftRight, ArrowUpFromLine, Building, Car, Coins, DollarSign, Film, Fuel, Gift, GraduationCap, HeartPulse, House, Percent, Plane, Receipt,
  Repeat, Scale, Shield, Shirt, ShoppingBag, ShoppingCart, Sparkles, Tag, TrendingUp, Utensils, Zap, type LucideIcon,
} from 'lucide-react'
import type { Category } from '../types/category'

// The names the built-in categories are stored with.
const ICONS: Record<string, LucideIcon> = {
  'arrow-down-to-line': ArrowDownToLine, 'arrow-left-right': ArrowLeftRight, 'arrow-up-from-line': ArrowUpFromLine, building: Building, car: Car, coins: Coins, 'dollar-sign': DollarSign, film: Film, fuel: Fuel, gift: Gift,
  'graduation-cap': GraduationCap, 'heart-pulse': HeartPulse, home: House, percent: Percent, plane: Plane, receipt: Receipt,
  repeat: Repeat, scale: Scale, shield: Shield, shirt: Shirt, 'shopping-bag': ShoppingBag, 'shopping-cart': ShoppingCart, sparkles: Sparkles,
  'trending-up': TrendingUp, utensils: Utensils, zap: Zap,
}

// CategoryIcon is a category's own icon and color. One the user made has
// neither and shows a tag.
export function CategoryIcon({ category, size = 34 }: { category?: Pick<Category, 'icon' | 'color'> | null; size?: number }) {
  const Icon = ICONS[category?.icon ?? ''] ?? Tag
  return <IconTile icon={Icon} color={category?.color || 'var(--color-soft)'} size={size} />
}

export function IconTile({ icon: Icon, color, size = 34 }: { icon: LucideIcon; color: string; size?: number }) {
  return (
    <span
      aria-hidden="true"
      className="inline-grid shrink-0 place-items-center rounded-[0.625rem]"
      style={{ width: size, height: size, background: `color-mix(in srgb, ${color} 14%, transparent)`, color: `color-mix(in srgb, ${color} 68%, var(--color-ink))` }}
    >
      <Icon size={Math.round(size * 0.5)} strokeWidth={1.8} />
    </span>
  )
}
