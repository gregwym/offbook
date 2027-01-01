import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { AlertTriangle, Landmark, Plus, RefreshCw } from 'lucide-react'
import { usePlaidLink, type PlaidLinkError } from 'react-plaid-link'
import { Link } from 'react-router-dom'
import { createLinkToken, disconnectItem, LINKED_KEY, listItems, needsPlaidRelinkReview, syncItem, updateItemPreferences } from '../api/plaid'
import { errMsg } from '../lib/errors'
import { answerTo, refresh as read } from '../lib/readCache'
import { consentOf } from '../lib/plaidConsent'
import { clearPendingLink, savePendingLink } from '../lib/plaidOAuth'
import { needsSignIn, signInDue, syncHold, syncQuiet } from '../lib/syncReminder'
import { useReconnectStore } from '../store/reconnectStore'
import type { PlaidItem } from '../types/plaid'
import { ConfirmDialog } from './ConfirmDialog'
import { ConnectionPreferences } from './ConnectionPreferences'
import { DateDisplay } from './DateDisplay'
import { LastSuccess } from './LastSuccess'
import { LoadFailed } from './LoadFailed'
import { SettingsCard } from './settings/SettingsCard'
import { PlaidRelinkModal } from './PlaidRelinkModal'
import { SyncErrorsModal } from './SyncErrorsModal'
import { TimeAgo } from './TimeAgo'

type Linked = Awaited<ReturnType<typeof listItems>>

export function LinkedInstitutions() {
  const [items, setItems] = useState(() => answerTo<Linked>(LINKED_KEY).data?.items ?? [])
  // Read at least once, so an empty list means nothing is linked.
  const [loaded, setLoaded] = useState(() => answerTo(LINKED_KEY).data !== undefined)
  const [error, setError] = useState<string | null>(null)
  const [disconnecting, setDisconnecting] = useState<PlaidItem | null>(null)
  const [syncing, setSyncing] = useState<string | null>(null)
  const [relinkItem, setRelinkItem] = useState<PlaidItem | null>(null)
  const [errorModalItem, setErrorModalItem] = useState<PlaidItem | null>(null)

  const [reconnectItemID, setReconnectItemID] = useState<string | null>(null)
  const [reconnectToken, setReconnectToken] = useState<string | null>(null)
  // Keyed by item: a failed attempt clears reconnectItemID, so the message
  // must remember which row it belongs to or it never renders (#641).
  const [reconnectError, setReconnectError] = useState<{ itemID: string; message: string; afterLink?: boolean } | null>(null)

  // Counts the starts and ends of preference saves. A list read that overlaps
  // one may answer with what was there before, so it is read again.
  const writes = useRef(0)

  const refresh = useCallback(() => {
    const list = (): Promise<void> => {
      const before = writes.current
      return read(LINKED_KEY, listItems)
        .then((r) => {
          if (before !== writes.current) return list()
          setItems(r.items)
          setLoaded(true)
          setError(null)
        })
        .catch((e: unknown) => setError(errMsg(e)))
    }
    return list()
  }, [])

  useEffect(() => {
    // setState only fires inside the then/catch callbacks — the effect body
    // itself is sync-pure, satisfying react-hooks/set-state-in-effect.
    void refresh()
  }, [refresh])

  const onSavePreferences = async (item: PlaidItem, change: Parameters<typeof updateItemPreferences>[1]) => {
    writes.current++
    try {
      const saved = await updateItemPreferences(item.plaid_item_id, change)
      setItems((list) => list.map((it) => (it.id === saved.id ? saved : it)))
    } finally {
      writes.current++
    }
    void useReconnectStore.getState().load()
  }

  const onSync = async (item: PlaidItem) => {
    setSyncing(item.plaid_item_id)
    setError(null)
    try {
      await syncItem(item.plaid_item_id)
      await refresh()
    } catch (e) {
      if (needsPlaidRelinkReview(e)) {
        await refresh()
        setRelinkItem(item)
      } else {
        setError(errMsg(e))
      }
    } finally {
      setSyncing(null)
    }
  }

  const onReconnectSuccess = useCallback(() => {
    // Update-mode Link doesn't need a public_token exchange — the item's
    // access_token is unchanged. Resuming a sync is what actually clears
    // reauth_required once the credentials verify.
    clearPendingLink()
    setReconnectItemID(null)
    setReconnectToken(null)
    if (!reconnectItemID) return
    setSyncing(reconnectItemID)
    syncItem(reconnectItemID)
      .then(() => refresh())
      .catch((e: unknown) => {
        if (needsPlaidRelinkReview(e)) return refresh()
        setError(errMsg(e))
      })
      .finally(() => setSyncing(null))
  }, [reconnectItemID, refresh])

  const onReconnectExit = useCallback((exitError: PlaidLinkError | null) => {
    const itemID = reconnectItemID
    clearPendingLink()
    setReconnectItemID(null)
    setReconnectToken(null)
    if (exitError && itemID) {
      setReconnectError({
        itemID,
        message: exitError.display_message || exitError.error_message || 'Plaid closed before reauthorization finished.',
        afterLink: true,
      })
    }
  }, [reconnectItemID])

  const { open: openReconnectLink, ready: reconnectLinkReady } = usePlaidLink({
    token: reconnectToken,
    onSuccess: onReconnectSuccess,
    onExit: onReconnectExit,
  })

  useEffect(() => {
    if (reconnectToken && reconnectLinkReady) {
      openReconnectLink()
    }
  }, [reconnectToken, reconnectLinkReady, openReconnectLink])

  const onReconnect = async (item: PlaidItem) => {
    setReconnectError(null)
    setReconnectItemID(item.plaid_item_id)
    try {
      const t = await createLinkToken({ plaid_item_id: item.plaid_item_id })
      // OAuth banks resume on /plaid/oauth-return after a full-page
      // redirect (#502) — stash what that page needs to finish re-auth.
      savePendingLink({
        mode: 'update',
        linkToken: t.link_token,
        expiration: t.expiration,
        itemId: item.plaid_item_id,
      })
      setReconnectToken(t.link_token)
    } catch (e) {
      setReconnectError({ itemID: item.plaid_item_id, message: errMsg(e) })
      setReconnectItemID(null)
    }
  }

  return (
    <SettingsCard
      title="Linked institutions"
      sub="Where synced balances and transactions come from."
      action={<Link to="/accounts/add" className="btn btn-sm shrink-0"><Plus size={15} /> Connect new</Link>}
    >
      {error && loaded && <p role="alert" className="note note-error mb-3">{error}</p>}
      {error && !loaded ? <LoadFailed what="your linked institutions" retry={() => void refresh()} /> : items.length === 0 && (
        <p className="empty">{!loaded ? 'Loading…' : 'No linked institutions yet. Use Connect new to add one.'}</p>
      )}
      {items.some((it) => it.last_sync_status !== 'disconnected') && (
        <p className="mb-3 text-xs text-sub">
          The reminder counts from the last successful sync. 0 reminds you as soon as a bank needs you to sign in. While a reminder waits, that bank’s data stays out of date until you reauthorize.
          Pausing stops automatic sync and sign-in reminders for that connection.
        </p>
      )}
      {items.map((it) => {
        const errCount = it.unresolved_sync_errors ?? 0
        const needsReconnect = it.last_sync_status === 'reauth_required'
        const disconnected = it.last_sync_status === 'disconnected'
        const consent = consentOf(it)
        const paused = !disconnected && !!it.sync_paused
        // Why this connection is not asking for a sign-in it needs or will need.
        const held = syncHold(it)
        const consentDue = consent !== null && consent.state !== 'later' && !held
        const askSignIn = needsSignIn(it) && !held
        const reauthorizationData = it.reauthorize_for?.map((product) =>
          product === 'transactions' ? 'account transactions' : 'investment activity').join(' and ')
        const label = it.institution_name ?? it.plaid_item_id
        const duplicate = items.some((other) => other.id !== it.id && (other.institution_name ?? other.plaid_item_id) === label)
        const connectionDate = duplicate ? new Date(it.created_at).toLocaleString() : null
        const connectionLabel = connectionDate ? `${label}, connected ${connectionDate}` : label
        return (
          // Wraps on narrow screens so the actions drop below the name and
          // status instead of squeezing them to one word a line.
          <div key={it.id} role="group" aria-label={connectionLabel} className="flex flex-wrap items-center gap-x-4 gap-y-3 border-t border-line py-3.5 first:border-t-0">
            <div className="flex min-w-64 flex-1 items-start gap-3">
              <span aria-hidden="true" className="grid size-10 shrink-0 place-items-center rounded-md bg-tint text-accent"><Landmark size={18} /></span>
              <div className="min-w-0 flex-1 wrap-anywhere">
                <div className="flex flex-wrap items-center gap-2">
                  <h3 className="font-semibold text-ink">{label}</h3>
                  {paused && <span className="badge">Paused</span>}
                  {errCount > 0 && (
                    <button type="button" onClick={() => setErrorModalItem(it)} className="badge badge-warn" aria-label={`Review ${errCount} sync errors for ${label}`}>
                      <AlertTriangle size={12} /> {errCount}
                    </button>
                  )}
                </div>
                <div className={`mt-0.5 text-xs ${askSignIn || disconnected ? 'text-warn' : 'text-sub'}`}>
                  {connectionDate && `Connected ${connectionDate} · `}
                  {statusSummary(it)}
                  {/* A reauth row's error is the raw Plaid code
                      (ITEM_LOGIN_REQUIRED: …) — the summary already says
                      what to do, so only other statuses show it (#641). */}
                  {it.last_sync_error && !needsReconnect ? ` · ${it.last_sync_error}` : ''}
                </div>
                {consent && (
                  <p className={`mt-0.5 text-xs ${consentDue ? 'text-warn' : 'text-sub'}`}>
                    Access {consent.state === 'expired' ? 'expired' : 'expires'} <DateDisplay value={consent.day} />
                    {consentDue && '. Reauthorize to keep it updating.'}
                  </p>
                )}
                {reauthorizationData && <p className="mt-0.5 text-xs text-sub">Reauthorize to share {reauthorizationData}.</p>}
                {!!it.hidden_accounts?.length && <p className="mt-0.5 text-xs text-sub">Hidden: {it.hidden_accounts.join(', ')}</p>}
                {it.replaced && <p className="mt-0.5 text-xs text-sub">A newer connection now updates these accounts. You can disconnect this one.</p>}
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {it.needs_relink_review && (
                <button type="button" onClick={() => setRelinkItem(it)} className="btn btn-sm btn-primary" aria-label={`Review connection for ${connectionLabel}`}>
                  Review connection
                </button>
              )}
              {!needsReconnect && !disconnected && (
                <button type="button" onClick={() => onSync(it)} disabled={syncing === it.plaid_item_id} className="btn btn-sm" aria-label={`Sync ${connectionLabel}`}>
                  <RefreshCw size={14} className={syncing === it.plaid_item_id ? 'animate-spin' : ''} />
                  {syncing === it.plaid_item_id ? 'Syncing…' : 'Sync'}
                </button>
              )}
              {!disconnected && (
                <button
                  type="button"
                  onClick={() => void onReconnect(it)}
                  disabled={reconnectItemID !== null || syncing === it.plaid_item_id}
                  className={`btn btn-sm ${askSignIn || consentDue ? 'btn-primary' : ''}`}
                  aria-label={`Reauthorize ${connectionLabel}`}
                >
                  {reconnectItemID === it.plaid_item_id ? 'Reauthorizing…' : 'Reauthorize'}
                </button>
              )}
              <button type="button" onClick={() => setDisconnecting(it)} disabled={syncing === it.plaid_item_id} className="btn btn-sm btn-ghost btn-quiet-danger" aria-label={`Disconnect ${connectionLabel}`}>
                Disconnect
              </button>
            </div>
            {!disconnected && (
              <ConnectionPreferences item={it} label={connectionLabel} onSave={(change) => onSavePreferences(it, change)} />
            )}
            {reconnectError?.itemID === it.plaid_item_id && (
              <p role="alert" className="note note-warn w-full">
                {reconnectError.afterLink ? 'Reauthorization didn’t finish: ' : 'Couldn’t start reauthorization: '}
                {reconnectError.message}
              </p>
            )}
          </div>
        )
      })}
      {disconnecting && (
        <ConfirmDialog
          title={`Disconnect ${disconnecting.institution_name ?? disconnecting.plaid_item_id}?`}
          action="Disconnect"
          onConfirm={async () => {
            await disconnectItem(disconnecting.plaid_item_id)
            await refresh()
          }}
          onClose={() => setDisconnecting(null)}
        >
          {disconnecting.replaced || disconnecting.last_sync_status === 'disconnected'
            ? 'This ends Plaid’s access through this connection.'
            : 'This ends Plaid’s access to the bank, and its accounts stop updating.'} Existing accounts and transactions stay.
        </ConfirmDialog>
      )}
      {relinkItem && (
        <PlaidRelinkModal
          item={relinkItem}
          onClose={() => {
            setRelinkItem(null)
            void refresh()
          }}
        />
      )}
      {errorModalItem && (
        <SyncErrorsModal
          item={errorModalItem}
          onClose={() => {
            setErrorModalItem(null)
            // Refresh the badge count after potential resolutions.
            void refresh()
          }}
        />
      )}
    </SettingsCard>
  )
}

function statusSummary(it: PlaidItem): ReactNode {
  // Neutral words for a paused connection and a put-off reminder (#1174).
  const held = syncHold(it)
  if (!held) return syncSummary(it)
  const success = <LastSuccess connection={it} delayed={held === 'delayed'} />
  if (!syncQuiet(it)) return <>{syncSummary(it)} · {success}</>
  if (held === 'delayed') return <>Not updating until you sign in again · {success}</>
  return <>Auto-sync is paused · {needsSignIn(it) && 'Sign in again to sync · '}{success}</>
}

function syncSummary(it: PlaidItem): ReactNode {
  const status = signInDue(it) ? 'reauth_required' : it.last_sync_status
  const pending = it.transactions_pending ? ' · Waiting for the bank\'s first transactions' : ''
  switch (status) {
    case 'ok':
      return it.last_synced_at
        ? <>Synced <TimeAgo when={it.last_synced_at} />{pending}</>
        : `Synced${pending}`
    case 'ok_with_errors':
      if (it.holdings_notice) return <span className="text-warn">{it.holdings_notice}</span>
      return it.last_synced_at
        ? <>Synced <TimeAgo when={it.last_synced_at} /> (with errors){pending}</>
        : `Synced (with errors)${pending}`
    case 'syncing':
      return 'Syncing…'
    case 'error':
      return 'Last sync failed'
    case 'reauth_required': {
      const synced = it.last_complete_sync_at ?? it.last_synced_at
      return synced ? (
        <>Your bank needs you to sign in again · last synced <TimeAgo when={synced} /></>
      ) : 'Your bank needs you to sign in again'
    }
    case 'disconnected':
      return 'Disconnected in Offbook, but Plaid still has access. Disconnect again to end it.'
    case 'never':
      return 'Not yet synced'
    default:
      return status
  }
}
