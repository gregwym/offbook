import { apiClient, type ApiItem } from './client'

export async function getMCPKeyStatus() {
  const res = await apiClient.get<ApiItem<{ active: boolean }>>('/me/mcp-key')
  return res.data.data.active
}

export async function issueMCPKey() {
  const res = await apiClient.put<ApiItem<{ key: string }>>('/me/mcp-key', {})
  return res.data.data.key
}

export async function revokeMCPKey() {
  await apiClient.delete('/me/mcp-key')
}

export function mcpEndpoint() {
  return new URL(apiClient.getUri({ url: '/mcp' }), window.location.origin).href
}
