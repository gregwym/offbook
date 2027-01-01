// #1307: a page that stays open learns about a new frontend when it comes
// back to the foreground, and offers a reload without throwing away a form.
import { act, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { VERSION_CHECK_INTERVAL_MS } from '../lib/versionCheck'
import { UpdateAvailableToast } from './UpdateAvailableToast'

const MESSAGE = 'A new version of Offbook is available.'
const BUILD_A = '/assets/index-aaaa1111.js'
const BUILD_B = '/assets/index-bbbb2222.js'
const BUILD_C = '/assets/index-cccc3333.js'

const pageHTML = (entry: string) =>
  `<!doctype html><html><head><script type="module" crossorigin src="${entry}"></script></head><body><div id="root"></div></body></html>`

let visibility: DocumentVisibilityState = 'visible'

function setVisibility(state: DocumentVisibilityState) {
  visibility = state
}

async function returnToForeground() {
  setVisibility('visible')
  await act(async () => {
    document.dispatchEvent(new Event('visibilitychange'))
  })
}

async function leaveForeground() {
  setVisibility('hidden')
  await act(async () => {
    document.dispatchEvent(new Event('visibilitychange'))
  })
}

function openPage(build = BUILD_A) {
  document.head.innerHTML = `<script type="module" crossorigin src="${build}"></script>`
  return render(<UpdateAvailableToast />)
}

function serveBuilds(...builds: string[]) {
  const pending = [...builds]
  const fetchMock = vi.fn(async () => {
    const next = pending.length > 1 ? pending.shift()! : pending[0]
    if (next === 'network-error') throw new TypeError('Failed to fetch')
    if (next === 'status-503') return new Response('unavailable', { status: 503 })
    return new Response(pageHTML(next), { status: 200, headers: { 'content-type': 'text/html' } })
  })
  vi.spyOn(globalThis, 'fetch').mockImplementation(fetchMock as unknown as typeof fetch)
  return fetchMock
}

beforeEach(() => {
  visibility = 'visible'
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility })
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 31, 12) })
  document.head.innerHTML = ''
})

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  document.head.innerHTML = ''
})

describe('UpdateAvailableToast', () => {
  it('offers a reload when the served build is newer than the open page', async () => {
    const fetchMock = serveBuilds(BUILD_B)
    openPage(BUILD_A)

    await returnToForeground()

    expect(await screen.findByText(MESSAGE)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Reload' })).toBeVisible()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledWith('/', { cache: 'no-store' })
    expect(screen.getAllByRole('status')).toHaveLength(1)
  })

  it('checks nothing while the page is in the background', async () => {
    const fetchMock = serveBuilds(BUILD_B)
    openPage(BUILD_A)

    await leaveForeground()
    expect(fetchMock).not.toHaveBeenCalled()
    expect(screen.queryByText(MESSAGE)).toBeNull()
  })

  it('stays quiet when the served build is the one already loaded', async () => {
    const fetchMock = serveBuilds(BUILD_A)
    openPage(BUILD_A)

    await returnToForeground()

    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(screen.queryByText(MESSAGE)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Reload' })).toBeNull()
  })

  it('stays quiet and reports nothing when the check fails', async () => {
    const fetchMock = serveBuilds('network-error', 'status-503')
    openPage(BUILD_A)

    await returnToForeground()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(screen.queryByText(MESSAGE)).toBeNull()

    vi.setSystemTime(Date.now() + VERSION_CHECK_INTERVAL_MS)
    await returnToForeground()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(screen.queryByText(MESSAGE)).toBeNull()
  })

  it('checks at most once per interval while the page keeps returning', async () => {
    const fetchMock = serveBuilds(BUILD_A)
    openPage(BUILD_A)

    for (let i = 0; i < 3; i++) {
      await leaveForeground()
      await returnToForeground()
    }
    expect(fetchMock).toHaveBeenCalledTimes(1)

    vi.setSystemTime(Date.now() + VERSION_CHECK_INTERVAL_MS - 1)
    await returnToForeground()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    vi.setSystemTime(Date.now() + 1)
    await returnToForeground()
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('keeps one prompt when another build ships before the user reloads', async () => {
    const fetchMock = serveBuilds(BUILD_B, BUILD_C)
    openPage(BUILD_A)

    await returnToForeground()
    expect(await screen.findByText(MESSAGE)).toBeVisible()

    vi.setSystemTime(Date.now() + VERSION_CHECK_INTERVAL_MS)
    await returnToForeground()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(screen.getAllByText(MESSAGE)).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Reload' })).toHaveLength(1)
  })
})
