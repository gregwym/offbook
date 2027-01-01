import { useCallback, useEffect, useState } from 'react'
import { errMsg } from '../lib/errors'
import { answered, answerTo, refresh } from '../lib/readCache'
import { useFlash } from './useFlash'

// useSavedSettings loads one group of settings and saves changes to it. A
// refused change keeps what the server has and says why. `key` is the place of
// the group in the read cache: a group that was open before shows at once.
export function useSavedSettings<View, Change>(key: string, get: () => Promise<View>, update: (change: Change) => Promise<View>) {
  const [settings, setSettings] = useState<View | null>(() => answerTo<View>(key).data ?? null)
  const [failed, setFailed] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [saved, showSaved] = useFlash<string>(1500)

  const load = useCallback(() => refresh(key, get)
    .then((v) => { setSettings(v); setFailed(false) })
    .catch(() => setFailed(true)), [key, get])
  useEffect(() => { void load() }, [load])

  const save = async (change: Change): Promise<boolean> => {
    setSaving(true)
    setError(null)
    try {
      const next = await update(change)
      answered(key, next)
      setSettings(next)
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
