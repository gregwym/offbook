// Mirror of backend auth response shapes. See backend/internal/handler/auth_handler.go.

export type SignupMode = 'invite_only' | 'local_multi_tenant'

export type SetupStatus = {
  bootstrapped: boolean
  signup_mode: SignupMode | null
}

export type AuthUser = {
  id: number
  email?: string
  is_admin?: boolean
}

// CurrentUser is what `GET /me` returns. `user_id` is the same as `id`.
export type CurrentUser = {
  id: number
  email?: string
  user_id: number
  is_admin?: boolean
}
