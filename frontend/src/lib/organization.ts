import type { PatternCategory, PatternGroup, PatternOption } from '../types/categorizationRule'
import { addDecimal } from './decimal'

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
  return (parentName ? parentName + ' › ' : '') + clean(draft.name)
}

export function destinationPath(draft: CategoryDraft, options: PatternOption[]) {
  return destination(draft, options)
}

export type CategoryLike = { id: number; name: string; parent_id?: number | null }

// Category paths always include the parent so a leaf name never looks like a
// different category in another group.
export function categoryPath(categories: CategoryLike[], id?: number | null): string {
  if (!id) return 'Uncategorized'
  const category = categories.find(c => c.id === id)
  if (!category) return ''
  const parent = category.parent_id != null ? categories.find(c => c.id === category.parent_id) : undefined
  return parent ? parent.name + ' › ' + category.name : category.name
}

export function firstSentence(text: string | undefined | null, max = 90): string {
  const value = (text ?? '').trim()
  if (!value) return ''
  const match = value.match(/^[\s\S]*?[.;](?=\s|$)/)
  let sentence = (match ? value.slice(0, match[0].length) : value).trim().replace(/[.;]$/, '')
  const chars = Array.from(sentence)
  if (chars.length > max) sentence = chars.slice(0, max - 1).join('').trimEnd() + '…'
  return sentence
}

function escapeRegExp(value: string) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

// Generic bank tokens are not merchant names even when they appear in a
// transaction description or a reason.
const GENERIC_BANK_WORDS = new Set([
  'debit', 'credit', 'payment', 'payments', 'interest', 'transfer', 'transfers',
  'deposit', 'deposits', 'withdrawal', 'withdrawals', 'fee', 'fees', 'dividend',
  'dividends', 'purchase', 'purchases', 'refund', 'refunds', 'sale', 'sales',
  'buy', 'sell', 'check', 'checks', 'cash', 'atm', 'bank', 'card', 'cards',
  'wire', 'ach', 'pos', 'direct', 'online', 'bill', 'autopay', 'payroll',
  'salary', 'tax', 'loan', 'rewards', 'reinvestment', 'standing', 'order',
])

function merchantTokens(name: string) {
  return name.toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean)
}

export type MerchantMatcher = { lower: string; whole: RegExp }

export function buildMerchantMatchers(all: Pick<PatternGroup, 'merchant'>[]): MerchantMatcher[] {
  const out: MerchantMatcher[] = []
  const seen = new Set<string>()
  for (const other of all) {
    const name = (other.merchant ?? '').trim()
    if (Array.from(name).length < 4) continue
    const lower = name.toLowerCase()
    if (seen.has(lower)) continue
    seen.add(lower)
    const tokens = merchantTokens(lower)
    if (tokens.length === 0 || tokens.every(token => GENERIC_BANK_WORDS.has(token))) continue
    const pattern = lower.split(/\s+/).map(escapeRegExp).join('\\s+')
    out.push({ lower, whole: new RegExp('(?<![\\p{L}\\p{N}_])' + pattern + '(?![\\p{L}\\p{N}_])', 'iu') })
  }
  return out
}

export function mentionsAnotherMerchantPrepared(
  group: Pick<PatternGroup, 'merchant' | 'reason'>,
  matchers: MerchantMatcher[],
): boolean {
  const reason = (group.reason ?? '').toLowerCase()
  const own = (group.merchant ?? '').trim().toLowerCase()
  if (!reason || !own) return false
  if (reason.includes(own)) return false
  return matchers.some(matcher => matcher.lower !== own && matcher.whole.test(reason))
}

// True when a reason names a different merchant from the preview and never
// names its own merchant. Whole words of 4+ characters only.
export function mentionsAnotherMerchant(group: Pick<PatternGroup, 'merchant' | 'reason'>, all: Pick<PatternGroup, 'merchant'>[]): boolean {
  return mentionsAnotherMerchantPrepared(group, buildMerchantMatchers(all))
}

export function isReviewRisky(group: PatternGroup, all: Pick<PatternGroup, 'merchant'>[]): boolean {
  return isReviewRiskyPrepared(group, buildMerchantMatchers(all))
}

export function isReviewRiskyPrepared(group: PatternGroup, matchers: MerchantMatcher[]): boolean {
  return !!group.conflict || mentionsAnotherMerchantPrepared(group, matchers)
}

export function effectiveTransactions(group: PatternGroup, excluded: Set<number>) {
  return (group.transactions ?? []).filter(t => !excluded.has(t.id))
}

export function effectiveCount(group: PatternGroup, excluded: Set<number>) {
  return group.transactions ? effectiveTransactions(group, excluded).length : group.count
}

export type CurrencyTotal = { currency: string; amount: string }

// Totals never combine different currencies. Prefer transaction rows when
// present so an excluded row updates only its own currency line.
export function effectiveTotals(groups: Pick<PatternGroup, 'transactions' | 'amount' | 'symbol'>[], excluded: Set<number> = new Set()): CurrencyTotal[] {
  const totals = new Map<string, string>()
  const add = (currency: string, amount: string) => {
    totals.set(currency, addDecimal(totals.get(currency) ?? '0', amount))
  }
  for (const group of groups) {
    if (group.transactions && group.transactions.length > 0) {
      for (const tx of group.transactions) {
        if (excluded.has(tx.id)) continue
        add(tx.currency || group.symbol || 'USD', tx.amount)
      }
    } else {
      add(group.symbol || 'USD', group.amount)
    }
  }
  return [...totals.entries()].map(([currency, amount]) => ({ currency, amount }))
}

// Resolve from the original group each time. Never write a draft name or
// category back into the model result when navigating between steps.
export function assign(g: PatternGroup, proposals: Proposal[], options: PatternOption[], override?: string): Assignment {
  if (g.review_only) {
    return { ...g, ready: false, blocked: false, markOnly: true, changes_category: false, changes_tags: false,
      to: g.from, to_id: g.from_id, budget_to: g.budget_from }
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
    return { ...g, ready: false, blocked: true, to: g.from, to_id: g.from_id, changes_category: false, budget_to: g.budget_from }
  }
  return { ...g, ready, blocked: g.review && !g.changes_category }
}

export type ReviewState = {
  picks: Record<string, boolean>
  choices: Record<string, string>
  drafts: Record<string, CategoryDraft>
  own: Proposal[]
  excluded: Record<number, boolean>
}

// Group keys change whenever a category is renamed, moved or merged, so the
// owner's decisions follow the transactions they were made for.
export function carryReview(
  state: ReviewState,
  before: { group: PatternGroup, picked: boolean }[],
  next: PatternGroup[],
  merged?: { from: number, to: number },
): ReviewState {
  const live = <T extends number | undefined>(id: T) => merged && id === merged.from ? merged.to : id
  const liveChoice = (c: string | undefined) => merged && c === String(merged.from) ? String(merged.to) : c
  const liveDraft = (d: CategoryDraft): CategoryDraft => ({
    ...d,
    ...(d.parent !== undefined ? { parent: live(d.parent) } : {}),
    ...(d.existing !== undefined ? { existing: live(d.existing) } : {}),
  })
  const byKey = new Map(before.map(b => [b.group.key, b]))
  const byTransaction = new Map(before.flatMap(b => (b.group.transactions ?? []).map(t => [t.id, b] as const)))
  const picks: ReviewState['picks'] = {}
  const choices: ReviewState['choices'] = {}
  const excluded: ReviewState['excluded'] = {}
  for (const group of next) {
    const rows = group.transactions ?? []
    for (const t of rows) if (state.excluded[t.id]) excluded[t.id] = true
    const same = byKey.get(group.key)
    const sources = same ? [same] : [...new Set(rows.flatMap(t => byTransaction.get(t.id) ?? []))]
    if (!sources.length) continue
    const on = sources.filter(s => s.picked)
    const targets = new Set((on.length ? on : sources).map(s => liveChoice(state.choices[s.group.key])))
    const [target] = targets
    // One row cannot hold two different picks, so the owner chooses again.
    if (targets.size > 1) {
      picks[group.key] = false
      continue
    }
    picks[group.key] = on.length > 0
    if (target) choices[group.key] = target
    if (!on.length) continue
    // Joining a checked and an unchecked row must not select more than before.
    for (const t of rows) if (byTransaction.get(t.id)?.picked === false) excluded[t.id] = true
  }
  const used = new Set(Object.values(choices))
  return {
    picks, choices, excluded,
    drafts: Object.fromEntries(Object.entries(state.drafts).map(([key, d]) => [key, liveDraft(d)])),
    own: state.own.filter(p => used.has(p.key)).map(p => ({ ...p, draft: liveDraft(p.draft) })),
  }
}

export function applySelection(selected: Assignment[], excluded: Iterable<number> = []) {
  const choices: Record<string, number> = {}
  const creates: Record<string, PatternCategory> = {}
  const excludedSet = new Set(excluded)
  const excludedIDs: number[] = []
  const seen = new Set<number>()
  for (const g of selected) {
    if (g.existing) choices[g.key] = g.existing
    if (g.creation) creates[g.key] = g.creation
    for (const tx of g.transactions ?? []) {
      if (!excludedSet.has(tx.id) || seen.has(tx.id)) continue
      seen.add(tx.id)
      excludedIDs.push(tx.id)
    }
  }
  return {
    selected: selected.map(g => g.key),
    choices,
    ...(Object.keys(creates).length ? { creates } : {}),
    ...(excludedIDs.length ? { excluded: excludedIDs } : {}),
  }
}

export const number = (n: number) => n.toLocaleString('en-US')
export const transactions = (n: number) => number(n) + (n === 1 ? ' transaction' : ' transactions')
export const total = (groups: PatternGroup[]) => groups.reduce((n, g) => n + g.count, 0)
export const field = 'min-h-11 w-full min-w-0 rounded-lg border border-gray-300 bg-surface px-3 text-base text-gray-900'
