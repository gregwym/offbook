import { describe, expect, it } from 'vitest'
import type { PatternGroup } from '../types/categorizationRule'
import { carryReview, type ReviewState } from './organization'

const group = (key: string, ids: number[]) => ({
  key, merchant: 'Shop', transactions: ids.map(id => ({ id })),
}) as PatternGroup
const state = (over: Partial<ReviewState> = {}): ReviewState => ({ picks: {}, choices: {}, drafts: {}, own: [], excluded: {}, ...over })

describe('carryReview', () => {
  it('joins a checked and an unchecked row without selecting more transactions', () => {
    const kept = carryReview(state({ excluded: { 1: true } }), [
      { group: group('a', [1, 2]), picked: true }, { group: group('b', [3]), picked: false },
    ], [group('joined', [1, 2, 3])])
    expect(kept.picks).toEqual({ joined: true })
    expect(kept.excluded).toEqual({ 1: true, 3: true })
  })

  it('asks again when joined rows had different picks', () => {
    const kept = carryReview(state({ choices: { a: '4' } }), [
      { group: group('a', [1]), picked: true }, { group: group('b', [2]), picked: true },
    ], [group('joined', [1, 2])])
    expect(kept.picks).toEqual({ joined: false })
    expect(kept.choices).toEqual({})
  })

  it('points choices and drafts at the category that replaced a merged one', () => {
    const own = { key: 'own:x', groups: [], draft: { mode: 'create' as const, name: 'X', parent: 5 } }
    const kept = carryReview(state({
      choices: { a: '5', b: 'own:x' }, own: [own], drafts: { 'new:y': { mode: 'existing', name: 'Y', existing: 5 } },
    }), [{ group: group('a', [1]), picked: true }, { group: group('b', [2]), picked: true }],
    [group('a2', [1]), group('b2', [2])], { from: 5, to: 9 })
    expect(kept.choices).toEqual({ a2: '9', b2: 'own:x' })
    expect(kept.own[0].draft.parent).toBe(9)
    expect(kept.drafts['new:y'].existing).toBe(9)
  })

  it('keeps the pick when two rows chose the categories that were just merged', () => {
    const kept = carryReview(state({ choices: { a: '5', b: '9' } }), [
      { group: group('a', [1]), picked: true }, { group: group('b', [2]), picked: true },
    ], [group('joined', [1, 2])], { from: 5, to: 9 })
    expect(kept.picks).toEqual({ joined: true })
    expect(kept.choices).toEqual({ joined: '9' })
  })

  it('leaves a merchant that was not in the last preview at its default', () => {
    expect(carryReview(state(), [{ group: group('a', [1]), picked: true }], [group('n', [2])]).picks).toEqual({})
  })
})
