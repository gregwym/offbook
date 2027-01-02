// Shared MSW fixture data — realistic-shaped responses for every endpoint
// the pages/hooks under test call. Kept in one place so a page test and the
// hook test agree on what "the API returned something sane" looks like.
import type { Account } from '../types/account'
import type { Asset } from '../types/asset'
import type { Budget, BudgetMonthSummary, BudgetSpend } from '../types/budget'
import type { Category } from '../types/category'
import type { CategorizationRule } from '../types/categorizationRule'
import type {
  AccountBalance,
  AccountChange,
  AssetClassAllocation,
  CashFlowStep,
  DashboardSummary,
  MerchantSpendItem,
  NetWorthPoint,
  RecurringItem,
  SpendByCategoryItem,
} from '../types/dashboard'
import type { HouseholdDetail } from '../types/household'
import type { PlaidItem } from '../types/plaid'
import type { ReconciliationReport } from '../types/reconciliation'
import type { ReportOptions, ReportSummary } from '../types/reports'
import type { SavingsGoal } from '../types/savingsGoal'
import type { Transaction } from '../types/transaction'

const now = '2026-07-01T00:00:00Z'

export const categoryGroceries: Category = {
  id: 1,
  parent_id: null,
  name: 'Groceries',
  slug: 'groceries',
  icon: null,
  color: null,
  is_system: true,
  created_at: now,
  updated_at: now,
}

const categoryIncome: Category = {
  id: 2,
  parent_id: null,
  name: 'Income',
  slug: 'income',
  icon: null,
  color: null,
  is_system: true,
  created_at: now,
  updated_at: now,
}

export const categories: Category[] = [categoryGroceries, categoryIncome]

export const account1: Account = {
  id: 1,
  user_id: 1,
  name: 'Checking',
  institution_slug: 'manual',
  account_type: 'checking',
  currency: 'USD',
  primary_quote_asset_id: 1,
  balance: '1234.560000000000000000',
  balance_complete: true,
  unpriced_assets: [],
  last_four: '1234',
  plaid_account_id: null,
  plaid_item_id: null,
  is_active: true,
  created_at: now,
  updated_at: now,
  last_sync_status: null,
  last_synced_at: null,
  last_sync_error: null,
  last_observed_at: null,
  last_observed_source: null,
  last_observed_balance: null,
  needs_attention: false,
}

export const accounts: Account[] = [account1]

export const budget1: Budget = {
  id: 1,
  user_id: 1,
  household_id: null,
  category_id: 1,
  period: 'monthly',
  amount: '500.000000000000000000',
  rollover: false,
  rollover_start: '0.000000000000000000',
  is_active: true,
  created_at: now,
  updated_at: now,
}

export const budgets: Budget[] = [budget1]

export const budgetSummary1: BudgetMonthSummary = {
  currency: 'USD',
  spending_complete: true,
  month: '2026-07',
  period_start: '2026-07-01T00:00:00Z',
  period_end: '2026-08-01T00:00:00Z',
  budget_count: 1,
  budgeted: '500',
  carryover: '0',
  available: '500',
  spent_in_budgets: '120',
  remaining: '380',
  not_in_budget: '83.5',
  total_spending: '203.5',
  unbudgeted: [
    { category_id: 2, spent: '80' },
    { category_id: null, spent: '3.5' },
  ],
}

export const budgetSpend1: BudgetSpend = {
  currency: 'USD',
  spending_complete: true,
  budget_id: 1,
  is_active: true,
  category_id: 1,
  category_ids: [1],
  period: 'monthly',
  period_start: '2026-07-01',
  period_end: '2026-07-31',
  limit: '500.000000000000000000',
  carryover: '0',
  available: '500.000000000000000000',
  spent: '120.000000000000000000',
  remaining: '380.000000000000000000',
  pct: 0.24,
}

export const goal1: SavingsGoal = {
  id: 1,
  user_id: 1,
  household_id: null,
  name: 'Emergency fund',
  target_amount: '1000.000000000000000000',
  current_amount: '200.000000000000000000',
  target_date: null,
  account_id: null,
  created_at: now,
  updated_at: now,
  progress_pct: 0.2,
  remaining: '800.000000000000000000',
}

export const goals: SavingsGoal[] = [goal1]

export const transaction1: Transaction = {
  id: 1,
  user_id: 1,
  account_id: 1,
  asset_id: 1,
  category_id: 1,
  kind: 'flow',
  amount: '-50.000000000000000000',
  description: 'WHOLEFDS MKT',
  description_clean: 'Whole Foods',
  merchant_name: 'Whole Foods',
  transaction_date: '2026-07-01',
  posted_date: '2026-07-01',
  source: 'manual',
  categorization_method: 'manual',
  transfer_pair_id: null,
  notes: null,
  created_at: now,
  updated_at: now,
}

export const transactions: Transaction[] = [transaction1]

export const rule1: CategorizationRule = {
  id: 1,
  user_id: 1,
  pattern: 'WHOLEFDS',
  category_id: 1,
  match_type: 'contains',
  priority: 0,
  is_active: true,
  created_at: now,
  updated_at: now,
}

export const rules: CategorizationRule[] = [rule1]

export const assetUSD: Asset = {
  id: 1,
  symbol: 'USD',
  kind: 'fiat',
  display_name: 'US Dollar',
  quote_currency_asset_id: null,
  precision: 2,
  created_at: now,
  updated_at: now,
}

export const assets: Asset[] = [assetUSD]

export const dashboardSummary: DashboardSummary = {
  flow_complete: true,
  period: { key: 'current_month', from: '2026-07-01', to: '2026-07-31' },
  net_worth: '10000.000000000000000000',
  net_worth_complete: true,
  net_worth_currency: 'USD',
  income: '5000.000000000000000000',
  spending: '3000.000000000000000000',
  account_count: 1,
  transaction_count: 1,
  history_from: '2024-01-15',
  flows_from: '2024-01-15',
  // Signed ledger sums, as the real endpoint returns (outflows negative).
  by_category: [{ complete: true, category_id: 1, name: 'Groceries', amount: '-120.000000000000000000' }],
}

// /dashboard/spend-by-category: positive spend, negative = net refund.
export const spendByCategory: SpendByCategoryItem[] = [
  { complete: true, category_id: 1, name: 'Groceries', amount: '120.000000000000000000' },
]

export const netWorthTrend: NetWorthPoint[] = [
  { date: '2026-06-30', total: '9000.000000000000000000', complete: true },
]

export const allocation: AssetClassAllocation[] = [
  { kind: 'fiat', value: '10000.000000000000000000', complete: true },
]

export const topMerchants: MerchantSpendItem[] = [
  { merchant: 'Whole Foods', amount: '120.000000000000000000', count: 3, complete: true },
]

export const cashFlow: CashFlowStep[] = [
  {
    complete: true,
    from: '2026-07-01',
    to: '2026-08-01',
    inflow: '5000.000000000000000000',
    outflow: '3000.000000000000000000',
    net: '2000.000000000000000000',
  },
]

export const recurring: RecurringItem[] = [
  {
    merchant: 'Netflix',
    currency: 'USD',
    cadence: 'monthly',
    occurrences: 5,
    last_amount: '15.990000000000000000',
    last_date: '2026-07-05',
    next_expected_date: '2026-08-04',
    monthly_equivalent: '15.990000000000000000',
    reported_amount: '15.990000000000000000',
    reported_monthly: '15.990000000000000000',
    status: 'active',
  },
]

export const globalAISettings = {
  can_manage: true,
  version: 'v1',
  connections: [
    { id: 1, name: 'OpenAI primary', protocol: 'openai' as const, host: 'api.openai.com', key_set: true, used_by: ['statement_extraction' as const] },
  ],
  use_cases: [
    { key: 'categorization' as const, enabled: false, model: '', effort: null },
    { key: 'statement_extraction' as const, enabled: true, connection_id: 1, connection_name: 'OpenAI primary', protocol: 'openai' as const, host: 'api.openai.com', model: 'gpt-6-luna', effort: null },
  ],
}


export const plaidItems: PlaidItem[] = []

// ── Household scope ──

export const householdDetail: HouseholdDetail = {
  household: { id: 10, name: 'The Test House', created_at: now, updated_at: now },
  members: [{ id: 1, household_id: 10, user_id: 1, role: 'owner', joined_at: now }],
  role: 'owner',
}

// /dashboard/accounts: whose accounts feed the household's totals.
export const accountChanges: AccountChange[] = [{ account_id: 1, change: '120.50' }]

export const accountBalances: AccountBalance[] = [
  {
    account_id: 1,
    name: 'Checking',
    account_type: 'checking',
    currency: 'USD',
    primary_quote_asset_id: 1,
    balance: '1234.560000000000000000',
    complete: true,
    balance_checked_on: '2026-07-01',
    owner_user_id: 1,
    visibility: 'full_read',
  },
]

// /reports/options and /reports/summary: synthetic December report.
export const reportOptions: ReportOptions = {
  currency: 'USD',
  history_from: '2024-01-15',
  flows_from: '2024-01-15',
  accounts: [{ id: 1, name: 'Checking' }, { id: 2, name: 'Savings' }],
  categories: [
    { id: 1, key: 'category:1', name: 'Groceries', color: '#6c9cf3' },
    { id: 2, key: 'category:2', name: 'Dining', color: '#ffac5b' },
    { id: 3, key: 'category:3', name: 'Salary', color: '#20b59b' },
    { key: 'category:none', name: 'Uncategorized' },
  ],
  merchants: ['Green Market', 'Nori House'],
  tags: ['trip', 'weekend'],
}

export const reportSummary: ReportSummary = {
  from: '2026-12-01',
  to: '2026-12-28',
  every: 'day',
  group_by: 'category',
  currency: 'USD',
  income: '5000',
  spending: '3000',
  net: '2000',
  income_complete: true,
  spending_complete: true,
  complete: true,
  history_from: '2024-01-15',
  flows_from: '2024-01-15',
  count: 4,
  groups: [
    { key: 'category:1', id: 1, name: 'Groceries', color: '#6c9cf3', income: '0', spending: '2000', income_complete: true, spending_complete: true, count: 2 },
    { key: 'category:2', id: 2, name: 'Dining', color: '#ffac5b', income: '0', spending: '1000', income_complete: true, spending_complete: true, count: 1 },
    { key: 'category:3', id: 3, name: 'Salary', color: '#20b59b', income: '5000', spending: '0', income_complete: true, spending_complete: true, count: 1 },
  ],
  trend: [
    { from: '2026-12-01', to: '2026-12-28', income: '5000', spending: '3000', net: '2000', income_complete: true, spending_complete: true, parts: [] },
  ],
  missing: [],
}

export const reconciliationReport: ReconciliationReport = {
  account_id: 1,
  checkpoints: [
    {
      observation_id: 1,
      asset_id: 1,
      as_of: now,
      source: 'plaid',
      observed_quantity: '1000.000000000000000000',
      prior_fold: '0',
      delta: '1000.000000000000000000',
      transaction_id: 1,
      kind: 'opening_balance',
      acknowledged: true,
      acknowledged_at: null,
      acknowledged_note: null,
      needs_attention: false,
    },
  ],
  needs_attention: false,
}
