import { describe, expect, it } from 'vitest'
import type { PatternGroup } from '../types/categorizationRule'
import { carryReview, draftProblem, withoutApplied, type ReviewState } from './organization'

const group = (key: string, ids: number[]) => ({
  key, merchant: 'Shop', transactions: ids.map(id => ({ id })),
}) as PatternGroup
const row = (key: string, ids: number[], picked: boolean) => ({ key, ids, picked })
const state = (over: Partial<ReviewState> = {}): ReviewState => ({ picks: {}, choices: {}, drafts: {}, own: [], excluded: {}, ...over })

describe('carryReview', () => {
  it('joins a checked and an unchecked row without selecting more transactions', () => {
    const kept = carryReview({ state: state({ excluded: { 1: true } }),
      rows: [row('a', [1, 2], true), row('b', [3], false)] }, [group('joined', [1, 2, 3])])
    expect(kept.picks).toEqual({ joined: true })
    expect(kept.excluded).toEqual({ 1: true, 3: true })
  })

  it('asks again when joined rows had different picks', () => {
    const kept = carryReview({ state: state({ choices: { a: '4' } }),
      rows: [row('a', [1], true), row('b', [2], true)] }, [group('joined', [1, 2])])
    expect(kept.picks).toEqual({ joined: false })
    expect(kept.choices).toEqual({})
  })

  it('points choices and drafts at the category that replaced a merged one', () => {
    const own = { key: 'own:x', groups: [], draft: { mode: 'create' as const, name: 'X', parent: 5 } }
    const kept = carryReview({ state: state({
      choices: { a: '5', b: 'own:x' }, own: [own], drafts: { 'new:y': { mode: 'existing', name: 'Y', existing: 5 } },
    }), rows: [row('a', [1], true), row('b', [2], true)] },
    [group('a2', [1]), group('b2', [2])], { merged: { from: 5, to: 9 } })
    expect(kept.choices).toEqual({ a2: '9', b2: 'own:x' })
    expect(kept.own[0].draft.parent).toBe(9)
    expect(kept.drafts['new:y'].existing).toBe(9)
  })

  it('keeps the pick when two rows chose the categories that were just merged', () => {
    const kept = carryReview({ state: state({ choices: { a: '5', b: '9' } }),
      rows: [row('a', [1], true), row('b', [2], true)] }, [group('joined', [1, 2])], { merged: { from: 5, to: 9 } })
    expect(kept.picks).toEqual({ joined: true })
    expect(kept.choices).toEqual({ joined: '9' })
  })

  it('leaves a merchant that was not in the last preview at its default', () => {
    expect(carryReview({ state: state(), rows: [row('a', [1], true)] }, [group('n', [2])]).picks).toEqual({})
  })
  it('leaves an undecided merchant at the default of the new preview', () => {
    const kept = carryReview({ state: state({ picks: { b: true } }), rows: [row('a', [1], false), row('b', [2], true)] },
      [group('a', [1]), group('b', [2])])
    expect(kept.picks).toEqual({ b: true })
  })

  it('points a choice at a proposed category once it exists', () => {
    const own = { key: 'own:x', groups: [], draft: { mode: 'create' as const, name: 'X' } }
    const drafts = { 'new:coffee': { mode: 'create' as const, name: 'Coffee' } }
    const kept = carryReview({ state: state({ choices: { a: 'own:x', b: 'new:coffee' }, own: [own], drafts }),
      rows: [row('a', [1], true), row('b', [2], true)] }, [group('a', [1]), group('b', [2])],
    { options: [{ id: 7, name: 'X', budget: '' }, { id: 8, name: 'Coffee', budget: '' }] })
    expect(kept.choices).toEqual({ a: '7', b: '8' })
  })

  it('keeps a new category apart from one with the same name under another parent', () => {
    const own = { key: 'own:1:rewards', groups: [], draft: { mode: 'create' as const, name: 'Rewards', parent: 1 } }
    const saved = { state: state({ choices: { a: own.key, b: 'new:refunds' }, own: [own],
      drafts: { 'new:refunds': { mode: 'create' as const, name: 'Refunds', newParent: 'Income' } } }),
    rows: [row('a', [1], true), row('b', [2], true)] }
    const options = [{ id: 1, name: 'Income', budget: '' }, { id: 2, name: 'Spending', budget: '' },
      { id: 22, name: 'Rewards', budget: '', parent_id: 2 }, { id: 23, name: 'Refunds', budget: '', parent_id: 2 }]
    const next = [group('a', [1]), group('b', [2])]
    const kept = carryReview(saved, next, { options })
    expect(kept.choices).toEqual({ a: own.key, b: 'new:refunds' })
    expect(kept.own.map(p => p.draft)).toEqual([own.draft, { mode: 'create', name: 'Refunds', parent: 1 }])
    expect(draftProblem(kept.own, options)).toBe('')

    const created = [...options, { id: 24, name: 'Rewards', budget: '', parent_id: 1 }, { id: 25, name: 'Refunds', budget: '', parent_id: 1 }]
    expect(carryReview(saved, next, { options: created }).choices).toEqual({ a: '24', b: '25' })
  })
})

describe('withoutApplied', () => {
  it('keeps only the decisions of groups that were not saved', () => {
    const own = (key: string) => ({ key, groups: [], draft: { mode: 'create' as const, name: key } })
    const left = withoutApplied({
      rows: [row('a', [1, 2], true), row('b', [3, 4], true)],
      state: state({ picks: { a: true, b: true }, choices: { a: 'own:x', b: 'own:y' }, own: [own('own:x'), own('own:y')],
        excluded: { 2: true, 4: true } }),
    }, [group('a', [1, 2]), group('b', [3, 4])], new Set(['a']))
    expect(left).toEqual({ rows: [row('b', [3, 4], true)], state: state({
      picks: { b: true }, choices: { b: 'own:y' }, own: [own('own:y')], excluded: { 4: true },
    }) })
  })
})
