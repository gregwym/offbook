// Shared render + store-reset helpers for page/hook tests. Zustand stores
// are module-level singletons, so without an explicit reset, state leaks
// between tests in the same file (and across files sharing a worker).
import type { ReactElement } from 'react'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { expect } from 'vitest'
import { useAccountViewsStore } from '../store/accountViewsStore'
import { useAccountsStore } from '../store/accountsStore'
import { useAssetsStore } from '../store/assetsStore'
import { useAuthStore } from '../store/authStore'
import { useCategoriesStore } from '../store/categoriesStore'
import { useHouseholdStore } from '../store/householdStore'
import { useReconnectStore } from '../store/reconnectStore'
import { useRulesStore } from '../store/rulesStore'
import { useScopeStore } from '../store/scopeStore'
import { useHouseholdTransactionsStore, useTransactionsStore, visitedLists } from '../store/transactionsStore'
import { forgetPlaces } from '../lib/keptScroll'
import { forgetViews, keepView, type KeptPage } from '../lib/keptViews'
import { emptyReadCache } from '../lib/readCache'
import { resetReportViewMemory } from '../lib/reportSavedViews'
import { resetCategoryGroupsMemory } from '../store/categoryGroupsStore'
import { SCOPE_PERSONAL } from '../types/scope'
import { resetAccountBackend } from './accountBackend'

// renderPage mounts a page component the way AppShell would — inside a
// router (several pages use <Link>/useNavigate) — without pulling in the
// full app shell/sidebar.
export function renderPage(ui: ReactElement, initialEntry = '/') {
  return render(<MemoryRouter initialEntries={[initialEntry]}>{ui}</MemoryRouter>)
}

// chooseAccountAction picks from the menu on an account's row or page.
export function chooseAccountAction(account: string, action: string) {
  fireEvent.click(screen.getByRole('button', { name: `Manage ${account}` }))
  fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: action }))
}

// pickDays chooses the days of the transaction list by hand.
export function pickDays(from: string, to: string) {
  fireEvent.click(screen.getByRole('button', { name: /^Transaction period/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Custom' }))
  const custom = within(screen.getByRole('dialog', { name: 'Custom period' }))
  fireEvent.change(custom.getByLabelText('From'), { target: { value: from } })
  fireEvent.change(custom.getByLabelText('To'), { target: { value: to } })
  fireEvent.click(custom.getByRole('button', { name: 'Apply' }))
}

// leftAt says how the user, number 1, last left a page of their own book.
export const leftAt = (page: KeptPage, view: string) => keepView(1, page, new URLSearchParams(view))

// resetStores restores every zustand store's data fields to its initial
// shape. Only data fields are touched (partial `set`, not replace) so the
// store's action functions stay intact.
export function resetStores() {
  emptyReadCache()
  forgetViews()
  forgetPlaces()
  // Most page tests exercise administrator-capable authoring flows; tests for
  // ordinary members override is_admin to false explicitly.
  useAuthStore.setState({ setup: null, user: { id: 1, is_admin: true }, hydrated: true, error: null })
  useScopeStore.setState({
    active: SCOPE_PERSONAL,
    preferred: SCOPE_PERSONAL,
    available: [SCOPE_PERSONAL],
    householdId: null,
    hydrated: true,
    loading: false,
    error: null,
  })
  useAccountsStore.setState({ accounts: [], hidden: null, total: 0, loaded: false, loading: false, error: null, filter: {} })
  useAssetsStore.setState({ assets: [], loaded: false, loading: false, error: null })
  useCategoriesStore.getState().reset()
  useRulesStore.setState({ rules: [], loaded: false, loading: false, error: null, code: null })
  visitedLists.clear()
  useTransactionsStore.setState({
    transactions: [],
    total: 0,
    spendTotal: null,
    loading: false,
    error: null,
    filter: {},
    appliedSearch: '',
    page: 0,
    pageSize: 50,
    reportsOnlyAccounts: 0,
  })
  useHouseholdTransactionsStore.setState({
    transactions: [],
    total: 0,
    spendTotal: null,
    loading: false,
    error: null,
    filter: {},
    appliedSearch: '',
    page: 0,
    pageSize: 50,
    reportsOnlyAccounts: 0,
  })
  useHouseholdStore.setState({ detail: null, error: null })
  useReconnectStore.setState({ waiting: [], expiring: [], closed: [] })
  useAccountViewsStore.getState().reset()
  resetAccountBackend()
  resetReportViewMemory()
  resetCategoryGroupsMemory()
}

// signInAs hands the tab to another user who has the same books. Without
// AppShell nothing reads the books of the next user again.
export function signInAs(id: number) {
  const books = useScopeStore.getState()
  useAuthStore.setState({ user: { id, is_admin: id === 1 } })
  useScopeStore.setState(books)
}

// setHouseholdScope switches the shared scope store into household scope
// for the household-surface smoke tests.
export function setHouseholdScope(householdId: number) {
  useScopeStore.setState({
    active: 'household',
    preferred: 'household',
    available: ['personal', 'household'],
    householdId,
    hydrated: true,
    loading: false,
    error: null,
  })
}

// expectHealthySmoke is the "no error banner, no stuck loading state"
// assertion the L5 issue calls for, applied generically across pages: every
// page in this app renders its error banners with the same
// `note note-error` classes (see .claude/rules/frontend.md),
// and its loading placeholders as literal "Loading…" text.
export async function expectHealthySmoke() {
  await waitFor(() => {
    expect(screen.queryAllByText(/loading/i)).toHaveLength(0)
  })
  expect(document.querySelector('.note-error')).toBeNull()
}
