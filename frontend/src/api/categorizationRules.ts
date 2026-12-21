import { apiClient, type ApiItem, type ApiList } from './client'
import type {
  AnalysisJob,
  ApplyResult,
  ApplyScope,
  PatternCategory,
  CategorizationRule,
  CreateRuleInput,
  DraftPreview,
  RuleApplyRun,
  UpdateRuleInput,
} from '../types/categorizationRule'

export async function listRules(): Promise<CategorizationRule[]> {
  const res = await apiClient.get<ApiList<CategorizationRule>>('/categorization-rules')
  return res.data.data
}

export async function createRule(input: CreateRuleInput): Promise<CategorizationRule> {
  const res = await apiClient.post<ApiItem<CategorizationRule>>('/categorization-rules', input)
  return res.data.data
}

export async function updateRule(id: number, input: UpdateRuleInput): Promise<CategorizationRule> {
  const res = await apiClient.patch<ApiItem<CategorizationRule>>(`/categorization-rules/${id}`, input)
  return res.data.data
}

export async function deleteRule(id: number): Promise<void> {
  await apiClient.delete(`/categorization-rules/${id}`)
}

// Sets the run order of all the user's rules (first id runs first) and
// returns them in that order (#540).
export async function reorderRules(ruleIds: number[]): Promise<CategorizationRule[]> {
  const res = await apiClient.post<ApiList<CategorizationRule>>('/categorization-rules/reorder', { rule_ids: ruleIds })
  return res.data.data
}

// Empty body defaults to scope='all' on the backend.
// dryRun reports what would change without writing.
export async function applyRules(scope?: ApplyScope, dryRun?: boolean, patterns?: {
  analyze?: boolean
  analysis_key?: string
  selected?: string[]
  choices?: Record<string, number>
  creates?: Record<string, PatternCategory>
  classification_prompt?: string
  reanalyze?: boolean
  since?: string
  deferred?: string[]
  excluded?: number[]
}): Promise<ApplyResult> {
  const body = { ...patterns, ...(scope ? { scope } : {}), ...(dryRun ? { dry_run: true } : {}) }
  const res = await apiClient.post<ApiItem<ApplyResult>>('/categorization-rules/apply', body)
  return res.data.data
}

// The latest committed apply run, or null when rules were never applied
// (#565).
export async function getLatestApplyRun(): Promise<RuleApplyRun | null> {
  const res = await apiClient.get<ApiItem<RuleApplyRun | null>>('/categorization-rules/apply-runs/latest')
  return res.data.data
}

// Reverts the latest apply run; rows changed since it are kept (#565).
export async function undoApplyRun(id: number): Promise<RuleApplyRun> {
  const res = await apiClient.post<ApiItem<RuleApplyRun>>(`/categorization-rules/apply-runs/${id}/undo`)
  return res.data.data
}

// Impact of an unsaved rule (ruleId set when editing); writes nothing.
export async function previewDraftRule(
  input: CreateRuleInput,
  ruleId?: number,
  signal?: AbortSignal,
): Promise<DraftPreview> {
  const res = await apiClient.post<ApiItem<DraftPreview>>(
    '/categorization-rules/preview',
    { ...input, ...(ruleId ? { rule_id: ruleId } : {}) },
    { signal },
  )
  return res.data.data
}

export type StartAnalysisInput = {
  reanalyze?: boolean
  since?: string
  analysis_key?: string
  classification_prompt?: string
}

// Starts (or returns the active) persisted manual analysis job. The server
// performs the paid batches in the background.
export async function startAnalysis(input: StartAnalysisInput): Promise<AnalysisJob> {
  const res = await apiClient.post<ApiItem<AnalysisJob>>('/categorization-rules/analysis', { action: 'start', ...input })
  return res.data.data
}

export async function getAnalysisJob(): Promise<AnalysisJob | null> {
  const res = await apiClient.get<ApiItem<AnalysisJob | null>>('/categorization-rules/analysis')
  return res.data.data
}

export async function analysisAction(action: 'pause' | 'resume' | 'retry' | 'discard', jobId?: number): Promise<AnalysisJob> {
  const body = action === 'discard' ? { action, job_id: jobId } : { action }
  const res = await apiClient.post<ApiItem<AnalysisJob>>('/categorization-rules/analysis', body)
  return res.data.data
}
