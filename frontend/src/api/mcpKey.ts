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

export async function getMCPDebugKeyStatus() {
  const res = await apiClient.get<ApiItem<{ active: boolean }>>('/me/mcp-debug-key')
  return res.data.data.active
}

export async function issueMCPDebugKey() {
  const res = await apiClient.put<ApiItem<{ key: string }>>('/me/mcp-debug-key', {})
  return res.data.data.key
}

export async function revokeMCPDebugKey() {
  await apiClient.delete('/me/mcp-debug-key')
}

export async function getMCPUnifiedKeyStatus() {
  const res = await apiClient.get<ApiItem<{ active: boolean }>>('/me/mcp-unified-key')
  return res.data.data.active
}

export async function issueMCPUnifiedKey() {
  const res = await apiClient.put<ApiItem<{ key: string }>>('/me/mcp-unified-key', {})
  return res.data.data.key
}

export async function revokeMCPUnifiedKey() {
  await apiClient.delete('/me/mcp-unified-key')
}

export function mcpEndpoint() {
  return new URL(apiClient.getUri({ url: '/mcp' }), window.location.origin).href
}
