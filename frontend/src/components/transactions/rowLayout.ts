// One row's cells lie on the table's shared subgrid. Below @2xl the selection
// column only exists in selection mode, so each cell's row/column changes.
// Index 0 is browsing, 1 is selection mode.
export const PLACE = {
  name: [
    '@max-2xl:col-start-1 @max-2xl:row-start-1',
    '@max-2xl:col-start-2 @max-2xl:row-start-1',
  ],
  category: [
    '@max-2xl:col-start-1 @max-2xl:col-end-4 @max-2xl:row-start-2',
    '@max-2xl:col-start-2 @max-2xl:col-end-5 @max-2xl:row-start-2',
  ],
  amount: [
    '@max-2xl:col-start-2 @max-2xl:row-start-1',
    '@max-2xl:col-start-3 @max-2xl:row-start-1',
  ],
  details: [
    '@max-2xl:col-start-3 @max-2xl:row-start-1',
    '@max-2xl:col-start-4 @max-2xl:row-start-1',
  ],
} as const

export const ROW = 'col-span-full grid grid-cols-subgrid items-center gap-x-3 px-3.5 md:px-5 @4xl:gap-x-5'
