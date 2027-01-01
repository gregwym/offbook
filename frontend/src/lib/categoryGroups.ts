// Shared category grouping for Insights and Reports. Visible rows arrive from
// the server already scoped and filtered; this module only arranges them under
// their catalog parent by ID and adds subtotals. It never reads the ledger and
// never invents a group for a category the catalog does not know.
import type { SpendByCategoryItem } from '../types/dashboard'
import type { ReportGroup, ReportSummary } from '../types/reports'
import { type CategoryChange, categoryChanges } from './cashFlow'
import {
  type CategoryCatalog,
  type CategoryCatalogEntry,
  categoryIDFromKey,
  categoryKey,
  parentOf,
} from './categoryTree'
import { addDecimal, subDecimal } from './decimal'
import { num } from './money'

// CategoryRow is the part of an Insights or Reports row that grouping needs.
export type CategoryRow = { category_id: number | null; name: string; color?: string }

export type CategoryGroup<R extends CategoryRow> = {
  // category:<id> for a parent, standalone or child-without-parent, else category:none.
  key: string
  categoryID: number | null
  name: string
  color?: string
  catalog?: CategoryCatalogEntry
  // The visible row posted directly to this category, when there is one. For a
  // parent this is its own direct postings; for a standalone row it is the row.
  direct: R | null
  // Visible child rows only, never empty placeholder rows.
  children: R[]
  hasChildren: boolean
}

// A spending drill-down target: parent queries its whole group, a child or a
// direct row stays exact.
export type SpendTarget = { categoryID: number | null; subcategoryIDs?: number[] }

export const targetOf = (categoryID: number | null, children: readonly { category_id: number | null }[]): SpendTarget => {
  const ids = children
    .map((child) => child.category_id)
    .filter((id): id is number => id != null)
    .sort((a, b) => a - b)
  return ids.length > 0 && categoryID != null ? { categoryID, subcategoryIDs: ids } : { categoryID }
}

// groupCategoryRows folds visible rows by catalog parent, keeping the order in
// which each group first appears. A parent with only child rows is still
// created from its catalog entry. Rows whose category is missing from the
// catalog stay on their own with the name and color the server returned.
export function groupCategoryRows<R extends CategoryRow>(catalog: CategoryCatalog, rows: readonly R[]): CategoryGroup<R>[] {
  const ordered: CategoryGroup<R>[] = []
  const byKey = new Map<string, CategoryGroup<R>>()
  for (const row of rows) {
    const id = row.category_id
    const parentID = id != null ? parentOf(catalog, id) : null
    const rootID = parentID ?? id
    const key = categoryKey(rootID)
    let group = byKey.get(key)
    if (!group) {
      const entry = rootID != null ? catalog.get(rootID) : undefined
      group = {
        key,
        categoryID: rootID,
        name: entry?.name ?? row.name,
        color: entry?.color ?? row.color ?? undefined,
        catalog: entry,
        direct: null,
        children: [],
        hasChildren: false,
      }
      byKey.set(key, group)
      ordered.push(group)
    }
    if (parentID == null) {
      if (group.direct == null) {
        group.direct = row
        // The server row is what is visible now; a catalog name only fills in
        // a parent that has no direct row of its own in this result.
        group.name = row.name
      }
    } else {
      group.children.push(row)
    }
    group.hasChildren = group.children.length > 0
  }
  return ordered
}

export type SpendCategoryGroup = Omit<CategoryGroup<SpendByCategoryItem>, 'direct' | 'children'> & {
  direct: SpendByCategoryItem | null
  children: SpendByCategoryItem[]
  // Sum of direct and visible children, in exact decimal strings.
  amount: string
  complete: boolean
  target: SpendTarget
}

// groupSpendByCategory is the Insights Spending view: one row per parent with
// direct and child postings summed, largest subtotal first. Children keep
// their own amounts and order inside the group. A zero subtotal stays in the
// list so a cancelled-out group can still be expanded.
export function groupSpendByCategory(catalog: CategoryCatalog, rows: readonly SpendByCategoryItem[]): SpendCategoryGroup[] {
  const groups = groupCategoryRows(catalog, rows).map((group): SpendCategoryGroup => {
    const members = [...(group.direct ? [group.direct] : []), ...group.children]
    const amount = members.reduce((sum, row) => addDecimal(sum, row.amount), '0')
    const children = [...group.children].sort((a, b) => num(b.amount) - num(a.amount) || a.name.localeCompare(b.name))
    return {
      ...group,
      children,
      hasChildren: children.length > 0,
      amount,
      complete: members.every((row) => row.complete),
      target: targetOf(group.categoryID, children),
    }
  })
  groups.sort((a, b) => num(b.amount) - num(a.amount) || a.name.localeCompare(b.name))
  return groups
}

export type CategoryChangeGroup = Omit<CategoryGroup<CategoryChange>, 'direct' | 'children'> & {
  category_id: number | null
  direct: CategoryChange | null
  children: CategoryChange[]
  // Current subtotal, previous subtotal and their exact difference (null when
  // any included row was incomplete on either side, as for a single row).
  amount: string
  before: string
  change: string | null
  complete: boolean
  target: SpendTarget
}

// groupCategoryChanges aggregates each period by parent before comparing, so
// every row is a group subtotal in the current period beside its previous
// subtotal. Groups that only had postings before still appear with a zero
// current amount, and their members explain the change. Groups are ordered by
// the size of the move, largest first.
export function groupCategoryChanges(
  catalog: CategoryCatalog,
  now: readonly SpendByCategoryItem[],
  before: readonly SpendByCategoryItem[],
): CategoryChangeGroup[] {
  const flat = categoryChanges([...now], [...before])
  const groups = groupCategoryRows(catalog, flat).map((group): CategoryChangeGroup => {
    const members = [...(group.direct ? [group.direct] : []), ...group.children]
    const amount = members.reduce((sum, row) => addDecimal(sum, row.amount), '0')
    const earlier = members.reduce((sum, row) => addDecimal(sum, row.before), '0')
    const fair = members.every((row) => row.change != null)
    const children = [...group.children].sort((a, b) =>
      Math.abs(num(b.change ?? '0')) - Math.abs(num(a.change ?? '0'))
      || num(b.amount) - num(a.amount)
      || a.name.localeCompare(b.name))
    return {
      ...group,
      category_id: group.categoryID,
      children,
      hasChildren: children.length > 0,
      amount,
      before: earlier,
      change: fair ? subDecimal(amount, earlier) : null,
      complete: members.every((row) => row.complete),
      target: targetOf(group.categoryID, children),
    }
  })
  groups.sort((a, b) =>
    Math.abs(num(b.change ?? '0')) - Math.abs(num(a.change ?? '0'))
    || num(b.amount) - num(a.amount)
    || a.name.localeCompare(b.name))
  return groups
}

// Reports category rows keep their server key ("category:<id>"), direction
// amounts and completeness flags. The adapter only reads the ID back from the
// key so both entries group by the same identity.
export type ReportCategoryRow = ReportGroup & { category_id: number | null }

const NO_PARENTS: CategoryCatalog = new Map()

export type ReportCategoryGroup = {
  key: string
  categoryID: number | null
  name: string
  color?: string
  catalog?: CategoryCatalogEntry
  direct: ReportCategoryRow | null
  children: ReportCategoryRow[]
  hasChildren: boolean
  income: string
  spending: string
  incomeComplete: boolean
  spendingComplete: boolean
}

// groupReportCategories folds a category-grouped Reports summary under its
// catalog parents. Callers keep the old flat path for merchant/account
// groupings, so this never transforms anything but category rows. Everything
// on the income side is below the one Income category, so a parent there says
// nothing: its rows stand on their own.
export function groupReportCategories(
  summary: Pick<ReportSummary, 'groups'>,
  catalog: CategoryCatalog,
  side: 'income' | 'spending',
): ReportCategoryGroup[] {
  const rows: ReportCategoryRow[] = []
  for (const group of summary.groups) {
    const id = categoryIDFromKey(group.key)
    if (id === undefined) continue
    rows.push({ ...group, category_id: id })
  }
  const groups = side === 'income' ? rows.flatMap((row) => groupCategoryRows(NO_PARENTS, [row])) : groupCategoryRows(catalog, rows)
  return groups.map((group): ReportCategoryGroup => {
    const members = [...(group.direct ? [group.direct] : []), ...group.children]
    return {
      ...group,
      income: members.reduce((sum, row) => addDecimal(sum, row.income), '0'),
      spending: members.reduce((sum, row) => addDecimal(sum, row.spending), '0'),
      incomeComplete: members.every((row) => row.income_complete),
      spendingComplete: members.every((row) => row.spending_complete),
    }
  })
}

// reportGroupTarget is the merged parent's whole-group drill target (the
// parent and its visible children). Single categories stay exact.
export function reportGroupTarget(group: Pick<ReportCategoryGroup, 'categoryID' | 'children'>): SpendTarget {
  return targetOf(group.categoryID, group.children)
}

// targetCategoryIDs lists the concrete category IDs behind a merged target,
// parent first, for the Reports detail's multi-category filter.
export function targetCategoryIDs(target: SpendTarget): number[] {
  if (target.categoryID == null) return []
  const ids = [target.categoryID, ...(target.subcategoryIDs ?? [])]
  return [...new Set(ids)].sort((a, b) => a - b)
}
