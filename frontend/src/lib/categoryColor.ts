import type { CSSProperties } from 'react'

// The row's left strip takes the category's own color. A row with no single
// category color keeps the neutral .category-strip.
export function categoryStripStyle(color?: string | null): CSSProperties | undefined {
  return color ? { background: color } : undefined
}
