import { useState } from 'react'
import { Plug, Plus } from 'lucide-react'
import type { GlobalAIConnection } from '../../types/aiSettings'
import { RowLink } from '../RowLink'
import { ConnectionDrawer } from './ConnectionDrawer'
import { PROTOCOL_LABELS, connectionLabel, labelsOf, type RunSave } from './labels'

export function ConnectionsPanel({ connections, run, onChanged }: {
  connections: GlobalAIConnection[]
  run: RunSave
  onChanged: (id: number) => void
}) {
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<number | null>(null)
  const edited = connections.find((c) => c.id === editing)

  return (
    <section aria-label="Connections">
      <div className="flex items-center justify-between gap-3">
        <h3 className="font-semibold">Connections</h3>
        <button type="button" onClick={() => setAdding(true)} className="btn btn-sm"><Plus size={15} /> Add connection</button>
      </div>
      {connections.length === 0 ? (
        <p className="mt-2 text-sub">No connections yet. AI features stay off until you add one and choose it below.</p>
      ) : (
        <ul className="mt-1">
          {connections.map((conn) => {
            const label = connectionLabel(conn, connections)
            return (
              <li key={conn.id} className="relative flex items-center gap-3 border-t border-line py-3 first:border-t-0 hover:bg-canvas">
                <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center rounded-md bg-tint text-accent"><Plug size={17} /></span>
                <div className="min-w-0 flex-1 wrap-anywhere">
                  <p className="font-semibold text-ink">{label}</p>
                  <p className="text-xs text-sub">
                    {PROTOCOL_LABELS[conn.protocol]} · {conn.host} · {conn.protocol === 'ollama' ? 'No key needed' : conn.key_set ? 'Key configured' : 'No key'}
                  </p>
                  <p className="text-xs text-sub">Used by: {labelsOf(conn.used_by) || 'No use case'}</p>
                </div>
                <RowLink wide onOpen={() => setEditing(conn.id)} label={`Edit ${label}`} />
              </li>
            )
          })}
        </ul>
      )}
      {adding && <ConnectionDrawer run={run} onClose={() => setAdding(false)} />}
      {edited && (
        <ConnectionDrawer
          key={edited.id}
          conn={edited}
          run={run}
          onSaved={() => onChanged(edited.id)}
          onClose={() => setEditing(null)}
        />
      )}
    </section>
  )
}
