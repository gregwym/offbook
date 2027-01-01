import { SCOPE_HOUSEHOLD, SCOPE_PERSONAL, type Scope } from '../types/scope'

// Settings is one page for every book: what it shows never depends on the
// chosen book.
export function isSettingsPath(pathname: string): boolean {
  return pathname === '/settings' || pathname.startsWith('/settings/')
}

// The URL is the source of truth for which book a page belongs to. Only the
// /h/* surfaces belong to the household book; every other authenticated route
// except Settings belongs to the personal book.
export function bookForPath(pathname: string): Scope {
  return pathname === '/h' || pathname.startsWith('/h/') ? SCOPE_HOUSEHOLD : SCOPE_PERSONAL
}

// Where a household link lands when the user has no usable household. Keep
// each surface on its personal counterpart; surfaces without a personal
// counterpart fall back to the personal Insights page.
const HOUSEHOLD_TO_PERSONAL: Record<string, string> = {
  '/h/investments': '/investments',
  '/h/insights': '/insights',
  '/h/dashboard': '/insights',
  '/h/budgets': '/budgets',
  '/h/goals': '/savings-goals',
  '/h/reports': '/reports',
  '/h/members': '/settings',
  '/h/settings': '/settings',
  '/h/ai': '/settings',
}

export function personalPathForHouseholdPath(pathname: string): string {
  return HOUSEHOLD_TO_PERSONAL[pathname] ?? '/insights'
}

// Where an explicit book switch lands. Paired surfaces preserve the section;
// a section with no counterpart in the target book opens the target's
// Insights page.
const PERSONAL_TO_HOUSEHOLD: Record<string, string> = {
  '/investments': '/h/investments',
  '/insights': '/h/insights',
  '/budgets': '/h/budgets',
  '/savings-goals': '/h/goals',
  '/reports': '/h/reports',
}

export function pathForBookSwitch(target: Scope, pathname: string): string {
  if (isSettingsPath(pathname)) return pathname
  if (target === SCOPE_HOUSEHOLD) return PERSONAL_TO_HOUSEHOLD[pathname] ?? '/h/insights'
  if (bookForPath(pathname) === SCOPE_HOUSEHOLD) {
    return personalPathForHouseholdPath(pathname)
  }
  return pathname
}
