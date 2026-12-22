import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { AlertTriangle, Landmark, Plug, RefreshCw, Trash2 } from 'lucide-react'
import { usePlaidLink, type PlaidLinkError } from 'react-plaid-link'
import { Link } from 'react-router-dom'
import { createLinkToken, disconnectItem, listItems, needsPlaidRelinkReview, syncItem } from '../api/plaid'
import { errMsg } from '../lib/errors'
import { clearPendingLink, savePendingLink } from '../lib/plaidOAuth'
import { LINKED_INSTITUTIONS_ID } from '../lib/plaidReconnect'
import type { PlaidItem } from '../types/plaid'
import { PlaidRelinkModal } from './PlaidRelinkModal'
import { SyncErrorsModal } from './SyncErrorsModal'
import { TimeAgo } from './TimeAgo'

export function LinkedInstitutions() {
  const [items, setItems] = useState<PlaidItem[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [disconnecting, setDisconnecting] = useState<string | null>(null)
  const [syncing, setSyncing] = useState<string | null>(null)
  const [relinkItem, setRelinkItem] = useState<PlaidItem | null>(null)
  const [errorModalItem, setErrorModalItem] = useState<PlaidItem | null>(null)

  const [reconnectItemID, setReconnectItemID] = useState<string | null>(null)
  const [reconnectToken, setReconnectToken] = useState<string | null>(null)
  // Keyed by item: a failed attempt clears reconnectItemID, so the message
  // must remember which row it belongs to or it never renders (#641).
  const [reconnectError, setReconnectError] = useState<{ itemID: string; message: string; afterLink?: boolean } | null>(null)

  const refresh = useCallback(() => {
    return listItems()
      .then((r) => {
        setItems(r.items)
        setError(null)
      })
      .catch((e: unknown) => setError(errMsg(e)))
      .finally(() => setLoading(false))
  }, [])

  useEffect(() => {
    // setState only fires inside the then/catch callbacks — the effect body
    // itself is sync-pure, satisfying react-hooks/set-state-in-effect.
    void refresh()
  }, [refresh])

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

  const onDisconnect = async (item: PlaidItem) => {
    const label = item.institution_name ?? item.plaid_item_id
    if (!window.confirm(`Disconnect ${label}? Existing accounts and transactions stay visible.`)) return
    setDisconnecting(item.plaid_item_id)
    setError(null)
    try {
      await disconnectItem(item.plaid_item_id)
      await refresh()
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setDisconnecting(null)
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
    <section id={LINKED_INSTITUTIONS_ID} className="scroll-mt-16 rounded-lg border border-gray-200 bg-surface md:scroll-mt-4">
      <div className="flex items-center justify-between border-b border-gray-200 px-5 py-3">
        <div className="flex items-center gap-2">
          <Plug size={16} className="text-gray-500" />
          <h2 className="text-base font-medium text-gray-900">Linked Institutions</h2>
        </div>
        <Link
          to="/accounts/add"
          className="rounded-md border border-gray-300 px-3 py-1.5 text-sm font-medium text-gray-700 hover:bg-gray-50"
        >
          Connect new
        </Link>
      </div>

      {error && (
        <div className="mx-5 mt-3 rounded-md border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          {error}
        </div>
      )}

      <div className="divide-y divide-gray-100">
        {loading && items.length === 0 && (
          <div className="px-5 py-6 text-center text-sm text-gray-400">Loading…</div>
        )}
        {!loading && items.length === 0 && (
          <div className="px-5 py-6 text-center text-sm text-gray-400">
            No linked institutions yet. Use Connect Bank to add one.
          </div>
        )}
        {items.map((it) => {
          const errCount = it.unresolved_sync_errors ?? 0
          const needsReconnect = it.last_sync_status === 'reauth_required'
          const reauthorizationData = it.reauthorize_for?.map((product) =>
            product === 'transactions' ? 'account transactions' : 'investment activity').join(' and ')
          const label = it.institution_name ?? it.plaid_item_id
          const duplicate = items.some((other) => other.id !== it.id && (other.institution_name ?? other.plaid_item_id) === label)
          const connectionDate = duplicate ? new Date(it.created_at).toLocaleString() : null
          const connectionLabel = connectionDate ? `${label}, connected ${connectionDate}` : label
          return (
            <div key={it.id} className={needsReconnect ? 'bg-amber-50/50' : undefined}>
              {/* Wraps on narrow screens so the actions drop below the name
                  and status instead of squeezing them to one word a line. */}
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3">
                <div className="flex min-w-[12rem] flex-1 items-center gap-4">
                  <div className="rounded-md bg-gray-50 p-2 text-gray-500">
                    <Landmark size={18} />
                  </div>
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-2">
                      <div className="truncate font-medium text-gray-900">{label}</div>
                      {errCount > 0 && (
                        <button
                          type="button"
                          onClick={() => setErrorModalItem(it)}
                          className="inline-flex items-center gap-1 rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800 hover:bg-amber-200"
                          aria-label={`Review ${errCount} sync errors for ${label}`}
                        >
                          <AlertTriangle size={12} />
                          {errCount}
                        </button>
                      )}
                    </div>
                    <div className="mt-0.5 text-xs text-gray-500">
                      {connectionDate && `Connected ${connectionDate} · `}
                      {statusSummary(it)}
                      {/* A reauth row's error is the raw Plaid code
                          (ITEM_LOGIN_REQUIRED: …) — the summary already says
                          what to do, so only other statuses show it (#641). */}
                      {it.last_sync_error && !needsReconnect ? ` · ${it.last_sync_error}` : ''}
                    </div>
                    {reauthorizationData && (
                      <p className="mt-0.5 text-xs text-gray-500">Reauthorize to share {reauthorizationData}.</p>
                    )}
                    {it.replaced && (
                      <p className="mt-0.5 text-xs text-gray-500">A newer connection now updates these accounts. You can disconnect this one.</p>
                    )}
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {it.needs_relink_review && (
                    <button
                      type="button"
                      onClick={() => setRelinkItem(it)}
                      className="min-h-[44px] rounded-md bg-amber-100 px-2.5 py-1 text-xs font-medium text-amber-800 md:min-h-0"
                      aria-label={`Review connection for ${connectionLabel}`}
                    >
                      Review connection
                    </button>
                  )}
                  {!needsReconnect && (
                    <button
                      type="button"
                      onClick={() => onSync(it)}
                      disabled={syncing === it.plaid_item_id || disconnecting === it.plaid_item_id}
                      className="inline-flex min-h-[44px] items-center gap-1 rounded-md border border-gray-300 px-2.5 py-1 text-xs font-medium text-gray-700 hover:bg-gray-50 disabled:opacity-50 md:min-h-0"
                      aria-label={`Sync ${connectionLabel}`}
                    >
                      <RefreshCw size={14} className={syncing === it.plaid_item_id ? 'animate-spin' : ''} />
                      {syncing === it.plaid_item_id ? 'Syncing…' : 'Sync'}
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => void onReconnect(it)}
                    disabled={reconnectItemID !== null || syncing === it.plaid_item_id || disconnecting === it.plaid_item_id}
                    className={`inline-flex min-h-[44px] items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium disabled:opacity-50 md:min-h-0 ${
                      needsReconnect
                        ? 'bg-amber-600 text-white hover:bg-amber-700'
                        : 'border border-gray-300 text-gray-700 hover:bg-gray-50'
                    }`}
                    aria-label={`Reauthorize ${connectionLabel}`}
                  >
                    {needsReconnect && <AlertTriangle size={14} aria-hidden="true" />}
                    {reconnectItemID === it.plaid_item_id ? 'Reauthorizing…' : 'Reauthorize'}
                  </button>
                  <button
                    type="button"
                    onClick={() => onDisconnect(it)}
                    disabled={disconnecting === it.plaid_item_id || syncing === it.plaid_item_id}
                    className="inline-flex min-h-[44px] items-center gap-1 rounded-md border border-gray-300 px-2.5 py-1 text-xs font-medium text-gray-700 hover:bg-gray-50 disabled:opacity-50 md:min-h-0"
                    aria-label={`Disconnect ${connectionLabel}`}
                  >
                    <Trash2 size={14} />
                    {disconnecting === it.plaid_item_id ? 'Working…' : 'Disconnect'}
                  </button>
                </div>
              </div>
              {reconnectError?.itemID === it.plaid_item_id && (
                <div role="alert" className="mx-5 mb-3 rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800">
                  {reconnectError.afterLink ? 'Reauthorization didn’t finish: ' : 'Couldn’t start reauthorization: '}
                  {reconnectError.message}
                </div>
              )}
            </div>
          )
        })}
      </div>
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
    </section>
  )
}

function statusSummary(it: PlaidItem): ReactNode {
  const status = it.last_sync_status
  const pending = it.transactions_pending ? ' · Waiting for the bank\'s first transactions' : ''
  switch (status) {
    case 'ok':
      return it.last_synced_at
        ? <>Synced <TimeAgo when={it.last_synced_at} />{pending}</>
        : `Synced${pending}`
    case 'ok_with_errors':
      if (it.holdings_notice) return <span className="text-amber-800">{it.holdings_notice}</span>
      return it.last_synced_at
        ? <>Synced <TimeAgo when={it.last_synced_at} /> (with errors){pending}</>
        : `Synced (with errors)${pending}`
    case 'syncing':
      return 'Syncing…'
    case 'error':
      return 'Last sync failed'
    case 'reauth_required':
      return it.last_synced_at ? (
        <>Your bank needs you to sign in again · last synced <TimeAgo when={it.last_synced_at} /></>
      ) : 'Your bank needs you to sign in again'
    case 'never':
      return 'Not yet synced'
    default:
      return status
  }
}
