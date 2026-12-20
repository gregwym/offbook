import { fireEvent, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { SettingsPage } from '../pages/SettingsPage'
import { renderPage, resetStores } from '../test/testUtils'
import {
  THEME_STORAGE_KEY,
  getThemePreference,
  initTheme,
  setThemePreference,
} from './theme'

type ThemeListener = (event: MediaQueryListEvent) => void

// jsdom has no matchMedia; keep one controllable query per test so React and
// the theme module both see the same MediaQueryList instance.
function installMatchMedia(initialDark: boolean) {
  let dark = initialDark
  const listeners = new Set<ThemeListener>()
  const query = {
    get matches() {
      return dark
    },
    media: '(prefers-color-scheme: dark)',
    onchange: null,
    addEventListener: (_type: string, listener: ThemeListener) => listeners.add(listener),
    removeEventListener: (_type: string, listener: ThemeListener) => listeners.delete(listener),
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => true,
  }
  window.matchMedia = (() => query) as unknown as typeof window.matchMedia
  return {
    setDark(next: boolean) {
      dark = next
      const event = { matches: dark, media: query.media } as MediaQueryListEvent
      listeners.forEach((listener) => listener(event))
    },
  }
}

let media: ReturnType<typeof installMatchMedia>

function resetDocumentTheme() {
  document.documentElement.className = ''
  document.documentElement.style.colorScheme = ''
}

beforeEach(() => {
  resetStores()
  window.localStorage.clear()
  resetDocumentTheme()
  media = installMatchMedia(false)
})

describe('theme preference', () => {
  it('defaults to System and follows prefers-color-scheme, including live changes', () => {
    media = installMatchMedia(true)
    initTheme()
    expect(getThemePreference()).toBe('system')
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(document.documentElement.style.colorScheme).toBe('dark')

    media.setDark(false)
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(document.documentElement.style.colorScheme).toBe('light')

    media.setDark(true)
    expect(document.documentElement.classList.contains('dark')).toBe(true)
  })

  it('writes Dark/Light and restores the saved choice after remount', async () => {
    initTheme()
    const first = renderPage(<SettingsPage />)
    expect(await screen.findByRole('heading', { name: 'Appearance' })).toBeVisible()
    expect(screen.getByRole('radio', { name: 'System' })).toBeChecked()

    fireEvent.click(screen.getByRole('radio', { name: 'Dark' }))
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('dark')
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(document.documentElement.style.colorScheme).toBe('dark')
    first.unmount()

    resetDocumentTheme()
    initTheme()
    const second = renderPage(<SettingsPage />)
    expect(await screen.findByRole('heading', { name: 'Appearance' })).toBeVisible()
    expect(screen.getByRole('radio', { name: 'Dark' })).toBeChecked()
    expect(document.documentElement.classList.contains('dark')).toBe(true)

    fireEvent.click(screen.getByRole('radio', { name: 'Light' }))
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe('light')
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(document.documentElement.style.colorScheme).toBe('light')
    second.unmount()

    resetDocumentTheme()
    initTheme()
    renderPage(<SettingsPage />)
    expect(await screen.findByRole('heading', { name: 'Appearance' })).toBeVisible()
    expect(screen.getByRole('radio', { name: 'Light' })).toBeChecked()
    expect(document.documentElement.classList.contains('dark')).toBe(false)
  })

  it('keeps an explicit choice when the system scheme changes', () => {
    initTheme()
    setThemePreference('dark')
    media.setDark(false)
    expect(document.documentElement.classList.contains('dark')).toBe(true)

    setThemePreference('light')
    media.setDark(false)
    media.setDark(true)
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(document.documentElement.style.colorScheme).toBe('light')
  })
})
