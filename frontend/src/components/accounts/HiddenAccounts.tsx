import { useState } from 'react'
import { Eye } from 'lucide-react'
import { institutionLabel } from '../../lib/accountGroups'
import type { HiddenAccount } from '../../types/account'
import { Disclosure } from '../Disclosure'
import { AccountIcon } from './AccountIcon'

// HiddenAccounts lists what the owner put away, without amounts, and brings
// an account back. A failure shows above the page's list.
export function HiddenAccounts({ accounts, plaidNames, onShow }: {
  accounts: HiddenAccount[]
  plaidNames: Map<string, string>
  onShow: (account: HiddenAccount) => Promise<void>
}) {
  const [busy, setBusy] = useState(false)
  const show = async (account: HiddenAccount) => {
    setBusy(true)
    await onShow(account).catch(() => { /* the store keeps the reason */ })
    setBusy(false)
  }
  return (
    <div className="mt-4">
      <Disclosure title={`Hidden accounts (${accounts.length})`}>
        <ul>
          {accounts.map((a) => (
            <li key={a.id} className="flex items-center gap-3 border-t border-line px-3.5 py-3 md:px-5">
              <AccountIcon type={a.account_type} />
              <div className="min-w-0 flex-1 wrap-anywhere">
                <div className="font-semibold text-ink">{a.name}</div>
                <div className="text-xs text-sub">
                  {[institutionLabel(a, plaidNames), a.syncing && 'Still syncing'].filter(Boolean).join(' · ')}
                </div>
              </div>
              <button type="button" onClick={() => void show(a)} disabled={busy} className="btn btn-sm" aria-label={`Show ${a.name}`}>
                <Eye size={14} aria-hidden="true" /> Show
              </button>
            </li>
          ))}
        </ul>
      </Disclosure>
    </div>
  )
}
