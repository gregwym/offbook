import { useCallback, useRef, useState } from 'react'
import { listAIConnectionModels } from '../../api/aiSettings'
import type { AIConnectionModelCatalog } from '../../types/aiSettings'

// undefined: not loaded yet, null: the request failed.
export type ModelCatalogs = Record<number, AIConnectionModelCatalog | null | undefined>

// Loads each connection's model list once and on request. Only the newest
// answer per connection counts.
export function useModelCatalogs() {
  const [catalogs, setCatalogs] = useState<ModelCatalogs>({})
  const latest = useRef<Record<number, number>>({})
  const load = useCallback(async (id: number) => {
    const request = (latest.current[id] ?? 0) + 1
    latest.current[id] = request
    setCatalogs((all) => ({ ...all, [id]: undefined }))
    const catalog = await listAIConnectionModels(id).catch(() => null)
    if (latest.current[id] === request) setCatalogs((all) => ({ ...all, [id]: catalog }))
  }, [])
  return { catalogs, load }
}
