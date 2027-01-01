import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { deviceRows } from '../test/deviceMemory'

vi.mock('./deviceDatabase', () => import('../test/deviceMemory'))

// Every tab runs the module for itself over the same database.
async function tab() {
  vi.resetModules()
  return import('./deviceCopy')
}
const settled = () => new Promise((resolve) => { setTimeout(resolve) })
const leave = async () => {
  window.dispatchEvent(new Event('pagehide'))
  await settled()
}

beforeEach(() => { deviceRows.clear() })
afterEach(() => { document.head.innerHTML = '' })

it('opens with what the same user saw last', async () => {
  const first = await tab()
  await first.claimCopy(1, { user: 1 })
  first.keep('answer:a', { data: 'old' })
  first.keep('answer:a', { data: 'new' })
  first.keep('answer:b', { data: 'gone' })
  first.keep('answer:b', null)
  await leave()
  const copy = await (await tab()).readCopy()
  expect(copy).toEqual({ session: { user: 1 }, rows: new Map([['answer:a', { data: 'new' }]]) })
})

it('keeps nothing of the last user for the next one, nor after a sign-out', async () => {
  const first = await tab()
  await first.claimCopy(1, {})
  first.keep('answer:a', 'theirs')
  await leave()
  await first.claimCopy(2, {})
  expect([...deviceRows.keys()]).toEqual(['owner'])
  first.keep('answer:a', 'mine')
  await first.emptyCopy()
  await leave()
  expect(deviceRows.size).toBe(0)
  first.keep('answer:a', 'late')
  await leave()
  expect(deviceRows.size).toBe(0)
})

it('takes nothing from a tab that still belongs to someone else', async () => {
  const old = await tab()
  await old.claimCopy(1, {})
  const now = await tab()
  await now.claimCopy(2, {})
  old.keep('answer:a', 'theirs')
  await leave()
  expect([...deviceRows.keys()]).toEqual(['owner'])
})

it('starts anew with every version', async () => {
  const first = await tab()
  await first.claimCopy(1, {})
  first.keep('answer:a', 'old shape')
  await leave()
  document.head.innerHTML = '<script type="module" src="/assets/index-2.js"></script>'
  const next = await tab()
  expect(await next.readCopy()).toBeNull()
  await next.claimCopy(1, {})
  expect([...deviceRows.keys()]).toEqual(['owner'])
})
