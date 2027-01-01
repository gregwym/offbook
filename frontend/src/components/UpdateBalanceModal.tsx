// A report can establish the opening. Later differences are handled in Reconciliation.
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { updateAccountBalance } from '../api/accounts'
import { AccountBalance } from './AccountBalance'
import { AmountDisplay } from './AmountDisplay'
import { isFixedAssetType, isLiabilityType, type Account, type UpdateBalanceResult } from '../types/account'
import { absDecimal } from '../lib/decimal'
import { entryFromLedger, ledgerFromEntry } from '../lib/liabilityEntry'
import { LiabilityReading } from './LiabilityReading'
import { ModalShell } from './ModalShell'
import { errMsg } from '../lib/errors'
import { Field } from './Field'
import { inputClass } from './fieldStyles'
import { todayISO } from '../lib/today'

type Props = {
  account: Account
  onClose: () => void
  // Fires after a successful save so the host page can refetch.
  onUpdated?: (res: UpdateBalanceResult) => void
}

const DECIMAL = /^-?\d+(\.\d+)?$/

export function UpdateBalanceModal({ account, onClose, onUpdated }: Props) {
  // #667: a liability is entered as the amount owed, as the statement shows it.
  const [balance, setBalance] = useState(entryFromLedger(account.account_type, account.balance))
  const [asOf, setAsOf] = useState(todayISO())
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [result, setResult] = useState<UpdateBalanceResult | null>(null)
  // A past-dated save (#669) is the balance on that day, not today's: the
  // confirmation shows both, since later transactions still apply.
  const [saved, setSaved] = useState<{ balance: string; asOf: string } | null>(null)
  const liability = isLiabilityType(account.account_type)
  const fixedAsset = isFixedAssetType(account.account_type)

  const submit = async () => {
    setError(null)
    const entered = balance.replace(/[,\s$]/g, '')
    if (!DECIMAL.test(entered)) {
      setError(fixedAsset ? 'Enter the value as a number, e.g. 500000.' : 'Enter the balance as a number, e.g. 1234.56.')
      return
    }
    if (!asOf) {
      setError(fixedAsset ? 'Pick the date the value is from.' : 'Pick the date the balance is from.')
      return
    }
    if (asOf > todayISO()) {
      setError('The date can’t be in the future.')
      return
    }
    const value = ledgerFromEntry(account.account_type, entered)
    const pastDate = asOf === todayISO() ? null : asOf
    setSubmitting(true)
    try {
      // Leave as_of off for today so the backend stamps the observation "now".
      const res = await updateAccountBalance(account.id, pastDate ? { balance: value, as_of: pastDate } : { balance: value })
      setSaved(pastDate ? { balance: value, asOf: pastDate } : null)
      setResult(res)
      onUpdated?.(res)
    } catch (err) {
      setError(errMsg(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <ModalShell title={`${fixedAsset ? 'Update value' : 'Update balance'}: ${account.name}`} onClose={onClose} closeDisabled={submitting}>
      {result ? (
        <>
          <div className="sheet-body space-y-2 text-sm text-body" role="status">
            {saved && (
              <p>
                Saved{' '}
                <span className="font-semibold">
                  <AccountBalance balance={saved.balance} currency={account.currency} liability={liability} />
                </span>{' '}
                as your {fixedAsset ? 'value' : 'balance'} on {formatDay(saved.asOf)}.{' '}
                {fixedAsset ? 'Later value reports keep their own day.' : 'Transactions after that date still count.'}
              </p>
            )}
            <p>
              {saved ? (fixedAsset ? 'Value today is ' : 'Balance today is ') : (fixedAsset ? 'Value is now ' : 'Balance is now ')}
              <span className="font-semibold">
                <AccountBalance balance={result.account.balance} currency={account.currency} liability={liability} />
              </span>
              .
            </p>
            {result.recorded ? (
              <p>
                <RecordedDifference
                  amount={result.recorded.amount}
                  currency={account.currency}
                  liability={liability}
                  fixedAsset={fixedAsset}
                  day={saved ? formatDay(saved.asOf) : null}
                />{' '}
                {fixedAsset
                  ? 'The change is recorded as this account’s value update, so it doesn’t count as spending or income.'
                  : 'The difference is recorded as this account’s opening balance, so it doesn’t count as spending or income.'}
              </p>
            ) : (
              <p>
                {fixedAsset ? 'Value saved.' : 'Report saved. Review any difference in Reconciliation.'}
              </p>
            )}
            {!fixedAsset && (
              <Link
                to={`/accounts/${account.id}/reconciliation`}
                onClick={onClose}
                className="link inline-block"
              >
                View reconciliation
              </Link>
            )}
          </div>
          <div className="sheet-foot">
            <button
              type="button"
              onClick={onClose}
              className="btn btn-primary"
            >
              Done
            </button>
          </div>
        </>
      ) : (
        <>
          <div className="sheet-body space-y-4">
            <p className="text-xs text-sub">
              {fixedAsset
                ? 'Enter what the asset is worth. A past date records what it was worth on that day.'
                : liability ? 'Enter what your statement says you owe.' : 'Enter the balance your bank shows.'}{' '}
              {fixedAsset ? '' : 'The first report can set an opening balance.'}
            </p>
            {error && (
              <div role="alert" className="note note-error">
                {error}
              </div>
            )}
            <Field label={`${liability ? 'Amount owed' : fixedAsset ? 'Value' : 'Balance'} (${account.currency})`}>
              <input
                className={inputClass}
                value={balance}
                onChange={(e) => {
                  setBalance(e.target.value)
                  // #512: a stale "enter a number" error must not sit next
                  // to a value that is now valid.
                  if (error && DECIMAL.test(e.target.value.replace(/[,\s$]/g, ''))) setError(null)
                }}
                inputMode="decimal"
                aria-describedby={liability ? 'update-balance-reading' : undefined}
                autoFocus
              />
            </Field>
            {liability && (
              <div className="-mt-2">
                <LiabilityReading id="update-balance-reading" entered={balance} currency={account.currency} />
              </div>
            )}
            <Field label="As of">
              <input
                type="date"
                className={inputClass}
                value={asOf}
                max={todayISO()}
                onChange={(e) => setAsOf(e.target.value)}
                aria-describedby={asOf && asOf < todayISO() ? 'update-balance-past' : undefined}
              />
            </Field>
            {asOf && asOf < todayISO() && (
              <p id="update-balance-past" className="-mt-2 text-xs text-sub">
                {fixedAsset
                  ? `The value from ${formatDay(asOf)} on changes on the curve. Income, spending and cash flow stay the same.`
                  : `Offbook checks this against your transactions up to ${formatDay(asOf)}. Transactions after that date stay as they are.`}
              </p>
            )}
          </div>
          <div className="sheet-foot">
            <button type="button" onClick={onClose} disabled={submitting} className="btn">
              Cancel
            </button>
            <button
              type="button"
              onClick={() => void submit()}
              disabled={submitting}
              className="btn btn-primary"
            >
              {submitting ? 'Saving…' : fixedAsset ? 'Save value' : 'Save balance'}
            </button>
          </div>
        </>
      )}
    </ModalShell>
  )
}

// RecordedDifference says what Offbook changed to match the reported balance,
// as a plain sentence (#673): "Offbook added 100.00 on Aug 30 so your
// transactions add up to it." For a card or loan the stored sign is the
// opposite of what's owed, so it speaks in amount owed.
function RecordedDifference({ amount, currency, liability, fixedAsset, day }: {
  amount: string
  currency: string
  liability: boolean
  fixedAsset?: boolean
  day: string | null
}) {
  const up = !amount.trim().startsWith('-')
  const value = <AmountDisplay amount={absDecimal(amount)} currency={currency} className="font-semibold" />
  const on = day ? ` on ${day}` : ''
  if (fixedAsset) {
    return <>{up ? 'Offbook raised' : 'Offbook lowered'} the value by {value}{on} to match what you entered.</>
  }
  if (liability) {
    return up ? (
      <>Offbook took {value} off what you owe{on} so your transactions add up to it.</>
    ) : (
      <>Offbook added {value} to what you owe{on} so your transactions add up to it.</>
    )
  }
  return (
    <>
      Offbook {up ? 'added' : 'took off'} {value}
      {on} so your transactions add up to it.
    </>
  )
}

// formatDay renders a YYYY-MM-DD date for copy, e.g. "May 31, 2026".
function formatDay(iso: string): string {
  const [y, m, d] = iso.split('-').map(Number)
  return new Date(y, m - 1, d).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
}
