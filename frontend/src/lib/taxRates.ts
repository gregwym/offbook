import type { UpdateUserSettingsInput } from '../types/userSettings'

type Rates = { long_term_tax_rate?: string | null; short_term_tax_rate?: string | null }

function parseRate(text: string): string | null {
  const trimmed = text.trim()
  if (trimmed === '') return ''
  if (!/^\d+(\.\d+)?$/.test(trimmed) || Number(trimmed) > 100) return null
  return trimmed
}

export const TAX_RATE_ERROR = 'Tax rates must be numbers between 0 and 100.'

// taxRateChange is what to save for the typed rates: nothing when they match
// the saved ones, and null when one is not a percentage. An empty rate clears
// the saved one.
export function taxRateChange(saved: Rates, longText: string, shortText: string): UpdateUserSettingsInput | null {
  const long = parseRate(longText)
  const short = parseRate(shortText)
  if (long == null || short == null) return null
  const change: UpdateUserSettingsInput = {}
  if (long !== (saved.long_term_tax_rate ?? '')) {
    if (long === '') change.clear_long_term_tax_rate = true
    else change.long_term_tax_rate = long
  }
  if (short !== (saved.short_term_tax_rate ?? '')) {
    if (short === '') change.clear_short_term_tax_rate = true
    else change.short_term_tax_rate = short
  }
  return change
}
