// Loan terms, payments and projections (#1242). Dates are YYYY-MM-DD, money
// and rates are decimal strings.

export type LoanTermParts = {
  rate?: string
  rate_type?: string
  rate_changes_on?: string
  principal_and_interest?: string
  escrow?: string
  matures_on?: string
  interest_only_until?: string
  opened_on?: string
  original_amount?: string
  credit_limit?: string
  escrow_balance?: string
}

export type LoanTermDay = {
  effective_on: string
  terms: LoanTermParts
  changed?: string[]
}

export type LoanTermData = LoanTermParts & {
  id?: number
  effective_on: string
  source?: string
  import_job_id?: number
}

export type LoanPaymentData = {
  id?: number
  date: string
  total?: string
  principal?: string
  interest?: string
  escrow?: string
  fees?: string
  unapplied?: string
  source?: string
}

export type AmortRow = {
  date: string
  rate: string
  payment: string
  interest: string
  principal: string
  extra?: string
  balance: string
}

export type LoanProjection = {
  payoff_date?: string
  paid_off?: boolean
  estimated?: boolean
  remaining_interest: string
  total_months: number
  missing?: string[]
  note?: string
  schedule?: AmortRow[]
}

export type LoanBalancePoint = {
  date: string
  principal: string
}

export type LoanView = {
  account_id: number
  currency: string
  as_of: string
  balance: string
  principal: string
  current_terms: LoanTermParts
  next_payment_on?: string
  terms_history: LoanTermDay[]
  term_rows: LoanTermData[]
  payments: LoanPaymentData[]
  projection: LoanProjection
  balance_history: LoanBalancePoint[]
  // The fixed asset this loan paid for (#1243). Hidden still names it so
  // the loan page and settings can show what it points to.
  fixed_asset?: { id: number; name: string; hidden: boolean } | null
}

export type LoanTermInput = {
  effective_on: string
  rate?: string | null
  rate_type?: string | null
  rate_changes_on?: string | null
  principal_and_interest?: string | null
  escrow?: string | null
  matures_on?: string | null
  interest_only_until?: string | null
  opened_on?: string | null
  original_amount?: string | null
  credit_limit?: string | null
  escrow_balance?: string | null
}

export type LoanPaymentInput = {
  date: string
  total?: string | null
  principal?: string | null
  interest?: string | null
  escrow?: string | null
  fees?: string | null
  unapplied?: string | null
}

export type LoanProjectionInput = {
  extra_monthly?: string
  extra_once_on?: string
  extra_once?: string
}

export type LoanExtraSummary = {
  projection: LoanProjection
  interest_saved: string
  months_earlier: number
}

export type LoanPreview = {
  effective_on?: string
  terms: LoanTermParts
  previous?: LoanTermParts
  changed?: string[]
  payments: LoanPaymentData[]
  notes?: string[]
}
