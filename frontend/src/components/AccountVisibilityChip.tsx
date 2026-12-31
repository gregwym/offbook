import { useCallback, useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import {
  listAccountShares,
  setAccountShare,
  type AccountShareVisibility,
} from '../api/accountShares'
import { describeError } from '../lib/errors'
import { VISIBILITY_OPTIONS } from '../lib/shareVisibility'
import { VisibilityMenu } from './VisibilityMenu'

type Props = {
  accountID: number
  householdID: number
}

const KNOWN = new Set(VISIBILITY_OPTIONS.map((o) => o.value))

// AccountVisibilityChip shows what the household sees of an account
// and lets its owner change it.
// Read happens lazily on mount; PUT is optimistic with rollback on error.
export function AccountVisibilityChip({ accountID, householdID }: Props) {
  const [visibility, setVisibility] = useState<AccountShareVisibility>('private')
  const [state, setState] = useState<'loading' | 'ready' | 'saving' | 'unread' | 'unsaved' | 'stale'>('loading')

  const load = useCallback(() => listAccountShares(accountID)
    .then((shares) => {
      // A user is in one household at most, so an account has one share or none.
      const found = shares[0]?.visibility ?? 'private'
      // A level this page does not know is never guessed as another one.
      if (!KNOWN.has(found)) { setState('unread'); return }
      setVisibility(found)
      setState('ready')
    })
    .catch(() => setState('unread')), [accountID])
  useEffect(() => { void load() }, [load])

  const choose = async (next: AccountShareVisibility) => {
    if (next === visibility) return
    const prev = visibility
    setVisibility(next)
    setState('saving')
    try {
      await setAccountShare(accountID, householdID, next)
      setState('ready')
    } catch (err) {
      setVisibility(prev)
      const message = describeError(err).message.toLowerCase()
      // An old page sent a level the server no longer knows (or the page is
      // behind a reload): keep the old level and ask to refresh before choosing.
      setState(message.includes('refresh') ? 'stale' : 'unsaved')
    }
  }

  const current = VISIBILITY_OPTIONS.find((o) => o.value === visibility) ?? VISIBILITY_OPTIONS[0]
  const Icon = current.icon

  if (state === 'loading' || state === 'saving') {
    return <span className="badge opacity-60"><Icon size={12} /> {state === 'loading' ? '…' : current.label}</span>
  }
  // What the household sees is never guessed.
  if (state === 'unread') {
    return (
      <button type="button" className="badge badge-warn" onClick={() => { setState('loading'); void load() }}>
        <RefreshCw size={12} /> Couldn’t check sharing
      </button>
    )
  }
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <VisibilityMenu value={visibility} onChange={(next) => void choose(next)} />
      {state === 'unsaved' && <span role="alert" className="text-xs text-loss">Not saved. Try again.</span>}
      {state === 'stale' && <span role="alert" className="text-xs text-loss">Sharing options changed. Refresh the page, then choose again.</span>}
    </span>
  )
}
