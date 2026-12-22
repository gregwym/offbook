export type UserSettingsView = {
  user_id: number
  auto_price_refresh: boolean
}

export type UpdateUserSettingsInput = {
  auto_price_refresh: boolean
}
