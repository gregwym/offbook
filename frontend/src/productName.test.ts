import { createElement } from 'react'
import { screen } from '@testing-library/react'
import { Route, Routes } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import indexHtml from '../index.html?raw'
import { AppShell } from './components/AppShell'
import { SettingsPage } from './pages/SettingsPage'
import { SetupAdminPage } from './pages/SetupAdminPage'
import { SigninPage } from './pages/SigninPage'
import { useAuthStore } from './store/authStore'
import { renderPage, resetStores } from './test/testUtils'

vi.mock('react-plaid-link', () => ({
  usePlaidLink: () => ({ open: vi.fn(), ready: false }),
}))

describe('product name', () => {
  beforeEach(() => {
    resetStores()
    vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('uses Offbook as the one HTML document title', () => {
    const titles = Array.from(indexHtml.matchAll(/<title(?:\s[^>]*)?>([\s\S]*?)<\/title>/gi))
    expect(titles).toHaveLength(1)
    expect(titles[0][1].trim()).toBe('Offbook')
  })

  it('names the product once, in the sidebar', async () => {
    renderPage(createElement(AppShell), '/insights')
    const logo = await screen.findByRole('link', { name: 'Offbook' })
    expect(screen.getAllByText('Offbook')).toHaveLength(1)
    expect(logo).toHaveAttribute('href', '/insights')
    expect(document.body).not.toHaveTextContent(/\bfrontend\b/i)
  })

  it('shows Offbook on sign-in without changing the rest of the copy', () => {
    useAuthStore.setState({
      user: null,
      hydrated: true,
      setup: { bootstrapped: true, signup_mode: 'invite_only' },
      error: null,
    })
    renderPage(createElement(SigninPage))
    expect(screen.getByRole('heading', { name: 'Sign in to Offbook' })).toBeVisible()
    expect(document.body).not.toHaveTextContent(/\bfrontend\b/i)
  })

  it('keeps setup copy without a product name', () => {
    useAuthStore.setState({
      user: null,
      hydrated: true,
      setup: { bootstrapped: false, signup_mode: null },
      error: null,
    })
    renderPage(createElement(SetupAdminPage))
    expect(screen.getByRole('heading', { name: 'Set up your admin account' })).toBeVisible()
    expect(document.body).not.toHaveTextContent(/\bfrontend\b/i)
  })

  it('uses Offbook in settings copy', async () => {
    renderPage(createElement(Routes, null, createElement(Route, { path: '/settings/:section', element: createElement(SettingsPage) })), '/settings/ai')
    expect(screen.getByRole('heading', { name: 'Settings' })).toBeVisible()
    expect(await screen.findByText('Changes this Offbook for everyone.')).toBeVisible()
    expect(document.body).not.toHaveTextContent(/\bfrontend\b/i)
  })
})
