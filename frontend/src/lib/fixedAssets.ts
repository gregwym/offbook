import { isFixedAssetType, type Account } from '../types/account'
import type { Category } from '../types/category'

export const FIXED_ASSETS_SLUG = 'fixed-assets'

// fixedAssetsCategoryIDs lists the Fixed assets system category and every
// category below it. A missing category maps to an empty set, so callers
// simply hide the asset choice.
export function fixedAssetsCategoryIDs(categories: readonly Pick<Category, 'id' | 'parent_id' | 'slug'>[]): Set<number> {
  const root = categories.find((c) => c.slug === FIXED_ASSETS_SLUG && c.parent_id == null)
    ?? categories.find((c) => c.slug === FIXED_ASSETS_SLUG)
  const ids = new Set<number>()
  if (!root) return ids
  ids.add(root.id)
  const byID = new Map(categories.map((c) => [c.id, c]))
  for (const category of categories) {
    let current: typeof category | undefined = category
    const seen = new Set<number>()
    while (current && !seen.has(current.id)) {
      if (current.parent_id === root.id) {
        ids.add(category.id)
        break
      }
      seen.add(current.id)
      current = current.parent_id == null ? undefined : byID.get(current.parent_id)
    }
  }
  return ids
}

export function isFixedAssetsCategory(categories: readonly Pick<Category, 'id' | 'parent_id' | 'slug'>[], id: number | null | undefined): boolean {
  return id != null && fixedAssetsCategoryIDs(categories).has(id)
}

// fixedAssetAccounts lists the added fixed assets a payment or loan can point
// at.
export function fixedAssetAccounts(accounts: readonly Account[]): Account[] {
  return accounts.filter((account) => isFixedAssetType(account.account_type))
}
