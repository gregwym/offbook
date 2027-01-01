// #1307: a page compares the entry module script it loaded with the one in
// the HTML the server sends now. A different address means a new frontend.
export const VERSION_CHECK_INTERVAL_MS = 60_000

const ENTRY_SCRIPT = 'script[type="module"][src]'

function entryScriptURLs(doc: Document, base: string): string[] {
  return Array.from(doc.querySelectorAll(ENTRY_SCRIPT))
    .map((script) => script.getAttribute('src'))
    .filter((src): src is string => !!src)
    .map((src) => new URL(src, base).href)
    .sort()
}

export function loadedEntryScripts(doc: Document = document): string[] {
  return entryScriptURLs(doc, window.location.href)
}

export function entryScriptsInHTML(html: string): string[] {
  const doc = new DOMParser().parseFromString(html, 'text/html')
  return entryScriptURLs(doc, window.location.href)
}

export function hasNewEntryScripts(current: string[], latest: string[]): boolean {
  if (current.length === 0 || latest.length === 0) return false
  return current.length !== latest.length || current.some((src, i) => src !== latest[i])
}

// fetchServedEntryScripts asks for the page HTML without the cache. Offline or
// a failed response is not an error the user needs to see: it just checks again
// on a later return to the foreground.
export async function fetchServedEntryScripts(): Promise<string[] | null> {
  try {
    const response = await fetch('/', { cache: 'no-store' })
    if (!response.ok) return null
    const scripts = entryScriptsInHTML(await response.text())
    return scripts.length > 0 ? scripts : null
  } catch {
    return null
  }
}
