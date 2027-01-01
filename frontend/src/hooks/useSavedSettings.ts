import { useCallback, useEffect, useState } from 'react'
import { errMsg } from '../lib/errors'
import { useFlash } from './useFlash'

// useSavedSettings loads one group of settings and saves changes to it. A
// refused change keeps what the server has and says why.
export function useSavedSettings<View, Change>(get: () => Promise<View>, update: (change: Change) => Promise<View>) {
  const [settings, setSettings] = useState<View | null>(null)
  const [failed, setFailed] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [saved, showSaved] = useFlash<string>(1500)

  const load = useCallback(() => get()
    .then((v) => { setSettings(v); setFailed(false) })
    .catch(() => setFailed(true)), [get])
  useEffect(() => { void load() }, [load])

  const save = async (change: Change): Promise<boolean> => {
    setSaving(true)
    setError(null)
    try {
      setSettings(await update(change))
      showSaved('Saved')
      return true
    } catch (e) {
      setError(errMsg(e))
      return false
    } finally {
      setSaving(false)
    }
  }

  return { settings, failed, saving, error, saved, load, save }
}
