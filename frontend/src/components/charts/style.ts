// What every chart shares. Fills come from the design tokens, so dark mode follows.
export const SERIES = [1, 2, 3, 4, 5, 6].map((n) => `var(--color-series-${n})`)
export const AXIS = { fontSize: 11, fill: 'var(--color-sub)' }
export const GRID = { stroke: 'var(--color-line)', strokeDasharray: '3 4', vertical: false }
