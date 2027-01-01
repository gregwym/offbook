import type { Scope } from './scope'

export type SavedReportRow = {
  id: number
  scope: Scope
  name: string
  query: string
}

export type UserSettingsView = {
  user_id: number
  // The owner's own rules for categories, sent with every classification.
  classification_preferences: string
  long_term_tax_rate?: string | null
  short_term_tax_rate?: string | null
  // Tab keys in the order their owner chose, one per book. Absent or null
  // means the account has never saved that book's order.
  nav_order_personal?: string[] | null
  nav_order_household?: string[] | null
  saved_reports?: SavedReportRow[]
}

export type UpdateUserSettingsInput = Partial<Omit<UserSettingsView, 'user_id' | 'saved_reports'>> & {
  clear_long_term_tax_rate?: boolean
  clear_short_term_tax_rate?: boolean
}

export type SavedReportInput = {
  scope: Scope
  name: string
  query: string
}

export type SavedReportChange = {
  name?: string
  query?: string
}
