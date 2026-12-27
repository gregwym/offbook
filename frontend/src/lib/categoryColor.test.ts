import { describe, expect, it } from 'vitest'
import {
  CATEGORY_COLOR_PALETTE,
  categoryStripStyle,
  defaultCategoryColor,
  safeCategoryColor,
} from './categoryColor'

describe('category colors (#1164)', () => {
  it('derives a stable palette color from the category id and cycles the palette', () => {
    const first = defaultCategoryColor(10)
    expect(defaultCategoryColor(10)).toBe(first)
    expect(first).toMatch(/^#[0-9A-F]{6}$/)
    expect(defaultCategoryColor(11)).not.toBe(first)
    expect(defaultCategoryColor(10 + CATEGORY_COLOR_PALETTE.length)).toBe(first)
    expect(defaultCategoryColor(-1)).toMatch(/^#[0-9A-F]{6}$/)
  })

  it('only lets canonical hex colors reach inline styles', () => {
    expect(safeCategoryColor('#a1b2c3')).toBe('#a1b2c3')
    expect(safeCategoryColor('#A1B2C3')).toBe('#A1B2C3')
    for (const bad of ['red', '#fff', 'url(https://example.test/x)', '#123456;background:red', 'rgb(1,2,3)', '']) {
      expect(safeCategoryColor(bad)).toBeUndefined()
    }
    expect(categoryStripStyle('#123abc')).toEqual({ background: '#123abc' })
    expect(categoryStripStyle('url(javascript:alert(1))')).toBeUndefined()
    expect(categoryStripStyle(null)).toBeUndefined()
  })
})
