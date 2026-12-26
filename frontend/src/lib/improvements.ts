import type { Improvement } from '../types/organize'
import { addDecimal } from './decimal'

// Words for improvements to the categories, tags and rules (ADR 0052).

// improvementTitle says what changes.
export function improvementTitle({ kind, subject, target }: Improvement): string {
  switch (kind) {
    case 'rename': return `Rename ${subject} to ${target}`
    case 'move': return `Move ${subject} to ${target}`
    case 'merge': return `Merge ${subject} into ${target}`
    case 'remove': return `Remove ${subject}`
    case 'file': return `File ${subject} under ${target}`
    case 'rule': return `Always file ${subject} under ${target}`
    case 'merge_tag': return `Merge tag ${subject} into ${target}`
    case 'remove_tag': return `Remove tag ${subject}`
  }
}

// moved is the amount that changes place in the spending report, per
// currency.
export function moved({ impact = [] }: Improvement): { currency: string, amount: string }[] {
  const out = new Map<string, string>()
  for (const t of impact.flatMap(i => i.totals)) out.set(t.currency, addDecimal(out.get(t.currency) ?? '0', t.amount))
  return [...out].map(([currency, amount]) => ({ currency, amount }))
}

// budgetMoves says which budget counts the transactions afterwards, once for
// each pair of budgets, and whether their limits are added together.
export const budgetMoves = ({ budget_moves = [] }: Improvement): string[] => [...new Set(budget_moves
  .filter(m => (m.from ?? '') !== (m.to ?? ''))
  .map(m => `${m.household ? 'Household' : 'Personal'} budget ${m.from || 'none'} → ${m.to || 'none'}${m.added ? ' (limits combined)' : ''}${m.existing ? ' (existing spending)' : ''}`))]

const plural = (n: number, one: string) => `${n.toLocaleString('en-US')} ${one}${n === 1 ? '' : 's'}`

// alongside names what else goes with a category.
export function alongside({ rules = 0, budgets = 0, others = 0 }: Improvement): string {
  const parts = [rules && plural(rules, 'rule'), budgets && plural(budgets, 'budget'), others && `${plural(others, 'transaction')} of other members`]
    .filter(Boolean)
  return parts.length ? `Includes ${parts.join(', ')}` : ''
}
