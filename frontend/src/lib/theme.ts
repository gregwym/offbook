import { useSyncExternalStore } from 'react'

export type ThemePreference = 'system' | 'light' | 'dark'

export const THEME_STORAGE_KEY = 'offbook.theme'
export const DARK_MEDIA_QUERY = '(prefers-color-scheme: dark)'

const listeners = new Set<() => void>()
let memoryPreference: ThemePreference | null = null
let boundQuery: MediaQueryList | null = null
let storageBound = false

function isThemePreference(value: string | null): value is ThemePreference {
  return value === 'system' || value === 'light' || value === 'dark'
}

function readStoredPreference(): { stored: boolean; value: string | null } {
  try {
    return { stored: true, value: window.localStorage.getItem(THEME_STORAGE_KEY) }
  } catch {
    return { stored: false, value: null }
  }
}

export function getThemePreference(): ThemePreference {
  const { stored, value } = readStoredPreference()
  if (stored) {
    if (isThemePreference(value)) {
      memoryPreference = value
      return value
    }
    memoryPreference = null
    return 'system'
  }
  return memoryPreference ?? 'system'
}

function systemPrefersDark(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false
  return window.matchMedia(DARK_MEDIA_QUERY).matches
}

export function resolveDark(preference: ThemePreference): boolean {
  if (preference === 'dark') return true
  if (preference === 'light') return false
  return systemPrefersDark()
}

export function applyTheme(preference: ThemePreference = getThemePreference()): void {
  if (typeof document === 'undefined') return
  const dark = resolveDark(preference)
  const root = document.documentElement
  root.classList.toggle('dark', dark)
  root.style.colorScheme = dark ? 'dark' : 'light'
}

function emit(): void {
  listeners.forEach((listener) => listener())
}

function onSystemChange(): void {
  if (getThemePreference() !== 'system') return
  applyTheme('system')
  emit()
}

function bindSystemListener(): void {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
  const query = window.matchMedia(DARK_MEDIA_QUERY)
  if (boundQuery === query) return
  if (boundQuery) boundQuery.removeEventListener?.('change', onSystemChange)
  boundQuery = query
  query.addEventListener?.('change', onSystemChange)
}

function onStorageChange(event: StorageEvent): void {
  if (event.key !== null && event.key !== THEME_STORAGE_KEY) return
  applyTheme()
  emit()
}

function bindStorageListener(): void {
  if (storageBound || typeof window === 'undefined') return
  storageBound = true
  window.addEventListener('storage', onStorageChange)
}

// Called once before React mounts; the inline script in index.html has
// already set the first-paint class from the same storage key.
export function initTheme(): void {
  bindSystemListener()
  bindStorageListener()
  applyTheme()
}

export function setThemePreference(preference: ThemePreference): void {
  memoryPreference = preference
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, preference)
  } catch {
    // Private mode or blocked storage: the choice still applies this session.
  }
  applyTheme(preference)
  emit()
}

function subscribeTheme(listener: () => void): () => void {
  bindSystemListener()
  bindStorageListener()
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function useThemePreference(): ThemePreference {
  return useSyncExternalStore(subscribeTheme, getThemePreference, () => 'system')
}
