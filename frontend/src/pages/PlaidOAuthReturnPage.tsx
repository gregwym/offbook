// PlaidOAuthReturnPage — /plaid/oauth-return (#502). OAuth institutions
// (Chase, BofA, Wells Fargo, …) finish sign-in on the bank's own site and
// redirect the whole tab back here, which loses Add account's in-memory Link
// state. We re-initialize Link with the link token stashed in sessionStorage
// plus `receivedRedirectUri`, then finish the same chain the originating page
// would have: exchange and sync for a new link
// (Add account), or just the syncs for an update-mode re-auth (Settings,
// #364). Every terminal state other than success shows a way back.
import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { usePlaidLink, type PlaidLinkError } from 'react-plaid-link'
import { Landmark } from 'lucide-react'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { exchangePublicToken, needsPlaidRelinkReview, syncItem } from '../api/plaid'
import {
  clearPendingLink,
  isLinkTokenExpired,
  loadPendingLink,
  savePendingLink,
  type PendingPlaidLink,
} from '../lib/plaidOAuth'
import { errMsg } from '../lib/errors'
import { PageHeader } from '../components/PageHeader'

type Step =
  | 'opening_link'
  | 'exchanging'
  | 'syncing'
  | 'done'
  | 'missing' // no stored session (new tab, storage cleared, already finished)
  | 'expired' // stored link token expired, or Plaid rejected it
  | 'exited' // user closed Link or Plaid reported an error
  | 'failed' // our exchange/sync call failed

type Initial = { step: Step; pending: PendingPlaidLink | null }

function initialState(): Initial {
  const pending = loadPendingLink()
  if (!pending) return { step: 'missing', pending: null }
  // Link already succeeded before a reload — resume the syncs (idempotent)
  // rather than reopening Link with a consumed token or exchanging twice.
  if (!pending.linkToken) {
    return pending.itemId ? { step: 'syncing', pending } : { step: 'missing', pending: null }
  }
  if (isLinkTokenExpired(pending)) return { step: 'expired', pending }
  return { step: 'opening_link', pending }
}

export function PlaidOAuthReturnPage() {
  const navigate = useNavigate()
  const [{ step: initialStep, pending }] = useState(initialState)
  const [step, setStep] = useState<Step>(initialStep)
  const [error, setError] = useState<string | null>(null)
  const [itemId, setItemId] = useState<string | null>(pending?.itemId ?? null)
  const mode = pending?.mode ?? 'new'
  const backTo = mode === 'update' ? RECONNECT_PATH : '/accounts/add'
  const backLabel = mode === 'update' ? 'Back to Settings' : 'Back to Add account'

  // Guards against StrictMode double-effects and a second onSuccess.
  const openedRef = useRef(false)
  const handledRef = useRef(false)
  const resumedRef = useRef(false)

  const runSyncs = useCallback(
    async (id: string) => {
      setError(null)
      try {
        setStep('syncing')
        await syncItem(id)
        clearPendingLink()
        setStep('done')
        navigate(mode === 'update' ? RECONNECT_PATH : '/accounts', { replace: true })
      } catch (e) {
        if (needsPlaidRelinkReview(e)) {
          clearPendingLink()
          navigate(RECONNECT_PATH, { replace: true })
          return
        }
        setError(errMsg(e))
        setStep('failed')
      }
    },
    [mode, navigate],
  )

  const onSuccess = useCallback(
    (publicToken: string) => {
      if (handledRef.current || !pending) return
      handledRef.current = true
      // Drop the token first: a reload from here on must never reopen Link.
      savePendingLink({ ...pending, linkToken: null })
      if (pending.mode === 'update') {
        // Update mode keeps the item's existing access_token; no exchange.
        if (pending.itemId) void runSyncs(pending.itemId)
        return
      }
      void (async () => {
        setStep('exchanging')
        let id: string
        try {
          id = (await exchangePublicToken(publicToken)).item_id
        } catch (e) {
          clearPendingLink()
          setError(errMsg(e))
          setStep('failed')
          return
        }
        savePendingLink({ ...pending, linkToken: null, itemId: id })
        setItemId(id)
        await runSyncs(id)
      })()
    },
    [pending, runSyncs],
  )

  const onExit = useCallback((err: PlaidLinkError | null) => {
    if (handledRef.current) return
    handledRef.current = true
    clearPendingLink()
    if (err?.error_code === 'INVALID_LINK_TOKEN') {
      setStep('expired')
      return
    }
    if (mode === 'new') {
      const state = err
        ? { plaidError: err.display_message || 'Plaid couldn’t finish the connection. Try again.' }
        : { plaidDismissed: true }
      navigate('/accounts/add', { replace: true, state })
      return
    }
    setError(err ? err.display_message || err.error_message || null : null)
    setStep('exited')
  }, [mode, navigate])

  const { open, ready, error: loadError } = usePlaidLink({
    token: step === 'opening_link' ? (pending?.linkToken ?? null) : null,
    receivedRedirectUri: step === 'opening_link' ? window.location.href : undefined,
    onSuccess,
    onExit,
  })

  useEffect(() => {
    if (step !== 'opening_link' || openedRef.current) return
    if (loadError) {
      clearPendingLink()
      return
    }
    if (ready) {
      openedRef.current = true
      open()
    }
  }, [step, ready, open, loadError])

  // Reload after a successful Link: pick the import back up.
  useEffect(() => {
    if (initialStep === 'syncing' && pending?.itemId && !resumedRef.current) {
      resumedRef.current = true
      void runSyncs(pending.itemId)
    }
  }, [initialStep, pending, runSyncs])

  const loadFailed = step === 'opening_link' && loadError
  const busy = (step === 'opening_link' && !loadFailed) || step === 'exchanging' || step === 'syncing' || step === 'done'

  return (
    <div className="max-w-xl">
      <PageHeader title={mode === 'update' ? 'Reauthorizing your connection' : 'Connecting your bank'} />
      <div className="card card-pad flex items-start gap-4">
        <span aria-hidden="true" className="grid size-12 shrink-0 place-items-center rounded-lg bg-tint text-accent"><Landmark size={22} /></span>
        {busy ? (
          <div role="status" aria-live="polite" className="flex min-h-12 items-center gap-2.5">
            <span aria-hidden="true" className="size-4 animate-spin rounded-full border-2 border-accent/35 border-t-accent" />
            {stepLabel(step)}
          </div>
        ) : (
          <div className="min-w-0 flex-1">
            <h2 role="alert" className="card-title">{loadFailed ? 'Plaid couldn’t load' : problemTitle(step, itemId)}</h2>
            <p className="mt-1 whitespace-pre-wrap text-[0.8125rem] text-sub">{loadFailed ? 'Return and try again.' : error ?? problemHint(step)}</p>
            <div className="mt-4 flex flex-wrap items-center gap-2">
              {step === 'failed' && itemId ? (
                <>
                  <button type="button" onClick={() => void runSyncs(itemId)} className="btn btn-primary">Retry import</button>
                  <Link to="/accounts" className="btn">Go to accounts</Link>
                </>
              ) : (
                <Link to={backTo} className="btn btn-primary">{backLabel}</Link>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  )
}

function stepLabel(s: Step): string {
  switch (s) {
    case 'opening_link':
      return 'Finishing bank sign-in with Plaid…'
    case 'exchanging':
      return 'Linking institution…'
    case 'syncing':
      return 'Syncing account data…'
    default:
      return 'Almost done…'
  }
}

function problemTitle(s: Step, itemId: string | null): string {
  switch (s) {
    case 'expired':
      return 'Your bank sign-in session expired'
    case 'missing':
      return 'We couldn’t find a bank sign-in to finish'
    case 'exited':
      return 'Bank sign-in didn’t finish'
    default:
      return itemId ? 'Connected, but the import didn’t finish' : 'Couldn’t link the institution'
  }
}

function problemHint(s: Step): string {
  switch (s) {
    case 'expired':
      return 'Plaid sign-in links are only valid for a few hours. Start again to get a fresh one.'
    case 'missing':
      return 'This page only works in the same browser tab you started connecting from. Start again from there.'
    case 'exited':
      return 'Nothing changed. You can start again whenever you’re ready.'
    default:
      return 'Something went wrong.'
  }
}
