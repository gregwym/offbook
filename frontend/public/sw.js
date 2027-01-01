// Opens Offbook without a connection: the page itself and the files it loaded
// before. It holds no figures and never answers for the API. Online, the page
// always comes from the server, so a new version shows at once.
const SHELL = 'offbook-shell'
const PAGE = '/index.html'

self.addEventListener('install', (event) => {
  self.skipWaiting()
  event.waitUntil(keepFirst())
})
self.addEventListener('activate', (event) => event.waitUntil(self.clients.claim()))

self.addEventListener('fetch', (event) => {
  const { request } = event
  const url = new URL(request.url)
  if (request.method !== 'GET' || url.origin !== self.location.origin || url.pathname.startsWith('/api/')) return
  if (request.mode === 'navigate') event.respondWith(openPage(event))
  else if (url.pathname.startsWith('/assets/')) event.respondWith(openAsset(event))
})

// The first visit loaded these before this file could see them.
async function keepFirst() {
  const shell = await caches.open(SHELL)
  const page = await fetch(PAGE, { cache: 'no-cache' })
  if (!page.ok) return
  const files = (await page.clone().text()).match(/\/assets\/[^"']+/g) ?? []
  await keepPage(shell, page)
  await shell.addAll(files)
}

async function openPage(event) {
  const shell = await caches.open(SHELL)
  try {
    const response = await fetch(event.request)
    if (response.ok) await keepPage(shell, response.clone())
    return response
  } catch (error) {
    const kept = await shell.match(PAGE)
    if (kept) return kept
    throw error
  }
}

// The files of an earlier version go with its page.
async function keepPage(shell, response) {
  const [page, before] = [await response.clone().text(), await shell.match(PAGE)]
  if (before && (await before.text()) !== page) {
    for (const request of await shell.keys()) await shell.delete(request)
  }
  await shell.put(PAGE, response)
}

// The name of a file changes with its content, so a kept one is never old.
async function openAsset(event) {
  const shell = await caches.open(SHELL)
  const kept = await shell.match(event.request)
  if (kept) return kept
  const response = await fetch(event.request)
  if (response.ok) event.waitUntil(shell.put(event.request, response.clone()))
  return response
}
