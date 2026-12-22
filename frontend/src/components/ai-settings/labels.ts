import { AISettingsError } from '../../api/aiSettings'
import type { AIProtocol, AIUseCaseKey, GlobalAIConnection } from '../../types/aiSettings'

export const PROTOCOLS: AIProtocol[] = ['openai', 'claude', 'ollama']
export const USE_CASES: AIUseCaseKey[] = ['categorization', 'statement_extraction', 'personal_qa', 'household_qa']

export const USE_CASE_LABELS: Record<AIUseCaseKey, string> = {
  categorization: 'Categorization',
  statement_extraction: 'Statement extraction',
  personal_qa: 'Personal Q&A',
  household_qa: 'Household Q&A',
}

// What each use case sends. The same sentence is shown to the administrator
// who sets it up and to everyone else.
export const USE_CASE_DATA: Record<AIUseCaseKey, string> = {
  categorization: 'Sends account type, institution and currency, merchant names, transaction descriptions, bank categories, direction, category names and your earlier corrections. IDs, contacts, credentials and other users’ data are left out.',
  statement_extraction: 'Only after you click Send & preview: sends the statement content shown in the import dialog.',
  personal_qa: 'Sends your messages and the financial context needed to answer them.',
  household_qa: 'Sends your messages and the financial context shared with the household.',
}

export const PROTOCOL_LABELS: Record<AIProtocol, string> = {
  openai: 'OpenAI compatible',
  claude: 'Claude (Anthropic)',
  ollama: 'Ollama',
}

export const PROTOCOL_ENDPOINTS: Record<AIProtocol, string> = {
  openai: 'https://api.openai.com/v1',
  claude: 'https://api.anthropic.com/v1/messages',
  ollama: 'http://localhost:11434',
}

// Offered when a connection does not report which levels a model accepts.
export const PROTOCOL_EFFORTS: Record<AIProtocol, string[]> = {
  openai: ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'],
  claude: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
  ollama: ['bool:false', 'bool:true', 'low', 'medium', 'high'],
}

const EFFORT_LABELS: Record<string, string> = {
  none: 'None (explicitly off)',
  minimal: 'Minimal',
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Max',
  'bool:false': 'Thinking off',
  'bool:true': 'Thinking on',
}

export function effortLabel(effort: string | null | undefined): string {
  return effort ? (EFFORT_LABELS[effort] ?? effort) : 'Model default'
}

export function labelsOf(keys: AIUseCaseKey[] | undefined): string {
  return (keys ?? []).map((key) => USE_CASE_LABELS[key]).join(', ')
}

// Connections can share a name, so repeated ones also show their ID.
export function connectionLabel(conn: GlobalAIConnection, all: GlobalAIConnection[]): string {
  const name = (c: GlobalAIConnection) => c.name.trim().toLowerCase()
  return all.some((c) => c.id !== conn.id && name(c) === name(conn)) ? `${conn.name} #${conn.id}` : conn.name
}

export function errorMessage(err: unknown): string {
  if (err instanceof AISettingsError) return err.message
  return (err as { message?: string })?.message ?? 'Could not load AI settings.'
}

export const inputClass = 'block w-full rounded-md border border-gray-300 px-3 py-2 text-sm focus:border-indigo-500 focus:outline-none'
export const primaryClass = 'rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50'
export const secondaryClass = 'rounded-md border border-gray-300 bg-surface px-3 py-1.5 text-sm text-gray-700 disabled:opacity-50'
