import { useCallback, useEffect, useState } from 'react'
import { getGlobalAISettings } from '../api/aiSettings'
import type { GlobalAISettings } from '../types/aiSettings'
import { ClassificationSample } from './ai-settings/ClassificationSample'
import { ConnectionsPanel } from './ai-settings/ConnectionsPanel'
import { UseCasesPanel } from './ai-settings/UseCasesPanel'
import { USE_CASE_DATA, USE_CASE_LABELS, effortLabel, errorMessage, type RunSave } from './ai-settings/labels'
import { useModelCatalogs } from './ai-settings/useModelCatalogs'
import { LoadFailed } from './LoadFailed'
import { SettingsCard } from './settings/SettingsCard'

// Administrators manage the instance's AI connections here; everyone else sees
// which services are used and what they receive.
export function GlobalAISettingsSection() {
  const [settings, setSettings] = useState<GlobalAISettings | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const { catalogs, load } = useModelCatalogs()

  const refresh = useCallback(() => getGlobalAISettings()
    .then((s) => { setSettings(s); setError(null) })
    .catch((e: unknown) => setError(errorMessage(e))), [])
  useEffect(() => { void refresh() }, [refresh])

  const run: RunSave = async (save, done) => {
    await save()
    await refresh()
    setNotice(done)
    window.setTimeout(() => setNotice(null), 3500)
  }

  return (
    <SettingsCard title="AI settings" sub="Applies to everyone on this Offbook instance." saved={notice}>
      {error && settings && <div role="alert" className="note note-error mb-4">{error}</div>}
      {!settings ? (
        error ? <LoadFailed what="the AI settings" retry={() => void refresh()} /> : <p className="text-soft">Loading AI settings…</p>
      ) : settings.can_manage ? (
        <div className="space-y-6">
          <ConnectionsPanel connections={settings.connections ?? []} run={run} onChanged={(id) => void load(id)} />
          <UseCasesPanel connections={settings.connections ?? []} useCases={settings.use_cases} catalogs={catalogs} run={run} loadModels={(id) => void load(id)} />
          <ClassificationSample key={settings.version} saved={settings.use_cases.find((uc) => uc.key === 'categorization')} />
        </div>
      ) : (
        <>
          <p className="text-sub">An instance administrator manages these AI services.</p>
          {settings.use_cases.length === 0 && <p className="mt-2">AI features are off. CSV imports and your ledger work without them.</p>}
          <ul className="mt-2">
            {settings.use_cases.map((uc) => (
              <li key={uc.key} className="border-t border-line py-3 first:border-t-0">
                <p className="font-semibold text-ink">{USE_CASE_LABELS[uc.key]}</p>
                <p className="mt-0.5">
                  {uc.connection_name || 'Configured service'} · {uc.model || 'Model default'} · {effortLabel(uc.effort)}{uc.host ? ` · ${uc.host}` : ''}
                </p>
                <p className="mt-1 text-xs text-sub">{USE_CASE_DATA[uc.key]}</p>
              </li>
            ))}
          </ul>
        </>
      )}
    </SettingsCard>
  )
}
