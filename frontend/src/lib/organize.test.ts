import { beforeEach, describe, expect, it } from 'vitest'
import { entry, group, view } from '../test/organize'
import {
  choose, chooseNew, decisions, draftProblem, emptyDraft, forget, KEEP, mergeCategory, pick, proposals, rowsFor, targetPath, totals,
} from './organize'
import { loadOrganizeDraft, saveOrganizeDraft } from './organizeDraft'

const cafe = group('Cafe', [1, 2], { suggestion: { category_id: 1 }, source: 'history', ready: true })
const kiosk = group('Kiosk', [3])

describe('organize rows', () => {
  it('starts with ready suggestions selected and leaves the rest to the owner', () => {
    const rows = rowsFor(view([cafe, kiosk]), emptyDraft(), true)
    expect(rows.map(r => [r.group.merchant, r.selected.length, r.target?.kind])).toEqual([['Kiosk', 0, undefined], ['Cafe', 2, 'existing']])
    expect(decisions(rows)).toEqual([{ key: 'cafe', transaction_ids: [1, 2], category_id: 1 }])
  })

  it('lets the owner choose anything, including leaving it uncategorized', () => {
    const v = view([cafe, kiosk])
    let draft = choose(emptyDraft(), rowsFor(v, emptyDraft(), true)[1], '3')
    draft = choose(draft, rowsFor(v, draft, true)[0], KEEP)
    expect(decisions(rowsFor(v, draft, true))).toEqual([
      { key: 'kiosk', transaction_ids: [3], keep: true },
      { key: 'cafe', transaction_ids: [1, 2], category_id: 3 },
    ])
  })

  it('keeps choices on their transactions when suggestions group them differently later', () => {
    const v = view([cafe])
    let draft = pick(emptyDraft(), [cafe.transactions[1]], false)
    draft = choose(draft, rowsFor(v, draft, true)[0], '3')
    // The same transactions, now with different suggestions and a new one.
    const later = view([
      group('Cafe', [2, 4], { key: 'cafe-a' }),
      group('Cafe', [1], { key: 'cafe-b', suggestion: { category_id: 1 } }),
    ])
    expect(rowsFor(later, draft, true).map(r => [r.key, r.choice, r.selected.map(t => t.id)])).toEqual([
      ['cafe-a', '3', []], ['cafe-b', '3', [1]],
    ])
  })

  it('leaves a transaction the owner has not seen out of a choice made before it arrived', () => {
    const draft = choose(emptyDraft(), rowsFor(view([kiosk]), emptyDraft(), true)[0], '3')
    const v = view([group('Kiosk', [3, 9], { key: 'kiosk' })])
    const [row] = rowsFor(v, draft, true)
    expect([row.choice, row.transactions.map(t => t.id), row.selected.map(t => t.id)]).toEqual(['3', [3, 9], [3]])
    expect(rowsFor(v, pick(draft, row.transactions, true), true)[0].selected.map(t => t.id)).toEqual([3, 9])
  })

  it('splits a group whose transactions have different choices', () => {
    const v = view([group('Shop', [1, 2, 3])])
    const draft = { ...emptyDraft(), picks: { 1: true, 2: true }, choices: { 1: '1', 2: '3' } }
    expect(decisions(rowsFor(v, draft, true)).map(d => [d.transaction_ids, d.category_id])).toEqual([[[1], 1], [[2], 3]])
  })

  it('drops the choice of a deleted category and follows a merged one', () => {
    const draft = choose(emptyDraft(), rowsFor(view([kiosk]), emptyDraft(), true)[0], '3')
    const without = view([kiosk], { options: [{ id: 2, name: 'Travel', can_parent: true, budget: '' }] })
    expect(rowsFor(without, draft, true)[0]).toMatchObject({ target: undefined, selected: [] })
    expect(decisions(rowsFor(without, mergeCategory(draft, 3, 2), true))[0].category_id).toBe(2)
  })

  it('forgets only what was saved', () => {
    const v = view([kiosk, group('Stand', [5])])
    let draft = choose(emptyDraft(), rowsFor(v, emptyDraft(), true)[0], '1')
    draft = choose(draft, rowsFor(v, draft, true)[1], '3')
    expect(forget(draft, [entry(3)])).toMatchObject({ picks: { 5: true }, choices: { 5: '3' } })
  })

  it('never adds different currencies together', () => {
    expect(totals([entry(1, { amount: '-0.1' }), entry(2, { amount: '-0.2' }), entry(3, { amount: '5', currency: 'CAD' })]))
      .toEqual([{ currency: 'USD', amount: '-0.3' }, { currency: 'CAD', amount: '5' }])
  })
})

describe('new categories', () => {
  const pets = { name: 'Pets', parent_name: 'Home' }
  const v = view([
    group('Vet', [1], { suggestion: { new: pets }, ready: true }),
    group('Kennel', [2], { suggestion: { new: { ...pets, name: 'pets' } }, ready: true }),
  ])

  it('confirms one shared category for every merchant that needs it', () => {
    const [shared, ...more] = proposals(v, emptyDraft())
    expect(more).toEqual([])
    const draft = { ...emptyDraft(), created: { [shared.key]: { ...shared.draft, name: 'Animals' } } }
    expect(decisions(rowsFor(v, draft, true)).map(d => d.new)).toEqual(
      [{ name: 'Animals', parent_name: 'Home' }, { name: 'Animals', parent_name: 'Home' }])
  })

  it('uses the existing category when the name is already there', () => {
    const own = chooseNew(emptyDraft(), rowsFor(v, emptyDraft(), true)[0], ' hotels ', 2)
    expect(rowsFor(v, own, true)[0].target).toEqual({ kind: 'existing', id: 3 })
  })

  it('declines or redirects a suggestion, and explains an unusable name', () => {
    const [shared] = proposals(v, emptyDraft())
    const edited = (more: object) => ({ ...emptyDraft(), created: { [shared.key]: { ...shared.draft, ...more } } })
    expect(decisions(rowsFor(v, edited({ mode: 'decline' }), true))).toEqual([])
    expect(decisions(rowsFor(v, edited({ mode: 'existing', existing: 1 }), true)).map(d => d.category_id)).toEqual([1, 1])
    expect(draftProblem(proposals(v, edited({ name: ' ' })), v.options)).toMatch(/1–60 characters/)
    expect(draftProblem(proposals(v, edited({ mode: 'existing' })), v.options)).toBe('Choose an existing category for Pets.')
  })

  it('shows where a new category goes', () => {
    expect(targetPath(rowsFor(v, emptyDraft(), true)[0].target, v.options)).toBe('Home › Pets')
  })

  it('offers no new category to someone who may not create one', () => {
    expect(rowsFor(v, emptyDraft(), false).every(r => !r.target)).toBe(true)
  })
})

describe('organize draft storage', () => {
  beforeEach(() => window.localStorage.clear())

  it('keeps one draft per person', () => {
    const draft = choose(emptyDraft(), rowsFor(view([kiosk]), emptyDraft(), true)[0], '1')
    saveOrganizeDraft(1, draft)
    expect(loadOrganizeDraft(1)).toEqual(draft)
    expect(loadOrganizeDraft(2)).toEqual(emptyDraft())
    saveOrganizeDraft(1, emptyDraft())
    expect(window.localStorage).toHaveLength(0)
  })

  it('ignores a draft it cannot read', () => {
    window.localStorage.setItem('offbook.organize.1', '{broken')
    expect(loadOrganizeDraft(1)).toEqual(emptyDraft())
  })

  it('carries over choices saved per merchant before 0.59', () => {
    window.localStorage.setItem('offbook.organize.1', JSON.stringify({
      state: { picks: { cafe: true }, choices: { cafe: '3', stand: 'own:pets' }, drafts: {}, excluded: { 2: true },
        own: [{ key: 'own:pets', draft: { mode: 'create', name: 'Pets' } }] },
      rows: [{ key: 'cafe', ids: [1, 2], picked: true }, { key: 'stand', ids: [5], picked: true }, { key: 'other', ids: [9], picked: true }],
    }))
    expect(loadOrganizeDraft(1)).toEqual({
      picks: { 1: true, 2: false, 5: true }, choices: { 1: '3', 2: '3', 5: 'own:pets' },
      created: { 'own:pets': { mode: 'create', name: 'Pets' } },
    })
  })

  it('keeps edits to a suggested category saved before its place was part of the key', () => {
    window.localStorage.setItem('offbook.organize.1', JSON.stringify({
      state: { drafts: { 'new:pets': { mode: 'create', name: 'Animals', parent: 2 } } }, rows: [],
    }))
    const v = view([group('Vet', [1], { suggestion: { new: { name: 'Pets', parent_name: 'Home' } }, ready: true })])
    expect(proposals(v, loadOrganizeDraft(1))[0].draft.name).toBe('Animals')
    expect(decisions(rowsFor(v, loadOrganizeDraft(1), true))[0].new?.name).toBe('Animals')
  })
})
