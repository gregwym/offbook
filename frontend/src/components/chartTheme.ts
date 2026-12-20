import type { CSSProperties } from 'react'

// Theme tokens for Recharts chrome (grid, axes, tooltips, legend). Data-series
// colors stay in chartColors.ts and at the call sites.
export const chartGridStroke = 'var(--color-gray-200)'
export const chartAxisTick = { fontSize: 11, fill: 'var(--color-gray-600)' }
export const chartLabelFill = 'var(--color-gray-600)'
export const chartLabelStrongFill = 'var(--color-gray-900)'

export const chartTooltipContentStyle: CSSProperties = {
  backgroundColor: 'var(--color-surface)',
  border: '1px solid var(--color-gray-200)',
  borderRadius: '0.375rem',
  color: 'var(--color-gray-900)',
  fontSize: '12px',
}
export const chartTooltipLabelStyle: CSSProperties = { color: 'var(--color-gray-700)' }
export const chartTooltipItemStyle: CSSProperties = { color: 'var(--color-gray-900)' }
export const chartLegendStyle: CSSProperties = { fontSize: 12, color: 'var(--color-gray-700)' }
