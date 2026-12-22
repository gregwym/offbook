import { apiClient, type ApiItem } from './client'
import type {
  AIClassificationSample,
  AIConnectionModelCatalog,
  AIProtocol,
  AIUseCaseKey,
  GlobalAIConnection,
  GlobalAISettings,
} from '../types/aiSettings'

function errorBody(err: unknown): { code?: string; error?: string } {
  return (err as { response?: { data?: { code?: string; error?: string } } })?.response?.data ?? {}
}

export class AISettingsError extends Error {
  code: string
  constructor(message: string, code: string) {
    super(message)
    this.name = 'AISettingsError'
    this.code = code
  }
}

function wrap(err: unknown): never {
  const body = errorBody(err)
  if (typeof body.code === 'string') throw new AISettingsError(body.error ?? 'Could not save AI settings.', body.code)
  throw err
}

export async function getGlobalAISettings(): Promise<GlobalAISettings> {
  const res = await apiClient.get<ApiItem<GlobalAISettings>>('/ai/settings')
  return res.data.data
}

export async function createAIConnection(input: {
  name: string
  protocol: AIProtocol
  endpoint: string
  api_key: string
}): Promise<GlobalAIConnection> {
  try {
    const res = await apiClient.post<ApiItem<GlobalAIConnection>>('/ai/connections', input)
    return res.data.data
  } catch (err) {
    return wrap(err)
  }
}

export async function updateAIConnection(
  id: number,
  input: {
    name?: string
    api_key?: string
  },
): Promise<GlobalAIConnection> {
  try {
    const res = await apiClient.patch<ApiItem<GlobalAIConnection>>(`/ai/connections/${id}`, input)
    return res.data.data
  } catch (err) {
    return wrap(err)
  }
}

export async function deleteAIConnection(id: number): Promise<void> {
  try {
    await apiClient.delete(`/ai/connections/${id}`)
  } catch (err) {
    wrap(err)
  }
}

export async function listAIConnectionModels(id: number): Promise<AIConnectionModelCatalog> {
  try {
    const res = await apiClient.get<ApiItem<AIConnectionModelCatalog>>(`/ai/connections/${id}/models`)
    const data = res.data.data
    return {
      models: Array.isArray(data?.models) ? data.models : [],
      capabilities: data?.capabilities ?? {},
    }
  } catch (err) {
    return wrap(err)
  }
}

export async function saveAIUseCase(
  key: AIUseCaseKey,
  input: {
    connection_id: number | null
    model: string
    effort: string | null
  },
): Promise<GlobalAISettings> {
  try {
    const res = await apiClient.put<ApiItem<GlobalAISettings>>(`/ai/use-cases/${key}`, input)
    return res.data.data
  } catch (err) {
    return wrap(err)
  }
}

export async function testCategorizationSample(): Promise<AIClassificationSample> {
  try {
    const res = await apiClient.post<ApiItem<AIClassificationSample>>('/ai/use-cases/categorization/sample')
    return res.data.data
  } catch (err) {
    return wrap(err)
  }
}
