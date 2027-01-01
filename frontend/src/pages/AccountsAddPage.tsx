import { useCallback, useEffect, useRef, useState } from 'react'
import { errMsg } from '../lib/errors'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { usePlaidLink } from 'react-plaid-link'
import { Landmark, PenLine } from 'lucide-react'
import { useAccountsStore } from '../store/accountsStore'
import {
  createLinkToken,
  exchangePublicToken,
  needsPlaidRelinkReview,
  syncItem,
} from '../api/plaid'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { clearPendingLink, savePendingLink } from '../lib/plaidOAuth'
import { ledgerFromEntry } from '../lib/liabilityEntry'
import { todayISO } from '../lib/today'
import { BackLink } from '../components/BackLink'
import { PageHeader } from '../components/PageHeader'
import { LiabilityReading } from '../components/LiabilityReading'
import {
  ACCOUNT_TYPES,
  accountTypeLabel,
  isFixedAssetType,
  isLiabilityType,
  type AccountType,
  type CreateAccountInput,
} from '../types/account'
import { Field } from '../components/Field'
import { inputClass } from '../components/fieldStyles'

type Mode = 'picker' | 'manual' | 'dismissed'

type PlaidStep =
  | 'idle'
  | 'fetching_token'
  | 'opening_link'
  | 'exchanging'
  | 'syncing'
  | 'done'

export function AccountsAddPage() {
  const navigate = useNavigate()
  const { create } = useAccountsStore()
  const { state } = useLocation()
  const [mode, setMode] = useState<Mode>(state?.plaidDismissed ? 'dismissed' : 'picker')

  // Plaid sub-state.
  const [plaidStep, setPlaidStep] = useState<PlaidStep>('idle')
  const [plaidError, setPlaidError] = useState<string | null>(state?.plaidError ?? null)
  const [linkToken, setLinkToken] = useState<string | null>(null)
  const [notice, setNotice] = useState<string>()

  // Once the token exchange succeeds the bank is linked server-side. A later
  // sync failure must resume the sync for that item — re-opening Link would
  // create a duplicate Plaid item.
  const [linkedItemId, setLinkedItemId] = useState<string | null>(null)

  const runSyncs = useCallback(
    async (itemId: string) => {
      setPlaidError(null)
      try {
        setPlaidStep('syncing')
        await syncItem(itemId)
        setPlaidStep('done')
        navigate('/accounts')
      } catch (e) {
        if (needsPlaidRelinkReview(e)) {
          navigate(RECONNECT_PATH)
          return
        }
        setPlaidError(errMsg(e))
        setPlaidStep('idle')
      }
    },
    [navigate],
  )

  const runExchangeAndSync = useCallback(
    async (publicToken: string) => {
      // Link finished in-page (no OAuth redirect): the stashed resume
      // state for /plaid/oauth-return is no longer needed.
      clearPendingLink()
      setLinkToken(null)
      setPlaidError(null)
      setPlaidStep('exchanging')
      let itemId: string
      try {
        itemId = (await exchangePublicToken(publicToken)).item_id
      } catch (e) {
        setPlaidError(errMsg(e))
        setPlaidStep('idle')
        return
      }
      setLinkedItemId(itemId)
      await runSyncs(itemId)
    },
    [runSyncs],
  )

  const onExit = useCallback((err: string | null) => {
    clearPendingLink()
    setLinkToken(null)
    setPlaidStep('idle')
    if (err) {
      setPlaidError(err)
      return
    }
    setMode('dismissed')
  }, [])

  const startPlaid = async (product: 'transactions' | 'investments') => {
    clearPendingLink()
    setMode('picker')
    setPlaidError(null)
    setNotice(undefined)
    setPlaidStep('fetching_token')
    try {
      const t = await createLinkToken({ product })
      // OAuth banks leave the app and come back to /plaid/oauth-return as a
      // full-page redirect (#502); stash the token so that page can resume.
      savePendingLink({ mode: 'new', linkToken: t.link_token, expiration: t.expiration })
      setNotice(t.notice)
      setLinkToken(t.link_token)
      setPlaidStep('opening_link')
    } catch (e) {
      setPlaidError(errMsg(e))
      setPlaidStep('idle')
    }
  }

  const plaidBusy = plaidStep !== 'idle' && plaidStep !== 'done'

  return (
    <div>
      <BackLink to="/accounts" label="Accounts" />
      <PageHeader title="Add an account" sub="Connect a bank, credit card or brokerage through Plaid, or enter an account yourself." />

      {mode === 'picker' && (
        <div className="grid gap-4 md:grid-cols-2">
          <Tile
            icon={<Landmark size={22} />}
            title="Connect an institution"
            description="Sync bank and credit card transactions and investment holdings through Plaid."
            primary
            onClick={() => void startPlaid('transactions')}
            busyLabel={plaidLabel(plaidStep)}
            error={plaidError}
            linked={linkedItemId !== null}
            onRetry={linkedItemId ? () => void runSyncs(linkedItemId) : () => void startPlaid('transactions')}
            onInvestments={linkedItemId ? undefined : () => void startPlaid('investments')}
          />
          <Tile
            icon={<PenLine size={22} />}
            title="Add manually"
            description="For accounts Plaid can't reach — crypto wallets, foreign banks, cash, retirement, property."
            disabled={plaidBusy}
            onClick={() => setMode('manual')}
          />
        </div>
      )}

      {linkToken && <NewLink token={linkToken} onSuccess={runExchangeAndSync} onExit={onExit} />}
      {notice && <p role="status" className="note note-warn mt-4">{notice}</p>}

      {mode !== 'picker' && (
        <ManualAccountForm
          dismissed={mode === 'dismissed'}
          onRetry={() => void startPlaid('transactions')}
          onInvestments={() => void startPlaid('investments')}
          onCreated={async (input) => {
            const account = await create(input)
            // Accounts confirms the new account and offers importing its
            // transactions as the next step (#520).
            navigate('/accounts', { state: { created: { id: account.id, name: account.name } } })
          }}
          onBack={() => {
            setPlaidError(null)
            setMode('picker')
          }}
        />
      )}
    </div>
  )
}

type TileProps = {
  icon: React.ReactNode
  title: string
  description: string
  primary?: boolean
  disabled?: boolean
  busyLabel?: string
  onClick: () => void
  error?: string | null
  onRetry?: () => void
  linked?: boolean
  onInvestments?: () => void
}

function Tile({
  icon,
  title,
  description,
  primary,
  disabled,
  busyLabel,
  onClick,
  error,
  onRetry,
  linked,
  onInvestments,
}: TileProps) {
  return (
    <section className="card card-pad flex flex-col items-start gap-4">
      <span aria-hidden="true" className="grid size-12 place-items-center rounded-lg bg-tint text-accent">{icon}</span>
      <div>
        <h2 className="card-title">{title}</h2>
        <p className="mt-1 text-[0.8125rem] text-sub">{description}</p>
      </div>
      {error ? (
        <div className="note note-error w-full">
          <div role="alert" className="font-semibold">
            {linked ? 'Connected, but the import didn’t finish' : 'Couldn’t connect through Plaid'}
          </div>
          <div className="mt-1 whitespace-pre-wrap">{error}</div>
          <div className="mt-3 flex flex-wrap items-center gap-2">
            {onRetry && <button type="button" onClick={onRetry} className="btn btn-sm">{linked ? 'Retry import' : 'Retry'}</button>}
            {onInvestments && <button type="button" className="btn btn-sm" onClick={onInvestments}>Retry with investments only</button>}
            {linked && <Link to="/accounts" className="btn btn-sm">Go to accounts</Link>}
          </div>
        </div>
      ) : busyLabel ? (
        <p role="status" className="mt-auto flex min-h-10 items-center">{busyLabel}</p>
      ) : linked ? null : (
        <button type="button" onClick={onClick} disabled={disabled} className={`btn mt-auto ${primary ? 'btn-primary' : ''}`}>{title}</button>
      )}
    </section>
  )
}

// Mount a fresh Link instance for each attempt. A prior token can still
// report ready while the SDK is creating its replacement.
function NewLink({ token, onSuccess, onExit }: {
  token: string
  onSuccess: (publicToken: string) => void
  onExit: (err: string | null) => void
}) {
  const opened = useRef(false)
  const handled = useRef(false)
  const { open, ready, error } = usePlaidLink({
    token,
    onSuccess: (publicToken) => {
      if (handled.current) return
      handled.current = true
      onSuccess(publicToken)
    },
    onExit: (err) => {
      if (handled.current) return
      handled.current = true
      onExit(err ? err.display_message || 'Plaid couldn’t finish the connection. Try again.' : null)
    },
  })
  useEffect(() => {
    if (opened.current || (!ready && !error)) return
    opened.current = true
    if (error) {
      onExit('Plaid couldn’t load. Try again.')
    } else {
      open()
    }
  }, [ready, error, open, onExit])
  return null
}

function ManualAccountForm({
  dismissed,
  onRetry,
  onInvestments,
  onCreated,
  onBack,
}: {
  dismissed: boolean
  onRetry: () => void
  onInvestments: () => void
  onCreated: (input: CreateAccountInput) => Promise<void>
  onBack: () => void
}) {
  const [name, setName] = useState('')
  const [institution, setInstitution] = useState('')
  const [accountType, setAccountType] = useState<AccountType>('checking')
  const [currency, setCurrency] = useState('USD')
  const [balance, setBalance] = useState('0')
  const [asOf, setAsOf] = useState(todayISO())
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const fixedAsset = isFixedAssetType(accountType)

  const submit = async (e?: React.FormEvent) => {
    e?.preventDefault()
    if (!name.trim()) {
      setError('Name is required.')
      return
    }
    if (!fixedAsset && !institution.trim()) {
      setError('Institution is required — the bank or provider, e.g. Ally Bank.')
      return
    }
    if (currency.trim().length !== 3) {
      setError('Currency must be a 3-letter code.')
      return
    }
    const opening = balance.replace(/[,\s$]/g, '') || '0'
    if (!/^-?\d+(\.\d+)?$/.test(opening)) {
      setError(fixedAsset ? 'Enter the value as a number, e.g. 500000.' : 'Enter the balance as a number, e.g. 1234.56.')
      return
    }
    if (fixedAsset) {
      if (!asOf) {
        setError('Pick the date the value is from.')
        return
      }
      if (asOf > todayISO()) {
        setError('The date can’t be in the future.')
        return
      }
    }
    setError(null)
    setSubmitting(true)
    try {
      await onCreated({
        name: name.trim(),
        institution_slug: institution.trim(),
        account_type: accountType,
        currency: currency.trim().toUpperCase(),
        // #667: a liability's entry is the amount owed; the API stores it negative.
        balance: ledgerFromEntry(accountType, opening),
        ...(fixedAsset ? { balance_as_of: asOf } : {}),
      })
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <form onSubmit={(e) => void submit(e)} noValidate className="card card-pad max-w-xl">
      {dismissed && (
        <div className="note note-warn mb-4">
          Plaid was dismissed. You can finish adding the account manually here.
          <div className="mt-3 flex flex-wrap gap-2">
            <button type="button" onClick={onRetry} className="btn btn-sm">Try Plaid again</button>
            <button type="button" onClick={onInvestments} className="btn btn-sm">Retry with investments only</button>
          </div>
        </div>
      )}
      <h2 className="card-title">Add an account manually</h2>
      <p className="mt-1 text-[0.8125rem] text-sub">
        You can add the holder name and full account number later from Accounts.
      </p>

      <div className="mt-5 space-y-4">
        {error && (
          <div role="alert" className="note note-error">
            {error}
          </div>
        )}
        <Field label="Account name">
          <input
            className={inputClass}
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={fixedAsset ? 'e.g. Home' : 'e.g. Ally HYSA'}
            autoFocus
          />
        </Field>
        <Field label={fixedAsset ? 'Institution (optional)' : 'Institution'}>
          <input
            className={inputClass}
            value={institution}
            onChange={(e) => setInstitution(e.target.value)}
            placeholder={fixedAsset ? 'Optional' : 'e.g. Ally Bank'}
          />
        </Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Type">
            <select
              className={inputClass}
              value={accountType}
              onChange={(e) => setAccountType(e.target.value as AccountType)}
            >
              {ACCOUNT_TYPES.map((t) => (
                <option key={t} value={t}>
                  {accountTypeLabel(t)}
                </option>
              ))}
            </select>
          </Field>
          <Field label="Currency">
            <input
              className={inputClass}
              value={currency}
              maxLength={3}
              onChange={(e) => setCurrency(e.target.value.toUpperCase())}
            />
          </Field>
        </div>
        <Field label={isLiabilityType(accountType) ? 'Amount owed (optional)' : fixedAsset ? 'Current value (optional)' : 'Current balance (optional)'}>
          <input
            className={inputClass}
            value={balance}
            onChange={(e) => setBalance(e.target.value)}
            inputMode="decimal"
            aria-describedby={fixedAsset ? 'manual-value-date-hint' : 'manual-balance-hint'}
          />
        </Field>
        {fixedAsset && (
          <Field label="As of">
            <input
              type="date"
              className={inputClass}
              value={asOf}
              max={todayISO()}
              onChange={(e) => setAsOf(e.target.value)}
              aria-describedby="manual-value-date-hint"
            />
            <p id="manual-value-date-hint" className="mt-1 text-xs text-sub">
              What it is worth on this date. You can update it later.
            </p>
          </Field>
        )}
        {isLiabilityType(accountType) ? (
          <div className="-mt-2">
            <LiabilityReading id="manual-balance-hint" entered={balance} currency={currency.trim().toUpperCase() || 'USD'} />
          </div>
        ) : !fixedAsset && (
          <p id="manual-balance-hint" className="-mt-2 text-xs text-sub">
            What the bank shows today. You can update it later.
          </p>
        )}
      </div>

      <div className="mt-5 flex justify-end gap-2">
        <button
          type="button"
          onClick={onBack}
          className="btn"
        >
          Back
        </button>
        <button
          type="submit"
          disabled={submitting}
          className="btn btn-primary"
        >
          {submitting ? 'Creating…' : 'Create account'}
        </button>
      </div>
    </form>
  )
}

function plaidLabel(s: PlaidStep): string | undefined {
  switch (s) {
    case 'idle':
    case 'done':
      return undefined
    case 'fetching_token':
      return 'Preparing…'
    case 'opening_link':
      return 'Opening Plaid…'
    case 'exchanging':
      return 'Linking institution…'
    case 'syncing':
      return 'Syncing account data…'
  }
}
