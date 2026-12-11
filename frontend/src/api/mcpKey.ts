import { apiClient, type ApiItem } from './client'
import type { Scope } from '../types/scope'

export async function getMCPKeyScope(): Promise<Scope | ''> {
  const res = await apiClient.get<ApiItem<{scope: Scope | ''}>>('/me/mcp-key')
  return res.data.data.scope
}

export async function issueMCPKey(scope: Scope) {
  const res = await apiClient.put<ApiItem<{scope: Scope; key: string}>>('/me/mcp-key', { scope })
  return res.data.data
}

export async function revokeMCPKey() {
  await apiClient.delete('/me/mcp-key')
}

export function mcpEndpoint() {
  return new URL(apiClient.getUri({ url: '/mcp' }), window.location.origin).href
}
