import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { Bot, Check, Pencil, Plus, Trash2, X } from 'lucide-react'
import { ModelPicker } from './ModelPicker'
import {
  AISettingsError,
  adoptExistingAIConnection,
  createAIConnection,
  deleteAIConnection,
  getGlobalAISettings,
  listAIConnectionModels,
  saveAIUseCase,
  testCategorizationSample,
  updateAIConnection,
} from '../api/aiSettings'
import type {
  AIClassificationSamplePreview,
  AIConnectionModelCatalog,
  AIProtocol,
  AIUseCaseKey,
  EffortCapability,
  GlobalAIConnection,
  GlobalAISettings,
  GlobalAIUseCase,
} from '../types/aiSettings'

const USE_CASE_ORDER: AIUseCaseKey[] = ['categorization', 'statement_extraction', 'personal_qa', 'household_qa']
const USE_CASE_LABELS: Record<AIUseCaseKey, string> = {
  categorization: 'Categorization',
  statement_extraction: 'Statement extraction',
  personal_qa: 'Personal Q&A',
  household_qa: 'Household Q&A',
}
const PROTOCOL_LABELS: Record<AIProtocol, string> = {
  openai: 'OpenAI compatible',
  claude: 'Claude (Anthropic)',
  ollama: 'Ollama',
}
const PROTOCOL_PLACEHOLDERS: Record<AIProtocol, string> = {
  openai: 'https://api.openai.com/v1',
  claude: 'https://api.anthropic.com/v1/messages',
  ollama: 'http://localhost:11434',
}
const PROTOCOL_HINTS: Record<AIProtocol, string> = {
  openai: 'OpenAI official is the default. A compatible service may use its own base URL and may omit a key.',
  claude: 'Anthropic Messages endpoint. Needs a key; the endpoint default is the public API.',
  ollama: 'Local or reachable Ollama daemon. No API key is stored.',
}
const UNKNOWN_EFFORT_CAPABILITY: EffortCapability = { status: 'unknown', options: [] }

// The server owns effort capability metadata keyed by exact model ID. The
// frontend only renders those options and never keeps a model-name list.
function modelEffortCapability(catalog: AIConnectionModelCatalog | null | undefined, model: string): EffortCapability | undefined {
  if (!catalog) return undefined
  const capability = catalog.capabilities?.[model.trim()]?.effort
  if (!capability || !Array.isArray(capability.options)) return UNKNOWN_EFFORT_CAPABILITY
  return capability
}

function effortLabel(effort: string | null | undefined): string {
  if (!effort) return 'Model default'
  switch (effort) {
    case 'none': return 'None (explicitly off)'
    case 'minimal': return 'Minimal'
    case 'low': return 'Low'
    case 'medium': return 'Medium'
    case 'high': return 'High'
    case 'xhigh': return 'Extra high'
    case 'max': return 'Max'
    case 'bool:false': return 'Thinking off'
    case 'bool:true': return 'Thinking on'
    default: return effort
  }
}

function errorMessage(err: unknown): string {
  if (err instanceof AISettingsError) return err.message
  return (err as { message?: string })?.message ?? 'Could not load AI settings.'
}

const classificationData = 'Automatic categorization and Organize share the same classification guidance. After new or changed transactions are committed by sync, import or manual entry, automatic processing sends sanitized account context (type, institution, currency), merchant and transaction names, representative descriptions, bank category details, direction, counts, categories, same-account examples and corrections in compact batches kept within one account. Organize and full re-analysis can also include asset hints and earlier proposal summaries. Account and transaction IDs, contacts, credentials, raw records and other users’ data are excluded. More input can increase model costs. The re-analysis estimate covers that scan only.'

function consentCopy(key: AIUseCaseKey, target: string): string {
  switch (key) {
    case 'categorization':
      return `Classification requests go to ${target}. ${classificationData}`
    case 'statement_extraction':
      return `Only after you click Send & preview, the statement scope shown in the import dialog is sent to ${target}.`
    case 'personal_qa':
      return `Messages and personal financial context in your personal Q&A conversations are sent to ${target}.`
    case 'household_qa':
      return `Messages and shared household context in household Q&A conversations are sent to ${target}.`
  }
}

function Labeled({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <div className="block text-sm">
      <label className="block">
        <span className="mb-1 block font-medium text-gray-700">{label}</span>
        {children}
      </label>
      {hint && <p className="mt-1 text-xs text-gray-500">{hint}</p>}
    </div>
  )
}

const inputClass = 'block w-full rounded-md border border-gray-300 px-3 py-2 text-sm focus:border-indigo-500 focus:outline-none'

export function GlobalAISettingsSection() {
  const [settings, setSettings] = useState<GlobalAISettings | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [addOpen, setAddOpen] = useState(false)
  const [newName, setNewName] = useState('')
  const [newProtocol, setNewProtocol] = useState<AIProtocol>('openai')
  const [newEndpoint, setNewEndpoint] = useState('')
  const [newKey, setNewKey] = useState('')
  const [editingID, setEditingID] = useState<number | null>(null)
  const [editName, setEditName] = useState('')
  const [editKey, setEditKey] = useState('')
  const [editKeyAck, setEditKeyAck] = useState(false)
  const [expanded, setExpanded] = useState<AIUseCaseKey | null>(null)
  const [draftConnection, setDraftConnection] = useState('')
  const [draftModel, setDraftModel] = useState('')
  const [draftEffort, setDraftEffort] = useState('')
  const [effortClearedNotice, setEffortClearedNotice] = useState<string | null>(null)
  const [catAck, setCatAck] = useState(false)
  const [modelsByConnection, setModelsByConnection] = useState<Record<number, AIConnectionModelCatalog | null | undefined>>({})
  const modelRequests = useRef<Record<number, number>>({})
  const [adoptionAck, setAdoptionAck] = useState(false)
  const [adoptionDismissed, setAdoptionDismissed] = useState(false)
  const [sampleOpen, setSampleOpen] = useState(false)
  const [sampleAck, setSampleAck] = useState(false)
  const [sampleBusy, setSampleBusy] = useState(false)
  const [sampleError, setSampleError] = useState<string | null>(null)
  const [sampleResult, setSampleResult] = useState<AIClassificationSamplePreview | null>(null)

  const resetSample = useCallback(() => {
    setSampleOpen(false)
    setSampleAck(false)
    setSampleError(null)
    setSampleResult(null)
  }, [])

  const refresh = useCallback((keepNotice = false) => {
    return getGlobalAISettings()
      .then((v) => {
        setSettings(v)
        resetSample()
        if (!keepNotice) setError(null)
        return v
      })
      .catch((e: unknown) => {
        setError(errorMessage(e))
        return null
      })
      .finally(() => setLoading(false))
  }, [resetSample])

  useEffect(() => { void refresh() }, [refresh])

  const flash = (msg: string) => {
    setNotice(msg)
    window.setTimeout(() => setNotice(null), 3500)
  }

  const loadModels = useCallback(async (id: number) => {
    const token = (modelRequests.current[id] ?? 0) + 1
    modelRequests.current[id] = token
    setModelsByConnection((m) => ({ ...m, [id]: undefined }))
    try {
      const catalog = await listAIConnectionModels(id)
      if (modelRequests.current[id] !== token) return
      setModelsByConnection((m) => ({ ...m, [id]: catalog }))
    } catch {
      if (modelRequests.current[id] !== token) return
      setModelsByConnection((m) => ({ ...m, [id]: null }))
    }
  }, [])

  const resetAdd = () => {
    setNewName('')
    setNewProtocol('openai')
    setNewEndpoint('')
    setNewKey('')
  }

  const submitConnection = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await createAIConnection({ name: newName, protocol: newProtocol, endpoint: newEndpoint, api_key: newProtocol === 'ollama' ? '' : newKey })
      resetAdd()
      setAddOpen(false)
      await refresh(true)
      flash('Connection added. Choose it in a use case when you are ready.')
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const saveConnectionEdit = async (conn: GlobalAIConnection) => {
    if (editKey.trim() && (conn.used_by?.length ?? 0) > 0 && !editKeyAck) {
      setError('Confirm the listed affected use cases before replacing this key.')
      return
    }
    setBusy(true)
    setError(null)
    try {
      await updateAIConnection(conn.id, {
        name: editName,
        ...(editKey.trim() ? { api_key: editKey } : {}),
        revision: conn.revision,
        ...(editKey.trim() && (conn.used_by?.length ?? 0) > 0 ? { confirm_affected: editKeyAck } : {}),
      })
      void loadModels(conn.id)
      setEditingID(null)
      setEditKey('')
      setEditKeyAck(false)
      await refresh(true)
      flash('Connection saved. Other use cases and models were not changed.')
    } catch (err) {
      if (err instanceof AISettingsError && err.code === 'AI_SETTINGS_CHANGED') {
        await refresh(true)
        setEditingID(null)
        setError('This connection changed elsewhere. We refreshed the latest version; your edit was not saved.')
      } else {
        setError(errorMessage(err))
      }
    } finally {
      setBusy(false)
    }
  }

  const removeConnection = async (conn: GlobalAIConnection) => {
    if (!window.confirm(`Delete the connection “${conn.name}”?`)) return
    setBusy(true)
    setError(null)
    try {
      await deleteAIConnection(conn.id)
      await refresh(true)
      flash('Connection deleted.')
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const openUseCase = (uc: GlobalAIUseCase) => {
    if (expanded === uc.key) {
      setExpanded(null)
      return
    }
    setExpanded(uc.key)
    setDraftConnection(uc.enabled && uc.connection_id ? String(uc.connection_id) : '')
    setDraftModel(uc.enabled ? uc.model : '')
    setDraftEffort(uc.enabled ? (uc.effort ?? '') : '')
    setEffortClearedNotice(null)
    setCatAck(false)
    setError(null)
    if (uc.enabled && uc.connection_id && modelsByConnection[uc.connection_id] === undefined) {
      void loadModels(uc.connection_id)
    }
  }

  const pickConnection = (value: string) => {
    setDraftConnection(value)
    setDraftModel('')
    setDraftEffort('')
    setEffortClearedNotice(null)
    if (value) void loadModels(Number(value))
  }

  const pickModel = (value: string) => {
    setDraftModel(value)
    const catalog = draftConnection ? modelsByConnection[Number(draftConnection)] : undefined
    const capability = modelEffortCapability(catalog, value)
    const stillSupported = capability?.status === 'supported' && capability.options.includes(draftEffort)
    if (draftEffort && value.trim() !== draftModel.trim() && !stillSupported) {
      setEffortClearedNotice(`The previous depth (${effortLabel(draftEffort)}) is not available for this model and was cleared in this draft. Cancel leaves the saved setting unchanged.`)
      setDraftEffort('')
    }
  }

  const saveUseCase = async (uc: GlobalAIUseCase) => {
    if (!settings) return
    const enabling = draftConnection !== ''
    const connID = enabling ? Number(draftConnection) : null
    const model = enabling ? draftModel.trim() : ''
    const effort = enabling && draftEffort ? draftEffort : null
    const targetChanged = !uc.enabled || uc.connection_id !== connID || uc.model !== model
    const needsAck = uc.key === 'categorization' && enabling && targetChanged
    if (needsAck && !catAck) {
      setError('Confirm the instance-wide categorization scope before saving.')
      return
    }
    setBusy(true)
    setError(null)
    try {
      const next = await saveAIUseCase(uc.key, {
        connection_id: connID,
        model,
        effort,
        revision: uc.revision,
        config_version: settings.version,
        confirm: needsAck,
      })
      setSettings(next)
      resetSample()
      setExpanded(null)
      setCatAck(false)
      setEffortClearedNotice(null)
      flash(`${USE_CASE_LABELS[uc.key]} saved for everyone. Other use cases are unchanged.`)
    } catch (err) {
      if (err instanceof AISettingsError && err.code === 'AI_SETTINGS_CHANGED') {
        await refresh(true)
        setExpanded(null)
        setError('AI settings changed elsewhere. We refreshed the latest values; your change was not saved.')
      } else {
        setError(errorMessage(err))
      }
    } finally {
      setBusy(false)
    }
  }

  const adopt = async () => {
    if (!settings?.adoption || !adoptionAck) return
    setBusy(true)
    setError(null)
    try {
      const next = await adoptExistingAIConnection(settings.adoption.preview_version)
      setSettings(next)
      resetSample()
      setAdoptionDismissed(true)
      setAdoptionAck(false)
      flash('Your connection is now the shared instance connection.')
    } catch (err) {
      if (err instanceof AISettingsError && err.code === 'AI_SETTINGS_CHANGED') {
        await refresh(true)
        setError('The AI settings changed or this preview expired. We refreshed them; nothing was shared.')
      } else {
        setError(errorMessage(err))
      }
    } finally {
      setBusy(false)
    }
  }

  if (loading || !settings) {
    return (
      <section className="rounded-lg border border-gray-200 bg-surface px-5 py-6 text-sm text-gray-400">
        {error ?? 'Loading AI settings…'}
      </section>
    )
  }

  if (!settings.can_manage) {
    return (
      <section aria-labelledby="ai-settings-heading" className="rounded-lg border border-gray-200 bg-surface">
        <div className="flex items-center gap-2 border-b border-gray-200 px-5 py-3">
          <Bot size={16} className="text-gray-500" />
          <h2 id="ai-settings-heading" className="text-base font-medium text-gray-900">AI settings</h2>
        </div>
        <div className="space-y-3 px-5 py-4 text-sm">
          <p className="text-gray-600">An instance administrator manages these AI services. Your account access and data permissions still apply.</p>
          {settings.use_cases.length === 0 && (
            <p className="rounded-md border border-gray-200 bg-gray-50 px-3 py-2 text-gray-700">
              AI features are not configured. CSV imports and your ledger still work normally.
            </p>
          )}
          {settings.use_cases.map((uc) => {
            const target = uc.host || uc.connection_name || 'the configured service'
            return (
              <div key={uc.key} className="rounded-md border border-gray-200 px-3 py-2">
                <p className="font-medium text-gray-800">{USE_CASE_LABELS[uc.key]}</p>
                <p className="mt-0.5 text-gray-700">
                  {uc.connection_name || 'Configured service'} · {uc.model || 'Model default'} · {effortLabel(uc.effort)}
                  {uc.host ? ` · ${uc.host}` : ''}
                </p>
                <p className="mt-1 text-xs text-gray-600">{consentCopy(uc.key, target)}</p>
              </div>
            )
          })}
        </div>
      </section>
    )
  }

  const connections = settings.connections ?? []
  const connectionCounts = new Map<string, number>()
  for (const c of connections) {
    const key = `${c.name.trim().toLowerCase()}|${c.protocol}|${c.host}`
    connectionCounts.set(key, (connectionCounts.get(key) ?? 0) + 1)
  }
  const connectionLabel = (c: GlobalAIConnection) =>
    `${c.name}${(connectionCounts.get(`${c.name.trim().toLowerCase()}|${c.protocol}|${c.host}`) ?? 0) > 1 ? ` #${c.id}` : ''}`
  const useCaseByKey = new Map(settings.use_cases.map((u) => [u.key, u]))
  const selectedConn = connections.find((c) => String(c.id) === draftConnection)
  const selectedCatalog = selectedConn ? modelsByConnection[selectedConn.id] : undefined
  const selectedModels = selectedCatalog === undefined ? undefined : selectedCatalog === null ? null : selectedCatalog.models
  const selectedCapability = modelEffortCapability(selectedCatalog, draftModel)

  const savedCat: GlobalAIUseCase = useCaseByKey.get('categorization') ?? {
    key: 'categorization', enabled: false, model: '', effort: null, revision: 0,
  }
  const savedCatConn = savedCat.enabled && savedCat.connection_id
    ? connections.find((c) => c.id === savedCat.connection_id)
    : undefined
  const catDraftDirty = expanded === 'categorization' && (
    draftConnection !== (savedCat.enabled && savedCat.connection_id ? String(savedCat.connection_id) : '')
    || draftModel.trim() !== (savedCat.enabled ? savedCat.model : '')
    || draftEffort !== (savedCat.enabled ? (savedCat.effort ?? '') : '')
  )
  const sampleUnavailableReason = !savedCat.enabled
    ? 'Turn on and save Categorization before running the test.'
    : !savedCatConn
      ? 'The saved categorization connection is not available.'
      : savedCatConn.protocol !== 'openai' || savedCatConn.host !== 'api.openai.com'
        ? 'The test only runs against the official OpenAI API. Save an official OpenAI connection to test.'
        : savedCat.model !== 'gpt-6-luna'
          ? 'The test only runs with gpt-6-luna and a verified price.'
          : !savedCatConn.key_set
            ? 'The saved official OpenAI connection has no key.'
            : null
  const sampleDisabledReason = catDraftDirty
    ? 'Save your categorization changes before testing.'
    : sampleUnavailableReason
  const savedTargetLabel = savedCat.enabled && savedCatConn
    ? `${savedCatConn.protocol === 'openai' ? 'OpenAI' : PROTOCOL_LABELS[savedCatConn.protocol]} · ${savedCatConn.host} · ${savedCat.model || 'Model default'} · ${effortLabel(savedCat.effort)}`
    : 'Categorization is off'

  const runSample = async () => {
    if (!settings || sampleBusy || !sampleAck || sampleDisabledReason) return
    setSampleBusy(true)
    setSampleError(null)
    setSampleResult(null)
    try {
      const preview = await testCategorizationSample({ confirm: true, config_version: settings.version })
      setSampleResult(preview)
      setSampleAck(false)
      setSampleOpen(false)
    } catch (err) {
      setSampleAck(false)
      if (err instanceof AISettingsError && err.code === 'AI_SETTINGS_CHANGED') {
        await refresh(true)
        setSampleError('AI settings changed. Review the saved target and confirm again; this stale confirmation sent nothing.')
      } else {
        setSampleError(errorMessage(err))
      }
    } finally {
      setSampleBusy(false)
    }
  }

  return (
    <section aria-labelledby="ai-settings-heading" className="rounded-lg border border-gray-200 bg-surface">
      <div className="flex flex-wrap items-start justify-between gap-2 border-b border-gray-200 px-5 py-3">
        <div className="flex items-center gap-2">
          <Bot size={16} className="text-gray-500" />
          <div>
            <h2 id="ai-settings-heading" className="text-base font-medium text-gray-900">AI settings</h2>
            <p className="text-xs text-gray-600">Applies to everyone on this Offbook instance.</p>
          </div>
        </div>
        {notice && (
          <span role="status" className="inline-flex items-center gap-1 text-xs text-emerald-700">
            <Check size={14} /> {notice}
          </span>
        )}
      </div>

      {error && (
        <div role="alert" className="mx-5 mt-3 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          {error}
        </div>
      )}

      <div className="space-y-6 px-5 py-4">
        {settings.adoption && !adoptionDismissed && (
          <section aria-label="Use existing connection" className="rounded-md border border-indigo-200 bg-indigo-50 p-4 text-sm">
            <h3 className="font-medium text-indigo-950">Use my existing connection for everyone</h3>
            <p className="mt-1 text-indigo-900">
              This shares your own saved {PROTOCOL_LABELS[settings.adoption.protocol]} connection
              ({settings.adoption.host}) as the single connection for this Offbook instance. You remain billed for all requests made by everyone on this instance.
            </p>
            <ul className="mt-2 space-y-1 rounded border border-indigo-200 bg-surface/70 px-3 py-2 text-indigo-950">
              {USE_CASE_ORDER.map((key) => {
                const uc = settings.adoption?.use_cases.find((u) => u.key === key)
                return (
                  <li key={key}>
                    <span className="font-medium">{USE_CASE_LABELS[key]}:</span>{' '}
                    {uc?.enabled ? `${uc.model || 'Model default'} · ${effortLabel(uc.effort)}` : 'Off'}
                  </li>
                )
              })}
            </ul>
            {settings.adoption.auto_categorize && (
              <p className="mt-2 text-indigo-900">Automatic categorization applies across the instance to new transactions only; earlier transactions are not scanned or resent.</p>
            )}
            {settings.adoption.use_cases.some((u) => (u.key === 'personal_qa' || u.key === 'household_qa') && u.enabled) && (
              <p className="mt-1 text-indigo-900">Future personal and household Q&amp;A conversation context will be sent to {settings.adoption.host}.</p>
            )}
            <label className="mt-3 flex items-start gap-2 text-indigo-950">
              <input type="checkbox" className="mt-0.5" checked={adoptionAck} onChange={(e) => setAdoptionAck(e.target.checked)} />
              <span>I understand this shares my connection and makes me responsible for everyone’s usage on this instance.</span>
            </label>
            <div className="mt-3 flex flex-wrap gap-2">
              <button
                type="button"
                disabled={busy || !adoptionAck}
                onClick={() => void adopt()}
                className="rounded-md bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
              >
                Use my existing connection for everyone
              </button>
              <button type="button" onClick={() => setAdoptionDismissed(true)} disabled={busy} className="rounded-md border border-gray-300 bg-surface px-3 py-1.5 text-gray-700">
                Cancel
              </button>
            </div>
          </section>
        )}

        <section aria-labelledby="ai-connections-heading">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 id="ai-connections-heading" className="text-sm font-semibold text-gray-900">Connections</h3>
              <p className="text-xs text-gray-600">Add a provider once, then choose it for any use case below. Connections do not belong to a person or household.</p>
            </div>
            <button
              type="button"
              onClick={() => { setAddOpen((v) => !v); if (addOpen) resetAdd() }}
              className="inline-flex items-center gap-1 rounded-md border border-indigo-300 px-2.5 py-1.5 text-sm font-medium text-indigo-700 hover:bg-indigo-50"
            >
              {addOpen ? <X size={14} /> : <Plus size={14} />} {addOpen ? 'Cancel' : 'Add connection'}
            </button>
          </div>

          {addOpen && (
            <form onSubmit={(e) => void submitConnection(e)} className="mt-3 space-y-3 rounded-md border border-gray-200 bg-gray-50 p-3">
              <div className="grid gap-3 sm:grid-cols-2">
                <Labeled label="Name">
                  <input className={inputClass} value={newName} onChange={(e) => setNewName(e.target.value)} maxLength={120} placeholder="e.g. OpenAI production" />
                </Labeled>
                <Labeled label="Protocol">
                  <select
                    className={inputClass}
                    value={newProtocol}
                    onChange={(e) => {
                      setNewProtocol(e.target.value as AIProtocol)
                      setNewEndpoint('')
                      setNewKey('')
                    }}
                  >
                    {(['openai', 'claude', 'ollama'] as const).map((p) => <option key={p} value={p}>{PROTOCOL_LABELS[p]}</option>)}
                  </select>
                </Labeled>
              </div>
              <p className="text-xs text-gray-600">{PROTOCOL_HINTS[newProtocol]}</p>
              <Labeled label="Address" hint={`Leave blank for ${PROTOCOL_PLACEHOLDERS[newProtocol]}.`}>
                <input className={inputClass} value={newEndpoint} onChange={(e) => setNewEndpoint(e.target.value)} placeholder={PROTOCOL_PLACEHOLDERS[newProtocol]} />
              </Labeled>
              {newProtocol !== 'ollama' && (
                <Labeled label="API key" hint={newProtocol === 'openai' ? 'Optional for a compatible keyless proxy. Saved encrypted and never shown again.' : 'Saved encrypted and never shown again.'}>
                  <input type="password" autoComplete="new-password" className={inputClass} value={newKey} onChange={(e) => setNewKey(e.target.value)} placeholder="Paste key" />
                </Labeled>
              )}
              <p className="text-xs text-gray-600">Saving adds the connection only. It does not bind a use case or send any request.</p>
              <button type="submit" disabled={busy || !newName.trim()} className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50">
                {busy ? 'Saving…' : 'Save connection'}
              </button>
            </form>
          )}

          {connections.length === 0 ? (
            <p className="mt-3 text-sm text-gray-500">No connections yet. Add one above; all four use cases remain off until you choose it.</p>
          ) : (
            <ul className="mt-3 divide-y divide-gray-100 rounded-md border border-gray-200">
              {connections.map((conn) => (
                <li key={conn.id} className="px-3 py-2 text-sm">
                  {editingID === conn.id ? (
                    <div className="space-y-2">
                      <Labeled label="Name">
                        <input className={inputClass} value={editName} onChange={(e) => setEditName(e.target.value)} maxLength={120} />
                      </Labeled>
                      <Labeled label="Replace API key" hint="Leave blank to keep the saved key. Address and protocol cannot be changed; add a new connection to change targets.">
                        <input type="password" autoComplete="new-password" className={inputClass} value={editKey} onChange={(e) => { setEditKey(e.target.value); setEditKeyAck(false) }} placeholder={conn.key_set ? 'Saved key is hidden' : 'No key saved'} />
                      </Labeled>
                      {editKey.trim() !== '' && (conn.used_by?.length ?? 0) > 0 && (
                        <label className="flex items-start gap-2 text-xs text-amber-900">
                          <input type="checkbox" className="mt-0.5" checked={editKeyAck} onChange={(e) => setEditKeyAck(e.target.checked)} />
                          <span>Replacing this key affects: {(conn.used_by ?? []).map((k) => USE_CASE_LABELS[k]).join(', ')}.</span>
                        </label>
                      )}
                      <div className="flex flex-wrap gap-2">
                        <button type="button" disabled={busy || !editName.trim() || (editKey.trim() !== '' && (conn.used_by?.length ?? 0) > 0 && !editKeyAck)} onClick={() => void saveConnectionEdit(conn)} className="rounded-md bg-indigo-600 px-2.5 py-1 text-white disabled:opacity-50">
                          {busy ? 'Saving…' : 'Save changes'}
                        </button>
                        <button type="button" onClick={() => { setEditingID(null); setEditKey(''); setEditKeyAck(false) }} className="rounded-md border border-gray-300 px-2.5 py-1">Cancel</button>
                      </div>
                    </div>
                  ) : (
                    <div className="flex flex-wrap items-start justify-between gap-2">
                      <div className="min-w-0">
                        <p className="font-medium text-gray-900 break-all">{connectionLabel(conn)}</p>
                        <p className="text-xs text-gray-600">
                          {PROTOCOL_LABELS[conn.protocol]} · {conn.host} · {conn.protocol === 'ollama' ? 'No key needed' : conn.key_set ? 'Key configured' : 'No key'}
                        </p>
                        <p className="mt-0.5 text-xs text-gray-600">
                          Used by: {(conn.used_by?.length ?? 0) > 0 ? (conn.used_by ?? []).map((k) => USE_CASE_LABELS[k]).join(', ') : 'No use case'}
                        </p>
                      </div>
                      <div className="flex gap-1.5">
                        <button type="button" onClick={() => { setEditingID(conn.id); setEditName(conn.name); setEditKey(''); setEditKeyAck(false) }} className="inline-flex items-center gap-1 rounded border border-gray-300 px-2 py-1 text-xs text-gray-700">
                          <Pencil size={12} /> Edit
                        </button>
                        <button type="button" disabled={busy} onClick={() => void removeConnection(conn)} className="inline-flex items-center gap-1 rounded border border-gray-300 px-2 py-1 text-xs text-red-700 disabled:opacity-50">
                          <Trash2 size={12} /> Delete
                        </button>
                      </div>
                    </div>
                  )}
                </li>
              ))}
            </ul>
          )}
        </section>

        <section aria-labelledby="ai-use-cases-heading">
          <h3 id="ai-use-cases-heading" className="text-sm font-semibold text-gray-900">Use cases</h3>
          <p className="text-xs text-gray-600">One choice each for the whole instance. Changing one use case leaves the other three untouched.</p>
          <ul className="mt-3 divide-y divide-gray-100 rounded-md border border-gray-200">
            {USE_CASE_ORDER.map((key) => {
              const uc = useCaseByKey.get(key) ?? { key, enabled: false, model: '', effort: null, revision: 0 }
              const isOpen = expanded === key
              const conn = connections.find((c) => c.id === uc.connection_id)
              return (
                <li key={key} className="text-sm">
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    onClick={() => openUseCase(uc)}
                    className="flex w-full items-start justify-between gap-3 px-3 py-2.5 text-left hover:bg-gray-50"
                  >
                    <div>
                      <p className="font-medium text-gray-900">{USE_CASE_LABELS[key]}</p>
                      <p className="mt-0.5 text-xs text-gray-600">
                        {uc.enabled
                          ? `${conn ? connectionLabel(conn) : (uc.connection_name || 'Connection')} · ${uc.model || 'Model default'} · ${effortLabel(uc.effort)}`
                          : 'Off'}
                      </p>
                    </div>
                    <span className="text-xs text-indigo-700">{isOpen ? 'Close' : 'Edit'}</span>
                  </button>

                  {isOpen && (
                    <div className="space-y-3 border-t border-gray-100 bg-gray-50 px-3 py-3">
                      <p className="text-xs text-gray-600">
                        {key === 'categorization'
                          ? `One categorization choice and guidance are shared by automatic post-sync processing, Organize and full re-analysis. ${classificationData} Enabling or changing the target starts a fresh authorization for new committed transactions only. Past transactions are never rescanned automatically.`
                          : key === 'statement_extraction'
                            ? 'Used by all statement import entry points after the user sees and explicitly confirms the destination and document scope.'
                            : key === 'personal_qa'
                              ? 'Used by personal Q&A for every signed-in user. Each user still only sees their own permitted financial context.'
                              : 'Used by household Q&A for active household members only, with the existing shared-context filtering.'}
                      </p>
                      <Labeled label="Connection">
                        <select className={inputClass} value={draftConnection} onChange={(e) => pickConnection(e.target.value)}>
                          <option value="">Off</option>
                          {connections.map((c) => <option key={c.id} value={c.id}>{connectionLabel(c)} · {c.host}</option>)}
                        </select>
                      </Labeled>
                      {draftConnection !== '' && (
                        <>
                          <ModelPicker
                            key={`${key}-${draftConnection}`}
                            label="Model"
                            value={draftModel}
                            models={selectedModels}
                            disabled={busy}
                            onChange={pickModel}
                            onRetry={() => { if (selectedConn) void loadModels(selectedConn.id) }}
                            hint={
                              selectedModels === undefined
                                ? 'Loading models from this connection…'
                                : selectedModels === null
                                  ? 'Could not load the model list. Type a model ID; no effort field is sent until levels are available.'
                                  : selectedModels.length === 0
                                    ? 'This connection returned no models. Type a model ID.'
                                    : `${selectedModels.length} models available. Pick one or type an ID.`
                            }
                          />
                          {(() => {
                            const savedEffort = uc.enabled ? (uc.effort ?? '') : ''
                            const savedTargetSame = uc.enabled && uc.connection_id === Number(draftConnection) && (uc.model || '') === draftModel.trim()
                            const capability = selectedCapability ?? UNKNOWN_EFFORT_CAPABILITY
                            const knownOptions = capability.status === 'supported' ? capability.options : []
                            const keepSavedEffort = savedTargetSame && savedEffort !== '' && draftEffort === savedEffort && !knownOptions.includes(savedEffort)
                            const shownOptions = keepSavedEffort && !knownOptions.includes(savedEffort) ? [...knownOptions, savedEffort] : knownOptions
                            const selectable = draftConnection !== '' && draftModel.trim() !== '' && ((capability.status === 'supported' && knownOptions.length > 0) || keepSavedEffort)
                            let effortHint: string
                            if (!selectedConn || draftModel.trim() === '') {
                              effortHint = 'Choose or type a model to see its available reasoning effort levels.'
                            } else if (selectedModels === undefined) {
                              effortHint = keepSavedEffort
                                ? 'Loading models and effort levels from this connection… The saved depth is kept for this unchanged target until you change it.'
                                : 'Loading models and effort levels from this connection…'
                            } else if (selectedModels === null) {
                              effortHint = keepSavedEffort
                                ? 'Could not load effort levels. The saved depth is kept for this unchanged target; Retry loading models to verify other levels.'
                                : 'Could not load effort levels. The model stays selectable with Model default and no effort field is sent. Retry loading models to see available levels.'
                            } else if (capability.status === 'supported') {
                              effortHint = keepSavedEffort
                                ? `The saved depth (${effortLabel(savedEffort)}) is kept for this unchanged target until you choose a listed level or Model default. Model default sends no effort field.`
                                : 'Model default sends no effort field. Available levels come from this connection and model; higher levels may cost more and take longer.'
                            } else if (capability.status === 'unsupported') {
                              effortHint = keepSavedEffort
                                ? `This model reports no supported effort levels. The saved depth (${effortLabel(savedEffort)}) is kept for this unchanged target; Model default sends no effort field.`
                                : 'This model reports that it does not support reasoning effort. It uses Model default and no effort field is sent.'
                            } else {
                              effortHint = keepSavedEffort
                                ? 'The saved depth is kept for this unchanged target; Retry loading models or verify this model ID to see available levels. Model default sends no effort field.'
                                : 'No effort metadata was returned for this model ID. It uses Model default and no effort field is sent. Pick or type a model listed by this connection to see available levels.'
                            }
                            return (
                              <Labeled label="Reasoning effort" hint={effortHint}>
                                <select className={inputClass} value={draftEffort} disabled={!selectable} onChange={(e) => { setDraftEffort(e.target.value); setEffortClearedNotice(null) }}>
                                  <option value="">Model default</option>
                                  {shownOptions.map((effort) => <option key={effort} value={effort}>{effortLabel(effort)}</option>)}
                                </select>
                              </Labeled>
                            )
                          })()}
                          {effortClearedNotice && <p className="text-xs text-amber-800">{effortClearedNotice}</p>}
                          {key === 'categorization' && (!uc.enabled || uc.connection_id !== Number(draftConnection) || uc.model !== draftModel.trim()) && (
                            <label className="flex items-start gap-2 rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-950">
                              <input type="checkbox" className="mt-0.5" checked={catAck} onChange={(e) => setCatAck(e.target.checked)} />
                              <span>I understand this turns automatic categorization on for the whole instance (or changes where it sends), applies only from now to new transactions, and will affect every user’s eligible merchant data.</span>
                            </label>
                          )}
                        </>
                      )}
                      <p className="text-xs text-gray-600">
                        Saving changes <span className="font-medium">{USE_CASE_LABELS[key]}</span> for everyone’s next call to this use case. The other three use cases stay unchanged.
                      </p>
                      <div className="flex flex-wrap gap-2">
                        <button
                          type="button"
                          disabled={busy || (key === 'categorization' && draftConnection !== '' && (!uc.enabled || uc.connection_id !== Number(draftConnection) || uc.model !== draftModel.trim()) && !catAck)}
                          onClick={() => void saveUseCase(uc)}
                          className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
                        >
                          {busy ? 'Saving…' : 'Save for everyone'}
                        </button>
                        <button type="button" onClick={() => { setExpanded(null); setCatAck(false); setError(null); setEffortClearedNotice(null) }} disabled={busy} className="rounded-md border border-gray-300 bg-surface px-3 py-1.5 text-sm">
                          Cancel
                        </button>
                      </div>
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
        </section>

        <section aria-labelledby="ai-classification-sample-heading" className="rounded-md border border-gray-200 bg-gray-50 p-4 text-sm">
          <h3 id="ai-classification-sample-heading" className="text-sm font-semibold text-gray-900">Test classification</h3>
          <p className="mt-1 text-xs text-gray-600">Run one fixed synthetic expense through the saved Categorization target. It does not read or change your ledger.</p>
          <dl className="mt-3 grid gap-1.5 text-xs text-gray-700 sm:grid-cols-2">
            <div>
              <dt className="font-medium text-gray-900">Sample</dt>
              <dd>Example Coffee · debit expense</dd>
            </div>
            <div>
              <dt className="font-medium text-gray-900">Categories offered</dt>
              <dd>Coffee, Groceries</dd>
            </div>
            <div>
              <dt className="font-medium text-gray-900">Saved target</dt>
              <dd>{savedTargetLabel}</dd>
            </div>
            <div>
              <dt className="font-medium text-gray-900">Maximum charge</dt>
              <dd>$0.01 USD · one request, no automatic retry</dd>
            </div>
          </dl>
          {!sampleOpen && (
            <button
              type="button"
              disabled={!!sampleDisabledReason || sampleBusy || busy}
              onClick={() => { setSampleOpen(true); setSampleAck(false); setSampleError(null); setSampleResult(null) }}
              className="mt-3 rounded-md border border-indigo-300 bg-surface px-3 py-1.5 font-medium text-indigo-700 hover:bg-indigo-50 disabled:opacity-50"
            >
              Test classification
            </button>
          )}
          {sampleDisabledReason && <p className="mt-2 text-xs text-gray-600">{sampleDisabledReason}</p>}
          {sampleOpen && !sampleDisabledReason && (
            <div className="mt-3 space-y-2 rounded-md border border-indigo-200 bg-indigo-50 p-3 text-indigo-950">
              <p className="font-medium">Confirm test classification</p>
              <p className="text-xs">This sends Example Coffee and the two fixed categories once to the saved target above, up to $0.01 USD. It only shows a preview and saves nothing to your ledger.</p>
              <label className="flex items-start gap-2 text-xs">
                <input type="checkbox" className="mt-0.5" checked={sampleAck} disabled={sampleBusy} onChange={(e) => setSampleAck(e.target.checked)} />
                <span>I understand this makes one paid request to the saved target and may cost up to $0.01 USD.</span>
              </label>
              <div className="flex flex-wrap gap-2">
                <button
                  type="button"
                  disabled={!sampleAck || sampleBusy || busy}
                  onClick={() => void runSample()}
                  className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
                >
                  {sampleBusy ? 'Testing…' : 'Send test request'}
                </button>
                <button type="button" disabled={sampleBusy} onClick={resetSample} className="rounded-md border border-gray-300 bg-surface px-3 py-1.5 text-sm text-gray-700 disabled:opacity-50">
                  Cancel
                </button>
              </div>
            </div>
          )}
          {sampleError && (
            <div role="alert" className="mt-3 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-xs text-red-700">
              {sampleError}
            </div>
          )}
          {sampleResult && (
            <div aria-live="polite" className="mt-3 rounded-md border border-emerald-200 bg-emerald-50 px-3 py-2 text-xs text-emerald-900">
              <p className="font-medium">Test succeeded</p>
              <p>Preview: {sampleResult.category_name} ({sampleResult.category_slug}) · {Math.round(sampleResult.confidence * 100)}% confidence</p>
              {sampleResult.reason && <p>Reason: {sampleResult.reason}</p>}
              <p className="mt-1 text-emerald-800">Preview only. Nothing was saved to your ledger.</p>
            </div>
          )}
        </section>
      </div>
    </section>
  )
}
