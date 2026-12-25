import { describe, expect, it } from 'vitest'
import { mergeTags } from './tags'

const known = [{ name: 'vacation', count: 2 }, { name: 'Work trip', count: 1 }]

describe('mergeTags (#544)', () => {
  it('normalizes like the server and reuses the existing spelling', () => {
    expect(mergeTags(['a'], '  work   TRIP , ,A, new', known)).toEqual({ next: ['a', 'Work trip', 'new'], error: null })
  })
  it('rejects an over-long tag and an 11th tag', () => {
    expect(mergeTags([], 'x'.repeat(41), []).error).toMatch(/40 characters/)
    const ten = Array.from({ length: 10 }, (_, i) => `t${i}`)
    expect(mergeTags(ten, 'eleven', []).error).toMatch(/up to 10 tags/)
  })
})
