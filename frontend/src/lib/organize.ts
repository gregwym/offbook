import type { NewCategory, OrganizeDecision, OrganizeGroup, OrganizeOption, OrganizeTransaction, OrganizeView } from '../types/organize'
import { addDecimal } from './decimal'

// The owner's unfinished decisions. They are kept per transaction, so they
// stay valid however later suggestions group the same transactions.
export type OrganizeDraft = {
  picks: Record<number, boolean>
  // Transaction id to a target: a category id, KEEP or a key in `created`.
  choices: Record<number, string>
  // New categories the owner edited or added.
  created: Record<string, CategoryDraft>
}
export type CategoryDraft = {
  mode: 'create' | 'existing' | 'decline'
  name: string
  parent?: number
  newParent?: string
  existing?: number
}
export type Proposal = { key: string, title: string, groups: OrganizeGroup[], draft: CategoryDraft }

// What applying a row files its transactions under.
export type Target =
  | { kind: 'keep' }
  | { kind: 'existing', id: number }
  | { kind: 'create', key: string, name: string, parent?: number, newParent?: string }

export type OrganizeRow = {
  key: string
  group: OrganizeGroup
  transactions: OrganizeTransaction[]
  selected: OrganizeTransaction[]
  // '' while the row follows the suggestion.
  choice: string
  suggested?: Target
  // Missing while nothing can be saved for the row.
  target?: Target
}

export const KEEP = 'keep'
export const emptyDraft = (): OrganizeDraft => ({ picks: {}, choices: {}, created: {} })
export const hasDecisions = (d: OrganizeDraft) =>
  [d.picks, d.choices, d.created].some(part => Object.keys(part).length > 0)

export const clean = (name: string) => name.trim().replace(/\s+/g, ' ')
const same = (a: string, b: string) => clean(a).toLowerCase() === clean(b).toLowerCase()
export const number = (n: number) => n.toLocaleString('en-US')
export const transactions = (n: number) => number(n) + (n === 1 ? ' transaction' : ' transactions')
export const leftText = (n: number) => n > 0 ? `${transactions(n)} left to organize` : 'Nothing left to organize'
export const field = 'min-h-11 w-full min-w-0 rounded-lg border border-gray-300 bg-surface px-3 text-base text-gray-900'

const proposalKey = (c: NewCategory) => ['new', c.parent_id ?? c.parent_name?.toLowerCase() ?? '', clean(c.name).toLowerCase()].join(':')
// Until 0.58 the place of a new category was not part of its key.
const formerKey = (c: NewCategory) => 'new:' + clean(c.name).toLowerCase()
const draftFrom = (c: NewCategory): CategoryDraft =>
  ({ mode: 'create', name: clean(c.name), parent: c.parent_id, newParent: c.parent_name || undefined })

// The new categories the suggestions ask for, with the owner's edits.
export function proposals(view: OrganizeView, draft: OrganizeDraft): Proposal[] {
  const out = new Map<string, Proposal>()
  for (const g of view.groups) {
    const created = g.suggestion?.new
    if (!created) continue
    const key = proposalKey(created)
    const known = out.get(key)
    if (known) known.groups.push(g)
    else out.set(key, { key, title: clean(created.name), groups: [g], draft: draft.created[key] ?? draft.created[formerKey(created)] ?? draftFrom(created) })
  }
  return [...out.values()]
}

export function categoryPath(options: { id: number, name: string, parent_id?: number | null }[], id?: number | null): string {
  if (!id) return 'Uncategorized'
  const category = options.find(o => o.id === id)
  if (!category) return ''
  const parent = options.find(o => o.id === category.parent_id)
  return parent ? parent.name + ' › ' + category.name : category.name
}

export function targetPath(target: Target | undefined, options: OrganizeOption[]): string {
  if (!target || target.kind === 'keep') return ''
  if (target.kind === 'existing') return categoryPath(options, target.id)
  const parent = target.newParent ?? options.find(o => o.id === target.parent)?.name
  return (parent ? parent + ' › ' : '') + target.name
}

// The category a draft stands for. A name that exists in the same place is
// that category, so typing or creating it earlier is never a mistake.
export function draftTarget(key: string, draft: CategoryDraft, options: OrganizeOption[]): Target | undefined {
  if (draft.mode === 'decline') return undefined
  if (draft.mode === 'existing') {
    return options.some(o => o.id === draft.existing) ? { kind: 'existing', id: draft.existing! } : undefined
  }
  const name = clean(draft.name)
  let { parent } = draft
  let newParent = draft.newParent === undefined ? undefined : clean(draft.newParent)
  const known = newParent && options.find(o => o.can_parent && same(o.name, newParent!))
  if (known) {
    parent = known.id
    newParent = undefined
  }
  if (nameProblem(name) || newParent !== undefined && nameProblem(newParent)) return undefined
  if (newParent === undefined) {
    const existing = options.find(o => (o.parent_id ?? undefined) === parent && same(o.name, name))
    if (existing) return { kind: 'existing', id: existing.id }
  }
  return { kind: 'create', key, name, parent, newParent }
}

const nameProblem = (name: string) => !name || Array.from(name).length > 60

export function draftProblem(list: Proposal[], options: OrganizeOption[]): string {
  for (const { title, key, draft } of list) {
    if (draft.mode === 'decline' || draftTarget(key, draft, options)) continue
    return draft.mode === 'existing' ? `Choose an existing category for ${title}.` : 'Category names must contain 1–60 characters.'
  }
  return ''
}

// One row per group, or several when the owner chose different categories
// for transactions that are now in one group.
export function rowsFor(view: OrganizeView, draft: OrganizeDraft, canCreate: boolean): OrganizeRow[] {
  const edited = new Map(proposals(view, draft).map(p => [p.key, p.draft]))
  const resolve = (key: string): Target | undefined => {
    const created = draft.created[key] ?? edited.get(key)
    return created && canCreate ? draftTarget(key, created, view.options) : undefined
  }
  const chosen = (group: OrganizeGroup, choice: string): Target | undefined => {
    if (choice === KEEP) return { kind: 'keep' }
    if (!/^\d+$/.test(choice)) return resolve(choice)
    const id = Number(choice)
    if (id === group.from_id && !group.from_mixed) return { kind: 'keep' }
    return view.options.some(o => o.id === id) ? { kind: 'existing', id } : undefined
  }
  const suggestion = (group: OrganizeGroup): Target | undefined => {
    const s = group.suggestion
    if (s?.new) return resolve(proposalKey(s.new))
    if (s?.category_id) return chosen(group, String(s.category_id))
    return group.from_id ? { kind: 'keep' } : undefined
  }
  return view.groups.flatMap(group => {
    const byChoice = new Map<string, OrganizeTransaction[]>()
    for (const t of group.transactions) {
      const choice = draft.choices[t.id] ?? ''
      byChoice.set(choice, [...byChoice.get(choice) ?? [], t])
    }
    // A new transaction joins the one choice made for its merchant, but the
    // owner has not seen it yet, so it is not selected.
    if (byChoice.size === 2 && byChoice.has('')) {
      const [only] = [...byChoice.keys()].filter(Boolean)
      byChoice.clear()
      byChoice.set(only, group.transactions)
    }
    const suggested = suggestion(group)
    return [...byChoice].map(([choice, list]): OrganizeRow => {
      const target = choice ? chosen(group, choice) : suggested
      return {
        key: byChoice.size > 1 ? group.key + '/' + choice : group.key,
        group, transactions: list, choice, suggested, target,
        selected: target ? list.filter(t => draft.picks[t.id] ?? (choice ? false : group.ready)) : [],
      }
    })
  }).sort((a, b) => Number(a.group.ready) - Number(b.group.ready) ||
    b.transactions.length - a.transactions.length || a.group.merchant.localeCompare(b.group.merchant))
}

const each = <T,>(list: OrganizeTransaction[], value: T) => Object.fromEntries(list.map(t => [t.id, value])) as Record<number, T>

export const pick = (draft: OrganizeDraft, list: OrganizeTransaction[], on: boolean): OrganizeDraft =>
  ({ ...draft, picks: { ...draft.picks, ...each(list, on) } })

// Choosing a category selects the row, or keeps the part already selected.
export function choose(draft: OrganizeDraft, row: OrganizeRow, choice: string): OrganizeDraft {
  const selected = row.selected.length ? row.selected : row.transactions
  const picks = { ...draft.picks, ...each(row.transactions, false), ...each(selected, true) }
  const choices = { ...draft.choices, ...each(row.transactions, choice) }
  if (!choice) for (const t of row.transactions) delete choices[t.id]
  return { ...draft, picks, choices }
}

// Puts a row's transactions under a new category that is created on apply.
export function chooseNew(draft: OrganizeDraft, row: OrganizeRow, name: string, parent?: number): OrganizeDraft {
  const key = ['own', parent ?? '', clean(name).toLowerCase()].join(':')
  return choose({ ...draft, created: { ...draft.created, [key]: { mode: 'create', name: clean(name), parent } } }, row, key)
}

// A merged category lives on as the one it was merged into.
export function mergeCategory(draft: OrganizeDraft, from: number, to: number): OrganizeDraft {
  const live = (id?: number) => id === from ? to : id
  return {
    ...draft,
    choices: Object.fromEntries(Object.entries(draft.choices).map(([id, c]) => [id, c === String(from) ? String(to) : c])),
    created: Object.fromEntries(Object.entries(draft.created).map(([key, d]) => [key, { ...d, parent: live(d.parent), existing: live(d.existing) }])),
  }
}

export function forget(draft: OrganizeDraft, list: OrganizeTransaction[]): OrganizeDraft {
  const picks = { ...draft.picks }
  const choices = { ...draft.choices }
  for (const t of list) {
    delete picks[t.id]
    delete choices[t.id]
  }
  return { ...draft, picks, choices }
}

export function decisions(rows: OrganizeRow[]): OrganizeDecision[] {
  return rows.filter(r => r.target && r.selected.length).map(({ key, target, selected }) => ({
    key, transaction_ids: selected.map(t => t.id),
    ...(target!.kind === 'keep' ? { keep: true } : target!.kind === 'existing' ? { category_id: target!.id }
      : { new: { name: target!.name, parent_id: target!.parent, parent_name: target!.newParent } }),
  }))
}

// Totals never combine different currencies.
export function totals(list: OrganizeTransaction[]): { currency: string, amount: string }[] {
  const out = new Map<string, string>()
  for (const t of list) out.set(t.currency, addDecimal(out.get(t.currency) ?? '0', t.amount))
  return [...out].map(([currency, amount]) => ({ currency, amount }))
}

export function groupBy<T>(rows: T[], key: (item: T) => string): [string, T[]][] {
  const out = new Map<string, T[]>()
  for (const item of rows) out.set(key(item), [...out.get(key(item)) ?? [], item])
  return [...out]
}
