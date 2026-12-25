import type { Transaction } from '../types/transaction'

// The name a transaction row leads with (#579): the merchant the user fixed
// (#569) or a rule renamed (#534), else the cleaned bank string, else the raw
// one. The raw bank string stays in the transaction's details.
export function txDisplayName(t: Pick<Transaction, 'merchant_name' | 'description_clean' | 'description'>): string {
  return (
    t.merchant_name?.trim() ||
    t.description_clean?.trim() ||
    t.description?.trim() ||
    ''
  )
}
