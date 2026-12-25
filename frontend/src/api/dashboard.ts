import { apiClient, unwrap, type ApiItem } from './client'
import { inScope } from './scope'
import type {
  AccountBalance,
  AssetClassAllocation,
  CashFlowMonth,
  CategoryTrendItem,
  DashboardPeriod,
  DashboardSummary,
  MerchantSpendItem,
  NetWorthPoint,
  RecurringItem,
  SpendByCategoryItem,
  TrendInterval,
} from '../types/dashboard'
import type { Scope } from '../types/scope'

// window is a [from, to) pair of YYYY-MM-DD dates; omitted = current month.
export type DateWindow = { from: string; to: string }

// month (YYYY-MM) is the last month of a series (#609, #611); omitted = now.

export const getDashboardSummary = (scope: Scope, period: DashboardPeriod) =>
  unwrap(apiClient.get<ApiItem<DashboardSummary>>('/dashboard/summary', inScope(scope, { period })))

export const getAccountBalances = (scope: Scope) => unwrap(apiClient.get<ApiItem<AccountBalance[]>>('/dashboard/accounts', inScope(scope)))

export const getSpendByCategory = (scope: Scope, window?: DateWindow) =>
  unwrap(apiClient.get<ApiItem<SpendByCategoryItem[]>>('/dashboard/spend-by-category', inScope(scope, window)))

export const getCashFlow = (scope: Scope, months: number, month?: string) =>
  unwrap(apiClient.get<ApiItem<CashFlowMonth[]>>('/dashboard/cash-flow', inScope(scope, { months, month })))

export const getNetWorth = (scope: Scope, months: number, interval: TrendInterval) =>
  unwrap(apiClient.get<ApiItem<NetWorthPoint[]>>('/dashboard/net-worth', inScope(scope, { months, interval })))

export const getAllocation = (scope: Scope) => unwrap(apiClient.get<ApiItem<AssetClassAllocation[]>>('/dashboard/allocation', inScope(scope)))

export const getCategoryTrend = (scope: Scope, months: number, month?: string) =>
  unwrap(apiClient.get<ApiItem<CategoryTrendItem[]>>('/dashboard/category-trend', inScope(scope, { months, month })))

export const getTopMerchants = (scope: Scope, limit: number, window?: DateWindow) =>
  unwrap(apiClient.get<ApiItem<MerchantSpendItem[]>>('/dashboard/top-merchants', inScope(scope, { limit, ...window })))

export const getRecurring = (scope: Scope) => unwrap(apiClient.get<ApiItem<RecurringItem[]>>('/dashboard/recurring', inScope(scope)))
