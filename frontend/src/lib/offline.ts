// What lets Offbook open without a connection: the files of the app, kept by
// public/sw.js. What the pages show is kept by deviceCopy.ts.
import { type ComponentType, lazy } from 'react'

const pages: (() => Promise<unknown>)[] = []

// page loads a page's code when it is first opened, or ahead of that below.
// eslint-disable-next-line @typescript-eslint/no-explicit-any -- as lazy() itself
export function page<T extends ComponentType<any>>(load: () => Promise<{ default: T }>) {
  pages.push(load)
  return lazy(load)
}

// keepApp also reads the code of pages that were not opened yet, once the one
// on screen is done, for a page cannot load its code later without a connection.
export async function keepApp() {
  if (!import.meta.env.PROD || !('serviceWorker' in navigator)) return
  try {
    await navigator.serviceWorker.register('/sw.js')
    await navigator.serviceWorker.ready
    setTimeout(() => { for (const load of pages) void load().catch(() => { /* loads when it is opened */ }) }, 3000)
  } catch {
    // Without it Offbook opens only with a connection, as any page does.
  }
}
