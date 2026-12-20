// Default MSW handlers — cover every endpoint a page or hook hits on mount
// so smoke tests render the "happy path" without per-test boilerplate.
// Tests that need a different shape (loading/error/partial) override with
// `server.use(...)` for just that one route (see useScopedInsights.test.ts).
import { http, HttpResponse } from 'msw'
import * as fx from './fixtures'

const API = '/api/v1'
const list = <T,>(data: T[]) => HttpResponse.json({ data, total: data.length })
const item = <T,>(data: T) => HttpResponse.json({ data })

export const handlers = [
  // Auth / setup / scope
  http.get(`${API}/setup/status`, () => item({ bootstrapped: true, signup_mode: 'invite_only' })),
  http.get(`${API}/me`, () => item({ id: 1, user_id: 1, is_admin: true })),
  http.get(`${API}/me/scope`, () => item({ active: 'personal', available: ['personal'], household_id: null })),
  http.patch(`${API}/me/scope`, () => item({ active: 'personal', available: ['personal'], household_id: null })),
  http.get(`${API}/me/mcp-key`, () => item({ scope: '' })),
  http.get(`${API}/me/mcp-debug-key`, () => item({ active: false })),
  http.get(`${API}/me/mcp-unified-key`, () => item({ active: false })),
  http.get(`${API}/me/settings`, () => item({ user_id: 1, auto_price_refresh: false })),
  http.patch(`${API}/me/settings`, () => item({ user_id: 1, auto_price_refresh: false })),
  http.get(`${API}/ai/settings`, () => item(fx.globalAISettings)),
  http.post(`${API}/ai/connections`, async ({ request }) => {
    const body = await request.json() as { adopt_existing?: boolean }
    if (body.adopt_existing) return item(fx.globalAISettings)
    return HttpResponse.json({ data: fx.globalAISettings.connections[0] }, { status: 201 })
  }),
  http.patch(`${API}/ai/connections/:id`, () => item(fx.globalAISettings.connections[0])),
  http.delete(`${API}/ai/connections/:id`, () => new HttpResponse(null, { status: 204 })),
  http.get(`${API}/ai/connections/:id/models`, () => item({
    models: ['gpt-5.6-sol', 'gpt-6-luna'],
    capabilities: {
      'gpt-5.6-sol': { effort: { status: 'supported', options: ['none', 'low', 'medium', 'high', 'xhigh', 'max'] } },
      'gpt-6-luna': { effort: { status: 'supported', options: ['none', 'low', 'medium', 'high', 'xhigh', 'max'] } },
    },
  })),
  http.put(`${API}/ai/use-cases/:key`, () => item(fx.globalAISettings)),
  http.post(`${API}/ai/use-cases/categorization/sample`, () => item({
    success: true, category_slug: 'coffee', category_name: 'Coffee', confidence: 0.95, reason: 'Example Coffee is a coffee shop',
  })),
  http.get(`${API}/health`, () => item({ status: 'ok', version: 'test-sha' })),

  // Categories / accounts / assets
  http.get(`${API}/categories`, () => list(fx.categories)),
  http.get(`${API}/accounts`, () => list(fx.accounts)),
  http.get(`${API}/accounts/:id`, () => item(fx.account1)),
  http.get(`${API}/accounts/:id/imports`, () => list([])),
  http.get(`${API}/accounts/:id/reconciliation`, () => item(fx.reconciliationReport)),
  http.patch(`${API}/transactions/:id/acknowledge`, () => item(fx.transaction1)),
  http.get(`${API}/assets`, () => list(fx.assets)),

  // Budgets / goals
  http.get(`${API}/budgets`, () => list(fx.budgets)),
  http.get(`${API}/budgets/:id/spend`, () => item(fx.budgetSpend1)),
  http.get(`${API}/budgets/summary`, () => item(fx.budgetSummary1)),
  http.get(`${API}/savings-goals`, () => list(fx.goals)),
  http.get(`${API}/savings-goals/:id/contributions`, () => list([])),
  http.get(`${API}/households/:id/shared-goals/:goalID/contributions`, () => list([])),

  // Transactions / rules
  http.get(`${API}/transactions`, () => list(fx.transactions)),
  http.get(`${API}/transactions/tags`, () => list([{ name: 'vacation', count: 2 }, { name: 'Work trip', count: 1 }])),
  http.get(`${API}/categorization-rules`, () => list(fx.rules)),
  http.post(`${API}/categorization-rules/preview`, () =>
    HttpResponse.json({ data: { scanned: 0, matched: 0, would_change: 0, would_rename: 0, would_hide: 0, would_mark_reviewed: 0, would_tag: 0, skipped_manual: 0, samples: [] } }),
  ),
  // No rules were ever re-applied, so nothing to undo (#565).
  http.get(`${API}/categorization-rules/apply-runs/latest`, () => HttpResponse.json({ data: null })),
  http.get(`${API}/categorization-verdicts`, () => list(fx.categorizationVerdicts)),

  // Transfer matching (#371) — happy path has no pending proposals.
  http.get(`${API}/transfers/candidates`, () => list([])),

  // Dashboard (personal Insights band)
  http.get(`${API}/dashboard/summary`, () => item(fx.dashboardSummary)),
  http.get(`${API}/dashboard/spend-by-category`, () => list(fx.spendByCategory)),
  http.get(`${API}/dashboard/net-worth`, () => list(fx.netWorthTrend)),
  http.get(`${API}/dashboard/allocation`, () => list(fx.allocation)),
  http.get(`${API}/dashboard/category-trend`, () => list(fx.categoryTrend)),
  http.get(`${API}/dashboard/top-merchants`, () => list(fx.topMerchants)),
  http.get(`${API}/dashboard/cash-flow`, () => list(fx.cashFlow)),
  http.get(`${API}/dashboard/recurring`, () => list(fx.recurring)),

  // Plaid (Settings — Linked Institutions)
  http.get(`${API}/plaid/items`, () => list(fx.plaidItems)),

  // Household aggregator + shared CRUD (household-scope smoke tests)
  http.get(`${API}/households/:id`, () => item(fx.householdDetail)),
  http.get(`${API}/households/:id/members`, () => item(fx.membersListing)),
  http.get(`${API}/households/:id/shared-budgets`, () => list([])),
  http.get(`${API}/households/:id/shared-goals`, () => list([])),
  http.get(`${API}/h/dashboard`, () => item(fx.householdDashboard)),
  http.get(`${API}/h/budgets/pace`, () => list([])),
  http.get(`${API}/h/budgets/summary`, () => item({ ...fx.budgetSummary1, budget_count: 0, budgeted: '0', available: '0', spent_in_budgets: '0', remaining: '0' })),
  http.get(`${API}/h/goals/progress`, () => list([])),
  http.get(`${API}/h/insights/allocation`, () => list(fx.householdAllocation)),
  http.get(`${API}/h/insights/net-worth`, () => list(fx.householdNetWorthTrend)),
  http.get(`${API}/h/insights/accounts`, () => list(fx.householdAccountSummaries)),
  http.get(`${API}/h/insights/category-trend`, () => list(fx.householdCategoryTrend)),
  http.get(`${API}/h/insights/top-merchants`, () => list(fx.householdTopMerchants)),
  http.get(`${API}/h/insights/cash-flow`, () => list(fx.householdCashFlow)),
  http.get(`${API}/h/insights/spend-by-category`, () => list(fx.householdSpendByCategory)),
]
