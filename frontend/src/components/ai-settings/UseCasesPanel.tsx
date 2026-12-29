import { useState, type FormEvent } from 'react'
import { FileText, Tags } from 'lucide-react'
import { saveAIUseCase } from '../../api/aiSettings'
import type { AIUseCaseKey, EffortCapability, GlobalAIConnection, GlobalAIUseCase } from '../../types/aiSettings'
import { ModelPicker } from '../ModelPicker'
import { ModalShell } from '../ModalShell'
import { RowLink } from '../RowLink'
import { inputClass } from '../fieldStyles'
import { Field } from './Field'
import { PROTOCOL_EFFORTS, USE_CASES, USE_CASE_DATA, USE_CASE_LABELS, connectionLabel, effortLabel, errorMessage, type RunSave } from './labels'
import type { ModelCatalogs } from './useModelCatalogs'

export function UseCasesPanel({ connections, useCases, catalogs, run, loadModels }: {
  connections: GlobalAIConnection[]
  useCases: GlobalAIUseCase[]
  catalogs: ModelCatalogs
  run: RunSave
  loadModels: (id: number) => void
}) {
  const [open, setOpen] = useState<AIUseCaseKey | null>(null)

  const caseOf = (key: AIUseCaseKey) => useCases.find((u) => u.key === key) ?? { key, enabled: false, model: '', effort: null }

  const edit = (uc: GlobalAIUseCase) => {
    setOpen(uc.key)
    if (uc.connection_id && catalogs[uc.connection_id] === undefined) loadModels(uc.connection_id)
  }

  return (
    <section aria-label="Use cases">
      <h3 className="font-semibold">Use cases</h3>
      <ul className="mt-1">
        {USE_CASES.map((key) => {
          const uc = caseOf(key)
          const conn = connections.find((c) => c.id === uc.connection_id)
          const Icon = key === 'categorization' ? Tags : FileText
          return (
            <li key={key} className="relative flex items-center gap-3 border-t border-line py-3 first:border-t-0 hover:bg-canvas">
              <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center rounded-md bg-tint text-accent"><Icon size={17} /></span>
              <div className="min-w-0 flex-1 wrap-anywhere">
                <p className="font-semibold text-ink">{USE_CASE_LABELS[key]}</p>
                <p className="text-xs text-sub">
                  {uc.enabled
                    ? `${conn ? connectionLabel(conn, connections) : (uc.connection_name || 'Connection')} · ${uc.model || 'Model default'} · ${effortLabel(uc.effort)}`
                    : 'Off'}
                </p>
              </div>
              <RowLink wide onOpen={() => edit(uc)} label={`Edit ${USE_CASE_LABELS[key]}`} />
            </li>
          )
        })}
      </ul>
      {open && <UseCaseDrawer uc={caseOf(open)} connections={connections} catalogs={catalogs} run={run} loadModels={loadModels} onClose={() => setOpen(null)} />}
    </section>
  )
}

function UseCaseDrawer({ uc, connections, catalogs, run, loadModels, onClose }: {
  uc: GlobalAIUseCase
  connections: GlobalAIConnection[]
  catalogs: ModelCatalogs
  run: RunSave
  loadModels: (id: number) => void
  onClose: () => void
}) {
  const [connectionID, setConnectionID] = useState(uc.connection_id ? String(uc.connection_id) : '')
  const [model, setModel] = useState(uc.model)
  const [effort, setEffort] = useState(uc.effort ?? '')
  const [dropped, setDropped] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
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
  const save = async (e: FormEvent) => {
    e.preventDefault()
    const input = conn ? { connection_id: conn.id, model: model.trim(), effort: effort || null } : { connection_id: null, model: '', effort: null }
    setBusy(true)
    setError(null)
    try {
      await run(() => saveAIUseCase(uc.key, input), `${USE_CASE_LABELS[uc.key]} saved for everyone`)
      onClose()
    } catch (err) {
      setError(errorMessage(err))
      setBusy(false)
    }
  }

  return (
    <ModalShell title={USE_CASE_LABELS[uc.key]} onClose={onClose} closeDisabled={busy}>
      <form className="contents" onSubmit={(e) => void save(e)}>
        <div className="sheet-body space-y-4">
          <p className="note">{USE_CASE_DATA[uc.key]}</p>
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
              {uc.key === 'statement_extraction' && <p className="text-xs text-sub">For PDFs and photos. CSV files are read without reasoning, because it takes up the whole reply.</p>}
              {dropped && <p role="status" className="text-xs text-warn">This model does not accept {effortLabel(dropped)}, so it now uses the model default.</p>}
              {uc.key === 'categorization' && !uc.enabled && (
                <p className="note note-warn">Turning this on categorizes new transactions automatically for everyone from now on. Earlier ones stay as they are.</p>
              )}
            </>
          )}
          {error && <p role="alert" className="note note-error">{error}</p>}
        </div>
        <div className="sheet-foot">
          <button type="button" disabled={busy} onClick={onClose} className="btn">Cancel</button>
          <button type="submit" disabled={busy} className="btn btn-primary">{busy ? 'Saving…' : 'Save for everyone'}</button>
        </div>
      </form>
    </ModalShell>
  )
}
