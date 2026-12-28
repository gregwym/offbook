import { absDecimal, addDecimal } from '../../lib/decimal'
import type { ImportResult } from '../../types/transaction'

export function signTotals(result: ImportResult) {
  let moneyIn = '0'
  let moneyOut = '0'
  let inCount = 0
  let outCount = 0
  let potentialIn = 0
  let potentialOut = 0
  for (const row of result.rows) {
    // Duplicates, excluded/review rows, invalid rows and non-flow rows never
    // count. A trade row's effective cash is the signed trade cash the detail
    // shows next to its units, never its units or quantity × price; a stock
    // row without cash moves no money. Ordinary cash rows keep their amount.
    if (row.status !== 'new') continue
    if (['opening', 'closing', 'position'].includes(row.activity ?? '')) continue
    const cash = (row.symbol ? row.cash : row.amount)?.trim() ?? ''
    if (!cash) continue
    const negative = cash.startsWith('-')
    // Money in that already has a category is a known repayment, refund or
    // reward, not a purchase exported backwards. Trades do not vote on the
    // statement direction; their cash only adds to the totals.
    const identified = row.card_credit?.category_id != null || !!row.symbol
    if (negative) {
      moneyOut = addDecimal(moneyOut, absDecimal(cash))
      outCount++
      if (!identified) potentialOut++
    } else {
      moneyIn = addDecimal(moneyIn, cash)
      inCount++
      if (!identified) potentialIn++
    }
  }
  // On a credit card or loan most rows should be money out.
  return { moneyIn, moneyOut, inCount, outCount, mostlyIn: !result.mapping.flip_sign && potentialIn > potentialOut }
}
