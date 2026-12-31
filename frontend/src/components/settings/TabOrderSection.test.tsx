import { fireEvent, screen, within } from '@testing-library/react'
import { Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it } from 'vitest'
import { AppearanceSection } from './AppearanceSection'
import { useScopeStore } from '../../store/scopeStore'
import { renderPage, resetStores } from '../../test/testUtils'

function openAppearance() {
  return renderPage(
    <Routes><Route path="/settings/appearance" element={<AppearanceSection />} /></Routes>,
    '/settings/appearance',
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

beforeEach(() => resetStores())

describe('TabOrderSection', () => {
  it('lists the personal tabs in the default order and lets a person move one', () => {
    openAppearance()
    expect(screen.getByRole('heading', { name: 'Tab order' })).toBeInTheDocument()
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
    expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Reports', 'Investments', 'Transactions', 'Budgets', 'Goals', 'Settings'])
    expect(getStoredOrder('1.personal')).toEqual(['insights', 'accounts', 'reports', 'investments', 'transactions', 'budgets', 'goals', 'settings'])
    expect(screen.getByRole('button', { name: 'Move Reports up' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Move Reports down' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Move Insights up' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Move Goals down' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Reset to default' })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: 'Reset to default' }))
    expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
    expect(window.localStorage.getItem('offbook.nav.order.1.personal')).toBeNull()
    expect(screen.getByRole('button', { name: 'Reset to default' })).toBeDisabled()
  })

  it('offers a Household list only when the person has a household, and remembers each book separately', () => {
    const first = openAppearance()
    expect(screen.queryByRole('group', { name: 'Book for tab order' })).toBeNull()
    expect(rowLabels()).not.toContain('Members')
    first.unmount()

    useScopeStore.setState({ active: 'personal', available: ['personal', 'household'], householdId: 10 })
    openAppearance()
    const books = screen.getByRole('group', { name: 'Book for tab order' })
    fireEvent.click(within(books).getByRole('button', { name: 'Household' }))
    expect(rowLabels()).toEqual(['Insights', 'Investments', 'Reports', 'Budgets', 'Goals', 'Members', 'Settings'])

    fireEvent.click(screen.getByRole('button', { name: 'Move Members up' }))
    expect(rowLabels()).toEqual(['Insights', 'Investments', 'Reports', 'Budgets', 'Members', 'Goals', 'Settings'])
    expect(getStoredOrder('1.household')).toEqual(['insights', 'investments', 'reports', 'budgets', 'members', 'goals', 'settings'])

    // Personal kept its own default order.
    fireEvent.click(within(books).getByRole('button', { name: 'Personal' }))
    expect(rowLabels()).toEqual(['Insights', 'Accounts', 'Investments', 'Reports', 'Transactions', 'Budgets', 'Goals', 'Settings'])
    expect(window.localStorage.getItem('offbook.nav.order.1.personal')).toBeNull()
  })
})

function getStoredOrder(suffix: string): unknown {
  return JSON.parse(window.localStorage.getItem(`offbook.nav.order.${suffix}`) ?? 'null')
}
