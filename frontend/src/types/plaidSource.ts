export type PlaidSource = {
  id: number
  provider_id: string
  product: 'bank' | 'investment'
  event: 'added' | 'modified' | 'removed' | 'investment'
  booked_date: string
  request_id: string
  first_seen_at: string
  last_seen_at: string
  outcome: string
  reason?: string
  transaction_id?: number
  cash_transaction_id?: number
}

export type PlaidSourceDetail = PlaidSource & {
  payload: string
  supplemental_description?: { text: string; received_at: string }
  security?: string
  entries: { id: number; symbol: string; amount: string; date: string; kind: string; deleted: boolean }[]
}

export type PlaidPreviewLine = {
  id?: number
  symbol: string
  date: string
  kind: string
  amount: string
  pending: boolean
  description?: string
  merchant?: string
  posted_date?: string
}

export type PlaidSourcePreview = {
  sources: number
  changes: { source_id?: number; before?: PlaidPreviewLine; after?: PlaidPreviewLine }[]
  excluded: { source_id: number; reason: string }[]
  balances: { asset_id: number; symbol: string; date: string; before?: string; after?: string; difference: string }[]
}
