export type AIProtocol = 'openai' | 'claude' | 'ollama'
export type ReasoningEffort = 'none' | 'low' | 'medium' | 'high'
export type AIUseCaseKey = 'categorization' | 'statement_extraction' | 'personal_qa' | 'household_qa'

export type GlobalAIConnection = {
  id: number
  name: string
  protocol: AIProtocol
  host: string
  key_set: boolean
  revision: number
  used_by?: AIUseCaseKey[]
}

export type GlobalAIUseCase = {
  key: AIUseCaseKey
  enabled: boolean
  connection_id?: number
  connection_name?: string
  protocol?: AIProtocol
  host?: string
  model: string
  effort: ReasoningEffort | null
  efforts?: ReasoningEffort[]
  revision: number
  active_since?: string
}

export type LegacyAdoptionPreview = {
  preview_version: string
  connection_name: string
  protocol: AIProtocol
  host: string
  model?: string
  use_cases: GlobalAIUseCase[]
  bill_payer: boolean
  auto_categorize: boolean
}

export type GlobalAISettings = {
  can_manage: boolean
  version: string
  connections?: GlobalAIConnection[]
  use_cases: GlobalAIUseCase[]
  adoption?: LegacyAdoptionPreview
}

export type AIClassificationSamplePreview = {
  success: boolean
  category_slug: string
  category_name: string
  confidence: number
  reason?: string
}
