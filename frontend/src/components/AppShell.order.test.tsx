import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, expect, it } from 'vitest'
import App from '../App'
import { useAuthStore } from '../store/authStore'
import { resetStores } from '../test/testUtils'

const STORAGE_KEY = 'offbook.nav.order.1.personal'

function openApp() {
  return render(<MemoryRouter initialEntries={['/settings/appearance']}><App /></MemoryRouter>)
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

it('starts from the new default order when this device has no saved choice', async () => {
  openApp()
  await screen.findByRole('heading', { name: 'Tab order' })
  expect(await sidebarTitles()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
  expect(dockLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports'])
  fireEvent.click(screen.getByRole('button', { name: 'More' }))
  expect(within(screen.getByRole('menu', { name: 'More pages' })).getByRole('menuitem', { name: /Transactions/ })).toBeInTheDocument()
})

it('applies a saved order to the sidebar, the phone bar and the More menu', async () => {
  window.localStorage.setItem(STORAGE_KEY, JSON.stringify([
    'budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings',
  ]))
  openApp()
  await screen.findByRole('heading', { name: 'Tab order' })
  expect(await sidebarTitles()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])
  expect(dockLabels()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments'])
  fireEvent.click(screen.getByRole('button', { name: 'More' }))
  const more = screen.getByRole('menu', { name: 'More pages' })
  expect(within(more).getAllByRole('menuitem').map((item) => item.textContent?.trim())).toEqual(['Reports', 'Transactions', 'Goals', 'Settings'])
})

it('reorders the live navigation from Settings and keeps Settings pinned last', async () => {
  window.localStorage.setItem(STORAGE_KEY, JSON.stringify(['settings', 'insights', 'bogus']))
  openApp()
  await screen.findByRole('heading', { name: 'Tab order' })
  expect(await sidebarTitles()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])

  fireEvent.click(screen.getByRole('button', { name: 'Move Budgets up' }))
  expect(await sidebarTitles()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Budgets', 'Transactions', 'Goals', 'Settings'])
  expect(dockLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports'])
  await waitFor(() => {
    expect(JSON.parse(window.localStorage.getItem(STORAGE_KEY) ?? 'null')).toEqual([
      'insights', 'accounts', 'investments', 'reports', 'budgets', 'transactions', 'goals', 'settings',
    ])
  })
  expect(screen.queryByRole('button', { name: /Move Settings/ })).toBeNull()
})
