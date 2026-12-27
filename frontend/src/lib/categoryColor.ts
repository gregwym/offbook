import type { CSSProperties } from 'react'

// The shared category palette. The order matches the backend's automatic
// color rule, so a swatch, a new category's default and a legacy uncolored
// category all use the same colors. Keep the two lists in sync.
export const CATEGORY_COLOR_PALETTE = [
  { name: 'Blue', hex: '#3B82F6' },
  { name: 'Amber', hex: '#F59E0B' },
  { name: 'Emerald', hex: '#10B981' },
  { name: 'Violet', hex: '#8B5CF6' },
  { name: 'Pink', hex: '#EC4899' },
  { name: 'Cyan', hex: '#06B6D4' },
  { name: 'Orange', hex: '#F97316' },
  { name: 'Indigo', hex: '#6366F1' },
  { name: 'Lime', hex: '#84CC16' },
  { name: 'Fuchsia', hex: '#D946EF' },
  { name: 'Sky', hex: '#0EA5E9' },
  { name: 'Red', hex: '#EF4444' },
  { name: 'Teal', hex: '#14B8A6' },
  { name: 'Yellow', hex: '#EAB308' },
  { name: 'Purple', hex: '#A855F7' },
  { name: 'Rose', hex: '#F43F5E' },
] as const

const HEX_COLOR = /^#[0-9a-fA-F]{6}$/

// safeCategoryColor only passes a canonical #RRGGBB color to inline styles.
export function safeCategoryColor(color?: string | null): string | undefined {
  return color && HEX_COLOR.test(color) ? color : undefined
}

// defaultCategoryColor is the stable display color for an uncolored category.
export function defaultCategoryColor(id: number): string {
  const n = CATEGORY_COLOR_PALETTE.length
  const index = ((Math.trunc(id) % n) + n) % n
  return CATEGORY_COLOR_PALETTE[index].hex
}

// categoryDisplayColor is the one color for a category row, dot or slice: its
// shared catalog color, else the server row's color, else its stable ID color.
export function categoryDisplayColor(
  category?: { id?: number | null; color?: string | null } | null,
  fallback?: string | null,
): string | undefined {
  return safeCategoryColor(category?.color)
    ?? safeCategoryColor(fallback)
    ?? (category?.id != null ? defaultCategoryColor(category.id) : undefined)
}

// The row's left strip takes the category's own color. A row with no single
// category color keeps the neutral .category-strip.
export function categoryStripStyle(color?: string | null): CSSProperties | undefined {
  const safe = safeCategoryColor(color)
  return safe ? { background: safe } : undefined
}
