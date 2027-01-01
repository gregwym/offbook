import { RefreshCw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import {
  fetchServedEntryScripts,
  hasNewEntryScripts,
  loadedEntryScripts,
  VERSION_CHECK_INTERVAL_MS,
} from '../lib/versionCheck'
import { Toast } from './transactions/Toast'

// UpdateAvailableToast looks for a newer frontend each time the page comes
// back to the foreground (#1307). It only offers a reload: the open page keeps
// its forms and state until the person chooses to load the new version.
export function UpdateAvailableToast() {
  const [available, setAvailable] = useState(false)
  const lastCheck = useRef(0)
  const checking = useRef(false)

  useEffect(() => {
    let mounted = true
    const check = async () => {
      if (document.visibilityState !== 'visible' || checking.current) return
      const now = Date.now()
      if (now - lastCheck.current < VERSION_CHECK_INTERVAL_MS) return
      lastCheck.current = now
      checking.current = true
      try {
        const latest = await fetchServedEntryScripts()
        if (mounted && latest && hasNewEntryScripts(loadedEntryScripts(), latest)) setAvailable(true)
      } finally {
        checking.current = false
      }
    }
    const onVisibilityChange = () => { void check() }
    document.addEventListener('visibilitychange', onVisibilityChange)
    return () => {
      mounted = false
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  }, [])

  if (!available) return null
  return (
    <Toast
      message="A new version of Offbook is available."
      icon={<RefreshCw size={18} aria-hidden="true" className="shrink-0 text-accent" />}
      busy={false}
      actionLabel="Reload"
      onAction={() => window.location.reload()}
    />
  )
}
