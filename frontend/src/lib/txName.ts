import type { Transaction } from '../types/transaction'

// The name a transaction row leads with (#579, #1117): a merchant the user
// fixed or a rule renamed comes first, then a CSV row's readable display name,
// then the old cleaned bank string, then the raw one. The raw bank string
// stays in the transaction's details.
export function txDisplayName(t: Pick<Transaction, 'merchant_name' | 'csv_display_name' | 'description_clean' | 'description'>): string {
  return (
    t.merchant_name?.trim() ||
    t.csv_display_name?.trim() ||
    t.description_clean?.trim() ||
    t.description?.trim() ||
    ''
  )
}
