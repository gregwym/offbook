import { mulDecimal } from './decimal'
import { num } from './money'

export type Vesting = {
  vested_quantity?: string
  unvested_quantity?: string
  unknown_vesting_quantity?: string
  vesting_state?: 'complete' | 'partial' | 'unknown'
  vesting_reason?: string
}

// An Award is the part of a stock plan holding that is not counted as owned.
export type Award = { status: 'Unvested' | 'Vesting unknown'; quantity: string; value: string | null }

// splitVesting tells the units that are owned, which every balance counts, from
// the awards that no balance counts. An ordinary holding is owned in full. The
// value of an award is what it would add at today's price; units whose vesting
// is not known get none.
export function splitVesting(h: Vesting & { quantity: string; price?: string | null }): { owned: string; awards: Award[] } {
  if (!h.vesting_state) return { owned: h.quantity, awards: [] }
  const awards: Award[] = []
  if (num(h.unvested_quantity ?? '0') !== 0) {
    awards.push({ status: 'Unvested', quantity: h.unvested_quantity!, value: h.price ? mulDecimal(h.price, h.unvested_quantity!) : null })
  }
  if (num(h.unknown_vesting_quantity ?? '0') !== 0) {
    awards.push({ status: 'Vesting unknown', quantity: h.unknown_vesting_quantity!, value: null })
  }
  return { owned: h.vested_quantity ?? '0', awards }
}
