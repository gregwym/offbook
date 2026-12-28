import { apiClient, unwrap, type ApiItem, type ApiList } from './client'

export type MCPKey = {
  id: number
  name: string
  // Empty for a key from before keys had names: it was never recorded.
  created_at: string | null
  last_used_at: string | null
}

export async function listMCPKeys() {
  const res = await apiClient.get<ApiList<MCPKey>>('/me/mcp-keys')
  return res.data.data
}

// createMCPKey returns the key's secret, which cannot be read again.
export function createMCPKey(name: string) {
  return unwrap(apiClient.post<ApiItem<MCPKey & { key: string }>>('/me/mcp-keys', { name }))
}

export async function revokeMCPKey(id: number) {
  await apiClient.delete(`/me/mcp-keys/${id}`)
}

export function mcpEndpoint() {
  return new URL(apiClient.getUri({ url: '/mcp' }), window.location.origin).href
}
