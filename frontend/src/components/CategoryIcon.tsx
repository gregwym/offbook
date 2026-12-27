import type { LucideIcon } from 'lucide-react'
import type { Category } from '../types/category'
import { defaultCategoryColor, safeCategoryColor } from '../lib/categoryColor'
import { CATEGORY_FALLBACK_ICON, CATEGORY_ICONS } from '../lib/categoryIcons'

// CategoryIcon is a category's own icon and color. A category without an icon
// shows Tag; a missing color falls back to the same stable ID color the
// server reads.
export function CategoryIcon({ category, size = 34 }: {
  category?: (Pick<Category, 'icon' | 'color'> & { id?: number }) | null
  size?: number
}) {
  const Icon = CATEGORY_ICONS[category?.icon ?? ''] ?? CATEGORY_FALLBACK_ICON
  const color = safeCategoryColor(category?.color)
    ?? (category?.id != null ? defaultCategoryColor(category.id) : 'var(--color-soft)')
  return <IconTile icon={Icon} color={color} size={size} />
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
