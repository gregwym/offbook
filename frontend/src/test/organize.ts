import type { Improvement, OrganizeGroup, OrganizeTransaction, OrganizeView } from '../types/organize'

// Builders for Organize test data; pass only what a test is about.
export const entry = (id: number, more: Partial<OrganizeTransaction> = {}): OrganizeTransaction => ({
  id, date: '2026-05-02', name: `Entry ${id}`, bank_description: `BANK ${id}`, amount: '-10', currency: 'USD',
  account_id: 1, category_id: null, unsettled: true, ...more,
})

export const group = (merchant: string, ids: number[], more: Partial<OrganizeGroup> = {}): OrganizeGroup => ({
  key: merchant.toLowerCase(), merchant, direction: 'debit', from_id: 0, ready: false,
  transactions: ids.map(id => entry(id, { category_id: more.from_id || null })), ...more,
})

export const view = (groups: OrganizeGroup[], more: Partial<OrganizeView> = {}): OrganizeView => ({
  groups,
  options: [
    { id: 1, name: 'Dining', can_parent: true, budget: 'Food' },
    { id: 2, name: 'Travel', can_parent: true, budget: '' },
    { id: 3, name: 'Hotels', parent_id: 2, can_parent: false, budget: '' },
  ],
  unsettled: groups.flatMap(g => g.transactions).filter(t => t.unsettled).length,
  pending: 0, model: 'openai / demo', preferences: '', rules: 'Sort these.', run: null, ...more,
})

export const improvement = (key: string, more: Partial<Improvement> = {}): Improvement => ({
  key, version: 'v1', kind: 'rename', subject: 'Dining', target: 'Food', reason: 'Shorter', count: 1, category_id: 1,
  transactions: [entry(90, { category_id: 1, unsettled: false })], ...more,
})
