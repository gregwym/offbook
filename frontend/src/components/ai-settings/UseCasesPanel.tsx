import { useState } from 'react'
import { saveAIUseCase } from '../../api/aiSettings'
import type { AIUseCaseKey, EffortCapability, GlobalAIConnection, GlobalAIUseCase } from '../../types/aiSettings'
import { ModelPicker } from '../ModelPicker'
import type { RunSave } from './ConnectionsPanel'
import { Field } from './Field'
import { PROTOCOL_EFFORTS, USE_CASES, USE_CASE_DATA, USE_CASE_LABELS, connectionLabel, effortLabel, inputClass, primaryClass, secondaryClass } from './labels'
import type { ModelCatalogs } from './useModelCatalogs'

export function UseCasesPanel({ connections, useCases, catalogs, busy, run, loadModels }: {
  connections: GlobalAIConnection[]
  useCases: GlobalAIUseCase[]
  catalogs: ModelCatalogs
  busy: boolean
  run: RunSave
  loadModels: (id: number) => void
}) {
  const [open, setOpen] = useState<AIUseCaseKey | null>(null)

  const toggle = (uc: GlobalAIUseCase) => {
    setOpen(open === uc.key ? null : uc.key)
    if (uc.connection_id && catalogs[uc.connection_id] === undefined) loadModels(uc.connection_id)
  }

  return (
    <section aria-labelledby="ai-use-cases-heading">
      <h3 id="ai-use-cases-heading" className="text-sm font-semibold text-gray-900">Use cases</h3>
      <p className="text-xs text-gray-600">Each one has its own connection and model, shared by everyone on this instance.</p>
      <ul className="mt-3 divide-y divide-gray-100 rounded-md border border-gray-200">
        {USE_CASES.map((key) => {
          const uc = useCases.find((u) => u.key === key) ?? { key, enabled: false, model: '', effort: null }
          const conn = connections.find((c) => c.id === uc.connection_id)
          return (
            <li key={key} className="text-sm">
              <button
                type="button"
                aria-expanded={open === key}
                onClick={() => toggle(uc)}
                className="flex w-full items-start justify-between gap-3 px-3 py-2.5 text-left hover:bg-gray-50"
              >
                <div>
                  <p className="font-medium text-gray-900">{USE_CASE_LABELS[key]}</p>
                  <p className="mt-0.5 text-xs text-gray-600">
                    {uc.enabled
                      ? `${conn ? connectionLabel(conn, connections) : (uc.connection_name || 'Connection')} · ${uc.model || 'Model default'} · ${effortLabel(uc.effort)}`
                      : 'Off'}
                  </p>
                </div>
                <span className="text-xs text-indigo-700">{open === key ? 'Close' : 'Edit'}</span>
              </button>
              {open === key && (
                <UseCaseForm uc={uc} connections={connections} catalogs={catalogs} busy={busy} run={run} loadModels={loadModels} onClose={() => setOpen(null)} />
              )}
            </li>
          )
        })}
      </ul>
    </section>
  )
}

function UseCaseForm({ uc, connections, catalogs, busy, run, loadModels, onClose }: {
  uc: GlobalAIUseCase
  connections: GlobalAIConnection[]
  catalogs: ModelCatalogs
  busy: boolean
  run: RunSave
  loadModels: (id: number) => void
  onClose: () => void
}) {
  const [connectionID, setConnectionID] = useState(uc.connection_id ? String(uc.connection_id) : '')
  const [model, setModel] = useState(uc.model)
  const [effort, setEffort] = useState(uc.effort ?? '')
  const [dropped, setDropped] = useState('')
  const conn = connections.find((c) => String(c.id) === connectionID)
  const catalog = conn && catalogs[conn.id]

  // Levels the model reports, or undefined when the connection does not say.
  const reported = (id: string): string[] | undefined => {
    const capability: EffortCapability | undefined = catalog?.capabilities?.[id.trim()]?.effort
    return capability && capability.status !== 'unknown' ? capability.options : undefined
  }
  const levels = reported(model)
  const offered = levels ?? (conn ? PROTOCOL_EFFORTS[conn.protocol] : [])
  // A level nobody listed is still shown while it is the saved one.
  const options = effort && !offered.includes(effort) ? [...offered, effort] : offered

  const pickConnection = (value: string) => {
    setConnectionID(value)
    setModel('')
    setEffort('')
    setDropped('')
    if (value) loadModels(Number(value))
  }
  const pickModel = (value: string) => {
    setModel(value)
    const next = reported(value)
    if (next && effort && !next.includes(effort)) {
      setEffort('')
      setDropped(effort)
    }
  }
  const save = async () => {
    const input = conn ? { connection_id: conn.id, model: model.trim(), effort: effort || null } : { connection_id: null, model: '', effort: null }
    if (await run(() => saveAIUseCase(uc.key, input), `${USE_CASE_LABELS[uc.key]} saved for everyone.`)) onClose()
  }

  return (
    <div className="space-y-3 border-t border-gray-100 bg-gray-50 px-3 py-3">
      <p className="text-xs text-gray-600">{USE_CASE_DATA[uc.key]}</p>
      <Field label="Connection">
        <select className={inputClass} value={connectionID} onChange={(e) => pickConnection(e.target.value)}>
          <option value="">Off</option>
          {connections.map((c) => <option key={c.id} value={c.id}>{connectionLabel(c, connections)} · {c.host}</option>)}
        </select>
      </Field>
      {conn && (
        <>
          <ModelPicker
            key={conn.id}
            label="Model"
            value={model}
            models={catalog ? catalog.models : catalog}
            disabled={busy}
            onChange={pickModel}
            onRetry={() => loadModels(conn.id)}
            hint={
              catalog === undefined
                ? 'Loading models from this connection…'
                : catalog === null
                  ? 'Could not load the model list. Type a model ID.'
                  : catalog.models.length === 0
                    ? 'This connection returned no models. Type a model ID.'
                    : `${catalog.models.length} models available. Pick one or type an ID.`
            }
          />
          <Field
            label="Reasoning effort"
            hint={
              levels === undefined
                ? 'This connection does not say which levels the model accepts, so the usual ones are listed. Higher levels cost more and take longer.'
                : levels.length === 0
                  ? 'This model does not support reasoning effort.'
                  : 'Levels this model accepts. Higher levels cost more and take longer.'
            }
          >
            <select className={inputClass} value={effort} disabled={options.length === 0} onChange={(e) => { setEffort(e.target.value); setDropped('') }}>
              <option value="">Model default</option>
              {options.map((o) => <option key={o} value={o}>{effortLabel(o)}</option>)}
            </select>
          </Field>
          {dropped && <p role="status" className="text-xs text-amber-900">This model does not accept {effortLabel(dropped)}, so it now uses the model default.</p>}
          {uc.key === 'categorization' && !uc.enabled && (
            <p className="text-xs text-amber-900">Turning this on categorizes new transactions automatically for everyone from now on. Earlier ones stay as they are.</p>
          )}
        </>
      )}
      <div className="flex flex-wrap gap-2">
        <button type="button" disabled={busy} onClick={() => void save()} className={primaryClass}>{busy ? 'Saving…' : 'Save for everyone'}</button>
        <button type="button" disabled={busy} onClick={onClose} className={secondaryClass}>Cancel</button>
      </div>
    </div>
  )
}
