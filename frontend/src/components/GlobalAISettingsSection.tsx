import { useCallback, useEffect, useState } from 'react'
import { Bot, Check } from 'lucide-react'
import { getGlobalAISettings } from '../api/aiSettings'
import type { GlobalAISettings } from '../types/aiSettings'
import { ClassificationSample } from './ai-settings/ClassificationSample'
import { ConnectionsPanel, type RunSave } from './ai-settings/ConnectionsPanel'
import { UseCasesPanel } from './ai-settings/UseCasesPanel'
import { USE_CASE_DATA, USE_CASE_LABELS, effortLabel, errorMessage } from './ai-settings/labels'
import { useModelCatalogs } from './ai-settings/useModelCatalogs'

// Administrators manage the instance's AI connections here; everyone else sees
// which services are used and what they receive.
export function GlobalAISettingsSection() {
  const [settings, setSettings] = useState<GlobalAISettings | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const { catalogs, load } = useModelCatalogs()

  const refresh = useCallback(() => getGlobalAISettings().then(setSettings).catch((e: unknown) => setError(errorMessage(e))), [])
  useEffect(() => { void refresh() }, [refresh])

  const run: RunSave = async (save, done) => {
    setBusy(true)
    setError(null)
    try {
      await save()
      await refresh()
      setNotice(done)
      window.setTimeout(() => setNotice(null), 3500)
      return true
    } catch (err) {
      setError(errorMessage(err))
      return false
    } finally {
      setBusy(false)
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
        <div role="alert" className="mx-5 mt-3 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">{error}</div>
      )}

      {!settings ? (
        !error && <p className="px-5 py-6 text-sm text-gray-400">Loading AI settings…</p>
      ) : settings.can_manage ? (
        <div className="space-y-6 px-5 py-4">
          <ConnectionsPanel connections={settings.connections ?? []} busy={busy} run={run} onChanged={(id) => void load(id)} />
          <UseCasesPanel connections={settings.connections ?? []} useCases={settings.use_cases} catalogs={catalogs} busy={busy} run={run} loadModels={(id) => void load(id)} />
          <ClassificationSample key={settings.version} saved={settings.use_cases.find((uc) => uc.key === 'categorization')} />
        </div>
      ) : (
        <div className="space-y-3 px-5 py-4 text-sm">
          <p className="text-gray-600">An instance administrator manages these AI services.</p>
          {settings.use_cases.length === 0 && <p className="text-gray-700">AI features are off. CSV imports and your ledger work without them.</p>}
          {settings.use_cases.map((uc) => (
            <div key={uc.key} className="rounded-md border border-gray-200 px-3 py-2">
              <p className="font-medium text-gray-800">{USE_CASE_LABELS[uc.key]}</p>
              <p className="mt-0.5 text-gray-700">
                {uc.connection_name || 'Configured service'} · {uc.model || 'Model default'} · {effortLabel(uc.effort)}{uc.host ? ` · ${uc.host}` : ''}
              </p>
              <p className="mt-1 text-xs text-gray-600">{USE_CASE_DATA[uc.key]}</p>
            </div>
          ))}
        </div>
      )}
    </section>
  )
}
