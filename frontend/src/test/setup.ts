import '@testing-library/jest-dom/vitest'
import { cleanup, configure, getConfig } from '@testing-library/react'
import { afterAll, afterEach, beforeAll } from 'vitest'
import { server } from './server'
import { resetAccountBackend } from './accountBackend'

// findBy* and waitFor resolve as soon as the DOM matches, which can be before
// React runs the effects of that render. A store-backed component is not
// subscribed until then, so a click made at once would not show in the next
// assertion. The library waits one timer for this, and a busy machine can run
// that timer first. React's scheduler runs effects from setImmediate, so wait
// for that queue too. The original function keeps working under fake timers.
const { setImmediate: immediate } = globalThis as unknown as { setImmediate: (run: () => void) => void }
const { asyncWrapper } = getConfig()
configure({
  asyncWrapper: (callback) => asyncWrapper(async () => {
    const result = await callback()
    for (let turn = 0; turn < 2; turn++) await new Promise<void>((done) => { immediate(done) })
    return result
  }),
})

beforeAll(() => server.listen({ onUnhandledRequest: 'warn' }))
afterEach(() => {
  server.resetHandlers()
  cleanup()
  window.localStorage.clear()
  resetAccountBackend()
})
afterAll(() => server.close())
