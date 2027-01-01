// Default MSW handlers — cover every endpoint a page or hook hits on mount
// so smoke tests render the "happy path" without per-test boilerplate.
// Tests that need a different shape (loading/error/partial) override with
// `server.use(...)` for just that one route (see useScopedInsights.test.ts).
import { http, HttpResponse } from 'msw'
import * as fx from './fixtures'
import {
  accountSettingsView,
  createBackendReport,
  currentBackendUser,
  deleteBackendReport,
  listBackendReports,
  patchAccountSettings,
  updateBackendReport,
} from './accountBackend'

const API = '/api/v1'
const list = <T,>(data: T[]) => HttpResponse.json({ data, total: data.length })
const item = <T,>(data: T) => HttpResponse.json({ data })

export const handlers = [
  // Auth / setup / scope
  http.get(`${API}/setup/status`, () => item({ bootstrapped: true, signup_mode: 'invite_only' })),
  http.get(`${API}/me`, () => item({ id: 1, user_id: 1, is_admin: true })),
  http.get(`${API}/me/scope`, () => item({ active: 'personal', available: ['personal'], household_id: null })),
  http.patch(`${API}/me/scope`, () => item({ active: 'personal', available: ['personal'], household_id: null })),
  http.get(`${API}/me/mcp-keys`, () => list([])),
  http.get(`${API}/me/settings`, () => item(accountSettingsView())),
  http.patch(`${API}/me/settings`, async ({ request }) => {
    const body = await request.json() as Record<string, unknown>
    try {
      return item(patchAccountSettings(currentBackendUser(), body))
    } catch (e) {
      return HttpResponse.json({ error: e instanceof Error ? e.message : 'invalid request', code: 'INVALID_REQUEST' }, { status: 400 })
    }
  }),
  http.get(`${API}/me/saved-reports`, () => {
    const rows = listBackendReports(currentBackendUser())
    return HttpResponse.json({ data: rows, total: rows.length })
  }),
  http.post(`${API}/me/saved-reports`, async ({ request }) => {
    const body = await request.json() as Record<string, unknown>
    try {
      const { status, row } = createBackendReport(currentBackendUser(), body)
      return HttpResponse.json({ data: row }, { status })
    } catch (e) {
      const err = e as Error & { status?: number; code?: string }
      return HttpResponse.json({ error: err.message, code: err.code ?? 'INVALID_REQUEST' }, { status: err.status ?? 400 })
    }
  }),
  http.patch(`${API}/me/saved-reports/:id`, async ({ request, params }) => {
    const body = await request.json() as Record<string, unknown>
    try {
      return item(updateBackendReport(currentBackendUser(), Number(params.id), body))
    } catch (e) {
      const err = e as Error & { status?: number; code?: string }
      return HttpResponse.json({ error: err.message, code: err.code ?? 'INVALID_REQUEST' }, { status: err.status ?? 400 })
    }
  }),
  http.delete(`${API}/me/saved-reports/:id`, ({ params }) => {
    try {
      deleteBackendReport(currentBackendUser(), Number(params.id))
      return new HttpResponse(null, { status: 204 })
    } catch (e) {
      const err = e as Error & { status?: number; code?: string }
      return HttpResponse.json({ error: err.message, code: err.code ?? 'INVALID_REQUEST' }, { status: err.status ?? 400 })
    }
  }),
  http.get(`${API}/server/settings`, () => item({ can_manage: true, auto_price_refresh: false, signup_mode: 'invite_only' })),
  http.get(`${API}/ai/settings`, () => item(fx.globalAISettings)),
  http.post(`${API}/ai/connections`, () => HttpResponse.json({ data: fx.globalAISettings.connections[0] }, { status: 201 })),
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
    category_slug: 'coffee', category_name: 'Coffee', confidence: 0.95, reason: 'Example Coffee is a coffee shop',
  })),
  http.get(`${API}/health`, () => item({ status: 'ok', version: 'test-sha' })),

  // Categories / accounts / assets
  http.get(`${API}/categories`, () => list(fx.categories)),
  http.get(`${API}/accounts`, ({ request }) => list(new URL(request.url).searchParams.get('is_active') === 'false' ? [] : fx.accounts)),
  http.get(`${API}/accounts/:id`, () => item(fx.account1)),
  http.get(`${API}/imports`, () => list([])),
  http.get(`${API}/accounts/:id/reconciliation`, () => item(fx.reconciliationReport)),
  http.patch(`${API}/transactions/:id/acknowledge`, () => item(fx.transaction1)),
  http.get(`${API}/assets`, () => list(fx.assets)),

  // Budgets / goals
  http.get(`${API}/budgets`, () => list(fx.budgets)),
  http.get(`${API}/budgets/spend`, () => list([fx.budgetSpend1])),
  http.get(`${API}/budgets/summary`, () => item(fx.budgetSummary1)),
  http.get(`${API}/savings-goals`, () => list(fx.goals)),
  http.get(`${API}/savings-goals/:id/contributions`, () => list([])),

  // Transactions / rules
  http.get(`${API}/transactions`, () => list(fx.transactions)),
  http.get(`${API}/transactions/tags`, () => list([{ name: 'vacation', count: 2 }, { name: 'Work trip', count: 1 }])),
  http.get(`${API}/organize/suggestions`, () => item([])),
  http.get(`${API}/categorization-rules`, () => list(fx.rules)),
  http.post(`${API}/categorization-rules/preview`, () =>
    HttpResponse.json({ data: { scanned: 0, matched: 0, would_change: 0, would_rename: 0, would_hide: 0, would_tag: 0, skipped_manual: 0, samples: [] } }),
  ),
  // No rules were ever re-applied, so nothing to undo (#565).
  http.get(`${API}/changes/runs`, () => HttpResponse.json({ data: [], total: 0 })),

  // Reports; the household's are the same routes with ?scope=household
  http.get(`${API}/reports/options`, ({ request }) => {
    const scope = new URL(request.url).searchParams.get('scope')
    return item(scope === 'household'
      ? { ...fx.reportOptions, accounts: undefined, merchants: undefined, tags: undefined }
      : fx.reportOptions)
  }),
  http.get(`${API}/reports/summary`, ({ request }) => {
    const query = new URL(request.url).searchParams
    return item({
      ...fx.reportSummary,
      from: query.get('from') ?? fx.reportSummary.from,
      to: query.get('to') ?? fx.reportSummary.to,
      every: query.get('interval') ?? fx.reportSummary.every,
      group_by: query.get('group_by') ?? fx.reportSummary.group_by,
    })
  }),
  http.get(`${API}/reports/transactions`, ({ request }) => {
    const query = new URL(request.url).searchParams
    return HttpResponse.json({
      from: query.get('from') ?? fx.reportSummary.from,
      to: query.get('to') ?? fx.reportSummary.to,
      direction: query.get('direction') ?? 'spending',
      group_by: query.get('group_by') ?? fx.reportSummary.group_by,
      currency: 'USD',
      data: [],
      total: 0,
      limit: Number(query.get('limit') ?? 50),
      offset: Number(query.get('offset') ?? 0),
      amount_total: '0',
    })
  }),
  http.get(`${API}/dashboard/accounts`, () => list(fx.accountBalances)),
  http.get(`${API}/dashboard/account-changes`, () => list(fx.accountChanges)),
  http.get(`${API}/dashboard/summary`, () => item(fx.dashboardSummary)),
  http.get(`${API}/dashboard/history`, () => item({ history_from: fx.dashboardSummary.history_from, flows_from: fx.dashboardSummary.flows_from })),
  http.get(`${API}/dashboard/spend-by-category`, () => list(fx.spendByCategory)),
  http.get(`${API}/dashboard/principal-paid`, () => item({ complete: false })),
  http.get(`${API}/dashboard/net-worth`, () => list(fx.netWorthTrend)),
  http.get(`${API}/dashboard/allocation`, () => list(fx.allocation)),
  http.get(`${API}/dashboard/top-merchants`, () => list(fx.topMerchants)),
  http.get(`${API}/dashboard/cash-flow`, () => list(fx.cashFlow)),
  http.get(`${API}/dashboard/recurring`, () => list(fx.recurring)),

  // Plaid (Settings — Linked Institutions)
  http.get(`${API}/plaid/items`, () => list(fx.plaidItems)),

  http.get(`${API}/household`, () => item(fx.householdDetail)),
  http.get(`${API}/household/account-shares`, () => list([])),
  http.get(`${API}/household/accounts/:id/transactions`, ({ request }) => {
    const query = new URL(request.url).searchParams
    return HttpResponse.json({
      data: [], total: 0, limit: Number(query.get('limit') ?? 50), offset: Number(query.get('offset') ?? 0),
    })
  }),
]
