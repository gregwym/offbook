import { expect } from '@playwright/test'

export async function expectNoOverflow(page) {
  const wide = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(wide, 'no horizontal overflow').toBe(false)
}

// expectInViewport checks that a control lies within the width of the screen as
// the page stands. It must not scroll first: that would bring a control into
// view from the side of a wrapper that scrolls sideways (#511).
export async function expectInViewport(page, locator) {
  await expect(locator).toBeVisible()
  const box = await locator.boundingBox()
  expect(box, 'control is rendered').not.toBeNull()
  expect(box.x, 'control starts on screen').toBeGreaterThanOrEqual(0)
  expect(box.x + box.width, 'control ends on screen').toBeLessThanOrEqual(page.viewportSize().width)
}

// expectReachable checks that all of an open list can be seen and tapped:
// nothing cuts it off, and no bar lies over it.
export async function expectReachable(locator) {
  await expect(locator).toBeVisible()
  await expect(async () => {
    expect(await locator.evaluate((el) => {
      const { left, right, top, bottom } = el.getBoundingClientRect()
      const out = []
      if (left < 0 || top < 0 || right > window.innerWidth || bottom > window.innerHeight) {
        out.push(`${[left, top, right, bottom].map(Math.round)} is outside ${window.innerWidth}x${window.innerHeight}`)
      }
      for (const [x, y] of [[left + 8, top + 8], [right - 8, top + 8], [left + 8, bottom - 8], [right - 8, bottom - 8]]) {
        const at = document.elementFromPoint(x, y)
        if (!el.contains(at)) out.push(`${Math.round(x)},${Math.round(y)} is under ${at?.tagName} ${at?.getAttribute('aria-label') ?? ''}`)
      }
      return out
    })).toEqual([])
  }).toPass({ timeout: 3_000 })
}

// clippedBoxes lists what the user can't see without a sideways scroll: the
// page itself, plus any visible element that clips or side-scrolls its own
// content (#561). A page-level scrollWidth check alone missed #470, #511,
// #512 and #554, where a table or modal wrapper hid the overflow. Intentional
// single-line ellipsis truncation and sr-only 1px boxes are not offenders.
// It measures the page at rest: a sheet that still slides in holds an open
// picker by its own corner instead of the screen's, so the picker sticks out.
export async function clippedBoxes(page) {
  return page.evaluate(async () => {
    await Promise.allSettled(document.getAnimations()
      .filter((a) => a.playState === 'running' && a.effect?.getComputedTiming().endTime !== Infinity)
      .map((a) => a.finished))
    const out = []
    const root = document.documentElement
    if (root.scrollWidth > root.clientWidth + 1) out.push(`page: scrollWidth ${root.scrollWidth} > ${root.clientWidth}`)
    for (const el of document.body.querySelectorAll('*')) {
      if (el.clientWidth <= 1 || el.scrollWidth <= el.clientWidth + 1) continue
      const s = getComputedStyle(el)
      if (!['auto', 'scroll', 'hidden', 'clip'].includes(s.overflowX)) continue
      if (s.textOverflow === 'ellipsis') continue
      if (s.visibility === 'hidden' || el.getClientRects().length === 0) continue
      const label = el.getAttribute('aria-label') || el.getAttribute('data-testid') || (el.textContent || '').trim().slice(0, 40)
      const cls = typeof el.className === 'string' ? el.className.split(/\s+/).slice(0, 4).join('.') : ''
      out.push(`<${el.tagName.toLowerCase()}${cls ? '.' + cls : ''}> "${label}": scrollWidth ${el.scrollWidth} > ${el.clientWidth}`)
    }
    return out
  })
}

// expectNoClipping is a soft assertion so one run reports every page's
// offenders rather than stopping at the first.
export async function expectNoClipping(page, where) {
  expect.soft(await clippedBoxes(page), `${where}: content clipped or side-scrolled`).toEqual([])
}

// WCAG 2 contrast check for visible text with direct text nodes. Formulas and
// thresholds come from W3C WCAG 2.2:
// - relative luminance: https://www.w3.org/TR/WCAG22/#dfn-relative-luminance
// - contrast ratio: https://www.w3.org/TR/WCAG22/#dfn-contrast-ratio
// - minimum contrast (SC 1.4.3): 4.5:1 for normal text, 3:1 for large text
//   (>= 24px, or >= 18.66px bold): https://www.w3.org/TR/WCAG22/#contrast-minimum
// The text paint is the computed color (SVG text paints with fill); the
// background is the first opaque backgroundColor walking up the ancestor chain,
// falling back to white. A 1x1 canvas resolves Tailwind's oklch()/color()
// strings, which getComputedStyle returns verbatim, into sRGB bytes.
// Returns one readable string per failing element so callers can assert on
// counts and attach the worst offenders as test annotations.
export async function contrastViolations(page) {
  return page.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 1
    canvas.height = 1
    const ctx = canvas.getContext('2d', { willReadFrequently: true })
    if (!ctx) return []
    const parseColor = (color) => {
      ctx.clearRect(0, 0, 1, 1)
      ctx.fillStyle = 'rgba(0, 0, 0, 0)'
      ctx.fillStyle = color
      ctx.fillRect(0, 0, 1, 1)
      const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data
      return { r, g, b, a: a / 255 }
    }
    const toLinear = (value) => {
      const srgb = value / 255
      return srgb <= 0.04045 ? srgb / 12.92 : Math.pow((srgb + 0.055) / 1.055, 2.4)
    }
    const luminance = ({ r, g, b }) =>
      0.2126 * toLinear(r) + 0.7152 * toLinear(g) + 0.0722 * toLinear(b)
    const contrastRatio = (foreground, background) => {
      const lumA = luminance(foreground)
      const lumB = luminance(background)
      return (Math.max(lumA, lumB) + 0.05) / (Math.min(lumA, lumB) + 0.05)
    }
    const overlay = (top, under) => {
      if (top.a >= 0.999) return top
      const mix = (channel) => top[channel] * top.a + under[channel] * (1 - top.a)
      return { r: mix('r'), g: mix('g'), b: mix('b'), a: 1 }
    }
    const opaqueBackground = (element) => {
      for (let node = element; node; node = node.parentElement) {
        const bg = parseColor(window.getComputedStyle(node).backgroundColor)
        if (bg.a >= 0.999) return bg
      }
      return { r: 255, g: 255, b: 255, a: 1 }
    }
    const isVisible = (element, style) => {
      if (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse') return false
      if (Number.parseFloat(style.opacity) === 0) return false
      const rect = element.getBoundingClientRect()
      if (rect.width <= 0 || rect.height <= 0) return false
      // Tailwind's sr-only / clip patterns hold 1px boxes that aren't readable.
      if (style.clip === 'rect(0px, 0px, 0px, 0px)' || style.clipPath === 'inset(50%)') return false
      return true
    }
    const hasDirectText = (element) => {
      for (const node of element.childNodes) {
        if (node.nodeType === Node.TEXT_NODE && (node.nodeValue || '').trim() !== '') return true
      }
      return false
    }
    const violations = []
    for (const element of Array.from(document.querySelectorAll('body *'))) {
      const tag = element.tagName.toLowerCase()
      if (['script', 'style', 'link', 'meta', 'noscript', 'template', 'option', 'optgroup'].includes(tag)) continue
      if (!hasDirectText(element)) continue
      const style = window.getComputedStyle(element)
      if (!isVisible(element, style)) continue
      const fontSize = Number.parseFloat(style.fontSize)
      if (!Number.isFinite(fontSize) || fontSize <= 0) continue
      const paint = element instanceof SVGElement && tag !== 'svg' ? style.fill : style.color
      const foreground = parseColor(paint)
      if (foreground.a === 0) continue
      const background = opaqueBackground(element)
      const ratio = contrastRatio(overlay(foreground, background), background)
      const bold = Number.parseInt(style.fontWeight, 10) >= 700 || ['bold', 'bolder'].includes(style.fontWeight)
      const large = fontSize >= 24 || (fontSize >= 18.66 && bold)
      const required = large ? 3 : 4.5
      if (ratio < required) {
        const text = (element.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 40)
        const classes =
          typeof element.className === 'string' ? element.className.trim().split(/\s+/).slice(0, 3).join('.') : ''
        const selector = `<${tag}${classes ? '.' + classes : ''}>`
        const ink = [foreground.r, foreground.g, foreground.b].map((n) => Math.round(n)).join(',')
        const fill = [background.r, background.g, background.b].map((n) => Math.round(n)).join(',')
        violations.push(
          `${selector} "${text}" ${ratio.toFixed(2)} < ${required} (fg ${ink} bg ${fill}; ${fontSize}px${bold ? ' bold' : ''})`,
        )
      }
    }
    return violations
  })
}
