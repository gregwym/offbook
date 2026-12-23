export type UserSettingsView = {
  user_id: number
  auto_price_refresh: boolean
  // The owner's own rules for categories, sent with every classification.
  classification_preferences: string
}

export type UpdateUserSettingsInput = Partial<Omit<UserSettingsView, 'user_id'>>
