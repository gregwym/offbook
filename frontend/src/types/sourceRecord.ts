// A source record is one thing a bank connection reported or one line of an
// imported file. Several can stand behind one ledger entry.
export type SourceRecord = {
  id: number
  source: string
  source_key: string
  // Where it came from: the bank, or the name of the file.
  origin?: string
  description?: string
  current: boolean
  event?: string
  line?: number
  booked_date: string
  outcome: string
  reason?: string
  transaction_id?: number
  cash_transaction_id?: number
  first_seen_at?: string
  last_seen_at?: string
}

export type SourceRecordDetail = SourceRecord & {
  payload: string
  supplemental_description?: { text: string; received_at: string }
  security?: string
  entries: { id: number; symbol: string; amount: string; date: string; kind: string; deleted: boolean }[]
}
