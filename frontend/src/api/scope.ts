import { apiClient, unwrap, type ApiItem } from './client'
import { SCOPE_HOUSEHOLD, type Scope, type ScopeView } from '../types/scope'

// GET /me/scope — current active scope + the set the user can switch to.
export const getScope = () => unwrap(apiClient.get<ApiItem<ScopeView>>('/me/scope'))

// PATCH /me/scope — persists the new scope on users.last_scope.
// Returns the canonical ScopeView the server settled on.
export const setScope = (scope: Scope) => unwrap(apiClient.patch<ApiItem<ScopeView>>('/me/scope', { scope }))

// inScope adds the book a request is about to its query: the household's
// shared one, or the signed-in user's own when nothing is sent.
export function inScope<T extends object>(scope: Scope, params?: T) {
  return { params: scope === SCOPE_HOUSEHOLD ? { ...params, scope } : params }
}
