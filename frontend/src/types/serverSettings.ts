import type { SignupMode } from './auth'

// Settings of the whole Offbook server. Everyone reads them; only an
// administrator changes them.
export type ServerSettings = {
  can_manage: boolean
  auto_price_refresh: boolean
  signup_mode: SignupMode
}

export type ServerSettingsInput = Partial<Omit<ServerSettings, 'can_manage'>>
