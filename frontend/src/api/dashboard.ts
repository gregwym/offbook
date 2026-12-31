import { apiClient, unwrap, type ApiItem } from './client'
import { inScope } from './scope'
import type {
  AccountBalance,
  AccountChange,
  AssetClassAllocation,
  CashFlowStep,
  DashboardPeriod,
  DashboardSummary,
  MerchantSpendItem,
  NetWorthPoint,
  PrincipalPaidSummary,
  RecurringItem,
  SpendByCategoryItem,
} from '../types/dashboard'
import type { DateSpan, Interval } from '../lib/period'
import type { Scope } from '../types/scope'

// Over time: the days [from, to) in steps of `interval`.
type OverTime = DateSpan & { interval: Interval }

const overTime = ({ from, to, interval }: OverTime) => ({ from, to, interval })
const days = ({ from, to }: DateSpan) => ({ from, to })

export const getDashboardSummary = (scope: Scope, period: DashboardPeriod) =>
  unwrap(apiClient.get<ApiItem<DashboardSummary>>('/dashboard/summary', inScope(scope, { period })))

export type HistoryBounds = { history_from: string | null; flows_from: string | null }

// The first ledger day and first day with income or spending. The summary
// carries the same values; this light read lets Insights place its cards first.
export const getHistoryBounds = (scope: Scope) =>
  unwrap(apiClient.get<ApiItem<HistoryBounds>>('/dashboard/history', inScope(scope)))

export const getAccountBalances = (scope: Scope) => unwrap(apiClient.get<ApiItem<AccountBalance[]>>('/dashboard/accounts', inScope(scope)))

// How far each account's balance moved since the day before `from` ended.
export const getAccountChanges = (scope: Scope, from: string) =>
  unwrap(apiClient.get<ApiItem<AccountChange[]>>('/dashboard/account-changes', inScope(scope, { from })))

export const getSpendByCategory = (scope: Scope, span: DateSpan) =>
  unwrap(apiClient.get<ApiItem<SpendByCategoryItem[]>>('/dashboard/spend-by-category', inScope(scope, days(span))))

export const getPrincipalPaid = (scope: Scope, span: DateSpan) =>
  unwrap(apiClient.get<ApiItem<PrincipalPaidSummary>>('/dashboard/principal-paid', inScope(scope, days(span))))

export const getCashFlow = (scope: Scope, span: OverTime) =>
  unwrap(apiClient.get<ApiItem<CashFlowStep[]>>('/dashboard/cash-flow', inScope(scope, overTime(span))))

// The first point is the closing value of the day before the span.
export const getNetWorth = (scope: Scope, span: OverTime) =>
  unwrap(apiClient.get<ApiItem<NetWorthPoint[]>>('/dashboard/net-worth', inScope(scope, overTime(span))))

export const getAllocation = (scope: Scope) => unwrap(apiClient.get<ApiItem<AssetClassAllocation[]>>('/dashboard/allocation', inScope(scope)))

export const getTopMerchants = (scope: Scope, limit: number, span: DateSpan) =>
  unwrap(apiClient.get<ApiItem<MerchantSpendItem[]>>('/dashboard/top-merchants', inScope(scope, { limit, ...days(span) })))

export const getRecurring = (scope: Scope) => unwrap(apiClient.get<ApiItem<RecurringItem[]>>('/dashboard/recurring', inScope(scope)))
