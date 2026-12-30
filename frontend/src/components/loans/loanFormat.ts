import { addDecimal, isZero } from '../../lib/decimal'
import { moneyText } from '../../lib/money'
import type { AmortRow, LoanPaymentData, LoanTermDay, LoanTermParts, LoanView } from '../../types/loan'

// Formats a loan's decimal rate as a percent, keeping at least two decimals.
export function formatRate(rate: string): string {
  const value = Number(rate)
  if (!Number.isFinite(value)) return `${rate}%`
  return `${value.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 3 })}%`
}

// monthYear writes a YYYY-MM-DD date as the month and year, e.g. Apr 2049.
export function monthYear(date: string | null | undefined): string {
  if (!date) return ''
  const [y, m] = date.slice(0, 10).split('-').map(Number)
  if (!y || !m) return date
  return new Intl.DateTimeFormat('en-US', { month: 'short', year: 'numeric', timeZone: 'UTC' })
    .format(new Date(Date.UTC(y, m - 1, 1)))
}

// fullDate writes a YYYY-MM-DD date for an accessible name or sentence.
export function fullDate(date: string): string {
  const [y, m, d] = date.slice(0, 10).split('-').map(Number)
  if (!y || !m || !d) return date
  return new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric', timeZone: 'UTC' })
    .format(new Date(Date.UTC(y, m - 1, d)))
}

export function cleanNumber(value: string): string | null {
  const t = value.trim().replace(/[$,%\s]/g, '')
  if (t === '') return null
  return t
}

export function yearOf(date: string): number {
  return Number(date.slice(0, 4))
}

export function addMoney(...parts: (string | undefined | null)[]): string {
  return parts.reduce<string>((sum, part) => part ? addDecimal(sum, part) : sum, '0')
}

export function positiveMoney(amount: string | undefined | null): string | undefined {
  return amount && !isZero(amount) && Number(amount) > 0 ? amount : undefined
}

export function sumPayments(rows: LoanPaymentData[], key: 'total' | 'principal' | 'interest' | 'escrow' | 'fees' | 'unapplied') {
  return rows.reduce((sum, row) => addDecimal(sum, row[key] ?? '0'), '0')
}

// groupPayments keeps the newest years first and each year's rows newest first.
export function groupPayments(payments: LoanPaymentData[]): [string, LoanPaymentData[]][] {
  const sorted = [...payments].sort((a, b) => b.date.localeCompare(a.date) || (b.id ?? 0) - (a.id ?? 0))
  const groups = new Map<string, LoanPaymentData[]>()
  for (const p of sorted) {
    const year = p.date.slice(0, 4)
    groups.set(year, [...(groups.get(year) ?? []), p])
  }
  return [...groups.entries()].sort((a, b) => b[0].localeCompare(a[0]))
}

export function yearGroups(schedule: AmortRow[] | undefined): [string, AmortRow[]][] {
  const groups = new Map<string, AmortRow[]>()
  for (const row of [...(schedule ?? [])].sort((a, b) => a.date.localeCompare(b.date))) {
    const year = row.date.slice(0, 4)
    groups.set(year, [...(groups.get(year) ?? []), row])
  }
  return [...groups.entries()]
}

export function scheduleRange(schedule: AmortRow[] | undefined): string {
  const years = yearGroups(schedule).map(([year]) => year)
  if (years.length === 0) return ''
  return years[0] === years[years.length - 1] ? years[0] : `${years[0]}–${years[years.length - 1]}`
}

export function scheduleSummary(schedule: AmortRow[] | undefined): string {
  const range = scheduleRange(schedule)
  return range || 'Not available'
}

export const TERM_FIELDS: { key: keyof LoanTermParts; label: string; kind: 'rate' | 'text' | 'date' | 'money' }[] = [
  { key: 'rate', label: 'Interest rate', kind: 'rate' },
  { key: 'rate_type', label: 'Rate type', kind: 'text' },
  { key: 'rate_changes_on', label: 'Next rate change', kind: 'date' },
  { key: 'principal_and_interest', label: 'Monthly principal & interest', kind: 'money' },
  { key: 'escrow', label: 'Monthly escrow', kind: 'money' },
  { key: 'matures_on', label: 'Maturity date', kind: 'date' },
  { key: 'interest_only_until', label: 'Interest-only until', kind: 'date' },
  { key: 'opened_on', label: 'Loan date', kind: 'date' },
  { key: 'original_amount', label: 'Original amount', kind: 'money' },
  { key: 'credit_limit', label: 'Credit limit', kind: 'money' },
  { key: 'escrow_balance', label: 'Escrow balance', kind: 'money' },
]

export function termField(field: string) {
  return TERM_FIELDS.find((f) => f.key === field)
}

export function termText(field: string, value: string | undefined, currency: string): string {
  if (value === undefined || value === '') return 'not set'
  const meta = termField(field)
  if (meta?.kind === 'rate') return formatRate(value)
  if (meta?.kind === 'money') return moneyText(value, currency)
  if (meta?.kind === 'date') return fullDate(value)
  if (field === 'rate_type') return value.charAt(0).toUpperCase() + value.slice(1)
  return value
}

export function termLines(parts: LoanTermParts): { key: string; label: string; value: string; kind: string }[] {
  return TERM_FIELDS
    .filter((f) => parts[f.key] !== undefined && parts[f.key] !== '')
    .map((f) => ({ key: f.key, label: f.label, value: parts[f.key] as string, kind: f.kind }))
}

export function changedLines(day: LoanTermDay): { key: string; label: string; value: string; kind: string }[] {
  const changed = day.changed && day.changed.length > 0 ? day.changed : Object.keys(day.terms).filter((k) => day.terms[k as keyof LoanTermParts])
  return changed.map((key) => {
    const meta = termField(key)
    return {
      key,
      label: meta?.label ?? key.replace(/_/g, ' '),
      value: day.terms[key as keyof LoanTermParts] ?? '',
      kind: meta?.kind ?? 'text',
    }
  })
}

export type MissingKinds = {
  rate: boolean
  payment: boolean
  lineOfCredit: boolean
  aboveInterest: boolean
  payoffDate: boolean
  any: boolean
}

export function missingKinds(missing: string[] | undefined): MissingKinds {
  const list = missing ?? []
  const lineOfCredit = list.some((m) => m.includes('line of credit'))
  const aboveInterest = list.some((m) => m.includes('above interest'))
  const payment = list.some((m) => m.startsWith('monthly payment') && !m.includes('line of credit') && !m.includes('above interest'))
  const rate = list.some((m) => m.startsWith('interest rate'))
  const payoffDate = list.some((m) => m === 'payoff date')
  return { rate, payment, lineOfCredit, aboveInterest, payoffDate, any: list.length > 0 }
}

// missingLabel says in a few words what a position needs, or why it is not worked out.
export function missingLabel(kinds: MissingKinds): string {
  if (kinds.lineOfCredit) return 'No fixed payment'
  if (kinds.rate) return 'Missing interest rate'
  if (kinds.payment) return 'Missing monthly payment'
  return 'Not worked out'
}

export function paymentYear(view: LoanView): { year: string; current: boolean } | null {
  if (view.payments.length === 0) return null
  const currentYear = view.as_of.slice(0, 4)
  if (view.payments.some((p) => p.date.slice(0, 4) === currentYear)) return { year: currentYear, current: true }
  const latest = [...view.payments].map((p) => p.date.slice(0, 4)).sort().at(-1)!
  return { year: latest, current: false }
}

export type NextPayment = {
  state: 'ok' | 'paid-off' | 'line-of-credit' | 'missing-payment' | 'missing-rate' | 'empty' | 'interest-only'
  date?: string
  total?: string
  principal?: string
  interest?: string
  escrow?: string
  combined?: boolean
  note?: string
  fill?: boolean
  message?: string
}

// nextPayment works out what the next payment costs from the first projected
// month and the current escrow, so the total is always the parts added up.
export function nextPayment(view: LoanView): NextPayment {
  const t = view.current_terms
  const proj = view.projection
  const kinds = missingKinds(proj.missing)
  const escrow = positiveMoney(t.escrow)
  if (proj.paid_off) return { state: 'paid-off', message: 'No next payment' }
  if (kinds.lineOfCredit) {
    return {
      state: 'line-of-credit', fill: true, message: 'A line of credit has no fixed monthly payment',
      note: t.credit_limit ? `Credit limit ${moneyText(t.credit_limit, view.currency || 'USD')}` : undefined,
    }
  }
  if (t.interest_only_until && !t.principal_and_interest && kinds.rate) {
    return { state: 'missing-rate', fill: true, message: 'Add the interest rate to see the next payment' }
  }
  const first = proj.schedule?.[0]
  if (first && view.next_payment_on) {
    const principal = first.principal
    const interest = first.interest
    const total = addMoney(principal, interest, escrow)
    const notes: string[] = []
    if (t.interest_only_until && isZero(principal)) notes.push(`Interest-only through ${fullDate(t.interest_only_until)}`)
    if (t.credit_limit) notes.push(`Credit limit ${moneyText(t.credit_limit, view.currency || 'USD')}`)
    return {
      state: t.interest_only_until && isZero(principal) ? 'interest-only' : 'ok',
      date: view.next_payment_on, total, principal, interest, escrow,
      note: notes.length > 0 ? notes.join(' · ') : undefined,
    }
  }
  if (t.principal_and_interest) {
    // The monthly payment is known even when the rate or payoff is not.
    const total = addMoney(t.principal_and_interest, escrow)
    return { state: 'ok', date: view.next_payment_on, total, combined: true, escrow }
  }
  if (kinds.payment) return { state: 'missing-payment', fill: true, message: 'Add the monthly payment to see the next payment' }
  if (kinds.rate) return { state: 'missing-rate', fill: true, message: 'Add the interest rate to see the next payment' }
  if (t.interest_only_until) {
    return { state: 'interest-only', fill: true, note: `Interest-only through ${fullDate(t.interest_only_until)}`, message: 'Add the rate and terms to see the next payment' }
  }
  return { state: 'empty', fill: true, message: 'No terms yet' }
}

export function payoffNotes(view: LoanView): string[] {
  const notes: string[] = []
  if (view.projection.estimated) notes.push('Estimated')
  if (view.current_terms.rate_type === 'variable') notes.push('Variable rate: estimate assumes the current rate')
  return notes
}

export function durationText(months: number): string {
  const years = Math.floor(months / 12)
  return `${years} yr ${months % 12} mo sooner`
}
