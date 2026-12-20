import type { PatternCategory, PatternGroup, PatternOption } from '../types/categorizationRule'

export type CategoryDraft = {
  mode: 'create' | 'existing' | 'decline'
  name: string
  parent?: number
  newParent?: string
  existing?: number
}
export type Proposal = { key: string, groups: PatternGroup[], draft: CategoryDraft }
export type Assignment = PatternGroup & {
  existing?: number
  creation?: PatternCategory
  blocked?: boolean
  keepOnly?: boolean
  markOnly?: boolean
  ready: boolean
}

export const clean = (name: string) => name.trim().replace(/\s+/g, ' ')
export const proposalKey = (g: PatternGroup) => 'new:' + clean(g.to).toLowerCase()

export function groupBy<T>(rows: T[], key: (item: T) => string) {
  const groups = new Map<string, T[]>()
  for (const item of rows) {
    const id = key(item)
    if (!groups.has(id)) groups.set(id, [])
    groups.get(id)!.push(item)
  }
  return [...groups.entries()]
}

export function proposalsFor(groups: PatternGroup[], options: PatternOption[], drafts: Record<string, CategoryDraft>): Proposal[] {
  return groupBy(groups.filter(g => g.create), proposalKey).map(([key, matching]) => {
    const first = matching[0]
    const parentName = clean(first.parent ?? '')
    const parent = parentName ? options.find(o => o.can_parent && o.name.toLowerCase() === parentName.toLowerCase()) : undefined
    const newParent = !parent && parentName ? parentName : undefined
    return { key, groups: matching, draft: drafts[key] ?? {
      mode: 'create', name: clean(first.to), ...(parent ? { parent: parent.id } : {}), ...(newParent ? { newParent } : {}),
    } }
  })
}

// A category the owner adds from a row's picker. Like a proposed one, it is
// created only when the changes are applied, and only if a row still uses it.
export const ownProposal = (name: string, parent?: number): Proposal =>
  ({ key: 'own:' + clean(name).toLowerCase(), groups: [], draft: { mode: 'create', name: clean(name), parent } })

export function draftProblem(proposals: Proposal[], options: PatternOption[]) {
  const existing = new Set(options.map(o => o.name.toLowerCase()))
  const names = new Set(existing)
  for (const { draft } of proposals) {
    if (draft.mode === 'decline') continue
    if (draft.mode === 'existing') {
      if (!options.some(o => o.id === draft.existing)) return 'Choose an existing category for ' + draft.name + '.'
      continue
    }
    const name = clean(draft.name)
    if (!name || Array.from(name).length > 60) return 'Category names must contain 1–60 characters.'
    if (names.has(name.toLowerCase())) return name + ' is already in use. Rename it or choose an existing category.'
    if (draft.newParent !== undefined) {
      const parent = clean(draft.newParent)
      if (!parent || Array.from(parent).length > 60) return 'Parent category names must contain 1–60 characters.'
      if (parent.toLowerCase() === name.toLowerCase()) return 'Choose a different name for the parent category.'
      if (existing.has(parent.toLowerCase())) return parent + ' is already in use. Choose it as the parent category.'
    }
    names.add(name.toLowerCase())
  }
  return ''
}

export function destination(draft: CategoryDraft, options: PatternOption[]) {
  const parent = options.find(o => o.id === draft.parent)
  const parentName = draft.newParent !== undefined ? clean(draft.newParent) : parent?.name
  return (parentName ? parentName + ' / ' : '') + clean(draft.name)
}

// Resolve from the original group each time. Never write a draft name or
// category back into the model result when navigating between steps.
export function assign(g: PatternGroup, proposals: Proposal[], options: PatternOption[], override?: string): Assignment {
  if (g.review_only) {
    return { ...g, ready: false, blocked: false, markOnly: true, changes_category: false, changes_tags: false,
      to: g.from, budget_to: g.budget_from }
  }
  const key = override || (g.create ? proposalKey(g) : '')
  const draft = proposals.find(p => p.key === key)?.draft
  const ready = !g.review || !!(g.create && g.reliable && !override)
  if (draft?.mode === 'create') {
    const parent = options.find(o => o.id === draft.parent)
    const creation: PatternCategory = {
      name: clean(draft.name),
      ...(draft.parent !== undefined ? { parent_id: draft.parent } : {}),
      ...(draft.newParent !== undefined ? { parent_name: clean(draft.newParent) } : {}),
    }
    return { ...g, ready, to: destination(draft, options), changes_category: true,
      creation, budget_to: parent?.budget ?? 'No active budget' }
  }
  const target = override ? Number(override) : draft?.mode === 'existing' ? draft.existing : undefined
  const keepByDefault = !override && !draft && g.no_suggestion
  if (g.can_keep && (keepByDefault || target === g.from_id)) {
    return { ...g, ready: false, keepOnly: true, existing: g.from_id, to: g.from, changes_category: false,
      changes_tags: false, budget_to: g.budget_from }
  }
  const existing = options.find(o => o.id === target)
  if (existing) {
    return { ...g, ready, existing: existing.id, to: existing.name, changes_category: existing.id !== g.from_id, budget_to: existing.budget }
  }
  if (g.create || override) {
    return { ...g, ready: false, blocked: true, to: g.from, changes_category: false, budget_to: g.budget_from }
  }
  return { ...g, ready, blocked: g.review && !g.changes_category }
}

export function applySelection(selected: Assignment[]) {
  const choices: Record<string, number> = {}
  const creates: Record<string, PatternCategory> = {}
  for (const g of selected) {
    if (g.existing) choices[g.key] = g.existing
    if (g.creation) creates[g.key] = g.creation
  }
  return { selected: selected.map(g => g.key), choices, ...(Object.keys(creates).length ? { creates } : {}) }
}

export const number = (n: number) => n.toLocaleString('en-US')
export const transactions = (n: number) => number(n) + (n === 1 ? ' transaction' : ' transactions')
export const total = (groups: PatternGroup[]) => groups.reduce((n, g) => n + g.count, 0)
export const field = 'min-h-11 w-full min-w-0 rounded-lg border border-gray-300 bg-surface px-3 text-base text-gray-900'
