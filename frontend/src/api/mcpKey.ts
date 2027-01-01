import { apiClient, unwrap, type ApiItem, type ApiList } from './client'

export type MCPKey = {
  id: number
  name: string
  // Empty or null means full access; [DEBUG_SCOPE] reaches every user's data.
  scopes: string[] | null
  // Empty for a key from before keys had names: it was never recorded.
  created_at: string | null
  last_used_at: string | null
}

export type MCPBook = 'personal' | 'household'

export const DEBUG_SCOPE = 'debug'

export type MCPCategory = {
  key: string
  label: string
  hint: string
  household: boolean
}

// The categories a limited key can be granted, in display order.
export const MCP_CATEGORIES: MCPCategory[] = [
  { key: 'totals', label: 'Totals', hint: 'Net worth, cash flow and allocation.', household: true },
  { key: 'accounts', label: 'Accounts', hint: 'Accounts, balances and loans.', household: true },
  { key: 'spending', label: 'Spending', hint: 'Spending by category, trend and merchants.', household: true },
  { key: 'transactions', label: 'Transactions', hint: 'Entries, tags, rules and suggestions.', household: false },
  { key: 'investments', label: 'Investments', hint: 'Holdings, prices and investment reports.', household: true },
  { key: 'budgets', label: 'Budgets', hint: 'Budgets and savings goals.', household: true },
  { key: 'source_records', label: 'Source records', hint: 'Bank originals, imports, receipts and history.', household: false },
]

export const scopeKey = (book: MCPBook, category: string) => `${book}:${category}`

export function orderedScopes(scopes: Iterable<string>): string[] {
  const chosen = new Set(scopes)
  const out: string[] = []
  for (const book of ['personal', 'household'] as const) {
    for (const category of MCP_CATEGORIES) {
      const key = scopeKey(book, category.key)
      if (chosen.has(key)) out.push(key)
    }
  }
  return out
}

export function scopeSummary(scopes: string[] | null | undefined): string {
  if (!scopes || scopes.length === 0) return 'Full access'
  if (scopes.includes(DEBUG_SCOPE)) return 'Debug'
  const parts: string[] = []
  for (const [book, label] of [['personal', 'Mine'], ['household', 'Household']] as const) {
    const names = MCP_CATEGORIES.filter((c) => scopes.includes(scopeKey(book, c.key))).map((c) => c.label)
    if (names.length > 0) parts.push(`${label}: ${names.join(', ')}`)
  }
  return parts.length > 0 ? parts.join(' · ') : 'Full access'
}

export type MCPKeyAccess = { full_access: true } | { full_access: false; scopes: string[] }

export async function listMCPKeys() {
  const res = await apiClient.get<ApiList<MCPKey>>('/me/mcp-keys')
  return res.data.data
}

// createMCPKey returns the key's secret, which cannot be read again.
export function createMCPKey(name: string, access: MCPKeyAccess) {
  return unwrap(apiClient.post<ApiItem<MCPKey & { key: string }>>('/me/mcp-keys', { name, ...access }))
}

export function updateMCPKey(id: number, access: MCPKeyAccess) {
  return unwrap(apiClient.patch<ApiItem<MCPKey>>(`/me/mcp-keys/${id}`, access))
}

export async function revokeMCPKey(id: number) {
  await apiClient.delete(`/me/mcp-keys/${id}`)
}

export function mcpEndpoint() {
  return new URL(apiClient.getUri({ url: '/mcp' }), window.location.origin).href
}
