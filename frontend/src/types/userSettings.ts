// Per-user preferences that remain after AI configuration moved to global
// administrator-managed settings (#960). The retired AI fields are rejected by
// the backend with SETTINGS_REFRESH_REQUIRED and must never be sent by clients.
export type UserSettingsView = {
  user_id: number
  auto_price_refresh: boolean
}

export type UpdateUserSettingsInput = {
  auto_price_refresh: boolean
}
