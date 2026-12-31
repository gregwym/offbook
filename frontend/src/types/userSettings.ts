export type UserSettingsView = {
  user_id: number
  auto_price_refresh: boolean
  // The owner's own rules for categories, sent with every classification.
  classification_preferences: string
  long_term_tax_rate?: string | null
  short_term_tax_rate?: string | null
}

export type UpdateUserSettingsInput = Partial<Omit<UserSettingsView, 'user_id'>> & {
  clear_long_term_tax_rate?: boolean
  clear_short_term_tax_rate?: boolean
}
