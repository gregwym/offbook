import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import App from '../App'
import { useAuthStore } from '../store/authStore'
import { resetStores } from '../test/testUtils'
import { server } from '../test/server'
import { accountSettingsView, patchAccountSettings } from '../test/accountBackend'

const STORAGE_KEY = 'offbook.nav.order.1.personal'

function openApp() {
  return render(<MemoryRouter initialEntries={['/settings/tabs']}><App /></MemoryRouter>)
}

async function sidebarTitles() {
  const aside = document.querySelector('aside')
  if (!aside) throw new Error('sidebar not found')
  const nav = await within(aside).findByRole('navigation')
  return within(nav).getAllByRole('link').map((link) => link.getAttribute('title'))
}

function dockLabels() {
  const dock = document.querySelector('nav.fixed[aria-label="Main"]') as HTMLElement
  return within(dock).getAllByRole('link').map((link) => link.textContent?.trim())
}

beforeEach(() => {
  resetStores()
  useAuthStore.setState({ user: null, hydrated: false })
})

it('starts from the new default order when the account has no saved choice', async () => {
  openApp()
  await screen.findByRole('heading', { name: 'Tab order' }, { timeout: 5000 })
  expect(await sidebarTitles()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
  expect(dockLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports'])
  fireEvent.click(screen.getByRole('button', { name: 'More' }))
  expect(within(screen.getByRole('menu', { name: 'More pages' })).getByRole('menuitem', { name: /Transactions/ })).toBeInTheDocument()
})

it('applies the account order to the sidebar, the phone bar and the More menu together', async () => {
  patchAccountSettings(1, {
    nav_order_personal: ['budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings'],
  })
  openApp()
  await screen.findByRole('heading', { name: 'Tab order' }, { timeout: 5000 })
  expect(await sidebarTitles()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])
  expect(dockLabels()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments'])
  fireEvent.click(screen.getByRole('button', { name: 'More' }))
  const more = screen.getByRole('menu', { name: 'More pages' })
  expect(within(more).getAllByRole('menuitem').map((item) => item.textContent?.trim())).toEqual(['Reports', 'Transactions', 'Goals', 'Settings'])
})

it('reorders the live navigation from Settings and saves it to the account', async () => {
  patchAccountSettings(1, { nav_order_personal: ['budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings'] })
  openApp()
  await screen.findByRole('heading', { name: 'Tab order' }, { timeout: 5000 })
  expect(await sidebarTitles()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])

  fireEvent.click(screen.getByRole('button', { name: 'Move Budgets down' }))
  await waitFor(async () => {
    expect(await sidebarTitles()).toEqual(['Insights', 'Budgets', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])
  })
  expect(dockLabels()).toEqual(['Insights', 'Budgets', 'Accounts', 'Investments'])
  expect(accountSettingsView(1).nav_order_personal).toEqual([
    'insights', 'budgets', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
  ])
  expect(window.localStorage.getItem(STORAGE_KEY)).toBeNull()
  expect(screen.queryByRole('button', { name: /Move Settings/ })).toBeNull()
})

it('brings an old device order up to the account on first open', async () => {
  window.localStorage.setItem(STORAGE_KEY, JSON.stringify([
    'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
  ]))
  openApp()
  await screen.findByRole('heading', { name: 'Tab order' }, { timeout: 5000 })
  expect(await sidebarTitles()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])
  expect(accountSettingsView(1).nav_order_personal).toEqual([
    'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
  ])
  await waitFor(() => expect(window.localStorage.getItem(STORAGE_KEY)).toBeNull())
})

it('uses and clears the account order when the browser holds a stale old one', async () => {
  patchAccountSettings(1, { nav_order_personal: ['budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings'] })
  window.localStorage.setItem(STORAGE_KEY, JSON.stringify(['goals', 'insights', 'settings']))
  openApp()
  await screen.findByRole('heading', { name: 'Tab order' }, { timeout: 5000 })
  expect(await sidebarTitles()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])
  expect(window.localStorage.getItem(STORAGE_KEY)).toBeNull()
  expect(accountSettingsView(1).nav_order_personal).toEqual([
    'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
  ])
})

it('does not show the default navigation before the account order arrives', async () => {
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  let asked = false
  server.use(http.get('*/me/settings', async () => {
    asked = true
    await gate
    return HttpResponse.json({ data: {
      user_id: 1,
      classification_preferences: '',
      nav_order_personal: ['budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings'],
      saved_reports: [],
    } })
  }))
  openApp()
  await waitFor(() => expect(asked).toBe(true))
  expect(document.querySelector('aside')).toBeNull()
  expect(screen.queryByRole('navigation')).toBeNull()
  release()
  await screen.findByRole('heading', { name: 'Tab order' }, { timeout: 5000 })
  expect(await sidebarTitles()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])
})

it('offers a retry instead of showing the default order when loading fails', async () => {
  let attempts = 0
  server.use(http.get('*/me/settings', () => {
    attempts++
    if (attempts === 1) return HttpResponse.json({ error: 'boom', code: 'INTERNAL' }, { status: 500 })
    return HttpResponse.json({ data: {
      user_id: 1,
      classification_preferences: '',
      nav_order_personal: ['budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings'],
      saved_reports: [],
    } })
  }))
  openApp()
  const alert = await screen.findByRole('alert')
  expect(alert).toHaveTextContent("Couldn't load your saved settings")
  expect(document.querySelector('aside')).toBeNull()
  fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
  await screen.findByRole('heading', { name: 'Tab order' }, { timeout: 5000 })
  expect(await sidebarTitles()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])
})
