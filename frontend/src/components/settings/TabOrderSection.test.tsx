import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { TabOrderSection } from './TabOrderSection'
import { useScopeStore } from '../../store/scopeStore'
import { renderPage, resetStores } from '../../test/testUtils'
import { server } from '../../test/server'
import { accountSettingsView, patchAccountSettings } from '../../test/accountBackend'

function openTabOrder() {
  return renderPage(
    <Routes><Route path="/settings/tabs" element={<TabOrderSection />} /></Routes>,
    '/settings/tabs',
  )
}

function tabList() {
  return screen.getByRole('list', { name: 'Tab order' })
}

function rowLabels() {
  return within(tabList())
    .getAllByRole('listitem')
    .map((row) => row.querySelector('span.truncate')?.textContent)
    .filter((label): label is string => Boolean(label))
}

function storedOrder(scope: 'personal' | 'household') {
  const view = accountSettingsView(1)
  return scope === 'personal' ? view.nav_order_personal : view.nav_order_household
}

beforeEach(() => resetStores())

describe('TabOrderSection', () => {
  it('lists the personal tabs in the default order and lets a person move one in their account', async () => {
    openTabOrder()
    expect(screen.getByRole('heading', { name: 'Tab order' })).toBeInTheDocument()
    expect(screen.getByText('Choose the order of your tabs. Saved to your account.')).toBeInTheDocument()
    expect(screen.queryByText(/Saved on this device/)).toBeNull()
    await screen.findByRole('list', { name: 'Tab order' })
    expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])

    // Settings stays last, with no move buttons.
    expect(screen.queryByRole('button', { name: /Move Settings/ })).toBeNull()
    expect(within(tabList()).getByText('Always last')).toBeInTheDocument()
    // The ends of the movable list cannot move further out.
    expect(screen.getByRole('button', { name: 'Move Insights up' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Move Goals down' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Reset to default' })).toBeDisabled()
    // The divider sits right after the first four tabs, before the fifth.
    const rows = Array.from(tabList().querySelectorAll('li'))
    const dividerAt = rows.findIndex((row) => row.textContent?.includes('First 4 show in the phone bar'))
    const labelAt = (label: string) => rows.findIndex((row) => row.querySelector('span.truncate')?.textContent === label)
    expect(dividerAt).toBe(labelAt('Reports') + 1)
    expect(labelAt('Transactions')).toBe(dividerAt + 1)

    fireEvent.click(screen.getByRole('button', { name: 'Move Reports up' }))
    await waitFor(() => expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Reports', 'Investments', 'Transactions', 'Budgets', 'Goals', 'Settings']))
    expect(storedOrder('personal')).toEqual(['insights', 'accounts', 'reports', 'investments', 'transactions', 'budgets', 'goals', 'settings'])
    expect(screen.getByRole('button', { name: 'Move Reports up' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Move Reports down' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Move Insights up' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Move Goals down' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Reset to default' })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: 'Reset to default' }))
    await waitFor(() => expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings']))
    expect(storedOrder('personal')).toBeUndefined()
    expect(screen.getByRole('button', { name: 'Reset to default' })).toBeDisabled()
    expect(window.localStorage.getItem('offbook.nav.order.1.personal')).toBeNull()
  })

  it('offers a Household list only when the person has a household, and remembers each book separately', async () => {
    const first = openTabOrder()
    await screen.findByRole('list', { name: 'Tab order' })
    expect(screen.queryByRole('group', { name: 'Book for tab order' })).toBeNull()
    first.unmount()

    useScopeStore.setState({ active: 'personal', available: ['personal', 'household'], householdId: 10 })
    openTabOrder()
    const books = screen.getByRole('group', { name: 'Book for tab order' })
    await screen.findByRole('list', { name: 'Tab order' })
    fireEvent.click(within(books).getByRole('button', { name: 'Household' }))
    expect(rowLabels()).toEqual(['Insights', 'Investments', 'Reports', 'Budgets', 'Goals', 'Settings'])

    fireEvent.click(screen.getByRole('button', { name: 'Move Goals up' }))
    await waitFor(() => expect(rowLabels()).toEqual(['Insights', 'Investments', 'Reports', 'Goals', 'Budgets', 'Settings']))
    expect(storedOrder('household')).toEqual(['insights', 'investments', 'reports', 'goals', 'budgets', 'settings'])

    // Personal kept its own default order.
    fireEvent.click(within(books).getByRole('button', { name: 'Personal' }))
    expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
    expect(storedOrder('personal')).toBeUndefined()
  })

  it('starts on Personal even when the household book is open', async () => {
    useScopeStore.setState({ active: 'household', available: ['personal', 'household'], householdId: 10 })
    patchAccountSettings(1, { nav_order_household: ['goals', 'insights', 'investments', 'reports', 'budgets', 'settings'] })
    openTabOrder()
    await screen.findByRole('list', { name: 'Tab order' })
    const books = screen.getByRole('group', { name: 'Book for tab order' })
    expect(within(books).getByRole('button', { name: 'Personal' })).toHaveAttribute('aria-pressed', 'true')
    expect(within(books).getByRole('button', { name: 'Household' })).toHaveAttribute('aria-pressed', 'false')
    expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
  })

  it('shows the account order on another device and lets Reset return both to default', async () => {
    patchAccountSettings(1, {
      nav_order_personal: ['budgets', 'insights', 'accounts', 'investments', 'reports', 'transactions', 'goals', 'settings'],
    })
    openTabOrder()
    await screen.findByRole('list', { name: 'Tab order' })
    expect(rowLabels()).toEqual(['Budgets', 'Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Goals', 'Settings'])
  })

  it('shows an error and keeps the old order when saving fails', async () => {
    openTabOrder()
    await screen.findByRole('list', { name: 'Tab order' })
    server.use(http.patch('*/me/settings', () =>
      HttpResponse.json({ error: 'Could not save the order.', code: 'INTERNAL' }, { status: 500 })))
    fireEvent.click(screen.getByRole('button', { name: 'Move Reports up' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveClass('note', 'note-error')
    expect(alert).toHaveTextContent('Could not save the order.')
    expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
    expect(storedOrder('personal')).toBeUndefined()
  })
})
