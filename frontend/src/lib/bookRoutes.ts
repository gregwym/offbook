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

// Addresses whose page has a book of its own. Settings is the one page for
// both books, so it passes through without changing the book.
export function isScopedPath(pathname: string): boolean {
  return [
    '/insights', '/investments', '/reports', '/budgets', '/savings-goals',
    '/accounts', '/transactions',
    '/h/insights', '/h/investments', '/h/reports', '/h/budgets', '/h/goals', '/h/dashboard',
    '/h/accounts', '/h/transactions',
  ].includes(pathname)
}

// Where a household link lands when the user has no usable household. Keep
// each surface on its personal counterpart; surfaces without a personal
// counterpart fall back to the personal Insights page.
const HOUSEHOLD_TO_PERSONAL: Record<string, string> = {
  '/h/accounts': '/accounts',
  '/h/investments': '/investments',
  '/h/insights': '/insights',
  '/h/dashboard': '/insights',
  '/h/budgets': '/budgets',
  '/h/goals': '/savings-goals',
  '/h/reports': '/reports',
  '/h/transactions': '/transactions',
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
  '/accounts': '/h/accounts',
  '/transactions': '/h/transactions',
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

// searchAfterBookSwitch drops what belongs to the book being left: its account
// filter and any open panel or detail. Everything else in the address, such as
// the time and per-page view, stays. Runs before the address changes so the new
// book is never asked for with the other book's account.
export function searchAfterBookSwitch(pathname: string, search: string): string {
  const next = new URLSearchParams(search)
  const personal = bookForPath(pathname) === SCOPE_HOUSEHOLD ? personalPathForHouseholdPath(pathname) : pathname
  if (personal === '/investments') {
    for (const name of ['account', 'panel', 'asset', 'group', 'day', 'kind', 'span']) next.delete(name)
  } else if (personal === '/reports') {
    next.delete('account_id')
  } else if (personal === '/transactions') {
    for (const name of ['account_id', 'transaction', 'trade']) next.delete(name)
  } else if (personal === '/budgets') {
    next.delete('budget')
  } else if (personal === '/insights') {
    for (const name of ['detail', 'day', 'category']) next.delete(name)
  }
  const query = next.toString()
  return query === '' ? '' : `?${query}`
}
