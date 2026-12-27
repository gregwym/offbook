import type { Category, CategoryUsage } from '../../types/category'

// CategoriesSection manages the instance-wide shared catalog. Every member
// can read and select from it; only an instance administrator sees and can use
// create, rename/move, restyle (icon and color) and merge/delete controls. The
// server enforces the same permission on every write.
export function categoryPath(c: Category, byID: Map<number, Category>): string {
  if (c.parent_id != null) {
    const p = byID.get(c.parent_id)
    if (p) return `${p.name} / ${c.name}`
  }
  return c.name
}

export function plural(n: number, noun: string, nouns = `${noun}s`): string {
  return `${n} ${n === 1 ? noun : nouns}`
}

// usageSentence lists what uses a category, e.g. "2 transactions, 1 rule
// and 1 budget".
export function usageSentence(u: CategoryUsage): string {
  const parts = [
    u.transactions > 0 && plural(u.transactions, 'transaction'),
    u.splits > 0 && plural(u.splits, 'split line'),
    u.rules > 0 && plural(u.rules, 'rule'),
    u.budgets > 0 && plural(u.budgets, 'budget'),
    u.subcategories > 0 && plural(u.subcategories, 'subcategory', 'subcategories'),
  ].filter(Boolean) as string[]
  if (parts.length <= 1) return parts.join('')
  return `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`
}
